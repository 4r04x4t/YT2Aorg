package wire

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/webstate"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	corebot "github.com/4r04x4t/YT2Aorg/internal/core/bot"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestDenoIsRequiredOnlyOnANewInstallation(t *testing.T) {
	s := newWebServer(t)
	s.w.sys.GOOS, s.w.sys.GOARCH = "linux", "amd64"
	required := func() bool { return s.w.denoRequired(t.Context(), s.cfg, s.paths) }
	if !required() {
		t.Error("no database yet: not required")
	}
	if err := ensureDirs(s.paths.Data); err != nil {
		t.Fatal(err)
	}
	store := s.openStore()
	job, err := store.Enqueue(t.Context(), domain.Job{URL: "https://a.example/1"})
	if err != nil {
		t.Fatal(err)
	}
	if !required() {
		t.Error("only a waiting job: not required")
	}
	s.w.sys.GOOS = "freebsd"
	if required() {
		t.Error("required where no build exists")
	}
	s.w.sys.GOOS = "linux"
	leased, _, err := store.Lease(t.Context(), "w", time.Hour)
	if err != nil || leased.ID != job.ID {
		t.Fatal(err)
	}
	leased.State = domain.JobDone
	if err := store.Complete(t.Context(), leased); err != nil {
		t.Fatal(err)
	}
	if required() {
		t.Error("an older server stops after an update")
	}
	if _, err := store.Prune(t.Context(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	channel := domain.Channel{ID: "c", URL: "https://a.example/", Collection: "c", LastChecked: time.Now()}
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	if required() {
		t.Error("the jobs were deleted, but a channel was checked before")
	}
}

// TestDenoIsNotRequiredWhereAJobRan has a server that worked before the update, even if
// its only job waits for the user.
func TestDenoIsNotRequiredWhereAJobRan(t *testing.T) {
	for _, state := range []domain.JobState{
		domain.JobDone, domain.JobFailed, domain.JobSkipped, domain.JobBlocked, domain.JobNeedsSession,
	} {
		t.Run(string(state), func(t *testing.T) {
			s := newWebServer(t)
			s.w.sys.GOOS, s.w.sys.GOARCH = "linux", "amd64"
			if err := ensureDirs(s.paths.Data); err != nil {
				t.Fatal(err)
			}
			store := s.openStore()
			if _, err := store.Enqueue(t.Context(), domain.Job{URL: "https://a.example/1"}); err != nil {
				t.Fatal(err)
			}
			job, _, err := store.Lease(t.Context(), "w", time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			job.State = state
			if err := store.Complete(t.Context(), job); err != nil {
				t.Fatal(err)
			}
			if s.w.denoRequired(t.Context(), s.cfg, s.paths) {
				t.Error("an older server stops after an update")
			}
		})
	}
}

func TestObservedStoreKeepsTheOptionalInterfaces(t *testing.T) {
	t.Parallel()

	var observed ports.JobStore = &observedStore{}
	if _, ok := observed.(ports.LiveSegmentStore); !ok {
		t.Error("the live segments are hidden")
	}
	if _, ok := observed.(interface {
		RescheduleJob(context.Context, string, time.Time) error
	}); !ok {
		t.Error("RescheduleJob is hidden")
	}
	if _, ok := observed.(interface {
		PauseSite(context.Context, string, time.Time) error
		PausedUntil(context.Context, string) (time.Time, bool, error)
	}); !ok {
		t.Error("the pause of a site is hidden")
	}
}

// observation watches what an observed store reports about one job.
type observation struct {
	t            *testing.T
	store        *observedStore
	subscription *app.HubSubscription
	id           string
}

func newObservation(t *testing.T) *observation {
	t.Helper()
	store, err := sqlstore.Open(t.Context(), filepath.Join(t.TempDir(), "jobs.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	o := &observation{t: t, store: &observedStore{Store: store, hub: &app.ProgressHub{}}}
	o.subscription = o.store.hub.Subscribe()
	t.Cleanup(o.subscription.Close)
	o.subscription.Collect = time.Millisecond
	job, err := o.store.Enqueue(t.Context(), domain.Job{URL: "https://a.example/1", Kind: domain.JobLive})
	o.id = job.ID
	o.changed("enqueue", err)
	return o
}

// changed checks that an operation worked and was reported.
func (o *observation) changed(what string, err error) {
	o.t.Helper()
	wantErr(o.t, what, err, nil)
	ctx, cancel := context.WithTimeout(o.t.Context(), 20*time.Second)
	defer cancel()
	update, err := o.subscription.Next(ctx)
	wantErr(o.t, what+": report", err, nil)
	wantEqual(o.t, what+" was reported", update.Jobs[o.id], true)
}

func (o *observation) lease() domain.Job {
	o.t.Helper()
	leased, ok, err := o.store.Lease(o.t.Context(), "w", time.Hour)
	wantEqual(o.t, "leased", ok, true)
	o.changed("lease", err)
	return leased
}

func (o *observation) title(want string) {
	o.t.Helper()
	stored, err := o.store.Get(o.t.Context(), o.id)
	wantErr(o.t, "read the job", err, nil)
	wantEqual(o.t, "title", stored.Options.Title, want)
}

func TestEveryChangeIsReported(t *testing.T) {
	t.Parallel()

	o := newObservation(t)
	ctx := t.Context()
	o.changed("reschedule", o.store.RescheduleJob(ctx, o.id, time.Now().Add(time.Hour)))
	o.changed("cancel", o.store.Cancel(ctx, o.id))
	o.changed("retry", o.store.Retry(ctx, o.id, time.Time{}))
	leased := o.lease()
	wantErr(t, "save a segment", o.store.SaveLiveSegment(ctx, domain.LiveSegment{
		JobID: o.id, Sequence: 1, Name: "a", Path: "/a", StartedAt: time.Now(), EndedAt: time.Now().Add(time.Minute),
	}), nil)
	o.changed("uploaded segment", o.store.MarkLiveSegmentUploaded(ctx, o.id, 1, time.Now()))
	o.changed("fail", o.store.Fail(ctx, leased, time.Now()))
	leased = o.lease()
	leased.State = domain.JobDone
	o.changed("complete", o.store.Complete(ctx, leased))
	wantErr(t, "an unknown job", o.store.Cancel(ctx, "missing"), domain.ErrJobNotFound)
}

// The overview shows pauses and jobs that wait for a login, so it has to hear of them.
func TestStoreTellsAboutPausesAndLogins(t *testing.T) {
	t.Parallel()

	o := newObservation(t)
	ctx := t.Context()
	_, err := o.store.PostponeJobs(ctx, []string{o.id}, time.Now().Add(time.Hour), "bot_check", "asked")
	o.changed("postpone", err)
	overview := func(what string, change func() error) {
		t.Helper()
		wantErr(t, what, change(), nil)
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		update, err := o.subscription.Next(ctx)
		wantErr(t, what+": report", err, nil)
		wantEqual(t, what+" refreshes the overview", update.Topics[app.TopicOverview], true)
	}
	overview("pause", func() error { return o.store.PauseSite(ctx, "youtube.com", time.Now().Add(-time.Second)) })
	overview("end of a pause", func() error {
		_, ended, err := o.store.EndSitePause(ctx, "youtube.com")
		wantEqual(t, "ended", ended, true)
		return err
	})
	overview("login", func() error {
		_, err := o.store.WakeSessionJobs(ctx, domain.Session{Owner: domain.OwnerOf(0), Site: "youtube.com"})
		return err
	})
}

func TestTitleOfAJobIsKept(t *testing.T) {
	t.Parallel()

	o := newObservation(t)
	leased := o.lease()
	_, err := o.store.hub.Runner(func(_ context.Context, _ domain.Job, onEvent func(app.Event)) (app.ArchiveJobRunner, error) {
		onEvent(app.Event{Title: "Learned"})
		return &app.Archiver{}, nil
	})(t.Context(), leased, nil)
	wantErr(t, "run", err, nil)
	leased.State = domain.JobDownloading
	o.changed("update", o.store.Update(t.Context(), leased))
	o.title("Learned")
	// The copy of the dispatcher is still without a title.
	o.changed("defer", o.store.Defer(t.Context(), leased, time.Time{}))
	o.title("Learned")
	wantEqual(t, "title in memory after the run", o.store.hub.Title(o.id), "")

	// A run that fails at once has written nothing before.
	o = newObservation(t)
	leased = o.lease()
	_, err = o.store.hub.Runner(func(_ context.Context, _ domain.Job, onEvent func(app.Event)) (app.ArchiveJobRunner, error) {
		onEvent(app.Event{Title: "Learned before the failure"})
		return &app.Archiver{}, nil
	})(t.Context(), leased, nil)
	wantErr(t, "second run", err, nil)
	o.changed("fail", o.store.Fail(t.Context(), leased, time.Now().Add(time.Hour)))
	o.title("Learned before the failure")
}

func TestLookupRemembersOnlySuccess(t *testing.T) {
	t.Parallel()

	tries, missing := 0, true
	resolver := &lookup{new: func(context.Context) (ports.Resolver, error) {
		if tries++; missing {
			return nil, errors.New("yt-dlp not found")
		}
		return &wireResolver{}, nil
	}}
	look := func() bool {
		_, probeErr := resolver.Probe(t.Context(), "x", domain.FetchOptions{})
		_, listErr := resolver.Entries(t.Context(), "x", domain.FetchOptions{})
		wantEqual(t, "both answers", errors.Is(probeErr, app.ErrNotReady), errors.Is(listErr, app.ErrNotReady))
		return !errors.Is(listErr, app.ErrNotReady)
	}
	for range 2 {
		wantEqual(t, "without yt-dlp", look(), false)
	}
	missing = false
	for range 3 {
		wantEqual(t, "after the installation", look(), true)
	}
	wantEqual(t, "times that yt-dlp was looked for", tries, 5)
}

func TestKeyVaultSwapsKeysInTheRunningArchiver(t *testing.T) {
	s := newWebServer(t)
	s.installToolsOrSkip()
	archive := s.archiveOrg()
	shared := &sharedArchiver{w: s.w, cfg: s.cfg, paths: s.paths}
	vault := s.w.newKeyVault(shared)
	reload := func(want bool) {
		t.Helper()
		changed, err := vault.Reload(t.Context())
		wantErr(t, "reload", err, nil)
		wantEqual(t, "new keys were found", changed, want)
	}
	wantEqual(t, "keys at the start", vault.Place().Present, false)
	reload(false)
	path, err := vault.Save(t.Context(), markerAccess, markerSecret)
	wantErr(t, "save", err, nil)
	wantEqual(t, "place", vault.Place(), ports.KeyPlace{Present: true, Path: path})
	archiver, err := shared.get(t.Context())
	wantErr(t, "archiver", err, nil)
	client, ok := archiver.Store.(twitchArchive)
	if !ok {
		t.Fatalf("store = %T", archiver.Store)
	}
	// Keys from a terminal are used by the running archiver, too.
	_, err = s.w.SaveCredentials(t.Context(), "TERMINALaccess", "TERMINALsecret")
	wantErr(t, "setup in a terminal", err, nil)
	reload(true)
	reload(false)
	archive.accepted.Store("TERMINALaccess")
	wantErr(t, "check with the running client", client.CheckKeys(t.Context()), nil)
	wantEqual(t, "answer before the first upload", shared.keyAnswer(), "")
	wantErr(t, "check of other keys", vault.Check(t.Context(), markerAccess, markerSecret), domain.ErrArchiveKeys)
	wantEqual(t, "key that was asked about", archive.asked.Load(), any(markerAccess))
	wantErr(t, "running client after the check of other keys", client.CheckKeys(t.Context()), nil)
}

// The page shows these details in every language, so they contain no sentence.
func TestReadinessDetailHasNoWords(t *testing.T) {
	t.Parallel()

	const work = "/var/lib/yt2aorg/work"
	space, keys := []string{"free", "20.0 GB", "dir", work}, []string{"source", "/home/a/ia.ini"}
	for _, test := range []struct {
		id    string
		check cli.CheckItem
		want  string
	}{
		{app.PartWorkDir, explained(cli.CheckItem{}, "check.space_ok", "", space...), work},
		{app.PartWorkDir, explained(cli.CheckItem{}, fullDiskText, "check.space_hint", space...), work},
		{app.PartWorkDir, cli.CheckItem{Detail: "mkdir /work: permission denied"}, "mkdir /work: permission denied"},
		{app.PartYtDlp, cli.CheckItem{Detail: "2026.12.06  /usr/bin/yt-dlp"}, "2026.12.06"},
		{app.PartArchiveKeys, explained(cli.CheckItem{}, "check.keys_from", "", keys...), "/home/a/ia.ini"},
		{app.PartArchiveKeys, explained(cli.CheckItem{}, "check.keys_found", "", keys...), "/home/a/ia.ini"},
		{app.PartArchiveKeys, explained(cli.CheckItem{}, "check.keys_readable", "", keys...), "/home/a/ia.ini"},
	} {
		wantEqual(t, test.check.Detail, readinessDetail(test.id, test.check), test.want)
	}
}

func TestKeyVaultReportsKeysThatAreNotStored(t *testing.T) {
	s := newWebServer(t)
	vault := s.w.newKeyVault(&sharedArchiver{w: s.w, cfg: s.cfg, paths: s.paths})
	path := vault.Place().Path
	wantEqual(t, "file", filepath.Base(path), "ia.ini")
	wantErr(t, "directory", ensureDirs(filepath.Dir(path)), nil)
	// setup writes into a section [S3], but only [s3] is read.
	wantErr(t, "write", os.WriteFile(path, []byte("[S3]\naccess = old\nsecret = old\n"), 0o600), nil)
	_, err := vault.Save(t.Context(), markerAccess, markerSecret)
	if err == nil || strings.Contains(err.Error(), "MARKER") {
		t.Errorf("a file that is not read back: %v", err)
	}
	wantErr(t, "replace the file", errors.Join(os.Remove(path), os.Mkdir(path, 0o700)), nil)
	got, err := vault.Save(t.Context(), markerAccess, markerSecret)
	if err == nil || got != path {
		t.Errorf("a path that cannot be written: %q %v", got, err)
	}
	getenv := s.w.sys.Getenv
	s.w.sys.Getenv = func(name string) string {
		if name == iarchive.EnvAccessKey || name == iarchive.EnvSecretKey {
			return markerSecret
		}
		return getenv(name)
	}
	wantEqual(t, "keys of the environment", vault.Place(), ports.KeyPlace{Present: true, Environment: true})
}

func (s *webServer) installToolsOrSkip() {
	s.t.Helper()
	if runtime.GOOS == "windows" {
		s.t.Skip("uses shell scripts as tools")
	}
	s.installTools()
}

// TestEverySettingIsListedOrLeftOut fails for a new setting that nobody decided
// about, so that a secret cannot appear on the page by accident.
func TestEverySettingIsListedOrLeftOut(t *testing.T) {
	t.Parallel()

	var keys func(prefix string, kind reflect.Type) []string
	keys = func(prefix string, kind reflect.Type) []string {
		var found []string
		for at := range kind.NumField() {
			field := kind.Field(at)
			name := prefix + field.Tag.Get("yaml")
			if field.Type.Kind() == reflect.Struct {
				found = append(found, keys(name+".", field.Type)...)
			} else {
				found = append(found, name)
			}
		}
		return found
	}
	listed := unlistedSettings()
	for _, table := range settingTables() {
		for _, row := range table.rows {
			listed = append(listed, row.key)
		}
	}
	all := keys("", reflect.TypeFor[config.Config]())
	for _, key := range all {
		if !slices.Contains(listed, key) {
			t.Errorf("decide whether the page shows %s", key)
		}
	}
	for _, key := range listed {
		if !slices.Contains(all, key) {
			t.Errorf("%s is no setting", key)
		}
	}
}

func TestSettingsPageHidesSecrets(t *testing.T) {
	s := newWebServer(t)
	s.cfg.Proxy, s.cfg.Telegram.TokenFile = "http://user:MARKER@proxy.example", "/MARKER/token"
	s.cfg.DataCap.Limit, s.cfg.Threads.Downloads = 100_000_000_000, 3
	shown := (&interfaces{w: s.w, cfg: s.cfg, paths: s.paths}).settings()
	if text := fmt.Sprintf("%+v", shown); strings.Contains(text, "MARKER") {
		t.Errorf("settings = %s", text)
	}
	values := map[string]app.Setting{}
	for _, group := range shown.Groups {
		for _, item := range group.Items {
			values[item.Key] = item
		}
	}
	for key, want := range map[string]app.Setting{
		"proxy":             {Key: "proxy", Hidden: true},
		"collection":        {Key: "collection", Default: true},
		"data_cap.limit":    {Key: "data_cap.limit", Value: "100GB"},
		"reserve":           {Key: "reserve", Value: "1GB", Default: true},
		"server.retention":  {Key: "server.retention", Value: "720h", Default: true},
		"web.login_ttl":     {Key: "web.login_ttl", Value: "10m", Default: true},
		"threads.downloads": {Key: "threads.downloads", Value: "3"},
		"server.database":   {Key: "server.database", Value: filepath.Join(s.paths.Data, "jobs.sqlite"), Default: true},
		"telegram.users":    {Key: "telegram.users", Value: "0", Default: true},
	} {
		if values[key] != want {
			t.Errorf("%s = %+v, want %+v", key, values[key], want)
		}
	}
	if shown.Exists || shown.File != s.paths.ConfigFile() {
		t.Errorf("file = %q %v", shown.File, shown.Exists)
	}
	if text := sizeText(1500) + spanText(90*time.Second) + spanText(time.Second); text != "1500"+"1m30s"+"1s" {
		t.Errorf("texts = %s", text)
	}
}

// botParts are the shared parts of a server with a bot, and what the bot gets.
func botParts(t *testing.T, withWeb bool) (*interfaces, corebot.Options) {
	t.Helper()
	s := newWebServer(t)
	s.cfg.Telegram.Users = []config.TelegramUser{{ID: 5, Role: corebot.RoleUser}, {ID: 6, Role: corebot.RoleAdmin}}
	store, err := s.w.openJobs(t.Context(), s.cfg, s.paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	parts, err := s.w.newAccessParts(s.cfg, s.paths, store, func(err error) { t.Error(err) })
	wantErr(t, "logins", err, nil)
	shared := s.w.newInterfaces(t.Context(), s.cfg, s.paths,
		interfaceParts{store: store, access: parts, logger: slog.New(slog.DiscardHandler)}, withWeb)
	wantEqual(t, "logins of the lookups", shared.intake.Access, parts.guard)
	var options corebot.Options
	shared.extendBot(&options)
	wantEqual(t, "intake of the bot", options.Intake, shared.intake)
	wantEqual(t, "channels of the bot", options.Channels, shared.manager)
	return shared, options
}

func TestBotSendsLoginLinks(t *testing.T) {
	shared, options := botParts(t, true)
	_, err := options.WebLink(t.Context(), 5)
	wantErr(t, "before the start", err, corebot.ErrWebOff)
	state, err := webstate.Open(shared.paths.Data, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = state.Close() }()
	shared.access.Store = state
	wantErr(t, "start", shared.access.Start(t.Context()), nil)
	shared.serving.Store(true)
	link, err := options.WebLink(t.Context(), 5)
	wantErr(t, "link", err, nil)
	wantEqual(t, "minutes", link.Minutes, 10)
	wantEqual(t, "the tunnel leaves the server open", strings.HasSuffix(link.Tunnel, " SERVER"), true)
	_, token, _ := strings.Cut(link.URL, "#t=")
	session, err := shared.access.Redeem(t.Context(), token)
	wantErr(t, "use the link", err, nil)
	user, err := shared.access.Authenticate(t.Context(), session)
	wantErr(t, "session", err, nil)
	wantEqual(t, "user", user.Actor.UserID(), 5)
	wantEqual(t, "administrator", user.Actor.Admin(), false)
	_, err = options.WebLink(t.Context(), 7)
	wantErr(t, "a stranger", err, corebot.ErrWebOff)

	shared.cfg.Web.PublicURL = "https://archive.example.org/"
	link, err = options.WebLink(t.Context(), 6)
	wantErr(t, "public link", err, nil)
	wantEqual(t, "tunnel to a public address", link.Tunnel, "")
	wantEqual(t, "public address", strings.HasPrefix(link.URL, "https://archive.example.org/login#t="), true)
}

func TestServerWithoutTheWebInterfaceHasNoGate(t *testing.T) {
	shared, options := botParts(t, false)
	if shared.gate != nil || shared.access != nil || options.WebLink != nil || !shared.intake.Ready() {
		t.Error("a server without the web interface waits for its setup")
	}
}

func TestTimeZoneName(t *testing.T) {
	t.Parallel()

	env := func(zone string) func(string) string { return func(string) string { return zone } }
	if got := timeZone(env(":Europe/Budapest")); got != "Europe/Budapest" {
		t.Errorf("zone = %q", got)
	}
	if got := timeZone(env("nonsense/zone")); got == "" || got == "Local" || strings.Contains(got, "nonsense") {
		t.Errorf("zone = %q", got)
	}
}
