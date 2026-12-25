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
// job and preserves its original options and owner, unless that job waits for a
// login of somebody else. An explicitly requested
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
	stored, ok, err := findUnfinished(ctx, tx, job.URL, job.UserID)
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

// placeOf returns the place in the queue that a new job keeps, see
// domain.JobOptions.Place.
func placeOf(job domain.Job, now time.Time) time.Time {
	if job.Kind == domain.JobVideo && job.NotBefore.Before(now) {
		return job.NotBefore.UTC()
	}
	return time.Time{}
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
	job.Options.Place = placeOf(job, now)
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
	// Only its owner may run a refused upload again.
	refused := existing.ErrorKind == "archive_spam" || existing.ErrorKind == "archive_refused" ||
		existing.ErrorKind == "upload_unlisted"
	switch {
	case requested.Kind == "" || activeState(existing.State) || refused:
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
		WHERE id = ? AND state IN ('queued', 'blocked', 'needs_session')`,
		existing.Kind, timeValue(existing.NotBefore), timeValue(now), existing.ID); err != nil {
		return domain.Job{}, fmt.Errorf("enqueue job: change kind: %w", err)
	}
	place := placeOf(existing, now)
	if err := changeOptions(ctx, tx, existing.ID, func(options *domain.JobOptions) bool {
		changed := !options.Place.Equal(place)
		options.Place, existing.Options.Place = place, place
		return changed
	}); err != nil {
		return domain.Job{}, fmt.Errorf("enqueue job: %w", err)
	}
	return existing, nil
}

// spamHeld selects, from jobs, those that hold the queue: the spam check of
// archive.org refused their upload, and every further one of the account can
// make that worse. A retry or cancel of the job lifts the hold.
const spamHeld = `state = 'blocked' AND error_kind = 'archive_spam'`

// noSpamHold is true, in SQL, while no job and no remembered refusal holds the
// queue.
const noSpamHold = `NOT EXISTS (SELECT 1 FROM jobs WHERE ` + spamHeld + `)
	AND NOT EXISTS (SELECT 1 FROM refused_uploads WHERE holds = 1)`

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
	conditions := ` AND ` + noSpamHold
	for _, f := range filter {
		if len(f.Kinds) > 0 {
			conditions += " AND kind IN (" + placeholders(len(f.Kinds)) + ")"
			for _, kind := range f.Kinds {
				args = append(args, kind)
			}
		}
		for _, list := range []struct {
			condition string
			ids       []string
		}{{" AND id NOT IN (", f.Except}, {" AND id IN (", f.Only}} {
			if len(list.ids) > 0 {
				conditions += list.condition + placeholders(len(list.ids)) + ")"
				for _, id := range list.ids {
					args = append(args, id)
				}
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
			ORDER BY `+queuePlace+`, created_at, id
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
// cancelled or newly leased job. The number of attempts can only go down, which
// starts a new series of them with this one.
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
			first_captured_at = ?, attempts = MIN(attempts, MAX(?, 1)), updated_at = ?
		WHERE id = ? AND lease_owner = ?
		  AND state IN ('leased', 'downloading', 'uploading', 'verifying')`,
		job.State, string(options), job.Identifier, job.ItemURL,
		job.ErrorKind, job.ErrorMessage, job.MessageID, boolValue(job.LiveFromStart),
		timeValue(job.FirstCapturedAt), job.Attempts, timeValue(now),
		job.ID, job.LeaseOwner)
	return leaseResult("update job", result, err)
}

// Complete marks a job done, skipped, blocked or cancelled and clears its
// lease. It never changes the owner of a different lease.
func (s *Store) Complete(ctx context.Context, job domain.Job) error {
	if !terminalState(job.State) {
		return fmt.Errorf("complete job: state %q is not terminal", job.State)
	}
	extras := "null"
	if job.State == domain.JobDone && job.ExtrasNoted {
		encoded, err := json.Marshal(job.Extras)
		if err != nil {
			return fmt.Errorf("complete job: encode extras: %w", err)
		}
		extras = string(encoded)
	}
	now := s.now().UTC()
	result, err := s.db.ExecContext(ctx, `UPDATE jobs
		SET state = ?, identifier = ?, item_url = ?, error_kind = ?,
			error_message = ?, message_id = ?, live_from_start = ?,
			first_captured_at = ?, lease_owner = '', lease_expires = '',
			updated_at = ?, finished_at = ?, options = json_set(options, '$.extras', json(?))
		WHERE id = ? AND lease_owner = ?
		  AND state IN ('leased', 'downloading', 'uploading', 'verifying')`,
		job.State, job.Identifier, job.ItemURL, job.ErrorKind, job.ErrorMessage,
		job.MessageID, boolValue(job.LiveFromStart), timeValue(job.FirstCapturedAt),
		timeValue(now), timeValue(now), extras, job.ID, job.LeaseOwner)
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
	if err := requireRows("cancel job", result, domain.ErrJobNotFound); err != nil {
		// id may name the item of a refusal that has no job.
		return s.actOnRefusal(ctx, `UPDATE refused_uploads SET holds = 0 WHERE identifier = ? AND holds = 1`, id)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE refused_uploads SET holds = 0 WHERE `+ofRefusedJob, id); err != nil {
		return fmt.Errorf("cancel job: lift the hold: %w", err)
	}
	return nil
}

// unfinishedStates are the states of which a link has at most one job. The jobs
// that wait for a login are not among them; see findUnfinished.
const unfinishedStates = `('queued', 'leased', 'downloading', 'uploading', 'verifying', 'blocked')`

// findUnfinished returns the unfinished job of a link. One that waits for a login
// is found only by its own user: nobody else can help it.
func findUnfinished(ctx context.Context, tx *sql.Tx, url string, userID int64) (domain.Job, bool, error) {
	row := tx.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs
		WHERE url = ? AND (state IN `+unfinishedStates+` OR state = 'needs_session' AND user_id = ?)
		ORDER BY state = 'needs_session' LIMIT 1`, url, userID)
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
