package sqlstore

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// private are the tables that never leave this computer, with the reason.
var private = map[string]string{
	"cookie_sessions":       "the logins of the users",
	"proxies":               "addresses with passwords, of an older version",
	"publish_confirmations": "they permit publishing videos that are not for everybody",
	"members_rules":         "what to do with such videos is decided on every computer",
	"route_rests":           "they concern the network of one computer",
	"route_switches":        "they concern the network of one computer",
}

func tableColumns(t *testing.T, store *Store) map[string][]string {
	t.Helper()
	rows, err := store.db.QueryContext(t.Context(), `SELECT tables.name, columns.name FROM sqlite_schema AS tables
		JOIN pragma_table_info(tables.name) AS columns
		WHERE tables.type = 'table' AND tables.name NOT LIKE 'sqlite!_%' ESCAPE '!'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	found := map[string][]string{}
	for rows.Next() {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			t.Fatal(err)
		}
		found[table] = append(found[table], column)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return found
}

// Whoever adds a table or a column has to decide whether it may leave the computer
// with a copy of the queue.
func TestEveryColumnIsSharedOrPrivate(t *testing.T) {
	t.Parallel()
	found := tableColumns(t, openTestStore(t, time.Now))
	for _, table := range shared {
		want := found[table.name]
		if got := slices.Sorted(slices.Values(table.columns)); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
			t.Errorf("shared columns of %s:\n  %v\nthe table has\n  %v", table.name, got, want)
		}
		delete(found, table.name)
	}
	for name := range private {
		if len(found[name]) == 0 {
			t.Errorf("there is no table %s", name)
		}
		delete(found, name)
	}
	for name := range found {
		t.Errorf("the table %s is neither shared nor private", name)
	}
}

func mustExec(t *testing.T, store *Store, query string, args ...any) {
	t.Helper()
	if _, err := store.db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

const marker = "never-leaves-this-computer"

// fillPrivate puts a marker into every column of the private tables that takes a
// text, and a second row that is deleted again, because SQLite keeps the bytes of
// deleted rows in its file.
func fillPrivate(t *testing.T, store *Store) {
	t.Helper()
	columns := tableColumns(t, store)
	fixed := map[string]any{
		"user_id": 0, "changed_by": 0, "enabled": 1, "failures": 0, "age_verified": 0, "member": 0, "revision": 0,
		"strikes": 1,
		"scope":   "channel", "mode": "publish", "channels": `["` + marker + `-channel"]`, "withdrawn_at": "",
	}
	// The confirmation comes before the choice that names it.
	for _, table := range []string{"cookie_sessions", "proxies", "publish_confirmations", "members_rules", "route_rests", "route_switches"} {
		for _, row := range []string{"kept", "deleted"} {
			if row == "deleted" && table == "publish_confirmations" {
				continue // cannot be deleted
			}
			var values []any
			for _, column := range columns[table] {
				value, ok := fixed[column]
				if !ok {
					value = strings.Join([]string{marker, table, column, row}, "-")
				}
				if column == "confirmation_id" {
					value = marker + "-publish_confirmations-id-kept"
				}
				values = append(values, value)
			}
			mustExec(t, store, "INSERT INTO "+table+" ("+strings.Join(columns[table], ", ")+") VALUES ("+placeholders(len(values))+")", values...) // #nosec G202 -- names from the schema
			if row == "deleted" {
				mustExec(t, store, "DELETE FROM "+table+" WHERE rowid = (SELECT max(rowid) FROM "+table+")") // #nosec G202 -- names of this test
			}
		}
	}
}

// secretJob is a job that has used a login.
func secretJob(t *testing.T, store *Store, url string, state domain.JobState, kind string) domain.Job {
	t.Helper()
	job := mustEnqueue(t, store, domain.Job{URL: url, Options: domain.JobOptions{Collection: "mine", SeenAudience: "subscriber_only"}})
	mustExec(t, store, `UPDATE jobs SET state = ?, error_kind = ?, error_message = ?,
		options = json_set(options, '$.session', ?, '$.bot_checked', json('true')) WHERE id = ?`,
		state, kind, marker+"-login can be used again", marker+"-session", job.ID)
	return job
}

// A copy of the queue lies in a cloud drive and is read by another computer. No login
// may get there, and nothing that lets that computer publish what is not for
// everybody.
func TestSnapshotHoldsNothingPrivate(t *testing.T) {
	t.Parallel()
	store := openTestStore(t, time.Now)
	fillPrivate(t, store)
	waits := secretJob(t, store, "https://videos.example/members", domain.JobNeedsSession, "session_member")
	rests := secretJob(t, store, "https://videos.example/rests", domain.JobQueued, "session_rests")

	path := snapshotOf(t, store)
	wantNoMarker(t, path)
	copied, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = copied.Close() }()
	wantPrivateRows(t, copied, 0)
	for id, want := range map[string]struct {
		state domain.JobState
		kind  string
	}{waits.ID: {domain.JobNeedsSession, "session_member"}, rests.ID: {domain.JobQueued, ""}} {
		job, err := copied.Get(t.Context(), id)
		if err != nil || job.State != want.state || job.ErrorKind != want.kind || job.ErrorMessage != "" ||
			job.Options.Session != "" || job.Options.BotChecked {
			t.Errorf("job in the copy = %+v, %v; want it %s without its login", job, err, want.state)
		}
		// That the video is not for everybody protects it from being published.
		if job.Options.SeenAudience != "subscriber_only" || job.Options.Collection != "mine" {
			t.Errorf("options in the copy = %+v", job.Options)
		}
	}
	// The protection of confirmations is there for those of the other computer.
	mustExec(t, copied, `INSERT INTO publish_confirmations (id, scope, site, target, statement, language, user_id, user_name, interface, confirmed_at)
		VALUES ('c', 'channel', 's', 't', 'x', 'en', 0, 'u', 'cli', 'now')`)
	if _, err := copied.db.ExecContext(t.Context(), `DELETE FROM publish_confirmations`); err == nil {
		t.Error("a confirmation could be deleted in the copy")
	}
}

// wantNoMarker looks at every byte of the file, also at what no table shows.
func wantNoMarker(t *testing.T, path string) {
	t.Helper()
	content, err := os.ReadFile(path) // #nosec G304 -- a file of this test
	if err != nil {
		t.Fatal(err)
	}
	for at := range bytes.Lines(bytes.ReplaceAll(content, []byte(marker), []byte("\n"+marker))) {
		if bytes.HasPrefix(at, []byte(marker)) {
			t.Errorf("the copy holds %.90q", at)
		}
	}
}

// wantPrivateRows counts the rows of each private table.
func wantPrivateRows(t *testing.T, store *Store, want int) {
	t.Helper()
	for table := range private {
		var rows int
		if err := store.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table).Scan(&rows); err != nil || rows != want { // #nosec G202 -- names of this test
			t.Errorf("%d rows of %s, %v; want %d", rows, table, err, want)
		}
	}
}

// fullQueue is a queue with a row in every shared table.
func fullQueue(t *testing.T) *Store {
	t.Helper()
	store := openTestStore(t, time.Now)
	for _, table := range shared {
		var values []any
		for _, column := range table.columns {
			value := any(fmt.Sprintf("%s of %s", column, table.name))
			switch column {
			case "options":
				value = `{"collection":"mine"}`
			case "job_id":
				value = "id of jobs"
			case "channel_id":
				value = "id of channels"
			case "not_before", "lease_expires", "created_at", "updated_at", "started_at", "finished_at", "first_captured_at",
				"ended_at", "uploaded_at", "next_check", "last_checked", "published_at":
				value = "2099-01-02T03:04:05.000000000Z"
			case "attempts", "user_id", "chat_id", "message_id", "live_from_start", "sequence", "size", "auto", "paused",
				"daily_video_count", "daily_byte_count", "policy_revision":
				value = 7
			}
			values = append(values, value)
		}
		mustExec(t, store, "INSERT INTO "+table.name+" ("+strings.Join(table.columns, ", ")+") VALUES ("+placeholders(len(values))+")", values...) // #nosec G202 -- names of the schema
	}
	return store
}

// content returns every shared row as text.
func content(t *testing.T, store *Store) []string {
	t.Helper()
	var found []string
	for _, table := range shared {
		rows, err := store.db.QueryContext(t.Context(), "SELECT json_array("+strings.Join(table.columns, ", ")+") FROM "+table.name) // #nosec G202 -- names of the schema
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var row string
			if err := rows.Scan(&row); err != nil {
				t.Fatal(err)
			}
			found = append(found, table.name+" "+row)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
	}
	return found
}

func snapshotOf(t *testing.T, store *Store) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "copy.sqlite")
	if err := store.Snapshot(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	return path
}

// Everything about the work gets through, both ways.
func TestAdoptBringsTheWholeQueue(t *testing.T) {
	t.Parallel()
	first := fullQueue(t)
	second := openTestStore(t, time.Now)
	adopted, err := second.Adopt(t.Context(), snapshotOf(t, first))
	if err != nil || !adopted {
		t.Fatalf("Adopt() = %t, %v", adopted, err)
	}
	if got, want := content(t, second), content(t, first); !slices.Equal(got, want) || len(got) != len(shared) {
		t.Errorf("adopted:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if _, err := second.Enqueue(t.Context(), domain.Job{URL: "https://videos.example/next"}); err != nil {
		t.Errorf("the queue does not go on: %v", err)
	}
}

// A computer may have logins, choices and pauses before it takes over a queue. The
// old way, putting the file of the copy in place of its own, would have deleted them.
func TestAdoptKeepsWhatBelongsToThisComputer(t *testing.T) {
	t.Parallel()
	store := openTestStore(t, time.Now)
	fillPrivate(t, store)
	soon, late := time.Now().Add(time.Hour).UTC(), time.Now().Add(5*time.Hour).UTC()
	other := openTestStore(t, time.Now)
	for _, pause := range []struct {
		store *Store
		site  string
		until time.Time
	}{{store, "a.example", late}, {other, "a.example", soon}, {store, "b.example", soon}, {other, "b.example", late}} {
		if err := pause.store.PauseSite(t.Context(), pause.site, pause.until); err != nil {
			t.Fatal(err)
		}
	}
	mustEnqueue(t, other, domain.Job{URL: "https://videos.example/1"})
	if adopted, err := store.Adopt(t.Context(), snapshotOf(t, other)); err != nil || !adopted {
		t.Fatalf("Adopt() = %t, %v", adopted, err)
	}
	wantPrivateRows(t, store, 1)
	for _, site := range []string{"a.example", "b.example"} {
		if until, _, err := store.PausedUntil(t.Context(), site); err != nil || !until.Equal(late) {
			t.Errorf("%s is paused until %s, %v; want the longer pause", site, until, err)
		}
	}
}

func TestAdoptLeavesAQueueWithWorkAlone(t *testing.T) {
	t.Parallel()
	copied := snapshotOf(t, fullQueue(t))
	withJob, withChannel := openTestStore(t, time.Now), openTestStore(t, time.Now)
	mustEnqueue(t, withJob, domain.Job{URL: "https://videos.example/mine"})
	mustExec(t, withChannel, `INSERT INTO channels (id, url, collection, options, created_at, updated_at)
		VALUES ('c', 'https://videos.example/channel', 'mine', '{}', '', '')`)
	for name, store := range map[string]*Store{"a job": withJob, "a watched channel": withChannel} {
		before := content(t, store)
		if adopted, err := store.Adopt(t.Context(), copied); err != nil || adopted {
			t.Errorf("%s: Adopt() = %t, %v", name, adopted, err)
		}
		if after := content(t, store); !slices.Equal(before, after) {
			t.Errorf("%s: the queue changed to\n%s", name, strings.Join(after, "\n"))
		}
	}
}

// Nothing is taken over by halves, and the queue works afterwards.
func TestAdoptOfADamagedCopyChangesNothing(t *testing.T) {
	t.Parallel()
	store := openTestStore(t, time.Now)
	broken := filepath.Join(t.TempDir(), "broken")
	if err := os.WriteFile(broken, bytes.Repeat([]byte("no database "), 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	half := snapshotOf(t, fullQueue(t))
	damaged, err := Open(t.Context(), half)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, damaged, `DROP TABLE channel_observations`)
	if err := damaged.Close(); err != nil {
		t.Fatal(err)
	}
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	for name, tt := range map[string]struct {
		ctx  context.Context
		path string
	}{"no database": {t.Context(), broken}, "a table is missing": {t.Context(), half}, "stopped": {stopped, half}} {
		if adopted, err := store.Adopt(tt.ctx, tt.path); err == nil || adopted {
			t.Errorf("%s: Adopt() = %t, %v", name, adopted, err)
		}
		if rows := content(t, store); len(rows) != 0 {
			t.Errorf("%s: left %v", name, rows)
		}
	}
	if adopted, err := store.Adopt(t.Context(), snapshotOf(t, fullQueue(t))); err != nil || !adopted {
		t.Errorf("after the failures: Adopt() = %t, %v", adopted, err)
	}
}
