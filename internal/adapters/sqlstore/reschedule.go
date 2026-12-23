package sqlstore

import (
	"context"
	"fmt"
	"time"
)

// RescheduleJob moves the start of a job that still waits for its first run,
// for example because a stream was postponed. A job that has started, or waits
// after a failed attempt, keeps its own timing.
func (s *Store) RescheduleJob(ctx context.Context, id string, notBefore time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET not_before = ?, updated_at = ?
		WHERE id = ? AND state = 'queued' AND attempts = 0`,
		timeValue(notBefore), timeValue(s.now()), id)
	if err != nil {
		return fmt.Errorf("reschedule job: %w", err)
	}
	return nil
}
