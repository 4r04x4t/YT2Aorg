package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// forgetsItem is true, in SQL, for a job whose stored item says nothing that a
// retry by hand has to respect. That is a job that is blocked for the ownership
// of an item, and a video job that ended in one of the ways after which the
// next run must take the item for what the archive says it is. A live job keeps
// its item, because it goes on with the segments it saved. The kinds are the
// ones that the dispatcher stores.
const forgetsItem = `(state = 'blocked' AND error_kind = 'item_ownership_unverified')
	OR (kind = 'video' AND (state = 'done'
		OR (state = 'skipped' AND error_kind = 'already_archived')
		OR (state = 'blocked' AND error_kind IN ('incomplete_item', 'side_files_missing', 'archive_spam', 'archive_refused'))))`

// Retry makes a non-active job runnable again with a fresh attempt budget. Files
// that were removed from the job's item since are not waited for. A queued job
// has a reason to wait and is refused, unless that is the data cap or a refused
// collection: the user can do something about these, and the job checks them again.
//
// Where forgetsItem holds, the job forgets its identifier and item URL: the
// retry is the owner's word that the item was looked at, or the job had only
// looked at it itself. Keeping the identifier would stop the next run for
// ownership once more. A run writes into an item that it finds only when the
// job's record of its upload proves the item its own.
func (s *Store) Retry(ctx context.Context, id string, notBefore time.Time) error {
	return s.retry(ctx, id, notBefore, nil)
}

// RetryOwnItem is Retry for a job that is blocked because an item exists already
// and nothing proves that the job created it. That is also so when the item was
// there without a video before the job began, for example because the database
// of the computer that began the upload is gone, or holds the video and lacks smaller
// files. The user has looked at the item
// and declares it their own, so this job may complete it, now and after any
// further interruption. Other jobs and other items are not affected. The error
// is domain.ErrNoOwnershipQuestion unless the job is blocked for that reason by
// exactly this item.
func (s *Store) RetryOwnItem(ctx context.Context, id, identifier string, notBefore time.Time) error {
	return s.retry(ctx, id, notBefore, func(tx *sql.Tx) error {
		var unused int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM jobs WHERE id = ? AND state = 'blocked'
			AND error_kind IN ('item_ownership_unverified', 'incomplete_item', 'side_files_missing') AND identifier = ? AND identifier <> ''`,
			id, identifier).Scan(&unused)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %s", domain.ErrNoOwnershipQuestion, id)
		}
		if err != nil {
			return fmt.Errorf("read reason: %w", err)
		}
		return changeOptions(ctx, tx, id, func(options *domain.JobOptions) bool {
			options.OwnItem, options.FillIncomplete = identifier, true
			return true
		})
	})
}

// retried is what a retry has to note about the upload of a job.
type retried struct {
	resend     time.Time
	unfinished string
}

// asked is what a retry at now of a job with this error kind and item notes.
func asked(kind, identifier string, now time.Time) retried {
	switch kind {
	case "upload_unlisted":
		return retried{resend: now}
	case "archive_spam", "archive_refused":
		return retried{unfinished: identifier}
	default:
		return retried{}
	}
}

// retryUpload tells the job's record of its upload that the user wants another
// attempt. resend is when the user asked for it after the job had stopped for a
// file that the archive accepted and never listed, else the zero time: it is the
// only way such a file is sent again. unfinished is the item of a refused
// upload, which a job without a record must not forget with its identifier.
func retryUpload(ctx context.Context, tx *sql.Tx, id string, state domain.JobState, after retried) error {
	resend, unfinished := after.resend, after.unfinished
	return changeOptions(ctx, tx, id, func(options *domain.JobOptions) bool {
		wasDown := !options.DownSince.IsZero()
		options.DownSince = time.Time{}
		if !resend.IsZero() {
			options.Resend = resend
		}
		if options.Upload == nil {
			if unfinished != "" {
				options.Unfinished = unfinished
			}
			return wasDown || unfinished != "" || !resend.IsZero()
		}
		journal := options.Upload.Retried(state == domain.JobDone || !resend.IsZero())
		options.Upload = &journal
		return true
	})
}

// changeOptions rewrites the stored options of a job when change returns true.
func changeOptions(ctx context.Context, tx *sql.Tx, id string, change func(*domain.JobOptions) bool) error {
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT options FROM jobs WHERE id = ?`, id).Scan(&raw); err != nil {
		return fmt.Errorf("read options: %w", err)
	}
	var options domain.JobOptions
	if err := json.Unmarshal([]byte(raw), &options); err != nil {
		return fmt.Errorf("decode options: %w", err)
	}
	if !change(&options) {
		return nil
	}
	encoded, err := json.Marshal(options.Durable())
	if err != nil {
		return fmt.Errorf("encode options: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE jobs SET options = ? WHERE id = ?`, string(encoded), id); err != nil {
		return fmt.Errorf("store options: %w", err)
	}
	return nil
}

// mayRetry reports a job that does not run, and does not wait for something that a retry
// cannot change.
func mayRetry(state domain.JobState, kind string) bool {
	switch state {
	case domain.JobDone, domain.JobFailed, domain.JobSkipped, domain.JobBlocked, domain.JobNeedsSession, domain.JobCancelled:
		return true
	case domain.JobQueued:
		return kind == "data_cap" || kind == "archive_access"
	default:
		return false
	}
}

// retry queues the job again. prepare, when set, runs first in the same
// transaction, while the job still has its old state. It is how the user claims
// the job's item, so then the job keeps it.
func (s *Store) retry(ctx context.Context, id string, notBefore time.Time, prepare func(*sql.Tx) error) error {
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("retry job: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var url, state, kind, identifier string
	if err := tx.QueryRowContext(ctx, `SELECT url, state, error_kind, identifier FROM jobs WHERE id = ?`, id).
		Scan(&url, &state, &kind, &identifier); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			_ = tx.Rollback()
			return s.sendAnyway(ctx, id)
		}
		return fmt.Errorf("retry job: read: %w", err)
	}
	if !mayRetry(domain.JobState(state), kind) {
		return domain.ErrJobNotFound
	}
	var unfinished int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs
		WHERE url = ? AND id <> ? AND (state IN `+unfinishedStates+`
			OR state = 'needs_session' AND user_id = (SELECT user_id FROM jobs WHERE id = ?))`,
		url, id, id).Scan(&unfinished); err != nil {
		return fmt.Errorf("retry job: conflict: %w", err)
	}
	if unfinished > 0 {
		return fmt.Errorf("%w: %s", domain.ErrJobAlreadyQueued, id)
	}
	// The owner's word that the refused upload may be sent again.
	if _, err := tx.ExecContext(ctx, `DELETE FROM refused_uploads WHERE `+ofRefusedJob, id); err != nil {
		return fmt.Errorf("retry job: forget the refusal: %w", err)
	}
	// The same for a file that archive.org had long enough to list. A command may have
	// sent it.
	if _, err := tx.ExecContext(ctx, `DELETE FROM sent_uploads WHERE identifier =
		(SELECT identifier FROM jobs WHERE id = ? AND error_kind = 'upload_unlisted')`, id); err != nil {
		return fmt.Errorf("retry job: forget the sent upload: %w", err)
	}
	if err := retryUpload(ctx, tx, id, domain.JobState(state), asked(kind, identifier, now)); err != nil {
		return fmt.Errorf("retry job: %w", err)
	}
	if prepare != nil {
		if err := prepare(tx); err != nil {
			return fmt.Errorf("retry job: %w", err)
		}
	}
	result, err := tx.ExecContext(ctx, `UPDATE jobs
		SET state = 'queued', attempts = 0, not_before = ?, lease_owner = '', lease_expires = '',
			identifier = CASE WHEN ? AND (`+forgetsItem+`) THEN '' ELSE identifier END,
			item_url = CASE WHEN ? AND (`+forgetsItem+`) THEN '' ELSE item_url END,
			error_kind = '', error_message = '', updated_at = ?, finished_at = ''
		WHERE id = ? AND (state IN ('done', 'failed', 'skipped', 'blocked', 'needs_session', 'cancelled')
		   OR state = 'queued' AND error_kind IN ('data_cap', 'archive_access'))`,
		timeValue(notBefore.UTC()), prepare == nil, prepare == nil, timeValue(now), id)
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
