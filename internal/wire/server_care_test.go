package wire

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/secretbox"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/supportbundle"
	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// careServer is a server whose data tests can look after.
type careServer struct {
	t     *testing.T
	care  serverCare
	cfg   config.Config
	paths config.Paths
	home  string
}

func newCareServer(t *testing.T) *careServer {
	t.Helper()
	sys, home := testSystem(t)
	w := &wiring{sys: sys, info: buildinfo.Info{Version: "test"}}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	return &careServer{t: t, care: serverCare{w}, cfg: config.Default(), paths: paths, home: home}
}

// newCareServerAt looks after the data in an existing folder.
func newCareServerAt(t *testing.T, dir string) *careServer {
	t.Helper()
	sys := OS()
	sys.Getenv = func(name string) string { return map[string]string{"YT2AORG_HOME": dir}[name] }
	return &careServer{t: t, care: serverCare{&wiring{sys: sys}}, cfg: config.Default(), paths: config.Paths{Data: dir, Work: filepath.Join(dir, "work")}}
}

func (s *careServer) write(path, content string) {
	s.t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600)); err != nil {
		s.t.Fatal(err)
	}
}

// fill makes the job list and runs statements on it.
func (s *careServer) fill(statements ...string) string {
	s.t.Helper()
	store, err := s.care.w.openJobs(s.t.Context(), s.cfg, s.paths)
	if err != nil {
		s.t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		s.t.Fatal(err)
	}
	path := filepath.Join(s.paths.Data, queueFile)
	execute(s.t, path, statements...)
	return path
}

func execute(t *testing.T, path string, statements ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, statement := range statements {
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("%v\n%s", err, statement)
		}
	}
}

func careJob(id, state, options, kind, message string) string {
	return `INSERT INTO jobs (id, url, options, state, identifier, error_kind, error_message, user_id, chat_id, not_before, created_at, updated_at)
		VALUES ('` + id + `', 'https://video.example/watch/` + id + `', '` + options + `', '` + state + `', 'item-of-` + id + `', '` + kind + `', '` + message +
		`', 7123456789, -1007123456789, '', '2026-12-01T00:00:00.000000000Z', '2026-12-01T00:00:00.000000000Z')`
}

func TestOverviewCountsWhatIsOnlyOnThisComputer(t *testing.T) {
	s := newCareServer(t)
	if _, err := s.care.Overview(t.Context(), s.cfg, s.paths); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("without a job list: %v", err)
	}
	if _, err := os.Stat(s.paths.Data); err == nil {
		t.Error("the look created the data folder")
	}
	s.fill(careJob("a", "queued", "{}", "", ""))
	s.write(filepath.Join(s.paths.Work, "yt2aorg-kept-a", "video.mkv"), "12345")
	s.write(filepath.Join(s.paths.Work, "other", "video.mkv"), "12345")
	s.write(filepath.Join(s.paths.PrivateDir(), "youtube-x", "files", "v"), "123")
	got, err := s.care.Overview(t.Context(), s.cfg, s.paths)
	if err != nil || got.Downloads != (cli.FolderTotal{Count: 1, Bytes: 5}) || got.Private != (cli.FolderTotal{Count: 1, Bytes: 3}) || got.Waiting() != 1 {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestBackupCanBePutBack(t *testing.T) {
	s := newCareServer(t)
	if _, err := s.care.Backup(t.Context(), s.cfg, s.paths, io.Discard); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("without a job list: %v", err)
	}
	path := s.fill(careJob("a", "queued", "{}", "", ""))
	var copied bytes.Buffer
	saved, err := s.care.Backup(t.Context(), s.cfg, s.paths, &copied)
	sum := sha256.Sum256(copied.Bytes())
	if err != nil || saved.Format == 0 || saved.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("%+v, %v", saved, err)
	}
	execute(t, path, "DELETE FROM jobs")
	if err := s.care.PutBack(t.Context(), s.cfg, s.paths, strings.NewReader("nonsense")); err == nil {
		t.Error("nonsense replaced the job list")
	}
	if err := s.care.PutBack(t.Context(), s.cfg, s.paths, &copied); err != nil {
		t.Fatal(err)
	}
	if got, err := s.care.Overview(t.Context(), s.cfg, s.paths); err != nil || got.Waiting() != 1 {
		t.Errorf("%+v, %v", got, err)
	}
	entries, err := os.ReadDir(s.paths.Data)
	if err != nil || slices.ContainsFunc(entries, func(e os.DirEntry) bool { return strings.HasPrefix(e.Name(), ".yt2aorg-") }) {
		t.Errorf("left behind: %v %v", entries, err)
	}
}

func TestPrepareNeverChangesSettings(t *testing.T) {
	s := newCareServer(t)
	for _, want := range []bool{true, false} {
		if created, err := s.care.Prepare(s.paths); err != nil || created != want {
			t.Errorf("created = %v, %v", created, err)
		}
	}
	// A server that works already keeps its pace.
	used := newCareServer(t)
	used.fill()
	if created, err := used.care.Prepare(used.paths); err != nil || created {
		t.Errorf("a server in use got settings: %v, %v", created, err)
	}
	cfg, warning, err := config.Load(s.paths.ConfigFile())
	if err != nil || warning != "" || cfg.RateLimit.SleepMin.Std().Minutes() != 3 || cfg.RateLimit.SleepMax.Std().Minutes() != 6 {
		t.Errorf("%+v %q %v", cfg.RateLimit, warning, err)
	}
}

func TestSaveBot(t *testing.T) {
	const token = "7000000001:AAfakefakefakefakefakefakefakefake"
	s := newCareServer(t)
	if _, err := s.care.Prepare(s.paths); err != nil {
		t.Fatal(err)
	}
	if err := s.care.SaveBot(s.cfg, s.paths, "my secret", 5); err == nil || strings.Contains(err.Error(), "my secret") || s.care.HasBot(s.cfg, s.paths) {
		t.Errorf("wrong token: %v", err)
	}
	if err := s.care.SaveBot(s.cfg, s.paths, token, 7123456789); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := config.Load(s.paths.ConfigFile())
	if err != nil || !slices.Equal(cfg.Telegram.Users, []config.TelegramUser{{ID: 7123456789, Role: "admin"}}) || cfg.RateLimit.SleepMin.Std().Minutes() != 3 {
		t.Errorf("%+v, %v", cfg.Telegram, err)
	}
	info, err := os.Stat(filepath.Join(s.paths.Config, "telegram-token"))
	if err != nil || info.Mode().Perm()&0o077 != 0 && runtime.GOOS != "windows" || !s.care.HasBot(cfg, s.paths) {
		t.Errorf("token file: %v %v", info, err)
	}
	for admin, want := range map[int64]error{5: cli.ErrBotSettings, 0: nil} {
		if err := s.care.SaveBot(cfg, s.paths, token, admin); !errors.Is(err, want) {
			t.Errorf("a second time, user %d: %v", admin, err)
		}
	}
}

// oldServer is a server of the first version: it knew no refusals.
func oldServer(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	var schema []string
	for _, name := range []string{"001_jobs", "002_site_cooldowns", "003_channels", "004_live"} {
		schema = append(schema, repositoryFile(t, "internal/adapters/sqlstore/migrations/"+name+".sql"))
	}
	execute(t, filepath.Join(dir, queueFile), append(schema,
		careJob("wait", "queued", `{"collection":"c"}`, "", ""),
		careJob("busy", "failed", `{"collection":"c"}`, "unknown", `PUT https://s3.example/x: giving up after 5 attempts: 503 SlowDown`),
		careJob("spam", "failed", `{"collection":"c"}`, "unknown", `403: the upload appears to be spam`),
		`INSERT INTO live_segments VALUES ('wait', 1, 'a', '/old/a', 700, '2026-12-25T10:00:00Z', '2026-12-25T10:10:00Z', '2026-12-25T10:10:00Z', '')`,
		`INSERT INTO channels (id, url, collection, options, created_at, updated_at) VALUES ('UCx', 'https://video.example/c', 'c', '{}', '2026-12-01T00:00:00.000000000Z', '2026-12-01T00:00:00.000000000Z')`,
		`PRAGMA user_version = 4`)...)
	return dir
}

func (s *careServer) refusals() []domain.RememberedRefusal {
	s.t.Helper()
	store, err := s.care.w.openJobs(s.t.Context(), s.cfg, s.paths)
	if err != nil {
		s.t.Fatal(err)
	}
	refusals, err := store.Refusals(s.t.Context())
	if err := errors.Join(err, store.Close()); err != nil {
		s.t.Fatal(err)
	}
	return refusals
}

func archiveOf(t *testing.T, zip bool, files ...string) []byte {
	t.Helper()
	var plain bytes.Buffer
	archive := tar.NewWriter(&plain)
	for _, file := range files {
		content, err := os.ReadFile(file) // #nosec G304 -- a file of this test
		if err != nil {
			t.Fatal(err)
		}
		err = archive.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "../some/folder/" + filepath.Base(file), Size: int64(len(content))})
		if _, writeErr := archive.Write(content); errors.Join(err, writeErr) != nil {
			t.Fatal(err, writeErr)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if !zip {
		return plain.Bytes()
	}
	var out bytes.Buffer
	compressed := gzip.NewWriter(&out)
	if _, err := compressed.Write(plain.Bytes()); errors.Join(err, compressed.Close()) != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestTakeOverFromEveryKindOfSource(t *testing.T) {
	old := oldServer(t)
	database := filepath.Join(old, queueFile)
	content, err := os.ReadFile(database) // #nosec G304 -- a file of this test
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "backup.tar.gz")
	if err := os.WriteFile(backup, archiveOf(t, true, database), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, source := range map[string]struct {
		path string
		in   io.Reader
	}{
		"folder": {old, nil}, "file": {database, nil}, "tar.gz": {backup, nil},
		"piped tar": {"-", bytes.NewReader(archiveOf(t, false, database))}, "piped database": {"-", bytes.NewReader(content)},
	} {
		t.Run(name, func(t *testing.T) { takeOver(t, name, source.path, source.in) })
	}
	after, err := os.ReadFile(database) // #nosec G304 -- a file of this test
	entries, listErr := os.ReadDir(old)
	if err != nil || listErr != nil || !bytes.Equal(content, after) || len(entries) != 1 {
		t.Errorf("the old server changed: %v %v %v", entries, err, listErr)
	}
}

func takeOver(t *testing.T, name, path string, in io.Reader) {
	t.Helper()
	s := newCareServer(t)
	taken, err := s.care.TakeOver(t.Context(), s.cfg, s.paths, path, in)
	if err != nil {
		t.Fatal(err)
	}
	if !taken.Whole || taken.From.Channels != 1 || taken.From.Refused != 2 || !taken.From.Held || taken.From.Unsent.Segments != 1 {
		t.Errorf("%s: %+v", name, taken)
	}
	// Neither the refused upload nor one that the spam check stopped starts again.
	if refusals := s.refusals(); len(refusals) != 2 {
		t.Errorf("%s: refusals %+v", name, refusals)
	}
	got, err := s.care.Overview(t.Context(), s.cfg, s.paths)
	if err != nil || got.Jobs[domain.JobBlocked] != 2 || got.Jobs[domain.JobQueued] != 1 || got.Channels != 1 || !got.Held {
		t.Errorf("%s: %+v, %v", name, got, err)
	}
}

func TestTakeOverKeepsTheWorkOfThisServer(t *testing.T) {
	s := newCareServer(t)
	s.fill(careJob("mine", "queued", "{}", "", ""))
	taken, err := s.care.TakeOver(t.Context(), s.cfg, s.paths, oldServer(t), nil)
	if err != nil || taken.Whole {
		t.Fatalf("%+v, %v", taken, err)
	}
	got, err := s.care.Overview(t.Context(), s.cfg, s.paths)
	if err != nil || got.Jobs[domain.JobQueued] != 1 || got.Channels != 0 || got.Refused != 2 {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestTakeOverRefusesWhatIsNoJobList(t *testing.T) {
	s := newCareServer(t)
	own := s.fill(careJob("mine", "queued", "{}", "", ""))
	dir := t.TempDir()
	text := filepath.Join(dir, "notes.txt")
	s.write(text, "these are only notes, and no job list at all")
	twice := filepath.Join(dir, "twice.tar")
	s.write(twice, string(archiveOf(t, false, own, own)))
	empty := filepath.Join(dir, "none.tar")
	s.write(empty, string(archiveOf(t, false, text)))
	for source, want := range map[string]string{
		filepath.Join(dir, "missing"): "", dir: "", text: "neither a job list nor a tar file", twice: "more than once",
		empty: "there is no jobs.sqlite", own: "itself", s.paths.Data: "itself",
	} {
		if _, err := s.care.TakeOver(t.Context(), s.cfg, s.paths, source, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", source, err)
		}
	}
}

// The secrets of the server in the test below. All are invented.
const (
	fakeAccess = "AKinvented0001"
	fakeSecret = "SKinvented0002xyz"
	fakeToken  = "7000000001:AAinventedinventedinventedinvented"
	fakeCookie = "inventedcookievalue"
	fakeMail   = "owner.of.this@mail.example.org"
)

// readBundle returns the files of a bundle.
func readBundle(t *testing.T, bundle []byte) map[string]string {
	t.Helper()
	compressed, err := gzip.NewReader(bytes.NewReader(bundle))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for archive := tar.NewReader(compressed); ; {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return files
		}
		content, readErr := io.ReadAll(archive)
		if err := errors.Join(err, readErr); err != nil {
			t.Fatal(err)
		}
		files[strings.TrimPrefix(header.Name, supportbundle.Folder+"/")] = string(content)
	}
}

func TestSupportHoldsNoSecretFromAnyPlace(t *testing.T) {
	s := newCareServer(t)
	keys := filepath.Join(s.home, ".config", "internetarchive", "ia.ini")
	s.write(keys, "[s3]\naccess = "+fakeAccess+"\nsecret = "+fakeSecret+"\n[cookies]\nlogged-in-user = owner.of.this%40mail.example.org; path=/\n[general]\nscreenname = theowner\nsecure = true\n")
	s.write(filepath.Join(s.paths.Config, "telegram-token"), fakeToken+"\n")
	s.write(filepath.Join(s.paths.Config, "telegram.env"), "YT2AORG_TELEGRAM_TOKEN=7000000002:AAothertokenothertokenothertoken\n")
	s.cfg.Telegram.Users = []config.TelegramUser{{ID: 7999999999, Role: "admin"}}
	s.cfg.Collection, s.cfg.Proxy = "collection_of_mine", "socks5://proxyuser:proxypass@proxy.example:1080"
	s.cfg.RateLimit.SleepMin = config.Duration(180e9)
	box := &secretbox.KeyFile{Path: s.paths.SecretKeyFile()}
	sealed, err := box.Seal([]byte("# Netscape HTTP Cookie File\n.video.example\tTRUE\t/\tTRUE\t0\tSID\t" + fakeCookie + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	s.fill(
		`INSERT INTO sent_uploads VALUES ('youtube-aB3dE5gH7jK', '{}', '')`,
		careJob("one", "failed", `{"meta":{"title":["Holiday at home"]}}`, "unknown", `upload of Holiday at home: LOW `+fakeAccess+`:`+fakeSecret),
		`INSERT INTO cookie_sessions (id, name, site, user_id, secret, created_at, updated_at) VALUES ('s', 'my login', 'video.example', 0, '`+sealed+`', '', '')`,
	)
	private := []string{
		fakeAccess, fakeSecret, fakeToken, "AAothertokenothertokenothertoken", fakeCookie, fakeMail, "owner.of.this", "theowner", "7999999999", "7123456789",
		"collection_of_mine", "proxypass", "proxyuser", "proxy.example", "Holiday at home", "https://video.example/watch/one", "item-of-one", "myserver", "kovacs", "aB3dE5gH7jK", sealed,
	}
	journal := "2026-12-25T12:00:00+0000 yt2aorg[7]: free words\n"
	for _, value := range private {
		journal += "2026-12-25T12:00:00+0000 yt2aorg[7]: text " + value + " more\n" +
			"2026-12-25T12:00:00+0000 yt2aorg[7]: time=2026-12-25T12:00:00Z level=ERROR msg=\"job failed\" error=\"about " + value + "\" path=/x/" + value + "\n"
	}
	in := archiveParts(t, map[string]string{
		partJournal: journal, partUnit: "Environment=EXTRA=" + fakeSecret + "\n", partSystem: "MemTotal: 4000000 kB\n",
		partPrivate: "myserver kovacs", "telegram-token": fakeToken,
	})
	var out bytes.Buffer
	if err := s.care.Support(t.Context(), s.cfg, nil, s.paths, in, &out); err != nil {
		t.Fatal(err)
	}
	files := readBundle(t, out.Bytes())
	for name, text := range files {
		for _, value := range private {
			if strings.Contains(text, value) {
				t.Errorf("%s holds %q", name, value)
			}
		}
	}
	for name, want := range map[string]string{
		"README.txt": "What was left out", "versions.txt": "yt2aorg: ", "state.txt": "jobs, failed: 1", "settings.txt": "rate_limit.sleep_min: 3m",
		"problems.txt": "1 x failed, unknown: upload of <private>", "journal.log": `msg="job failed"`, "unit.txt": "EXTRA=<left out>", "system.txt": "MemTotal",
	} {
		if !strings.Contains(files[name], want) {
			t.Errorf("%s lacks %q:\n%s", name, want, files[name])
		}
	}
	if !strings.Contains(files["settings.txt"], "proxy: set (the value was left out)") || len(files) != 8 {
		t.Errorf("settings:\n%s\n%d files", files["settings.txt"], len(files))
	}
	if again, err := s.care.Overview(t.Context(), s.cfg, s.paths); err != nil || again.Jobs[domain.JobFailed] != 1 {
		t.Errorf("%+v, %v", again, err)
	}
}

func TestVideoNames(t *testing.T) {
	t.Parallel()

	for text, want := range map[string][]string{
		"https://www.youtube.com/watch?v=aB3dE5gH7jK": {"aB3dE5gH7jK"},
		"https://www.twitch.tv/videos/2212345678":     {"2212345678"},
		"https://www.youtube.com/@somebody/videos":    nil,
		"youtube-aB3dE5gH7jK":                         {"aB3dE5gH7jK"},
		"A title - with 3 words":                      nil,
	} {
		if got := videoNames(text); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", text, got, want)
		}
	}
}

func archiveParts(t *testing.T, parts map[string]string) io.Reader {
	t.Helper()
	var out bytes.Buffer
	archive := tar.NewWriter(&out)
	for name, content := range parts {
		err := archive.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "./" + name, Size: int64(len(content))})
		if _, writeErr := io.WriteString(archive, content); errors.Join(err, writeErr) != nil {
			t.Fatal(err, writeErr)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return &out
}

func TestSupportWorksWithoutAQueueAndWithABrokenOne(t *testing.T) {
	s := newCareServer(t)
	var out bytes.Buffer
	if err := s.care.Support(t.Context(), s.cfg, errors.New("line 3: mapping"), s.paths, nil, &out); err != nil {
		t.Fatal(err)
	}
	if files := readBundle(t, out.Bytes()); !strings.Contains(files["settings.txt"], "config.yaml has a mistake") || !strings.Contains(files["state.txt"], "cannot be read") {
		t.Errorf("%v", files)
	}
	s.write(filepath.Join(s.paths.Data, queueFile), strings.Repeat("this is no database ", 100))
	out.Reset()
	if err := s.care.Support(t.Context(), s.cfg, nil, s.paths, nil, &out); err != nil {
		t.Fatal(err)
	}
	if files := readBundle(t, out.Bytes()); !strings.Contains(files["README.txt"], "The job list is damaged") {
		t.Errorf("%v", files)
	}
}

// When a secret is there but cannot be read, nobody can tell whether the log holds it.
func TestSupportRefusesWhenASecretCannotBeRead(t *testing.T) {
	s := newCareServer(t)
	if err := os.MkdirAll(filepath.Join(s.paths.Config, "telegram-token"), 0o700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := s.care.Support(t.Context(), s.cfg, nil, s.paths, nil, &out)
	if err == nil || !strings.Contains(err.Error(), "telegram-token") || out.Len() != 0 {
		t.Errorf("%v, %d bytes", err, out.Len())
	}
}
