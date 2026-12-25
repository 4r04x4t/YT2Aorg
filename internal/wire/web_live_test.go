package wire

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	telegramadapter "github.com/4r04x4t/YT2Aorg/internal/adapters/telegram"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	corebot "github.com/4r04x4t/YT2Aorg/internal/core/bot"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// The tests here run the complete server. They fail when a part is connected
// past the hub, the gate or the watch for new keys, which no test of a single
// part can notice.

// complete gives the server its tools and keys, so that the queue runs.
func (s *webServer) complete() {
	s.t.Helper()
	if runtime.GOOS == "windows" {
		s.t.Skip("uses shell scripts as tools")
	}
	s.installTools()
	s.archiveOrg().accepted.Store(markerAccess)
	if _, err := s.w.SaveCredentials(s.t.Context(), markerAccess, markerSecret); err != nil {
		s.t.Fatal(err)
	}
	s.w.sys.Host.LookEvery = 5 * time.Millisecond
}

// jobEvents passes on the state of every job that the event stream reports.
func (s *webServer) jobEvents(ctx context.Context) <-chan [2]string {
	s.t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+"/api/v1/events", nil)
	if err != nil {
		s.t.Fatal(err)
	}
	request.Header.Set("Cookie", s.cookie)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		s.t.Fatal(err)
	}
	wantEqual(s.t, "event stream", response.StatusCode, http.StatusOK)
	states := make(chan [2]string, 100)
	go func() {
		defer close(states)
		defer func() { _ = response.Body.Close() }()
		name := ""
		for lines := bufio.NewScanner(response.Body); lines.Scan(); {
			if text, ok := strings.CutPrefix(lines.Text(), "event: "); ok {
				name = text
			}
			data, ok := strings.CutPrefix(lines.Text(), "data: ")
			var job struct{ ID, State string }
			if ok && name == "job" && json.Unmarshal([]byte(data), &job) == nil {
				states <- [2]string{job.ID, job.State}
			}
		}
	}()
	return states
}

func TestChangesOfTheWholeServerReachThePage(t *testing.T) {
	s := newWebServer(t)
	s.complete()
	getenv := s.w.sys.Getenv
	s.w.sys.Getenv = func(key string) string {
		if key == "YT2AORG_TELEGRAM_TOKEN" {
			return "123456789:test-token"
		}
		return getenv(key)
	}
	url, messages := fakeBotAPI(t)
	s.w.sys.TelegramOptions = []telegramadapter.Option{telegramadapter.WithServerURL(url)}
	s.cfg.Telegram.Users = []config.TelegramUser{{ID: 10, Role: corebot.RoleAdmin, Language: "en"}}
	s.start()
	s.login()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	states := s.jobEvents(ctx)
	reported := func(what, id string, want domain.JobState) {
		t.Helper()
		for got := range states {
			if got == [2]string{id, string(want)} {
				return
			}
		}
		t.Fatalf("%s was never reported", what)
	}
	// The jobs are stored past the hub, so only what the server does is reported.
	store := s.openStore()
	job, err := store.Enqueue(ctx, domain.Job{URL: "https://site.example/video"})
	wantErr(t, "add a job", err, nil)
	reported("a job that a worker ended", job.ID, domain.JobFailed)
	later, err := store.Enqueue(ctx, domain.Job{URL: "https://site.example/later", NotBefore: time.Now().Add(time.Hour)})
	wantErr(t, "add a job for later", err, nil)
	messages <- "/cancel " + later.ID
	reported("a job that somebody cancelled in Telegram", later.ID, domain.JobCancelled)
	s.end()
}

// A channel in its quiet hours is moved to their end without any request, so it
// tells whether the observer has been there.
func TestObserverWaitsForTheSetup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses shell scripts as tools")
	}
	s := newWebServer(t)
	s.archiveOrg().accepted.Store(markerAccess)
	wantErr(t, "folder", ensureDirs(s.paths.Data), nil)
	store := s.openStore()
	due := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	channel := domain.Channel{
		ID: "UCExample0Channel0000000", URL: "https://www.youtube.com/channel/UCExample0Channel0000000", Collection: "test_collection",
		Auto: true, NextCheck: due, Options: domain.ChannelOptions{Interval: time.Hour, QuietStart: "00:00", QuietEnd: "23:59"},
	}
	if now := time.Now(); now.Hour() == 23 && now.Minute() >= 58 {
		channel.Options.QuietStart, channel.Options.QuietEnd = "12:00", "11:59"
	}
	wantErr(t, "add a channel", store.CreateChannel(t.Context(), channel), nil)
	visited := func() bool {
		stored, err := store.GetChannel(t.Context(), channel.ID)
		return err == nil && !stored.NextCheck.Equal(due)
	}
	s.w.sys.Host.LookEvery = 5 * time.Millisecond
	s.start()
	time.Sleep(500 * time.Millisecond)
	wantEqual(t, "the observer works before the setup is complete", visited(), false)
	s.installTools()
	_, err := s.w.SaveCredentials(t.Context(), markerAccess, markerSecret)
	wantErr(t, "save the keys", err, nil)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	waitUntil(ctx, t, s.done, visited)
	s.end()
}

// Keys that somebody replaces in a terminal are used at the next look while
// something is missing, and what was known about the old ones is forgotten.
func TestKeysFromATerminalAreNoticed(t *testing.T) {
	s := newWebServer(t)
	s.complete()
	wantErr(t, "remove ffmpeg", os.Remove(filepath.Join(s.paths.Bin, "ffmpeg")), nil)
	s.start()
	s.login()
	state := func() string {
		var keys struct{ State string }
		s.call("GET", "/api/v1/settings/archive-keys", nil, &keys)
		return keys.State
	}
	s.call("PUT", "/api/v1/settings/archive-keys", map[string]string{"access_key": markerAccess, "secret_key": markerSecret}, nil)
	wantEqual(t, "keys of the page", state(), app.KeysAccepted)
	_, err := s.w.SaveCredentials(t.Context(), "TERMINALaccess", "TERMINALsecret")
	wantErr(t, "setup in a terminal", err, nil)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	waitUntil(ctx, t, s.done, func() bool { return state() == app.KeysUnknown })
	s.end()
}

// acceptingArchive knows no item and accepts every key.
type acceptingArchive struct{ ports.Archive }

func (acceptingArchive) Find(context.Context, domain.Info) (domain.ExistingItem, bool, error) {
	return domain.ExistingItem{}, false, nil
}
func (acceptingArchive) CheckKeys(context.Context) error { return nil }

func TestAnswerAboutOldKeysIsForgotten(t *testing.T) {
	s := newWebServer(t)
	s.complete()
	shared := &sharedArchiver{w: s.w, cfg: s.cfg, paths: s.paths}
	vault := s.w.newKeyVault(shared)
	archiver, err := shared.get(t.Context())
	wantErr(t, "archiver", err, nil)
	const video = "https://site.example/video"
	archiver.Store, archiver.Resolver = acceptingArchive{}, &wireResolver{entries: []ports.Entry{{ID: "video", URL: video}}}
	_, err = archiver.ArchiveMany(t.Context(), []string{video}, app.Options{})
	wantErr(t, "run", err, nil)
	wantEqual(t, "answer about the first keys", shared.keyAnswer(), app.KeysAccepted)
	_, err = vault.Save(t.Context(), "SECONDaccess", "SECONDsecret")
	wantErr(t, "save", err, nil)
	wantEqual(t, "answer about the second keys", shared.keyAnswer(), "")
}

func TestLostToolComesBackByItself(t *testing.T) {
	s := newWebServer(t)
	s.complete()
	s.start()
	s.login()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	program := filepath.Join(s.paths.Bin, "yt-dlp")
	missing := func() string { return s.setup("GET", "/api/v1/setup") }
	// Until the first look has ended, the page lists nothing and is not ready.
	waitUntil(ctx, t, s.done, func() bool {
		var page setupAnswer
		return s.call("GET", "/api/v1/setup", nil, &page) == http.StatusOK && page.Ready
	})
	wantErr(t, "lose yt-dlp", os.Rename(program, program+".away"), nil)
	wantEqual(t, "missing after a look", s.setup("POST", "/api/v1/setup/check"), "ytdlp")
	link := map[string]string{"text": "https://www.youtube.com/watch?v=aaaaaaaaaaa"}
	wantEqual(t, "preview without yt-dlp", s.call("POST", "/api/v1/previews", link, nil), http.StatusServiceUnavailable)
	wantErr(t, "bring yt-dlp back", os.Rename(program+".away", program), nil)
	waitUntil(ctx, t, s.done, func() bool { return missing() == "" }) // nobody asks for a check
	wantEqual(t, "preview with yt-dlp", s.call("POST", "/api/v1/previews", link, nil), http.StatusAccepted)
	s.end()
}

func TestServerStartsWithoutItsCookiesFile(t *testing.T) {
	s := newWebServer(t)
	s.complete()
	s.cfg.Cookies = filepath.Join(t.TempDir(), "cookies.txt")
	status, err := s.w.serverStatus(t.Context(), s.cfg, s.paths)
	wantErr(t, "status", err, nil)
	wantEqual(t, "ready", status.Ready, false)
	queue, err := s.w.queueStatus(t.Context(), s.cfg, s.paths)
	wantErr(t, "status without the web interface", err, nil)
	wantEqual(t, "ready without the web interface", queue.Ready, false)
	at := slices.IndexFunc(status.Checks, func(check cli.CheckItem) bool { return check.Name == cookiesFileName })
	if at < 0 || status.Checks[at].OK || !strings.Contains(status.Checks[at].Detail, s.cfg.Cookies) || status.Checks[at].Hint == "" {
		t.Fatalf("checks = %+v", status.Checks)
	}
	s.start()
	s.login()
	var setup struct {
		Items []struct{ ID, State, Detail string }
	}
	s.call("GET", "/api/v1/setup", nil, &setup)
	last := setup.Items[len(setup.Items)-1]
	if last.ID != app.PartCookiesFile || last.State != app.PartMissing || !strings.Contains(last.Detail, s.cfg.Cookies) {
		t.Errorf("setup = %+v", setup.Items)
	}
	wantErr(t, "folder instead of a file", os.Mkdir(s.cfg.Cookies, 0o700), nil)
	wantEqual(t, "a folder", cookiesItem(s.cfg.Cookies).OK, false)
	wantErr(t, "copy the file", os.Remove(s.cfg.Cookies), nil)
	wantErr(t, "copy the file", os.WriteFile(s.cfg.Cookies, []byte("# Netscape HTTP Cookie File\n"), 0o600), nil)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	waitUntil(ctx, t, s.done, func() bool {
		var overview struct{ Server struct{ Queue string } }
		s.call("GET", "/api/v1/overview", nil, &overview)
		return overview.Server.Queue == app.ServerRunning
	})
	s.end()
}

// Whoever sets cookies because of a bot check restarts the server for them.
func TestNewCookiesEndThePauseAtTheStart(t *testing.T) {
	s := newWebServer(t)
	s.complete()
	wantErr(t, "folder", ensureDirs(s.paths.Data), nil)
	store := s.openStore()
	paused := func() bool {
		t.Helper()
		pauses, err := store.SitePauses(t.Context())
		wantErr(t, "pauses", err, nil)
		return len(pauses) > 0
	}
	wantErr(t, "pause", store.PauseSite(t.Context(), "youtube.com", time.Now().Add(time.Hour)), nil)
	s.start()
	s.end()
	wantEqual(t, "paused after a restart without a change", paused(), true)

	s.cfg.Cookies = filepath.Join(t.TempDir(), "cookies.txt")
	wantErr(t, "cookies", os.WriteFile(s.cfg.Cookies, nil, 0o600), nil)
	old := time.Now().Add(-time.Hour)
	wantErr(t, "older cookies", os.Chtimes(s.cfg.Cookies, old, old), nil)
	s.start()
	s.end()
	wantEqual(t, "paused after a restart with the old cookies", paused(), true)

	later := time.Now().Add(time.Minute)
	wantErr(t, "newer cookies", os.Chtimes(s.cfg.Cookies, later, later), nil)
	s.start()
	s.end()
	wantEqual(t, "paused after a restart with new cookies", paused(), false)
}

// A full disk is no missing part of the setup: the server starts, the queue waits, and
// the page says why. Whatever is downloaded already can still be uploaded.
func TestFullDiskDoesNotStopTheServer(t *testing.T) {
	s := newWebServer(t)
	s.complete()
	s.cfg.Reserve = 1 << 62
	status, err := s.w.serverStatus(t.Context(), s.cfg, s.paths)
	wantErr(t, "status", err, nil)
	wantEqual(t, "ready", status.Ready, true)
	s.start()
	s.login()
	var setup struct {
		Ready bool
		Items []struct {
			ID, State string
			Required  bool
		}
	}
	s.call("GET", "/api/v1/setup", nil, &setup)
	at := slices.IndexFunc(setup.Items, func(item struct {
		ID, State string
		Required  bool
	}) bool {
		return item.ID == app.PartWorkDir
	})
	if !setup.Ready || at < 0 || setup.Items[at].State != app.PartMissing || setup.Items[at].Required {
		t.Errorf("setup = %+v", setup)
	}
	store := s.openStore()
	job, err := store.Enqueue(t.Context(), domain.Job{URL: "https://www.youtube.com/watch?v=aaaaaaaaaaa"})
	wantErr(t, "add a job", err, nil)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	var overview struct {
		Server  struct{ Queue, Hold string }
		Notices []struct{ Code string }
	}
	waitUntil(ctx, t, s.done, func() bool {
		s.call("GET", "/api/v1/overview", nil, &overview)
		return overview.Server.Hold == app.ProblemDiskFull
	})
	wantEqual(t, "queue", overview.Server.Queue, app.ServerHeld)
	if len(overview.Notices) != 1 || overview.Notices[0].Code != app.ProblemDiskFull {
		t.Errorf("notices = %+v", overview.Notices)
	}
	stored, err := store.Get(t.Context(), job.ID)
	wantErr(t, "job", err, nil)
	wantEqual(t, "the job waits", stored.State, domain.JobQueued)
	s.end()
}
