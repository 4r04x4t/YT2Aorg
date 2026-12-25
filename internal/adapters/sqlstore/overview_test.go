package sqlstore

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

var overviewNow = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

const (
	leaseHeld  = "'2026-12-25T12:01:00.000000000Z'"
	leaseEnded = "'2026-12-25T11:00:00.000000000Z'"
)

func overviewJob(id, kind, state, lease, options, problem string) string {
	return `INSERT INTO jobs (id, url, kind, state, lease_expires, options, error_kind, identifier, not_before, created_at, updated_at)
		VALUES ('` + id + `', 'https://example.org/` + id + `', '` + kind + `', '` + state + `', ` + lease + `, '` + options + `', '` + problem +
		`', '` + id + `', '', '2026-12-01T00:00:00.000000000Z', '2026-12-01T00:00:00.000000000Z')`
}

// The program looks into the queue of an old server that still runs, so neither the
// format nor anything else may change.
func TestOverviewReadsEveryFormatWithoutChangingIt(t *testing.T) {
	t.Parallel()

	const sent = `{"upload":{"identifier":"x"}}`
	fill := []string{
		overviewJob("up", "video", "uploading", leaseHeld, sent, ""),
		overviewJob("list", "video", "verifying", leaseHeld, sent, ""),
		overviewJob("down", "video", "downloading", leaseHeld, `{}`, ""),
		overviewJob("live", "live", "downloading", leaseHeld, `{}`, ""),
		overviewJob("cut", "video", "uploading", leaseEnded, `{}`, ""),
		overviewJob("again", "video", "queued", "''", sent, ""),
		overviewJob("no", "video", "blocked", "''", `{}`, "archive_refused"),
		overviewJob("done", "video", "done", "''", sent, "extras_incomplete"),
		`INSERT INTO live_segments VALUES
			('live', 1, 'a', '/w/a', 700, '2026-12-25T10:00:00Z', '2026-12-25T10:10:00Z', '2026-12-25T10:10:00Z', ''),
			('live', 2, 'b', '/w/b', 300, '2026-12-25T10:10:00Z', '2026-12-25T10:15:00Z', '2026-12-25T10:15:00Z', ''),
			('live', 0, 'c', '', 900, '2026-12-25T09:00:00Z', '2026-12-25T10:00:00Z', '2026-12-25T10:00:00Z', '2026-12-25T10:01:00Z')`,
	}
	for _, format := range []int{4, 13, 14, schemaVersion} {
		path := databaseAt(t, format, fill...)
		got, err := Overview(t.Context(), path, overviewNow)
		if err != nil {
			t.Fatalf("format %d: %v", format, err)
		}
		if now := [6]int64{int64(got.Format), got.Uploading, got.Verifying, got.Downloading, got.Recording, got.CutOff}; now != [6]int64{int64(format), 1, 1, 1, 1, 2} {
			t.Errorf("format %d: %+v", format, got)
		}
		if want := (domain.UnsentTotal{Streams: 1, Segments: 2, Bytes: 1000, Length: 15 * time.Minute}); got.Unsent != want {
			t.Errorf("format %d: unsent %+v, want %+v", format, got.Unsent, want)
		}
		if got.Waiting() != 2 || !maps.Equal(got.Problems, map[string]int64{"archive_refused": 1}) || !got.Busy() {
			t.Errorf("format %d: %+v", format, got)
		}
		if after, err := copyFormat(t.Context(), path); err != nil || after != format {
			t.Errorf("the format %d became %d: %v", format, after, err)
		}
	}
}

func TestOverviewOfNothingAndOfTheFuture(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "jobs.sqlite")
	if _, err := Overview(t.Context(), missing, overviewNow); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing: %v", err)
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("the look created a database")
	}
	path := databaseAt(t, schemaVersion, "CREATE TABLE later (x)")
	store := openAt(t, path)
	mustExec(t, store, "PRAGMA user_version = 99")
	if _, err := Overview(t.Context(), path, overviewNow); !errors.Is(err, ErrNewerFormat) {
		t.Errorf("newer: %v", err)
	}
	if _, err := Overview(t.Context(), t.TempDir(), overviewNow); err == nil {
		t.Error("a folder is no database")
	}
}

func TestVerifyingIsBusyOnlyForVersionsWithoutARecord(t *testing.T) {
	t.Parallel()

	for format, want := range map[int]bool{4: true, schemaVersion: false} {
		overview := domain.QueueOverview{Format: format, Verifying: 1}
		if overview.Busy() != want {
			t.Errorf("format %d: busy = %v", format, overview.Busy())
		}
	}
}

func TestBackupAndPutBack(t *testing.T) {
	t.Parallel()

	path := databaseAt(t, 4, overviewJob("one", "video", "queued", "''", "{}", ""))
	dir := filepath.Dir(path)
	saved := filepath.Join(dir, "saved")
	// The server goes on while the copy is made.
	format, err := Backup(t.Context(), path, saved)
	if err != nil || format != 4 {
		t.Fatalf("format %d, %v", format, err)
	}
	if info, err := os.Stat(saved); err != nil || info.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Errorf("the copy is not private: %v %v", info, err)
	}
	if _, err := Backup(t.Context(), path, saved); err == nil {
		t.Error("a copy was overwritten")
	}

	store := openAt(t, path) // the new program changes the format
	mustExec(t, store, `DELETE FROM jobs`)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := PutBack(t.Context(), saved, path); err != nil {
		t.Fatal(err)
	}
	got, err := Overview(t.Context(), path, overviewNow)
	if err != nil || got.Format != 4 || got.Jobs[domain.JobQueued] != 1 {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestPutBackRefusesWhatIsNoQueue(t *testing.T) {
	t.Parallel()

	path := databaseAt(t, schemaVersion)
	for name, content := range map[string]string{"text": "hello", "empty": ""} {
		bad := filepath.Join(filepath.Dir(path), name)
		if err := os.WriteFile(bad, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := PutBack(t.Context(), bad, path); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Overview(t.Context(), path, overviewNow); err != nil {
		t.Errorf("the database is gone: %v", err)
	}
	if _, err := Backup(t.Context(), filepath.Join(filepath.Dir(path), "text"), filepath.Join(filepath.Dir(path), "copy")); err == nil {
		t.Error("a text was backed up")
	}
}

func TestPrivateTextsOfEveryFormat(t *testing.T) {
	t.Parallel()

	fill := []string{
		`INSERT INTO jobs (id, url, options, state, identifier, item_url, error_kind, error_message, user_id, chat_id, not_before, created_at, updated_at)
			VALUES ('j', 'https://v.example/1', '{"collection":"mine_all","meta":{"title":["A title"]},"fetch":{"streams":"mux"}}', 'failed',
			'item-1', 'https://archive.example/item-1', 'unknown', 'it broke', 11, -22, '', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`,
		`INSERT INTO channels (id, url, collection, options, user_id, chat_id, created_at, updated_at) VALUES ('UCx', 'https://v.example/c', 'mine', '{}', 33, 0, '', '')`,
		`INSERT INTO channel_observations VALUES ('UCx', 'vid', 'https://v.example/v', 'Seen title', '', '', '', '')`,
	}
	for _, format := range []int{4, schemaVersion} {
		got, err := ReadPrivateTexts(t.Context(), databaseAt(t, format, fill...))
		if err != nil {
			t.Fatalf("format %d: %v", format, err)
		}
		for _, want := range []string{"https://v.example/1", "item-1", "mine_all", "A title", "UCx", "vid", "Seen title"} {
			if !slices.Contains(got.Texts, want) {
				t.Errorf("format %d: %q is missing in %q", format, want, got.Texts)
			}
		}
		if slices.Contains(got.Texts, "mux") || !slices.Contains(got.Numbers, 11) || !slices.Contains(got.Numbers, -22) || !slices.Contains(got.Numbers, 33) {
			t.Errorf("format %d: %+v", format, got)
		}
		if len(got.Problems) != 1 || got.Problems[0].Message != "it broke" || got.Problems[0].Count != 1 {
			t.Errorf("format %d: problems %+v", format, got.Problems)
		}
	}
	if _, err := ReadPrivateTexts(t.Context(), filepath.Join(t.TempDir(), "none")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing: %v", err)
	}
}
