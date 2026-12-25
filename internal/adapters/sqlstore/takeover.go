package sqlstore

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Import stores a job of another queue as it is there. A job with the same ID is
// replaced. The error of the database says so when another unfinished job has
// the same address.
func (s *Store) Import(ctx context.Context, job domain.Job) error {
	options, err := json.Marshal(job.Options.Durable())
	if err != nil {
		return fmt.Errorf("import job: encode options: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO jobs (`+jobColumns+`) VALUES
		(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			url = excluded.url, options = excluded.options, state = excluded.state,
			attempts = excluded.attempts, not_before = excluded.not_before,
			lease_owner = excluded.lease_owner, lease_expires = excluded.lease_expires,
			identifier = excluded.identifier, item_url = excluded.item_url,
			error_kind = excluded.error_kind, error_message = excluded.error_message,
			updated_at = excluded.updated_at, started_at = excluded.started_at,
			finished_at = excluded.finished_at`,
		job.ID, job.URL, string(options), job.State, job.Attempts, timeValue(job.NotBefore),
		job.LeaseOwner, timeValue(job.LeaseExpires), job.Identifier, job.ItemURL, job.ErrorKind, job.ErrorMessage,
		job.UserID, job.ChatID, job.MessageID, timeValue(job.CreatedAt),
		timeValue(job.UpdatedAt), timeValue(job.StartedAt), timeValue(job.FinishedAt),
		job.Kind, boolValue(job.LiveFromStart), timeValue(job.FirstCapturedAt))
	if err != nil {
		return fmt.Errorf("import job: %w", err)
	}
	// What was refused there stays refused here.
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO refused_uploads
		(identifier, spam, holds, message, refused_at)
		SELECT identifier, error_kind = 'archive_spam', 0, error_message, updated_at
		FROM jobs WHERE id = ? AND error_kind IN ('archive_spam', 'archive_refused') AND identifier <> ''`,
		job.ID); err != nil {
		return fmt.Errorf("import job: remember the refusal: %w", err)
	}
	return nil
}
