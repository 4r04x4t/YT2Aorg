// Package sqlstore implements the durable job queue with SQLite.
package sqlstore

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	maxListLimit  = 200
	defaultLimit  = 50
	schemaVersion = 16
)

//go:embed migrations/001_jobs.sql
var initialSchema string

//go:embed migrations/002_site_cooldowns.sql
var siteCooldownSchema string

//go:embed migrations/003_channels.sql
var channelSchema string

//go:embed migrations/004_live.sql
var liveSchema string

const jobColumns = `id, url, options, state, attempts, not_before, lease_owner,
	lease_expires, identifier, item_url, error_kind, error_message, user_id,
	chat_id, message_id, created_at, updated_at, started_at, finished_at,
	kind, live_from_start, first_captured_at`

// Store is a SQLite-backed JobStore.
type Store struct {
	db  *sql.DB
	now func() time.Time
	// synchronous is the SQLite setting of that name, see sqliteDSN.
	synchronous string
}

// Option configures a Store.
type Option func(*Store)

// WithNow replaces the clock used for leases and timestamps.
func WithNow(now func() time.Time) Option {
	return func(s *Store) { s.now = now }
}

// WithoutFlush commits without waiting for the disk. It is for tests, which cannot
// lose the power: they write thousands of changes. A real queue needs the wait, see
// sqliteDSN.
func WithoutFlush() Option {
	return func(s *Store) { s.synchronous = "OFF" }
}

// Open creates or opens the queue database at path and applies migrations.
func Open(ctx context.Context, path string, opts ...Option) (*Store, error) {
	if path == "" {
		return nil, errors.New("job database path is empty")
	}
	if err := preparePath(path); err != nil {
		return nil, err
	}
	store := &Store{now: time.Now, synchronous: "FULL"}
	for _, opt := range opts {
		opt(store)
	}
	if store.now == nil {
		return nil, errors.New("job store clock is nil")
	}
	db, err := sql.Open("sqlite", sqliteDSN(path, store.synchronous))
	if err != nil {
		return nil, fmt.Errorf("open job database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	store.db = db
	if err := retrySQLiteBusy(ctx, func() error { return db.PingContext(ctx) }); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("connect to job database: %w", err)
	}
	if err := store.upgrade(ctx, path); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

// upgrade gives the database the current format and keeps a copy of an old one.
func (s *Store) upgrade(ctx context.Context, path string) error {
	var saved string
	err := retrySQLiteBusy(ctx, func() (err error) {
		saved, err = s.saveOldFormat(ctx, path)
		return err
	})
	if err != nil {
		return err
	}
	if err := retrySQLiteBusy(ctx, func() error { return s.migrate(ctx) }); err != nil {
		return err
	}
	if saved != "" {
		removeDrafts(saved, 0)
	}
	return nil
}

func retrySQLiteBusy(ctx context.Context, operation func() error) error {
	deadline := time.Now().Add(10 * time.Second)
	var err error
	for {
		err = operation()
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "database is locked") {
			return err
		}
		if time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// Close closes the underlying database.
func (s *Store) Close() error {
	return s.db.Close()
}

// Get returns one job or ErrJobNotFound.
func (s *Store) Get(ctx context.Context, id string) (domain.Job, error) {
	job, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Job{}, fmt.Errorf("%w: %s", domain.ErrJobNotFound, id)
	}
	if err != nil {
		return domain.Job{}, fmt.Errorf("get job: %w", err)
	}
	return job, nil
}

// queuePlace is the time that decides which of the jobs that may run comes first, see
// domain.JobOptions.Place.
const queuePlace = `COALESCE(CASE WHEN json_valid(options) THEN json_extract(options, '$.place') END,
	CASE WHEN not_before = '' THEN created_at ELSE not_before END)`

// nextFirst sorts jobs as domain.JobPage.NextFirst describes. Waiting jobs come in
// the order in which Lease takes them, and those that may not run yet by their time. Its
// argument is the current time.
const nextFirst = `CASE WHEN state IN ('leased', 'downloading', 'uploading', 'verifying') THEN 0
		WHEN state = 'queued' THEN 1 WHEN state IN ('blocked', 'needs_session') THEN 2 ELSE 3 END,
	CASE WHEN state <> 'queued' THEN '' WHEN not_before > ? THEN not_before ELSE ` + queuePlace + ` END,
	CASE WHEN state = 'queued' THEN ` + queuePlace + ` ELSE '' END,
	CASE WHEN state = 'queued' THEN created_at ELSE '' END,
	julianday(created_at) DESC, id`

// List returns one page of jobs.
func (s *Store) List(ctx context.Context, filter domain.JobFilter, page domain.JobPage) ([]domain.Job, error) {
	limit, offset, err := normalizePage(page)
	if err != nil {
		return nil, err
	}
	conditions, args := jobConditions(filter)
	order := "julianday(created_at) DESC, id DESC"
	switch {
	case page.NextFirst:
		order, args = nextFirst, append(args, timeValue(s.now()))
	case filter.LastEnded:
		// A job that never ended has no time and comes last.
		order = "julianday(NULLIF(finished_at, '')) DESC, " + order
	}
	// #nosec G202 -- conditions hold placeholders only, order is one of three constants
	rows, err := s.db.QueryContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE 1 = 1`+conditions+
		` ORDER BY `+order+` LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var jobs []domain.Job
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("list jobs: %w", err)
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

// jobConditions returns filter as SQL that follows other conditions, and its values.
func jobConditions(filter domain.JobFilter) (conditions string, args []any) {
	if len(filter.States) > 0 {
		conditions += " AND state IN (" + placeholders(len(filter.States)) + ")"
		for _, state := range filter.States {
			args = append(args, state)
		}
	}
	if filter.UserID != 0 {
		conditions += " AND user_id = ?"
		args = append(args, filter.UserID)
	}
	if filter.ChatID != 0 {
		conditions += " AND chat_id = ?"
		args = append(args, filter.ChatID)
	}
	if filter.Query != "" {
		conditions += ` AND (id LIKE ? ESCAPE '\' OR url LIKE ? ESCAPE '\')`
		needle := literalContainsPattern(filter.Query)
		args = append(args, needle, needle)
	}
	return conditions, args
}

func literalContainsPattern(query string) string {
	return "%" + strings.NewReplacer(
		`\`, `\\`,
		`%`, `\%`,
		`_`, `\_`,
	).Replace(query) + "%"
}

// Stats summarizes all persisted jobs.
func (s *Store) Stats(ctx context.Context) (domain.JobStats, error) {
	return s.CountJobs(ctx, domain.JobFilter{})
}

// CountJobs implements ports.JobCounter.
func (s *Store) CountJobs(ctx context.Context, filter domain.JobFilter) (domain.JobStats, error) {
	conditions, args := jobConditions(filter)
	// #nosec G202 -- conditions hold placeholders only, values stay parameterized
	rows, err := s.db.QueryContext(ctx, `SELECT state, COUNT(*) FROM jobs WHERE 1 = 1`+conditions+` GROUP BY state`, args...)
	if err != nil {
		return domain.JobStats{}, fmt.Errorf("job stats: %w", err)
	}
	defer func() { _ = rows.Close() }()
	stats := domain.JobStats{ByState: make(map[domain.JobState]int64)}
	for rows.Next() {
		var state domain.JobState
		var count int64
		if err := rows.Scan(&state, &count); err != nil {
			return domain.JobStats{}, fmt.Errorf("job stats: %w", err)
		}
		stats.ByState[state] = count
		stats.Total += count
	}
	return stats, rows.Err()
}

// Prune deletes jobs that ended before cutoff. A blocked job waits for a decision of
// the user, and recorded footage that is not uploaded is found by its job only, so
// both stay.
func (s *Store) Prune(ctx context.Context, cutoff time.Time) (int64, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM jobs
		WHERE state IN ('done', 'failed', 'skipped', 'cancelled')
		  AND finished_at <> '' AND julianday(finished_at) <= julianday(?)
		  AND NOT EXISTS (SELECT 1 FROM live_segments
			WHERE live_segments.job_id = jobs.id AND live_segments.uploaded_at = '')`,
		timeValue(cutoff.UTC()))
	if err != nil {
		return 0, fmt.Errorf("prune jobs: %w", err)
	}
	return result.RowsAffected()
}

// PauseSite records the longest cooldown for one normalized site.
func (s *Store) PauseSite(ctx context.Context, site string, until time.Time) error {
	site = strings.TrimSpace(site)
	if site == "" {
		return errors.New("pause site: key is empty")
	}
	now := s.now().UTC()
	_, err := s.db.ExecContext(ctx, `INSERT INTO site_cooldowns(site, not_before, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(site) DO UPDATE SET
			updated_at = CASE WHEN excluded.not_before > site_cooldowns.not_before
				THEN excluded.updated_at ELSE site_cooldowns.updated_at END,
			not_before = MAX(site_cooldowns.not_before, excluded.not_before)`,
		site, timeValue(until.UTC()), timeValue(now))
	if err != nil {
		return fmt.Errorf("pause site: %w", err)
	}
	return nil
}

// PausedUntil returns the durable cooldown for one site.
func (s *Store) PausedUntil(ctx context.Context, site string) (time.Time, bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx,
		`SELECT not_before FROM site_cooldowns WHERE site = ?`, site).Scan(&raw)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return time.Time{}, false, nil
	case err != nil:
		return time.Time{}, false, fmt.Errorf("read site cooldown: %w", err)
	}
	until, err := parseTime(raw)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("decode site cooldown: %w", err)
	}
	return until, true, nil
}

func (s *Store) migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin job migration %d: %w", schemaVersion, err)
	}
	var current int
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&current); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("read job schema version: %w", err)
	}
	if current > schemaVersion {
		_ = tx.Rollback()
		return fmt.Errorf("%w: job database version %d is newer than this binary supports", domain.ErrQueueTooNew, current)
	}
	migrations := allMigrations()
	for version := current + 1; version <= schemaVersion; version++ {
		if _, err := tx.ExecContext(ctx, migrations[version-1]); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply job migration %d: %w", version, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("version job migration %d: %w", version, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit job migration %d: %w", schemaVersion, err)
	}
	return nil
}

func preparePath(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve job database path: %w", err)
	}
	dir := filepath.Dir(abs)
	info, statErr := os.Stat(dir)
	switch {
	case statErr == nil:
		if !info.IsDir() {
			return fmt.Errorf("job database parent %s is not a directory", dir)
		}
	case errors.Is(statErr, os.ErrNotExist):
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create job database directory: %w", err)
		}
		if err := os.Chmod(dir, 0o700); err != nil { // #nosec G302 -- newly-created owner-only directory
			return fmt.Errorf("secure job database directory: %w", err)
		}
	default:
		return fmt.Errorf("inspect job database directory: %w", statErr)
	}
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- the path is operator configuration
	if err != nil {
		return fmt.Errorf("create job database: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close job database: %w", err)
	}
	if err := os.Chmod(abs, 0o600); err != nil {
		return fmt.Errorf("secure job database: %w", err)
	}
	return nil
}

// sqliteDSN is the address of the database with its settings.
func sqliteDSN(path, synchronous string) string {
	abs, _ := filepath.Abs(path)
	u := url.URL{Scheme: "file", Path: sqliteURLPath(abs)}
	q := u.Query()
	q.Set("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	// A file is sent, or deleted, because the queue has recorded it. In WAL mode
	// only FULL keeps that record through a power failure.
	q.Add("_pragma", "synchronous("+synchronous+")")
	q.Add("_pragma", "foreign_keys(1)")
	q.Set("_txlock", "immediate")
	u.RawQuery = q.Encode()
	return u.String()
}

func sqliteURLPath(path string) string {
	slashed := strings.ReplaceAll(path, `\`, "/")
	if len(slashed) >= 2 && slashed[1] == ':' {
		return "/" + slashed
	}
	return slashed
}

type rowScanner interface {
	Scan(dest ...any) error
}

// finishedOptions are the options of a job that is done, together with what was archived
// next to its video. Everything that writes the options of a running job drops it.
type finishedOptions struct {
	domain.JobOptions
	Extras *domain.ExtrasReport `json:"extras"`
}

func scanJob(row rowScanner) (domain.Job, error) {
	var (
		job     domain.Job
		options string
		state   string
		times   [7]string
		live    int
	)
	err := row.Scan(&job.ID, &job.URL, &options, &state, &job.Attempts, &times[0],
		&job.LeaseOwner, &times[1], &job.Identifier, &job.ItemURL,
		&job.ErrorKind, &job.ErrorMessage, &job.UserID, &job.ChatID,
		&job.MessageID, &times[2], &times[3], &times[4], &times[5],
		&job.Kind, &live, &times[6])
	if err != nil {
		return domain.Job{}, err
	}
	job.State = domain.JobState(state)
	var stored finishedOptions
	if err := json.Unmarshal([]byte(options), &stored); err != nil {
		return domain.Job{}, fmt.Errorf("decode job %s options: %w", job.ID, err)
	}
	job.Options = stored.JobOptions
	if job.State == domain.JobDone && stored.Extras != nil {
		job.Extras, job.ExtrasNoted = *stored.Extras, true
	}
	values := []*time.Time{
		&job.NotBefore, &job.LeaseExpires, &job.CreatedAt,
		&job.UpdatedAt, &job.StartedAt, &job.FinishedAt, &job.FirstCapturedAt,
	}
	for i, raw := range times {
		parsed, err := parseTime(raw)
		if err != nil {
			return domain.Job{}, fmt.Errorf("decode job %s time: %w", job.ID, err)
		}
		*values[i] = parsed
	}
	job.LiveFromStart = live != 0
	return job, nil
}

func timeValue(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02T15:04:05.000000000Z07:00")
}

func parseTime(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, raw)
}

func newID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate job ID: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

func normalizePage(page domain.JobPage) (limit, offset int, err error) {
	if page.Offset < 0 || page.Limit < 0 {
		return 0, 0, errors.New("list jobs: negative page")
	}
	limit = page.Limit
	if limit == 0 {
		limit = defaultLimit
	}
	if limit > maxListLimit {
		return 0, 0, fmt.Errorf("list jobs: limit %d exceeds %d", limit, maxListLimit)
	}
	return limit, page.Offset, nil
}

func activeState(state domain.JobState) bool {
	switch state {
	case domain.JobLeased, domain.JobDownloading, domain.JobUploading, domain.JobVerifying:
		return true
	default:
		return false
	}
}

func terminalState(state domain.JobState) bool {
	switch state {
	case domain.JobDone, domain.JobFailed, domain.JobSkipped, domain.JobBlocked, domain.JobNeedsSession,
		domain.JobCancelled:
		return true
	default:
		return false
	}
}

func leaseResult(operation string, result sql.Result, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	return requireRows(operation, result, domain.ErrJobLeaseLost)
}

func requireRows(operation string, result sql.Result, sentinel error) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	if affected != 1 {
		return fmt.Errorf("%s: %w", operation, sentinel)
	}
	return nil
}

var (
	_ ports.JobStore    = (*Store)(nil)
	_ ports.JobCounter  = (*Store)(nil)
	_ ports.JobPostpone = (*Store)(nil)
)
