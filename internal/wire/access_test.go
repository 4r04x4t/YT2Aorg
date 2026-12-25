package wire

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	loginMarker   = "s3cr3t-login-value"
	renewedMarker = "s3cr3t-renewed-value"
	memberChannel = "UCaaaaaaaaaaaaaaaaaaaaaa"
	memberVideo   = "https://www.youtube.com/watch?v=aaaaaaaaaaa"
	loginFile     = "# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t0\tLOGIN_INFO\t" + loginMarker + "\n" +
		".youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\t" + loginMarker + "\n"

	// membersYtDlp shows a video for members only to a visitor with cookies. Like
	// yt-dlp, it adds a cookie that the site has renewed.
	membersYtDlp = `#!/bin/sh
printf '%s\n' "$*" >> '@LOG@'
cookies= dir= download=
while [ $# -gt 0 ]; do
	case $1 in
	--cookies) cookies=$2; shift ;;
	-P) dir=$2; shift ;;
	--write-info-json) download=1 ;;
	esac
	shift
done
if [ -z "$cookies" ]; then
	echo 'ERROR: [youtube] aaaaaaaaaaa: Join this channel to get access to members-only content like this video, and other exclusive perks.' >&2
	exit 1
fi
printf '.youtube.com\tTRUE\t/\tTRUE\t0\tROTATED\t@RENEWED@\n' >> "$cookies"
info='{"id":"aaaaaaaaaaa","extractor":"youtube","webpage_url":"@URL@","title":"Members film","channel_id":"@CHANNEL@","channel":"Name","availability":"subscriber_only","filesize_approx":5,"formats":[{"cookies":"LOGIN_INFO=@LOGIN@"}]}'
if [ -n "$download" ]; then
	printf '%s' "$info" > "$dir/aaaaaaaaaaa.info.json"
	printf 'media' > "$dir/aaaaaaaaaaa.webm"
	echo 'yt2aorg-selected "aaaaaaaaaaa.webm" null'
	echo "yt2aorg-finished \"$dir/aaaaaaaaaaa.webm\""
else
	printf '%s\n' "$info"
fi
`
)

// membersServer is an installation with the fake yt-dlp and an archive.org that
// holds nothing.
type membersServer struct {
	t     *testing.T
	w     *wiring
	cfg   config.Config
	paths config.Paths
	calls string // the arguments of every yt-dlp call

	mu   sync.Mutex
	puts []string
	log  bytes.Buffer
}

func (s *membersServer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.log.Write(p)
}

func newMembersServer(t *testing.T) *membersServer {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake yt-dlp")
	}
	s := &membersServer{t: t, cfg: config.Default(), calls: filepath.Join(t.TempDir(), "calls")}
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut:
			s.mu.Lock()
			s.puts = append(s.puts, r.URL.Path)
			s.mu.Unlock()
		case r.URL.Query().Has("check_auth"):
			_, _ = w.Write([]byte(`{"authorized":true,"username":"u"}`))
		case strings.HasPrefix(r.URL.Path, "/metadata/"):
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{"response":{"numFound":0,"start":0,"docs":[]}}`))
		}
	}))
	t.Cleanup(remote.Close)
	sys, _ := testSystem(t)
	getenv := sys.Getenv
	sys.Getenv = func(key string) string {
		if key == "IA_ACCESS_KEY_ID" || key == "IA_SECRET_ACCESS_KEY" {
			return "test-key"
		}
		return getenv(key)
	}
	sys.Now, sys.LogOutput = time.Now, s
	sys.ArchiveOptions = []iarchive.Option{iarchive.WithArchiveURL(remote.URL), iarchive.WithS3URL(remote.URL), iarchive.WithHTTPClient(remote.Client())}
	s.w = &wiring{sys: sys}
	var err error
	if s.paths, err = s.w.paths(); err != nil {
		t.Fatal(err)
	}
	fakeYtDlp(t, s.w, s.paths)
	script := strings.NewReplacer("@LOG@", s.calls, "@RENEWED@", renewedMarker, "@LOGIN@", loginMarker, "@URL@", memberVideo,
		"@CHANNEL@", memberChannel).Replace(membersYtDlp)
	if err := os.WriteFile(filepath.Join(s.w.tools(s.paths).BinDir(), "yt-dlp"), []byte(script), 0o700); err != nil { //nolint:gosec // G306: test executable
		t.Fatal(err)
	}
	s.cfg.Server.Poll = config.Duration(5 * time.Millisecond)
	s.cfg.RateLimit.SleepMin, s.cfg.RateLimit.SleepMax, s.cfg.RateLimit.SleepRequests = 0, 0, 0
	return s
}

func (s *membersServer) access() *cli.Access {
	s.t.Helper()
	service, err := s.w.newAccess(s.t.Context(), s.cfg, s.paths)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = service.Close() })
	return service
}

func (s *membersServer) login(service *cli.Access, owner int64) access.Added {
	s.t.Helper()
	added, err := service.Sessions.Add(s.t.Context(), domain.OwnerOf(owner), access.NewSession{
		Site: "youtube.com", Member: true, Channels: []string{memberChannel}, Cookies: []byte(loginFile)})
	if err != nil {
		s.t.Fatal(err)
	}
	return added
}

func (s *membersServer) keep(service *cli.Access) {
	s.t.Helper()
	target := access.Target{Site: "youtube.com", Channel: memberChannel}
	if err := service.Choices.Choose(s.t.Context(), service.Actor, target, domain.MembersKeepPrivate); err != nil {
		s.t.Fatal(err)
	}
}

// wantNoSecrets looks for the login everywhere a person or another program could
// find it: arguments, logs, and every file but the encryption key.
func (s *membersServer) wantNoSecrets() {
	s.t.Helper()
	calls, err := os.ReadFile(s.calls)
	if err != nil {
		s.t.Fatal(err)
	}
	places := map[string][]byte{"arguments": calls, "log": s.log.Bytes()}
	err = filepath.WalkDir(s.paths.Data, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Base(path) == "yt-dlp" {
			return err
		}
		places[path], err = os.ReadFile(path) // #nosec G304 G122 -- a file of this test
		return err
	})
	if err != nil {
		s.t.Fatal(err)
	}
	for place, content := range places {
		if bytes.Contains(content, []byte(loginMarker)) || bytes.Contains(content, []byte(renewedMarker)) {
			s.t.Errorf("the login can be read in %s", place)
		}
	}
	if len(places) < 4 {
		s.t.Errorf("only %d places were searched", len(places))
	}
}

// wantKept looks for the video of the Telegram user in the private folder.
func (s *membersServer) wantKept(service *cli.Access) {
	s.t.Helper()
	kept, err := service.Kept.List(s.t.Context(), service.Actor)
	if err != nil || len(kept) != 1 {
		s.t.Fatalf("kept = %+v, %v", kept, err)
	}
	if kept[0].Identifier != "youtube-aaaaaaaaaaa" || kept[0].ChannelID != memberChannel || kept[0].OwnerID != 42 || kept[0].Confirmed || len(kept[0].Files) != 2 {
		s.t.Errorf("kept = %+v", kept[0])
	}
}

// TestServerKeepsAMembersOnlyVideo runs the whole server: a job of a Telegram
// user for a video that only a member can see.
func TestServerKeepsAMembersOnlyVideo(t *testing.T) {
	s := newMembersServer(t)
	service := s.access()
	s.keep(service)
	components, closer, err := s.w.buildDefaultServer(t.Context(), s.cfg, s.paths, slog.New(slog.NewTextHandler(s, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closer.Close() })
	store, err := s.w.openJobs(t.Context(), s.cfg, s.paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	job, err := store.Enqueue(t.Context(), domain.Job{URL: memberVideo, UserID: 42})
	if err != nil {
		t.Fatal(err)
	}
	s.login(service, 0) // the administrator's login is not the user's
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- components[0](ctx) }()
	reached := func(state domain.JobState, kind string) {
		t.Helper()
		waitUntil(ctx, t, done, func() bool {
			job, err = store.Get(ctx, job.ID)
			return err == nil && job.State == state
		})
		if job.ErrorKind != kind {
			t.Fatalf("job = %+v, want kind %s", job, kind)
		}
	}
	reached(domain.JobNeedsSession, "session_member")
	added := s.login(service, 42)
	if added.Woken != 1 {
		t.Errorf("%d jobs were woken", added.Woken)
	}
	reached(domain.JobSkipped, "kept_private")
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	if len(s.puts) != 0 {
		t.Fatalf("something was sent to archive.org: %v", s.puts)
	}
	s.wantKept(service)
	stored, err := store.LoadSession(t.Context(), added.Session.Ref())
	if err != nil || stored.Revision == 0 || stored.UsedAt.IsZero() {
		t.Errorf("the renewed cookies were not stored: revision %d, used %s, %v", stored.Revision, stored.UsedAt, err)
	}
	if left, _ := filepath.Glob(filepath.Join(s.paths.Work, "*")); len(left) != 0 {
		t.Errorf("left in the work directory: %v", left)
	}
	s.wantNoSecrets()
}

func TestCommandUsesTheSessionsOfTheAdministrator(t *testing.T) {
	s := newMembersServer(t)
	service := s.access()
	s.keep(service)
	archive := func() app.Result {
		t.Helper()
		runner, err := s.w.newLocalRunner(t.Context(), s.cfg, s.paths, true, nil)
		if err != nil {
			t.Fatal(err)
		}
		report, err := runner.ArchiveMany(t.Context(), []string{memberVideo}, app.Options{})
		if err != nil {
			t.Fatal(err)
		}
		return report.Results[0]
	}
	s.login(service, 42)
	if result := archive(); !errors.Is(result.Err, domain.ErrSessionNeeded) {
		t.Fatalf("with the login of another user: %+v", result)
	}
	ref := s.login(service, 0).Session.Ref()
	if result := archive(); !errors.Is(result.Err, domain.ErrKeptPrivate) || result.ItemURL != "" {
		t.Fatalf("result = %+v", result)
	}
	if info, err := service.Look(t.Context(), ref, memberVideo); err != nil || info.Title != "Members film" {
		t.Errorf("look: %+v, %v", info, err)
	}
	if len(s.puts) != 0 {
		t.Errorf("something was sent to archive.org: %v", s.puts)
	}
	s.wantNoSecrets()
}

func TestSecretKeyIsCreatedOnlyForALogin(t *testing.T) {
	s := newMembersServer(t)
	service := s.access()
	if _, err := service.Sessions.List(t.Context(), domain.OwnerOf(0)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.paths.SecretKeyFile()); err == nil {
		t.Error("a key was created although nobody needs one")
	}
	id := s.login(service, 0).Session.ID
	info, err := os.Stat(s.paths.SecretKeyFile())
	if err != nil || info.Mode().Perm() != 0o600 || info.Size() != 32 {
		t.Fatalf("key file: %v, %v", info, err)
	}
	if err := os.Remove(s.paths.SecretKeyFile()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.access().Sessions.Check(t.Context(), domain.OwnerOf(0), id); !errors.Is(err, access.ErrSecretKey) {
		t.Errorf("without the key: %v", err)
	}
	if _, err := os.Stat(s.paths.SecretKeyFile()); err == nil {
		t.Error("a new key was made, which hides that the old one is lost")
	}
}
