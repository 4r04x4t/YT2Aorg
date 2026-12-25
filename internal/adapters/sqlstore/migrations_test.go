package sqlstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// databaseAt makes a database as the program with that schema version left it.
func databaseAt(t *testing.T, version int, fill ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "jobs.sqlite")
	db, err := sql.Open("sqlite", sqliteDSN(path, "FULL"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	for _, statement := range append(allMigrations()[:version:version], append(fill, fmt.Sprintf("PRAGMA user_version = %d", version))...) {
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("%v\n%s", err, statement)
		}
	}
	return path
}

func openAt(t *testing.T, path string) *Store {
	t.Helper()
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func (s *Store) one(t *testing.T, query string, args ...any) string {
	t.Helper()
	var value string
	if err := s.db.QueryRowContext(t.Context(), query, args...).Scan(&value); err != nil {
		t.Fatalf("%v\n%s", err, query)
	}
	return value
}

// ownersJobs are jobs as a server in use has them: with comments and chat,
// options of a newer program, finished, waiting and interrupted ones.
var ownersJobs = []struct{ id, url, state, kind, options string }{
	{"job-done", "https://www.youtube.com/watch?v=aaaaaaaaaaa", "done", "video",
		`{"collection":"opensource_movies","fetch":{"streams":"mux","sleep_requests":1000000000},"chat":"messages+avatars","comments":{"mode":"all","limit":5000,"max_bytes":67108864},"meta":{"title":["Élő adás – „idézet”"]}}`},
	{"job-queued", "https://www.youtube.com/watch?v=bbbbbbbbbbb", "queued", "video",
		`{"collection":"opensource_movies","fetch":{"streams":"mux"},"comments":{"mode":"top"},"chat":"messages"}`},
	{"job-blocked", "https://www.youtube.com/watch?v=ccccccccccc", "blocked", "video",
		`{"fetch":{"streams":"separate"},"include_members_only":true,"meta":{"subject":["a","b"]}}`},
	{"job-uploading", "https://www.youtube.com/watch?v=ddddddddddd", "uploading", "video",
		`{"collection":"c","fetch":{},"upload":{"identifier":"youtube-ddddddddddd","names":["d.mkv"],"files":[{"name":"d.mkv","size":123,"md5":"0cc175b9c0f1b6a831c399e269772661","accepted":true}]},"own_item":"youtube-ddddddddddd"}`},
	{"job-live", "https://www.youtube.com/watch?v=eeeeeeeeeee", "queued", "live", `{"collection":"c","fetch":{},"chat":"messages+avatars"}`},
}

func ownersDatabase() []string {
	fill := []string{
		`INSERT INTO channels (id, url, collection, options, auto, created_at, updated_at) VALUES
			('UCaaaaaaaaaaaaaaaaaaaaaa', 'https://www.youtube.com/channel/UCaaaaaaaaaaaaaaaaaaaaaa', 'c',
			'{"sections":["videos"],"interval":900000000000,"chat":"messages","backfill_checks":{"videos":"2026-12-24T00:00:00.000000000Z"}}', 1,
			'2026-12-01T00:00:00.000000000Z', '2026-12-01T00:00:00.000000000Z')`,
		`INSERT INTO channel_observations VALUES ('UCaaaaaaaaaaaaaaaaaaaaaa', 'bbbbbbbbbbb', 'u', 't', 'public', '', '2026-12-01T00:00:00.000000000Z', '2026-12-01T00:00:00.000000000Z')`,
		`INSERT INTO site_cooldowns VALUES ('youtube.com', '2099-01-01T00:00:00.000000000Z', '2026-12-01T00:00:00.000000000Z')`,
	}
	for i, job := range ownersJobs {
		finished := ""
		if job.state == "done" || job.state == "blocked" {
			finished = "2026-12-20T00:00:00.000000000Z"
		}
		fill = append(fill, fmt.Sprintf(`INSERT INTO jobs (id, url, options, state, attempts, not_before, identifier, user_id, chat_id, message_id,
			created_at, updated_at, finished_at, kind) VALUES ('%s', '%s', '%s', '%s', %d, '', 'item-%d', 42, 42, %d,
			'2026-12-19T00:00:00.000000000Z', '2026-12-20T00:00:00.000000000Z', '%s', '%s')`,
			job.id, job.url, strings.ReplaceAll(job.options, "'", "''"), job.state, i, i, 100+i, finished, job.kind))
	}
	return append(fill, `INSERT INTO live_segments (job_id, sequence, name, started_at, ended_at, created_at)
		VALUES ('job-live', 1, 's.mkv', '2026-12-19T00:00:00.000000000Z', '2026-12-19T01:00:00.000000000Z', '2026-12-19T01:00:00.000000000Z')`)
}

// wantOwnersJob checks that the job at position i of ownersJobs is as it was.
func wantOwnersJob(t *testing.T, store *Store, i int) {
	t.Helper()
	want := ownersJobs[i]
	// The text must stay as it is, also the options that only a newer or older
	// program knows.
	if got := store.one(t, `SELECT options FROM jobs WHERE id = ?`, want.id); got != want.options {
		t.Errorf("%s: options became %s", want.id, got)
	}
	job, err := store.Get(t.Context(), want.id)
	if err != nil {
		t.Fatal(err)
	}
	if job.URL != want.url || string(job.State) != want.state || string(job.Kind) != want.kind || job.Attempts != i ||
		job.UserID != 42 || job.MessageID != int64(100+i) || job.Identifier != fmt.Sprint("item-", i) {
		t.Errorf("%s: %+v", want.id, job)
	}
}

func TestUpgradeKeepsTheOwnersJobs(t *testing.T) {
	path := databaseAt(t, 4, ownersDatabase()...)
	store := openAt(t, path)
	if version := store.one(t, `PRAGMA user_version`); version != fmt.Sprint(schemaVersion) {
		t.Errorf("version = %s", version)
	}
	for i := range ownersJobs {
		wantOwnersJob(t, store, i)
	}
	if done, err := store.Get(t.Context(), "job-done"); err != nil || done.Options.Chat != domain.ChatMessagesAndAvatars ||
		done.Options.Collection != "opensource_movies" || done.Options.Fetch.SleepRequests != time.Second {
		t.Errorf("options = %+v, %v", done.Options, err)
	}
	if segments, err := store.ListLiveSegments(t.Context(), "job-live"); err != nil || len(segments) != 1 {
		t.Errorf("segments = %v, %v", segments, err)
	}
	checks, err := store.ListChannelBackfillChecks(t.Context(), "UCaaaaaaaaaaaaaaaaaaaaaa")
	if err != nil || len(checks) != 1 {
		t.Errorf("backfill checks = %v, %v", checks, err)
	}
	if _, paused, err := store.PausedUntil(t.Context(), "youtube.com"); err != nil || !paused {
		t.Errorf("the pause of the site is lost: %v", err)
	}
}

func TestQueueGoesOnAfterTheUpgrade(t *testing.T) {
	store := openAt(t, databaseAt(t, 4, ownersDatabase()...))
	_, ok, err := store.Lease(t.Context(), "w", time.Minute)
	if err != nil || !ok {
		t.Fatalf("no job can be leased: %t, %v", ok, err)
	}
	if again, err := store.Enqueue(t.Context(), domain.Job{URL: ownersJobs[2].url}); err != nil || !again.Existing {
		t.Errorf("the blocked job is no longer found by its link: %+v, %v", again, err)
	}
}

func TestUpgradeFromEveryVersion(t *testing.T) {
	for version := range schemaVersion {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			store := openAt(t, databaseAt(t, version))
			if _, err := store.Enqueue(t.Context(), domain.Job{URL: "https://example.com/v"}); err != nil {
				t.Error(err)
			}
			if _, _, err := store.PutSession(t.Context(), sealed("a", nil)); err != nil {
				t.Error(err)
			}
			if _, err := store.MembersRules(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
}

// TestUpgradeFromTheAccessBranch opens a database of the branch feat/m3-access.
func TestUpgradeFromTheAccessBranch(t *testing.T) {
	const now = "'2026-12-01T00:00:00.000000000Z'"
	row := func(id, name, site, channel string, user int, proxy, expires, cooldown string) string {
		return fmt.Sprintf(`INSERT INTO cookie_sessions (id, name, site, channel_id, user_id, secret, age_verified, member, proxy_id, expires_at,
			created_at, updated_at, cooldown_until) VALUES ('%s', '%s', '%s', '%s', %d, 'v1:%s', 1, 1, '%s', '%s', %s, %s, '%s')`,
			id, name, site, channel, user, id, proxy, expires, now, now, cooldown)
	}
	path := databaseAt(t, 12,
		row("local0001", "main", "youtube.com", "UCaaaaaaaaaaaaaaaaaaaaaa", -1, "", "2026-12-01T00:30:00.000000000Z", ""),
		row("local0002", "main", "youtube.com", "", -1, "", "", "2026-12-01T00:30:00.000000000Z"),
		row("telegram1", "main", "youtube.com", "", 42, "proxy-1", "", ""),
		row("unclear01", "main", "youtube.com", "", -2, "", "", ""),
		`INSERT INTO proxies (id, label, secret, user_id, created_at, updated_at) VALUES ('proxy-1', 'l', 'v1:x', 42, `+now+`, `+now+`)`,
		`INSERT INTO channels (id, url, collection, options, created_at, updated_at, generation, policy_revision)
			VALUES ('UCa', 'https://www.youtube.com/channel/UCa', 'c', '{"chat":"messages"}', `+now+`, `+now+`, 'g', 3)`,
		`INSERT INTO channel_observations VALUES ('UCa', 'known', 'u', 't', 'public', '', `+now+`, `+now+`)`,
		`INSERT INTO channel_pending_items (channel_id, item_key, video_id, url, title) VALUES ('UCa', 'waiting', 'waiting', 'https://w', 'W'), ('UCa', 'known', 'known', 'https://k', 'K')`,
		`INSERT INTO channel_backfill_state VALUES ('UCa', 'videos', '2026-12-24T00:00:00.000000000Z'), ('UCa', 'shorts', '2026-12-25T00:00:00.000000000Z')`,
		`INSERT INTO jobs (id, url, options, state, not_before, user_id, created_at, updated_at)
			VALUES ('waits', 'https://www.youtube.com/watch?v=x', '{"channel_id":"UCa","last_failed_session":"s","fetch":{}}', 'needs_session', '', 42, `+now+`, `+now+`)`)
	store := openAt(t, path)
	wantBranchSessions(t, store)
	wantTelegramSession(t, store)
	if loaded, err := store.LoadSession(t.Context(), domain.SessionRef{ID: "local0001", Owner: domain.OwnerOf(0)}); err != nil ||
		loaded.Secret != "v1:local0001" || loaded.Import == "" {
		t.Errorf("loaded = %+v, %v", loaded, err)
	}
	if left := store.one(t, `SELECT COUNT(*) FROM cookie_sessions`); left != "3" {
		t.Errorf("%s sessions are left", left)
	}
	wantBranchChannels(t, store)
	if woken, err := store.WakeSessionJobs(t.Context(), domain.Session{Owner: domain.OwnerOf(42), Site: "youtube.com", AgeVerified: true, Member: true}); err != nil || woken != 1 {
		t.Errorf("woken = %d, %v", woken, err)
	}
}

// wantBranchSessions checks the sessions of TestUpgradeFromTheAccessBranch.
func wantBranchSessions(t *testing.T, store *Store) {
	t.Helper()
	local, err := store.ListSessions(t.Context(), domain.OwnerOf(0))
	if err != nil {
		t.Fatal(err)
	}
	if len(local) != 2 {
		t.Fatalf("local sessions = %+v", local)
	}
	first, second := local[0], local[1]
	if first.ID != "local0001" || len(first.Channels) != 1 || !first.AgeVerified || !first.Member || !first.ExpiresAt.IsZero() || first.Health.Problem != "" {
		t.Errorf("first = %+v", first)
	}
	if second.Name != "main local0" || second.Health.Problem != domain.SessionRests || second.Health.RestUntil.IsZero() || len(second.Channels) != 0 {
		t.Errorf("second = %+v", second)
	}
}

// wantTelegramSession checks the session that was meant for one proxy only.
func wantTelegramSession(t *testing.T, store *Store) {
	t.Helper()
	theirs, err := store.ListSessions(t.Context(), domain.OwnerOf(42))
	if err != nil || len(theirs) != 1 || theirs[0].Health.Problem != domain.SessionPinned {
		t.Errorf("Telegram sessions = %+v, %v", theirs, err)
	}
}

// wantBranchChannels checks the channel of TestUpgradeFromTheAccessBranch.
func wantBranchChannels(t *testing.T, store *Store) {
	t.Helper()
	counts, err := store.CountObservations(t.Context(), "UCa")
	if err != nil || counts[ports.ObservationPending] != 1 || counts["public"] != 1 {
		t.Errorf("observations = %v, %v", counts, err)
	}
	if waiting, err := store.GetObservation(t.Context(), "UCa", "waiting"); err != nil || time.Since(waiting.CreatedAt) > time.Hour || waiting.URL != "https://w" {
		t.Errorf("waiting = %+v, %v", waiting, err)
	}
	if checks, err := store.ListChannelBackfillChecks(t.Context(), "UCa"); err != nil || len(checks) != 2 || checks["shorts"].Day() != 25 {
		t.Errorf("backfill checks = %v, %v", checks, err)
	}
	if channel, err := store.GetChannel(t.Context(), "UCa"); err != nil || channel.Options.Chat != domain.ChatMessages {
		t.Errorf("channel = %+v, %v", channel, err)
	}
}

func TestOpenSavesTheOldDatabase(t *testing.T) {
	path := databaseAt(t, 4, ownersDatabase()...)
	store := openAt(t, path)
	copied := path + ".v4.bak"
	info, err := os.Stat(copied)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode())
	}
	db, err := sql.Open("sqlite", sqliteDSN(copied, "FULL"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var version, jobs int
	if err := db.QueryRowContext(t.Context(), `SELECT (SELECT user_version FROM pragma_user_version), COUNT(*) FROM jobs`).Scan(&version, &jobs); err != nil {
		t.Fatal(err)
	}
	if version != 4 || jobs != len(ownersJobs) {
		t.Errorf("the copy has version %d and %d jobs", version, jobs)
	}
	_ = store.Close()
	openAt(t, path)
	if again, err := os.Stat(copied); err != nil || !os.SameFile(info, again) {
		t.Errorf("a later start replaced the copy: %v", err)
	}
	fresh := filepath.Join(t.TempDir(), "jobs.sqlite")
	openAt(t, fresh)
	if found, _ := filepath.Glob(fresh + "*.bak"); len(found) != 0 {
		t.Errorf("a new database was copied: %v", found)
	}
}

// TestInterruptedCopyIsNoCopy: the first start of the new version was killed
// while it saved the old database.
func TestInterruptedCopyIsNoCopy(t *testing.T) {
	whole, err := os.ReadFile(databaseAt(t, 4, ownersDatabase()...))
	if err != nil {
		t.Fatal(err)
	}
	other, err := os.ReadFile(databaseAt(t, 3))
	if err != nil {
		t.Fatal(err)
	}
	for name, left := range map[string][]byte{
		"empty": {}, "half": whole[:len(whole)/2], "text": []byte("not a database"), "another version": other,
	} {
		t.Run(name, func(t *testing.T) {
			path := databaseAt(t, 4, ownersDatabase()...)
			draft := path + ".v4.bak" + draftMark + "1"
			for _, file := range []string{path + ".v4.bak", draft} {
				if err := os.WriteFile(file, left, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			long := time.Now().Add(-2 * time.Hour)
			if err := os.Chtimes(draft, long, long); err != nil {
				t.Fatal(err)
			}
			openAt(t, path)
			if err := checkCopy(t.Context(), path+".v4.bak", 4); err != nil {
				t.Fatalf("the database was upgraded without a good copy: %v", err)
			}
			back := filepath.Join(t.TempDir(), "jobs.sqlite") // as the guide says
			raw, err := os.ReadFile(path + ".v4.bak")         // #nosec G304 -- a file of this test
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(back, raw, 0o600); err != nil { // #nosec G703 -- a file of this test
				t.Fatal(err)
			}
			if jobs, err := openAt(t, back).List(t.Context(), domain.JobFilter{}, domain.JobPage{}); err != nil || len(jobs) != len(ownersJobs) {
				t.Errorf("the copy holds %d jobs, %v", len(jobs), err)
			}
			if found, _ := filepath.Glob(path + ".v4.bak" + draftMark + "*"); len(found) != 0 {
				t.Errorf("drafts are left: %v", found)
			}
		})
	}
}

// TestAnUpgradeThatIsRepeatedLaterSavesTheJobsOfNow: the first try saved the database
// and stopped, for example because the disk was full. The old program went on for some
// days, so the copy of that day is not what an owner who goes back needs.
func TestAnUpgradeThatIsRepeatedLaterSavesTheJobsOfNow(t *testing.T) {
	path := databaseAt(t, 4, ownersDatabase()...)
	earlier, err := os.ReadFile(databaseAt(t, 4)) // #nosec G304 -- a file of this test
	if err != nil {
		t.Fatal(err)
	}
	target := path + ".v4.bak"
	if err := os.WriteFile(target, earlier, 0o600); err != nil { // #nosec G703 -- a file of this test
		t.Fatal(err)
	}
	day := time.Date(2026, 12, 1, 2, 3, 4, 0, time.UTC)
	if err := os.Chtimes(target, day, day); err != nil {
		t.Fatal(err)
	}
	openAt(t, path)
	if jobs := jobsIn(t, target); jobs != len(ownersJobs) {
		t.Errorf("the copy holds %d jobs, want those of now", jobs)
	}
	kept := path + ".v4-20261201T020304Z.bak"
	if raw, err := os.ReadFile(kept); err != nil || !bytes.Equal(raw, earlier) { // #nosec G304 -- a file of this test
		t.Errorf("the earlier copy is lost: %v", err)
	}
}

// jobsIn counts the jobs of a copy without changing it.
func jobsIn(t *testing.T, path string) (jobs int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM jobs`).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	return jobs
}

// TestUpgradeAfterAnInterruptedOne: the program was killed after it had saved the
// database, and while it saved it. The next start needs no second copy and leaves no rest.
func TestUpgradeAfterAnInterruptedOne(t *testing.T) {
	path := databaseAt(t, 4, ownersDatabase()...)
	db, err := sql.Open("sqlite", sqliteDSN(path, "FULL"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&Store{db: db}).saveOldFormat(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	first, err := os.Stat(path + ".v4.bak")
	if err != nil {
		t.Fatal(err)
	}
	for _, rest := range []string{"1", "1-journal"} {
		if err := os.WriteFile(path+".v4.bak"+draftMark+rest, []byte("half"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	openAt(t, path)
	if again, err := os.Stat(path + ".v4.bak"); err != nil || !os.SameFile(first, again) {
		t.Errorf("the copy was replaced by the same one: %v", err)
	}
	if found, _ := filepath.Glob(path + ".v4*"); len(found) != 1 {
		t.Errorf("files are left: %v", found)
	}
}

func TestUpgradeStopsWithoutACopy(t *testing.T) {
	path := databaseAt(t, 4, ownersDatabase()...)
	if err := os.Mkdir(path+".v4.bak", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path+".v4.bak", "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if store, err := Open(t.Context(), path); err == nil {
		_ = store.Close()
		t.Fatal("the format was changed although the old database could not be saved")
	}
	if err := checkCopy(t.Context(), path, 4); err != nil {
		t.Errorf("the old database has changed: %v", err)
	}
}

func TestUpgradeByTwoProcesses(t *testing.T) {
	path := databaseAt(t, 4, ownersDatabase()...)
	results := make(chan error, 4)
	for range cap(results) {
		go func() {
			store, err := Open(context.WithoutCancel(t.Context()), path)
			if err == nil {
				err = store.Close()
			}
			results <- err
		}()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
}

func TestOptionsStayValidJSON(t *testing.T) {
	for _, job := range ownersJobs {
		if !json.Valid([]byte(job.options)) {
			t.Errorf("%s: the fixture is no JSON", job.id)
		}
	}
}
