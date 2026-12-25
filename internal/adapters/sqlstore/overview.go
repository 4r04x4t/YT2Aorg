package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// ErrNewerFormat reports a database that only a newer program understands.
var ErrNewerFormat = errors.New("the job database was written by a newer version")

// openReading opens the database at path without changing its content or its format, so
// that a new program can look into the queue of an old server that still runs.
func openReading(path string) (*sql.DB, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("the job database is not a regular file")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	address := url.URL{Scheme: "file", Path: sqliteURLPath(abs), RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", address.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// Overview reads what the database at path holds, also when it has an older format.
// The error is fs.ErrNotExist when there is none.
func Overview(ctx context.Context, path string, now time.Time) (overview domain.QueueOverview, err error) {
	db, err := openReading(path)
	if err != nil {
		return overview, fmt.Errorf("look into the job database: %w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&overview.Format); err != nil {
		return overview, fmt.Errorf("look into the job database: %w", err)
	}
	if overview.Format > schemaVersion {
		return overview, fmt.Errorf("%w (format %d)", ErrNewerFormat, overview.Format)
	}
	overview.Jobs, overview.Problems = map[domain.JobState]int64{}, map[string]int64{}
	for _, part := range overviewParts(&overview, timeValue(now)) {
		if overview.Format < part.since {
			continue
		}
		if err := part.read(ctx, db); err != nil {
			return overview, fmt.Errorf("look into the job database: %w", err)
		}
	}
	return overview, nil
}

// overviewPart reads one part that databases have since a format.
type overviewPart struct {
	since int
	read  func(context.Context, *sql.DB) error
}

func overviewParts(o *domain.QueueOverview, now string) []overviewPart {
	one := func(query string, args []any, into ...any) func(context.Context, *sql.DB) error {
		return func(ctx context.Context, db *sql.DB) error {
			return db.QueryRowContext(ctx, query, args...).Scan(into...)
		}
	}
	// A job counts as running only while a server renews its lease.
	const running = `state IN ('leased', 'downloading', 'uploading', 'verifying') 
		AND COALESCE(julianday(lease_expires) > julianday(?), 0)`
	var seconds float64
	return []overviewPart{
		{1, func(ctx context.Context, db *sql.DB) error {
			return eachCount(ctx, db, `SELECT state, COUNT(*) FROM jobs GROUP BY state`,
				func(state string, count int64) { o.Jobs[domain.JobState(state)] = count })
		}},
		{1, func(ctx context.Context, db *sql.DB) error {
			return eachCount(ctx, db, `SELECT error_kind, COUNT(*) FROM jobs
				WHERE error_kind <> '' AND state NOT IN ('done', 'skipped', 'cancelled') GROUP BY error_kind`,
				func(kind string, count int64) { o.Problems[kind] = count })
		}},
		{4, one(`SELECT COALESCE(SUM(kind <> 'live' AND state = 'uploading'), 0),
				COALESCE(SUM(kind <> 'live' AND state = 'verifying'), 0),
				COALESCE(SUM(kind <> 'live' AND state IN ('leased', 'downloading')), 0),
				COALESCE(SUM(kind = 'live'), 0) FROM jobs WHERE `+running,
			[]any{now}, &o.Uploading, &o.Verifying, &o.Downloading, &o.Recording)},
		// Old versions noted only the item that an upload was meant for.
		{1, one(`SELECT COUNT(*) FROM jobs WHERE state NOT IN ('done', 'skipped', 'cancelled') AND NOT (`+running+`)
				AND (state IN ('uploading', 'verifying')
					OR json_valid(options) AND COALESCE(json_extract(options, '$.upload.identifier'), '') <> '')`,
			[]any{now}, &o.CutOff)},
		{3, one(`SELECT COUNT(*) FROM channels`, nil, &o.Channels)},
		{4, func(ctx context.Context, db *sql.DB) error {
			err := db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT job_id), COUNT(*), COALESCE(SUM(size), 0),
					COALESCE(SUM(julianday(ended_at) - julianday(started_at)) * 86400, 0)
				FROM live_segments WHERE uploaded_at = ''`).
				Scan(&o.Unsent.Streams, &o.Unsent.Segments, &o.Unsent.Bytes, &seconds)
			o.Unsent.Length = time.Duration(math.Round(seconds)) * time.Second
			return err
		}},
		{5, one(`SELECT COUNT(*) FROM cookie_sessions`, nil, &o.Logins)},
		{14, one(`SELECT COUNT(*), COALESCE(MAX(holds), 0) FROM refused_uploads`, nil, &o.Refused, &o.Held)},
	}
}

func eachCount(ctx context.Context, db *sql.DB, query string, use func(string, int64)) (err error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var name string
		var count int64
		if err := rows.Scan(&name, &count); err != nil {
			return err
		}
		use(name, count)
	}
	return rows.Err()
}

// Backup writes a complete, checked copy of the database at from to the new file to and
// returns its format. Unlike Snapshot it holds everything, so it stays on this computer.
// The database is not changed, and a server may go on using it.
func Backup(ctx context.Context, from, to string) (format int, err error) {
	if _, err := os.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
		return 0, fmt.Errorf("back up the job database: %s exists already", to)
	}
	db, err := openReading(from)
	if err != nil {
		return 0, fmt.Errorf("back up the job database: %w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&format); err != nil {
		return 0, fmt.Errorf("back up the job database: %w", err)
	}
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, to); err != nil {
		return 0, fmt.Errorf("back up the job database: %w", err)
	}
	if err := errors.Join(os.Chmod(to, 0o600), checkCopy(ctx, to, format), syncFile(to)); err != nil {
		return 0, fmt.Errorf("the copy of the job database is not good: %w", err)
	}
	return format, nil
}

// PutBack makes the checked copy at from the database at path. No program may use that
// database. The copy is moved, so both have to be in one folder.
func PutBack(ctx context.Context, from, path string) error {
	format, err := copyFormat(ctx, from)
	if err != nil {
		return fmt.Errorf("put back the job database: %w", err)
	}
	if err := checkCopy(ctx, from, format); err != nil {
		return fmt.Errorf("put back the job database: the copy is not good: %w", err)
	}
	// The log of the old database must not be read together with the copy.
	for _, name := range []string{path + "-wal", path + "-shm"} {
		if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("put back the job database: %w", err)
		}
	}
	if err := os.Rename(from, path); err != nil {
		return fmt.Errorf("put back the job database: %w", err)
	}
	return nil
}

func copyFormat(ctx context.Context, path string) (format int, err error) {
	db, err := openReading(path)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&format); err != nil {
		return 0, err
	}
	if format == 0 {
		return 0, errors.New("it is not a job database")
	}
	return format, nil
}
