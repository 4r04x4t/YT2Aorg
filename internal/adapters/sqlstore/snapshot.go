package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

// sharedTable is a table that a copy of the queue has rows of.
type sharedTable struct {
	name string
	// columns are written as in the table, and read as change says, when it has an
	// expression for them.
	columns []string
	change  map[string]string
	// conflict is what happens to a row that the target has already.
	conflict string
}

// shared is everything that leaves this computer with a copy of the queue: the
// work, and nothing that opens a door or permits something. A copy lies in a cloud
// drive, and another computer goes on with it. So it never holds login sessions,
// proxies, or the choices and confirmations for videos that are not for everybody
// (ADR-0018): those tables stay empty there, and such videos are left out until
// somebody chooses anew. What is not named here is not copied. A new table or
// column needs a decision, which TestEveryColumnIsSharedOrPrivate asks for.
//
// A job that waits for a login keeps waiting for one in the copy. It only forgets
// which login was tried and what its owner calls it. When a login merely rested, the
// other computer finds out by itself that it has none.
var shared = []sharedTable{
	{
		name: "jobs",
		columns: []string{
			"id", "url", "options", "state", "attempts", "not_before", "lease_owner", "lease_expires", "identifier",
			"item_url", "error_kind", "error_message", "user_id", "chat_id", "message_id", "created_at", "updated_at",
			"started_at", "finished_at", "kind", "live_from_start", "first_captured_at",
		},
		change: map[string]string{
			"options":       `CASE WHEN json_valid(options) THEN json_remove(options, '$.session', '$.bot_checked') ELSE options END`,
			"error_kind":    `CASE WHEN error_kind = 'session_rests' THEN '' ELSE error_kind END`,
			"error_message": `CASE WHEN error_kind LIKE 'session!_%' ESCAPE '!' THEN '' ELSE error_message END`,
		},
	},
	{
		// What archive.org refused stays refused on every computer.
		name:     "refused_uploads",
		columns:  []string{"identifier", "spam", "holds", "message", "refused_at"},
		conflict: `ON CONFLICT(identifier) DO NOTHING`,
	},
	{
		// So does what a command has sent and nobody has seen in its item.
		name:     "sent_uploads",
		columns:  []string{"identifier", "journal", "updated_at"},
		conflict: `ON CONFLICT(identifier) DO NOTHING`,
	},
	{
		name:    "live_segments",
		columns: []string{"job_id", "sequence", "name", "path", "size", "started_at", "ended_at", "created_at", "uploaded_at"},
	},
	{
		name:    "site_cooldowns",
		columns: []string{"site", "not_before", "updated_at"},
		conflict: `ON CONFLICT(site) DO UPDATE SET not_before = excluded.not_before, updated_at = excluded.updated_at
			WHERE excluded.not_before > not_before`,
	},
	{
		name: "channels",
		columns: []string{
			"id", "url", "collection", "options", "auto", "paused", "user_id", "chat_id", "feed_etag", "feed_last_modified",
			"next_check", "last_checked", "daily_date", "daily_video_count", "daily_byte_count", "created_at", "updated_at",
			"generation", "policy_revision",
		},
	},
	{
		name: "channel_observations",
		columns: []string{
			"channel_id", "video_id", "url", "title", "availability", "published_at", "created_at", "updated_at",
		},
	},
}

// copyStatement returns the SQL that adds the rows of table in the database from to
// those in the database to.
func (t sharedTable) copyStatement(from, to string) string {
	var columns, values string
	for i, column := range t.columns {
		if i > 0 {
			columns += ", "
			values += ", "
		}
		columns += column
		if change, ok := t.change[column]; ok {
			column = change
		}
		values += column
	}
	// Without a condition, SQLite takes ON CONFLICT for a part of a join.
	return "INSERT INTO " + to + "." + t.name + " (" + columns + ") SELECT " + values +
		" FROM " + from + "." + t.name + " WHERE true " + t.conflict
}

// Snapshot writes a copy of the queue to path, which must not exist. The copy is a
// complete database in one file, without a write-ahead log. It shows a single
// moment, also while other programs use the database, so unlike the database's own
// files it can be copied anywhere. It holds only what shared names.
func (s *Store) Snapshot(ctx context.Context, path string) error {
	// SQLite fills an existing empty file and keeps its permissions.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- the caller's own directory
	if err != nil {
		return fmt.Errorf("create queue snapshot: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("create queue snapshot: %w", err)
	}
	if err := createSchema(ctx, path); err != nil {
		return errors.Join(fmt.Errorf("write queue snapshot: %w", err), os.Remove(path))
	}
	if err := s.withAttached(ctx, path, "BEGIN", func(conn *sql.Conn) error { return copyShared(ctx, conn, "main", "other") }); err != nil {
		return errors.Join(fmt.Errorf("write queue snapshot: %w", err), os.Remove(path))
	}
	return nil
}

// Adopt takes over everything in the copy at path, when this queue has no work of its
// own yet. Otherwise it changes nothing and returns false. The login sessions, choices
// and confirmations of this computer stay as they are, and so does a pause of a site
// that lasts longer than in the copy. The copy must have the format of this program.
func (s *Store) Adopt(ctx context.Context, path string) (adopted bool, err error) {
	err = s.withAttached(ctx, path, "BEGIN IMMEDIATE", func(conn *sql.Conn) error {
		var used bool
		if err := conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM main.jobs) OR EXISTS (SELECT 1 FROM main.channels)`).
			Scan(&used); err != nil {
			return err
		}
		if used {
			return nil
		}
		adopted = true
		return copyShared(ctx, conn, "other", "main")
	})
	if err != nil {
		return false, fmt.Errorf("take over a copy of the queue: %w", err)
	}
	return adopted, nil
}

func copyShared(ctx context.Context, conn *sql.Conn, from, to string) error {
	for _, table := range shared {
		if _, err := conn.ExecContext(ctx, table.copyStatement(from, to)); err != nil {
			return fmt.Errorf("copy the table %s: %w", table.name, err)
		}
	}
	return nil
}

// createSchema makes an empty queue in the empty file at path. It uses no write-ahead
// log, which would be a second file.
func createSchema(ctx context.Context, path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	address := url.URL{Scheme: "file", Path: sqliteURLPath(abs), RawQuery: "_pragma=synchronous(OFF)"}
	db, err := sql.Open("sqlite", address.String())
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	empty := &Store{db: db, now: time.Now}
	return errors.Join(empty.migrate(ctx), db.Close())
}

// withAttached runs use in one transaction on this database, called main, and the one
// at path, called other.
func (s *Store) withAttached(ctx context.Context, path, begin string, use func(*sql.Conn) error) (err error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS other`, path); err != nil {
		return err
	}
	// The connection is used again, also after a stop.
	after := context.WithoutCancel(ctx)
	defer func() {
		_, detachErr := conn.ExecContext(after, `DETACH DATABASE other`)
		err = errors.Join(err, detachErr)
	}()
	if _, err := conn.ExecContext(ctx, begin); err != nil {
		return err
	}
	if err := use(conn); err != nil {
		_, _ = conn.ExecContext(after, `ROLLBACK`) // SQLite may have done that itself
		return err
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		_, _ = conn.ExecContext(after, `ROLLBACK`)
		return err
	}
	return nil
}
