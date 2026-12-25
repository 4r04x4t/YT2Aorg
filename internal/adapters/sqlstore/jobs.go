package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Enqueue persists job once. A matching unfinished URL returns the existing
// job and preserves its original options and owner. An explicitly requested
// kind replaces the kind of an existing job that is not running, and a stream
// that begins earlier than planned moves its waiting live job forward.
func (s *Store) Enqueue(ctx context.Context, job domain.Job) (domain.Job, error) {
	if strings.TrimSpace(job.URL) == "" {
		return domain.Job{}, errors.New("enqueue job: URL is empty")
	}
	switch job.Kind {
	case "", domain.JobVideo, domain.JobLive:
	default:
		return domain.Job{}, fmt.Errorf("enqueue job: invalid kind %q", job.Kind)
	}
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Job{}, fmt.Errorf("enqueue job: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	stored, ok, err := findUnfinished(ctx, tx, job.URL)
	if err != nil {
		return domain.Job{}, err
	}
	if ok {
		stored, err = adaptExisting(ctx, tx, stored, job, now)
		stored.Existing = true
	} else {
		stored, err = insertJob(ctx, tx, job, now)
	}
	if err != nil {
		return domain.Job{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Job{}, fmt.Errorf("enqueue job: commit: %w", err)
	}
	return stored, nil
}

func insertJob(ctx context.Context, tx *sql.Tx, job domain.Job, now time.Time) (domain.Job, error) {
	if job.ID == "" {
		id, err := newID()
		if err != nil {
			return domain.Job{}, err
		}
		job.ID = id
	}
	job.State = domain.JobQueued
	if job.Kind == "" {
		job.Kind = domain.JobVideo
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
	return job, nil
}

// adaptExisting applies the kind and time that a new request states to the
// unfinished job of the same link. A running job stays as it is.
func adaptExisting(
	ctx context.Context,
	tx *sql.Tx,
	existing, requested domain.Job,
	now time.Time,
) (domain.Job, error) {
	switch {
	case requested.Kind == "" || activeState(existing.State):
		return existing, nil
	case requested.Kind == existing.Kind:
		return startEarlier(ctx, tx, existing, requested, now)
	default:
		return convertKind(ctx, tx, existing, requested, now)
	}
}

// startEarlier moves a live job that only waits for its stream forward to the
// requested time, because a stream can begin before its scheduled time. A job
// that waits for another reason, such as a failed run, keeps its time.
func startEarlier(
	ctx context.Context,
	tx *sql.Tx,
	existing, requested domain.Job,
	now time.Time,
) (domain.Job, error) {
	due := requested.NotBefore.UTC()
	if due.IsZero() {
		due = now
	}
	waits := existing.Kind == domain.JobLive && existing.State == domain.JobQueued && existing.Attempts == 0 &&
		(existing.ErrorKind == "" || existing.ErrorKind == "stream_not_started")
	if !waits || !existing.NotBefore.After(due) {
		return existing, nil
	}
	existing.NotBefore, existing.UpdatedAt = due, now
	if _, err := tx.ExecContext(ctx, `UPDATE jobs SET not_before = ?, updated_at = ?
		WHERE id = ? AND state = 'queued'`, timeValue(due), timeValue(now), existing.ID); err != nil {
		return domain.Job{}, fmt.Errorf("enqueue job: start earlier: %w", err)
	}
	return existing, nil
}

// convertKind gives an existing job the requested kind and makes it runnable.
// The identifier stays: it is what keeps the next run from touching an item
// that an earlier run may have left behind. A live job with recorded footage
// stays live, because no other job uploads that footage.
func convertKind(
	ctx context.Context,
	tx *sql.Tx,
	existing, requested domain.Job,
	now time.Time,
) (domain.Job, error) {
	if existing.Kind == domain.JobLive {
		var segments int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM live_segments
			WHERE job_id = ?`, existing.ID).Scan(&segments); err != nil {
			return domain.Job{}, fmt.Errorf("enqueue job: count live segments: %w", err)
		}
		if segments > 0 {
			return existing, nil
		}
	}
	existing.Kind = requested.Kind
	existing.State = domain.JobQueued
	existing.Attempts = 0
	existing.NotBefore = requested.NotBefore.UTC()
	existing.ErrorKind, existing.ErrorMessage = "", ""
	existing.UpdatedAt = now
	existing.FinishedAt = time.Time{}
	if _, err := tx.ExecContext(ctx, `UPDATE jobs
		SET kind = ?, state = 'queued', attempts = 0, not_before = ?,
			error_kind = '', error_message = '', updated_at = ?, finished_at = ''
		WHERE id = ? AND state IN ('queued', 'blocked')`,
		existing.Kind, timeValue(existing.NotBefore), timeValue(now), existing.ID); err != nil {
		return domain.Job{}, fmt.Errorf("enqueue job: change kind: %w", err)
	}
	return existing, nil
}

// Lease atomically claims the next queued or expired job. Jobs run in the
// order they became due; a job without a due time was due when it was created.
func (s *Store) Lease(
	ctx context.Context,
	owner string,
	ttl time.Duration,
	filter ...ports.LeaseFilter,
) (domain.Job, bool, error) {
	if strings.TrimSpace(owner) == "" {
		return domain.Job{}, false, errors.New("lease job: owner is empty")
	}
	if ttl <= 0 {
		return domain.Job{}, false, errors.New("lease job: ttl must be positive")
	}
	now := s.now().UTC()
	args := []any{
		owner, timeValue(now.Add(ttl)), timeValue(now), timeValue(now), timeValue(now), timeValue(now),
	}
	var conditions string
	for _, f := range filter {
		if len(f.Kinds) > 0 {
			conditions += " AND kind IN (" + placeholders(len(f.Kinds)) + ")"
			for _, kind := range f.Kinds {
				args = append(args, kind)
			}
		}
		if len(f.Except) > 0 {
			conditions += " AND id NOT IN (" + placeholders(len(f.Except)) + ")"
			for _, id := range f.Except {
				args = append(args, id)
			}
		}
	}
	// #nosec G202 -- conditions hold placeholders only, values stay parameterized
	row := s.db.QueryRowContext(ctx, `UPDATE jobs
		SET state = 'leased',
			attempts = attempts + 1,
			lease_owner = ?,
			lease_expires = ?,
			started_at = CASE WHEN started_at = '' THEN ? ELSE started_at END,
			updated_at = ?
		WHERE id = (
			SELECT id FROM jobs
			WHERE ((state = 'queued'
			        AND (not_before = '' OR julianday(not_before) <= julianday(?)))
			   OR (state IN ('leased', 'downloading', 'uploading', 'verifying')
			        AND lease_expires <> ''
			        AND julianday(lease_expires) <= julianday(?)))`+conditions+`
			ORDER BY CASE WHEN not_before = '' THEN created_at ELSE not_before END, created_at, id
			LIMIT 1
		)
		RETURNING `+jobColumns, args...)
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

func placeholders(count int) string {
	return strings.TrimSuffix(strings.Repeat("?,", count), ",")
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
		  AND state IN ('leased', 'downloading', 'uploading', 'verifying')`,
		timeValue(now.Add(ttl)), timeValue(now), id, owner)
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
		  AND state IN ('leased', 'downloading', 'uploading', 'verifying')`,
		job.State, string(options), job.Identifier, job.ItemURL,
		job.ErrorKind, job.ErrorMessage, job.MessageID, boolValue(job.LiveFromStart),
		timeValue(job.FirstCapturedAt), timeValue(now),
		job.ID, job.LeaseOwner)
	return leaseResult("update job", result, err)
}

// Complete marks a job done, skipped, blocked or cancelled and clears its
// lease. It never changes the owner of a different lease.
func (s *Store) Complete(ctx context.Context, job domain.Job) error {
	if !terminalState(job.State) {
		return fmt.Errorf("complete job: state %q is not terminal", job.State)
	}
	now := s.now().UTC()
	result, err := s.db.ExecContext(ctx, `UPDATE jobs
		SET state = ?, identifier = ?, item_url = ?, error_kind = ?,
			error_message = ?, message_id = ?, live_from_start = ?,
			first_captured_at = ?, lease_owner = '', lease_expires = '',
			updated_at = ?, finished_at = ?
		WHERE id = ? AND lease_owner = ?
		  AND state IN ('leased', 'downloading', 'uploading', 'verifying')`,
		job.State, job.Identifier, job.ItemURL, job.ErrorKind, job.ErrorMessage,
		job.MessageID, boolValue(job.LiveFromStart), timeValue(job.FirstCapturedAt),
		timeValue(now), timeValue(now), job.ID, job.LeaseOwner)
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
		SET state = ?, attempts = ?, not_before = ?, options = ?, identifier = ?,
			item_url = ?, error_kind = ?, error_message = ?, live_from_start = ?, first_captured_at = ?,
			lease_owner = '', lease_expires = '',
			updated_at = ?, finished_at = ?
		WHERE id = ? AND lease_owner = ?
		  AND state IN ('leased', 'downloading', 'uploading', 'verifying')`,
		state, job.Attempts, timeValue(notBefore), string(options), job.Identifier,
		job.ItemURL, job.ErrorKind, job.ErrorMessage, boolValue(job.LiveFromStart),
		timeValue(job.FirstCapturedAt), timeValue(now), timeValue(finishedAt),
		job.ID, job.LeaseOwner)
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
		SET state = 'queued', attempts = ?, not_before = ?, options = ?, identifier = ?,
			item_url = ?, error_kind = ?, error_message = ?, lease_owner = '',
			lease_expires = '', updated_at = ?, started_at = ?, finished_at = ''
		WHERE id = ? AND lease_owner = ?
		  AND state IN ('leased', 'downloading', 'uploading', 'verifying')`,
		max(job.Attempts-1, 0), timeValue(notBefore.UTC()), string(options), job.Identifier,
		job.ItemURL, job.ErrorKind, job.ErrorMessage, timeValue(now), timeValue(job.StartedAt),
		job.ID, job.LeaseOwner)
	return leaseResult("defer job", result, err)
}

// forgetsItem is true, in SQL, for a job whose stored item says nothing that a
// retry by hand has to respect. That is a job that is blocked for the ownership
// of an item, and a video job that ended in one of the ways after which the
// next run must take the item for what the archive says it is. A live job keeps
// its item, because it goes on with the segments it saved. The kinds are the
// ones that the dispatcher stores.
const forgetsItem = `(state = 'blocked' AND error_kind = 'item_ownership_unverified')
	OR (kind = 'video' AND (state = 'done'
		OR (state = 'skipped' AND error_kind = 'already_archived')
		OR (state = 'blocked' AND error_kind IN ('incomplete_item', 'archive_spam', 'archive_refused'))))`

// Retry makes a non-active job runnable again with a fresh attempt budget. The
// job normally keeps its identifier: it names the item in messages, and it
// keeps the next run from touching an item that an earlier run may have left
// behind. Where forgetsItem holds, the retry is the owner's word that the item
// was looked at, or the job had only looked at it itself. Keeping the
// identifier would stop the next run for ownership once more. Forgetting it is
// safe: a run never writes into an item that it finds, it ends as already
// archived or as an incomplete item.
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
	case domain.JobDone, domain.JobFailed, domain.JobSkipped, domain.JobBlocked, domain.JobCancelled:
	default:
		return domain.ErrJobNotFound
	}
	var unfinished int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs
		WHERE url = ? AND id <> ? AND state IN
		('queued', 'leased', 'downloading', 'uploading', 'verifying', 'blocked')`,
		url, id).Scan(&unfinished); err != nil {
		return fmt.Errorf("retry job: conflict: %w", err)
	}
	if unfinished > 0 {
		return fmt.Errorf("%w: %s", domain.ErrJobAlreadyQueued, id)
	}
	// Every right-hand side sees the row as it was, so the CASE reads the state
	// and the error kind that this statement replaces.
	result, err := tx.ExecContext(ctx, `UPDATE jobs
		SET state = 'queued', attempts = 0, not_before = ?, lease_owner = '', lease_expires = '',
			identifier = CASE WHEN `+forgetsItem+` THEN '' ELSE identifier END,
			item_url = CASE WHEN `+forgetsItem+` THEN '' ELSE item_url END,
			error_kind = '', error_message = '', updated_at = ?, finished_at = ''
		WHERE id = ? AND state IN ('done', 'failed', 'skipped', 'blocked', 'cancelled')`,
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

func findUnfinished(ctx context.Context, tx *sql.Tx, url string) (domain.Job, bool, error) {
	row := tx.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs
		WHERE url = ? AND state IN ('queued', 'leased', 'downloading',
			'uploading', 'verifying', 'blocked')`, url)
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
