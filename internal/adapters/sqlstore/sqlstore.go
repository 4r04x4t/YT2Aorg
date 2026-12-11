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
	schemaVersion = 12
)

//go:embed migrations/001_jobs.sql
var initialSchema string

//go:embed migrations/002_site_cooldowns.sql
var siteCooldownSchema string

//go:embed migrations/003_channels.sql
var channelSchema string

//go:embed migrations/004_live.sql
var liveSchema string

//go:embed migrations/005_access.sql
var accessSchema string

//go:embed migrations/006_needs_session.sql
var needsSessionSchema string

//go:embed migrations/007_access_owner.sql
var accessOwnerSchema string

//go:embed migrations/008_session_health.sql
var sessionHealthSchema string

//go:embed migrations/009_access_site.sql
var accessSiteSchema string

//go:embed migrations/010_pending_feed.sql
var pendingFeedSchema string

//go:embed migrations/011_backfill_state.sql
var backfillStateSchema string

//go:embed migrations/012_channel_revision.sql
var channelRevisionSchema string

const jobColumns = `id, url, options, state, attempts, not_before, lease_owner,
	lease_expires, identifier, item_url, error_kind, error_message, user_id,
	chat_id, message_id, created_at, updated_at, started_at, finished_at,
	kind, live_from_start, first_captured_at`

// Store is a SQLite-backed JobStore.
type Store struct {
	db        *sql.DB
	now       func() time.Time
	secretBox ports.SecretBox
}

// Option configures a Store.
type Option func(*Store)

// WithNow replaces the clock used for leases and timestamps.
func WithNow(now func() time.Time) Option {
	return func(s *Store) { s.now = now }
}

// WithSecretBox configures encryption for proxy and cookie-session values.
func WithSecretBox(box ports.SecretBox) Option {
	return func(s *Store) { s.secretBox = box }
}

// Open creates or opens the queue database at path and applies migrations.
func Open(ctx context.Context, path string, opts ...Option) (*Store, error) {
	if path == "" {
		return nil, errors.New("job database path is empty")
	}
	if err := preparePath(path); err != nil {
		return nil, err
	}
	dsn := sqliteDSN(path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open job database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	store := &Store{db: db, now: time.Now}
	for _, opt := range opts {
		opt(store)
	}
	if store.now == nil {
		_ = db.Close()
		return nil, errors.New("job store clock is nil")
	}
	if err := retrySQLiteBusy(ctx, func() error { return db.PingContext(ctx) }); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("connect to job database: %w", err)
	}
	if err := retrySQLiteBusy(ctx, func() error { return store.migrate(ctx) }); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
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

// Enqueue persists job once. A matching unfinished URL returns the existing
// job and preserves its original options and owner.
func (s *Store) Enqueue(ctx context.Context, job domain.Job) (domain.Job, error) {
	return s.enqueue(ctx, nil, job)
}

// EnqueueForChannel creates a job only while the observed policy is current.
func (s *Store) EnqueueForChannel(ctx context.Context, channel domain.Channel, job domain.Job) (domain.Job, error) {
	if job.Options.ChannelID != channel.ID {
		return domain.Job{}, errors.New("enqueue channel job: channel mismatch")
	}
	return s.enqueue(ctx, &channel, job)
}

func (s *Store) enqueue(ctx context.Context, channel *domain.Channel, job domain.Job) (domain.Job, error) {
	if strings.TrimSpace(job.URL) == "" {
		return domain.Job{}, errors.New("enqueue job: URL is empty")
	}
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Job{}, fmt.Errorf("enqueue job: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if channel != nil {
		if err := checkChannelSnapshot(ctx, tx, *channel); err != nil {
			return domain.Job{}, err
		}
	}
	existing, ok, err := findUnfinished(ctx, tx, job.URL)
	if err != nil {
		return domain.Job{}, err
	}
	if ok {
		return existing, tx.Commit()
	}
	if job.ID == "" {
		job.ID, err = newID()
		if err != nil {
			return domain.Job{}, err
		}
	}
	job.State = domain.JobQueued
	if job.Kind == "" {
		job.Kind = domain.JobVideo
	}
	if job.Kind != domain.JobVideo && job.Kind != domain.JobLive {
		return domain.Job{}, fmt.Errorf("enqueue job: invalid kind %q", job.Kind)
	}
	job.Attempts = 0
	job.NotBefore = job.NotBefore.UTC()
	job.LeaseOwner = ""
	job.LeaseExpires = time.Time{}
	job.CreatedAt = now
	job.UpdatedAt = now
	job.Options = job.Options.Durable()
	options, err := json.Marshal(job.Options)
	if err != nil {
		return domain.Job{}, fmt.Errorf("enqueue job: encode options: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO jobs (`+jobColumns+`) VALUES
		(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		job.ID, job.URL, string(options), job.State, job.Attempts, timeValue(job.NotBefore),
		"", "", job.Identifier, job.ItemURL, job.ErrorKind, job.ErrorMessage,
		job.UserID, job.ChatID, job.MessageID, timeValue(job.CreatedAt),
		timeValue(job.UpdatedAt), timeValue(job.StartedAt), timeValue(job.FinishedAt),
		job.Kind, boolValue(job.LiveFromStart), timeValue(job.FirstCapturedAt))
	if err != nil {
		return domain.Job{}, fmt.Errorf("enqueue job: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return domain.Job{}, fmt.Errorf("enqueue job: commit: %w", err)
	}
	return job, nil
}

// Lease atomically claims the next queued or expired job.
func (s *Store) Lease(ctx context.Context, owner string, ttl time.Duration) (domain.Job, bool, error) {
	if strings.TrimSpace(owner) == "" {
		return domain.Job{}, false, errors.New("lease job: owner is empty")
	}
	if ttl <= 0 {
		return domain.Job{}, false, errors.New("lease job: ttl must be positive")
	}
	now := s.now().UTC()
	expires := now.Add(ttl)
	row := s.db.QueryRowContext(ctx, `UPDATE jobs
		SET state = 'leased',
			attempts = attempts + 1,
			lease_owner = ?,
			lease_expires = ?,
			started_at = CASE WHEN started_at = '' THEN ? ELSE started_at END,
			updated_at = ?
		WHERE id = (
			SELECT id FROM jobs
			WHERE (state = 'queued'
			       AND (not_before = '' OR julianday(not_before) <= julianday(?)))
			   OR (state IN ('leased', 'downloading', 'uploading', 'verifying')
			       AND lease_expires <> ''
			       AND julianday(lease_expires) <= julianday(?))
			ORDER BY not_before, created_at, id
			LIMIT 1
		)
		RETURNING `+jobColumns,
		owner, timeValue(expires), timeValue(now), timeValue(now), timeValue(now), timeValue(now))
	job, err := scanJob(row)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return domain.Job{}, false, nil
	case err != nil:
		return domain.Job{}, false, fmt.Errorf("lease job: %w", err)
	default:
		return job, true, nil
	}
}

// Heartbeat renews the lease and rejects cancelled or expired ownership.
func (s *Store) Heartbeat(ctx context.Context, id, owner string, ttl time.Duration) error {
	if ttl <= 0 {
		return errors.New("heartbeat job: ttl must be positive")
	}
	now := s.now().UTC()
	result, err := s.db.ExecContext(ctx, `UPDATE jobs
		SET lease_expires = ?, updated_at = ?
		WHERE id = ? AND lease_owner = ?
		  AND state IN ('leased', 'downloading', 'uploading', 'verifying')
		  AND julianday(lease_expires) > julianday(?)`,
		timeValue(now.Add(ttl)), timeValue(now), id, owner, timeValue(now))
	return leaseResult("heartbeat job", result, err)
}

// Update stores progress for a live lease. A stale owner cannot overwrite a
// cancelled or newly leased job.
func (s *Store) Update(ctx context.Context, job domain.Job) error {
	if !activeState(job.State) {
		return fmt.Errorf("update job: state %q is not active", job.State)
	}
	options, err := json.Marshal(job.Options.Durable())
	if err != nil {
		return fmt.Errorf("update job: encode options: %w", err)
	}
	now := s.now().UTC()
	result, err := s.db.ExecContext(ctx, `UPDATE jobs
		SET state = ?, options = ?, identifier = ?, item_url = ?, error_kind = ?,
			error_message = ?, message_id = ?, live_from_start = ?,
			first_captured_at = ?, updated_at = ?
		WHERE id = ? AND lease_owner = ?
		  AND state IN ('leased', 'downloading', 'uploading', 'verifying')
		  AND julianday(lease_expires) > julianday(?)`,
		job.State, string(options), job.Identifier, job.ItemURL,
		job.ErrorKind, job.ErrorMessage, job.MessageID, boolValue(job.LiveFromStart),
		timeValue(job.FirstCapturedAt), timeValue(now),
		job.ID, job.LeaseOwner, timeValue(now))
	return leaseResult("update job", result, err)
}

// Complete records a terminal or parked job state and clears its
// lease. It never changes the owner of a different lease.
func (s *Store) Complete(ctx context.Context, job domain.Job) error {
	if !terminalState(job.State) {
		return fmt.Errorf("complete job: state %q is not terminal", job.State)
	}
	options, err := json.Marshal(job.Options.Durable())
	if err != nil {
		return fmt.Errorf("complete job: encode options: %w", err)
	}
	now := s.now().UTC()
	result, err := s.db.ExecContext(ctx, `UPDATE jobs
		SET state = ?, options = ?, identifier = ?, item_url = ?, error_kind = ?,
			error_message = ?, message_id = ?, live_from_start = ?,
			first_captured_at = ?, lease_owner = '', lease_expires = '',
			updated_at = ?, finished_at = ?
		WHERE id = ? AND lease_owner = ?
		  AND state IN ('leased', 'downloading', 'uploading', 'verifying')
		  AND julianday(lease_expires) > julianday(?)`,
		job.State, string(options), job.Identifier, job.ItemURL, job.ErrorKind, job.ErrorMessage,
		job.MessageID, boolValue(job.LiveFromStart), timeValue(job.FirstCapturedAt),
		timeValue(now), timeValue(now), job.ID, job.LeaseOwner, timeValue(now))
	return leaseResult("complete job", result, err)
}

// Fail releases the owned job to queued at retryAt. A zero retryAt marks the
// job terminally failed.
func (s *Store) Fail(ctx context.Context, job domain.Job, retryAt time.Time) error {
	options, err := json.Marshal(job.Options.Durable())
	if err != nil {
		return fmt.Errorf("fail job: encode options: %w", err)
	}
	now := s.now().UTC()
	state := domain.JobFailed
	notBefore := time.Time{}
	finishedAt := now
	if !retryAt.IsZero() {
		state = domain.JobQueued
		notBefore = retryAt.UTC()
		finishedAt = time.Time{}
	}
	result, err := s.db.ExecContext(ctx, `UPDATE jobs
		SET state = ?, not_before = ?, options = ?, identifier = ?, item_url = ?, error_kind = ?,
			error_message = ?, live_from_start = ?, first_captured_at = ?,
			lease_owner = '', lease_expires = '',
			updated_at = ?, finished_at = ?
		WHERE id = ? AND lease_owner = ?
		  AND state IN ('leased', 'downloading', 'uploading', 'verifying')
		  AND julianday(lease_expires) > julianday(?)`,
		state, timeValue(notBefore), string(options), job.Identifier, job.ItemURL, job.ErrorKind,
		job.ErrorMessage, boolValue(job.LiveFromStart), timeValue(job.FirstCapturedAt),
		timeValue(now), timeValue(finishedAt), job.ID, job.LeaseOwner, timeValue(now))
	return leaseResult("fail job", result, err)
}

// Defer releases an owned job without consuming one of its run attempts.
func (s *Store) Defer(ctx context.Context, job domain.Job, notBefore time.Time) error {
	options, err := json.Marshal(job.Options.Durable())
	if err != nil {
		return fmt.Errorf("defer job: encode options: %w", err)
	}
	now := s.now().UTC()
	result, err := s.db.ExecContext(ctx, `UPDATE jobs
		SET state = 'queued', attempts = CASE WHEN attempts > 0 THEN attempts - 1 ELSE 0 END,
			not_before = ?, options = ?, identifier = ?, item_url = ?,
			error_kind = ?, error_message = ?, lease_owner = '', lease_expires = '',
			updated_at = ?, finished_at = ''
		WHERE id = ? AND lease_owner = ?
		  AND state IN ('leased', 'downloading', 'uploading', 'verifying')
		  AND julianday(lease_expires) > julianday(?)`,
		timeValue(notBefore.UTC()), string(options), job.Identifier, job.ItemURL,
		job.ErrorKind, job.ErrorMessage, timeValue(now), job.ID, job.LeaseOwner, timeValue(now))
	return leaseResult("defer job", result, err)
}

// Retry makes a non-active job runnable again with a fresh attempt budget.
func (s *Store) Retry(ctx context.Context, id string, notBefore time.Time) error {
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("retry job: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var url, state string
	if err := tx.QueryRowContext(ctx, `SELECT url, state FROM jobs WHERE id = ?`, id).Scan(&url, &state); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ErrJobNotFound
		}
		return fmt.Errorf("retry job: read: %w", err)
	}
	switch domain.JobState(state) {
	case domain.JobDone, domain.JobFailed, domain.JobSkipped, domain.JobBlocked, domain.JobNeedsSession, domain.JobCancelled:
	default:
		return domain.ErrJobNotFound
	}
	var unfinished int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs
		WHERE url = ? AND id <> ? AND state IN
		('queued', 'leased', 'downloading', 'uploading', 'verifying', 'blocked', 'needs_session')`,
		url, id).Scan(&unfinished); err != nil {
		return fmt.Errorf("retry job: conflict: %w", err)
	}
	if unfinished > 0 {
		return fmt.Errorf("%w: %s", domain.ErrJobAlreadyQueued, id)
	}
	result, err := tx.ExecContext(ctx, `UPDATE jobs
		SET state = 'queued', attempts = 0, not_before = ?, lease_owner = '', lease_expires = '',
			error_kind = '', error_message = '', updated_at = ?, finished_at = ''
		WHERE id = ? AND state IN ('done', 'failed', 'skipped', 'blocked', 'needs_session', 'cancelled')`,
		timeValue(notBefore.UTC()), timeValue(now), id)
	if err != nil {
		return fmt.Errorf("retry job: %w", err)
	}
	if err := requireRows("retry job", result, domain.ErrJobNotFound); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("retry job: commit: %w", err)
	}
	return nil
}

// Cancel marks a job cancelled and invalidates any worker currently holding it.
func (s *Store) Cancel(ctx context.Context, id string) error {
	now := s.now().UTC()
	result, err := s.db.ExecContext(ctx, `UPDATE jobs
		SET state = 'cancelled', lease_owner = '', lease_expires = '',
			updated_at = ?, finished_at = ?
		WHERE id = ? AND state NOT IN ('done', 'skipped', 'cancelled')`,
		timeValue(now), timeValue(now), id)
	if err != nil {
		return fmt.Errorf("cancel job: %w", err)
	}
	return requireRows("cancel job", result, domain.ErrJobNotFound)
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

// List returns one page of jobs in newest-first order.
func (s *Store) List(ctx context.Context, filter domain.JobFilter, page domain.JobPage) ([]domain.Job, error) {
	limit, offset, err := normalizePage(page)
	if err != nil {
		return nil, err
	}
	query := `SELECT ` + jobColumns + ` FROM jobs WHERE 1 = 1`
	var args []any
	if len(filter.States) > 0 {
		placeholders := make([]string, len(filter.States))
		for i, state := range filter.States {
			placeholders[i] = "?"
			args = append(args, state)
		}
		query += " AND state IN (" + strings.Join(placeholders, ",") + ")" // #nosec G202 -- placeholders only, values stay parameterized
	}
	if filter.UserID != 0 {
		query += " AND user_id = ?"
		args = append(args, filter.UserID)
	}
	if filter.ChatID != 0 {
		query += " AND chat_id = ?"
		args = append(args, filter.ChatID)
	}
	if filter.Query != "" {
		query += ` AND (id LIKE ? ESCAPE '\' OR url LIKE ? ESCAPE '\')`
		needle := "%" + strings.NewReplacer(
			`\`, `\\`,
			`%`, `\%`,
			`_`, `\_`,
		).Replace(filter.Query) + "%"
		args = append(args, needle, needle)
	}
	query += " ORDER BY julianday(created_at) DESC, id DESC LIMIT ? OFFSET ?"
	args = append(args, limit, offset)
	rows, err := s.db.QueryContext(ctx, query, args...)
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

// Stats summarizes all persisted jobs.
func (s *Store) Stats(ctx context.Context) (domain.JobStats, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT state, COUNT(*) FROM jobs GROUP BY state`)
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

// Prune deletes terminal jobs finished before cutoff.
func (s *Store) Prune(ctx context.Context, cutoff time.Time) (int64, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM jobs
		WHERE state IN ('done', 'failed', 'skipped', 'blocked', 'cancelled')
		  AND finished_at <> '' AND julianday(finished_at) <= julianday(?)`,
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
			not_before = MAX(site_cooldowns.not_before, excluded.not_before),
			updated_at = excluded.updated_at`,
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
		return fmt.Errorf("job database version %d is newer than this binary supports", current)
	}
	migrations := []string{initialSchema, siteCooldownSchema, channelSchema, liveSchema, accessSchema, needsSessionSchema, accessOwnerSchema, sessionHealthSchema, accessSiteSchema, pendingFeedSchema, backfillStateSchema, channelRevisionSchema}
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

func sqliteDSN(path string) string {
	abs, _ := filepath.Abs(path)
	u := url.URL{Scheme: "file", Path: sqliteURLPath(abs)}
	q := u.Query()
	q.Set("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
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

func findUnfinished(ctx context.Context, tx *sql.Tx, url string) (domain.Job, bool, error) {
	row := tx.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs
		WHERE url = ? AND state IN ('queued', 'leased', 'downloading',
			'uploading', 'verifying', 'blocked', 'needs_session')`, url)
	job, err := scanJob(row)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return domain.Job{}, false, nil
	case err != nil:
		return domain.Job{}, false, fmt.Errorf("find unfinished job: %w", err)
	default:
		return job, true, nil
	}
}

type rowScanner interface {
	Scan(dest ...any) error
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
	if err := json.Unmarshal([]byte(options), &job.Options); err != nil {
		return domain.Job{}, fmt.Errorf("decode job %s options: %w", job.ID, err)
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
	case domain.JobDone, domain.JobFailed, domain.JobSkipped, domain.JobBlocked, domain.JobNeedsSession, domain.JobCancelled:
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

var _ ports.JobStore = (*Store)(nil)
