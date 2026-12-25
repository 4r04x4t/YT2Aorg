package sqlstore

import (
	"context"
	"fmt"
	"slices"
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

// postponedAtOnce bounds the values of one statement.
const postponedAtOnce = 500

// PostponeJobs implements ports.JobPostpone.
func (s *Store) PostponeJobs(ctx context.Context, ids []string, notBefore time.Time, kind, message string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("postpone jobs: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var moved int64
	for part := range slices.Chunk(ids, postponedAtOnce) {
		args := []any{timeValue(notBefore), kind, message, timeValue(s.now())}
		for _, id := range part {
			args = append(args, id)
		}
		// #nosec G202 -- placeholders only, values stay parameterized
		result, err := tx.ExecContext(ctx, `UPDATE jobs SET not_before = ?,
			error_kind = CASE WHEN error_kind IN ('stream_not_started', 'live_not_finished') THEN error_kind ELSE ? END,
			error_message = ?, updated_at = ?
			WHERE state = 'queued' AND id IN (`+placeholders(len(part))+`)`, args...)
		if err != nil {
			return 0, fmt.Errorf("postpone jobs: %w", err)
		}
		count, err := result.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("postpone jobs: %w", err)
		}
		moved += count
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("postpone jobs: %w", err)
	}
	return moved, nil
}
