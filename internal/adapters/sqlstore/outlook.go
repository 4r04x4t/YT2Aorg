package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Outlook tells how many jobs are unfinished and when the next video can run.
func (s *Store) Outlook(ctx context.Context) (domain.QueueOutlook, error) {
	var outlook domain.QueueOutlook
	err := s.db.QueryRowContext(ctx, `SELECT
			COUNT(CASE WHEN kind <> 'live' AND state <> 'needs_session' THEN 1 END),
			COUNT(CASE WHEN kind = 'live' AND state <> 'needs_session' THEN 1 END),
			COUNT(CASE WHEN state = 'needs_session' THEN 1 END)
		FROM jobs WHERE state IN ('queued', 'leased', 'downloading', 'uploading', 'verifying', 'needs_session')`).
		Scan(&outlook.Videos, &outlook.Streams, &outlook.NeedSession)
	if err != nil {
		return domain.QueueOutlook{}, fmt.Errorf("count unfinished jobs: %w", err)
	}
	// A job is named before an item: it is what `jobs list` shows.
	err = s.db.QueryRowContext(ctx, `SELECT name FROM (
			SELECT 0 AS rank, id AS name, updated_at AS at FROM jobs WHERE `+spamHeld+`
			UNION ALL SELECT 1, identifier, refused_at FROM refused_uploads WHERE holds = 1)
		ORDER BY rank, at, name LIMIT 1`).Scan(&outlook.SpamHold)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return domain.QueueOutlook{}, fmt.Errorf("look for a hold of the queue: %w", err)
	}
	// The same rule as in Lease: a queued job runs at its time, and a job of a
	// worker that is gone runs when its lease has expired. A job that waits for the
	// end of a stream comes last, because nobody knows whether its time is right.
	next, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs
		WHERE kind <> 'live' AND (state = 'queued'
			OR (state IN ('leased', 'downloading', 'uploading', 'verifying') AND lease_expires <> ''))
		ORDER BY state = 'queued' AND error_kind IN ('live_not_finished', 'stream_not_started'), julianday(CASE WHEN state <> 'queued' THEN lease_expires
			WHEN not_before = '' THEN created_at ELSE not_before END), created_at, id
		LIMIT 1`))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return outlook, nil
	case err != nil:
		return domain.QueueOutlook{}, fmt.Errorf("find the next job: %w", err)
	}
	outlook.Next, outlook.NextAt = next, next.LeaseExpires
	if next.State == domain.JobQueued {
		outlook.NextAt = next.NotBefore
		if next.NotBefore.IsZero() {
			outlook.NextAt = next.CreatedAt
		}
	}
	return outlook, nil
}
