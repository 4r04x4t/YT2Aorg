package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

var _ ports.UploadHolds = (*Store)(nil)

// spamHeld selects, from jobs, those that hold the uploads: the spam check of
// archive.org refused them, and every further one of the account can make that worse.
// A retry or cancel of the job lifts the hold.
const spamHeld = `state = 'blocked' AND error_kind = 'archive_spam'`

// noSpamHold is true, in SQL, while no job and no remembered refusal holds the
// uploads.
const noSpamHold = `NOT EXISTS (SELECT 1 FROM jobs WHERE ` + spamHeld + `)
	AND NOT EXISTS (SELECT 1 FROM refused_uploads WHERE holds = 1)`

// recordedStream selects, from jobs, the streams that are recorded and only wait for
// the end of a hold. uploads_held is app.UploadsHeldKind.
const recordedStream = `kind = 'live' AND error_kind = 'uploads_held'`

// startsDuringHold is true, in SQL, for a job that has something to do although nothing
// may be sent: a stream that is not recorded yet would be lost.
const startsDuringHold = `(` + noSpamHold + ` OR kind = 'live' AND error_kind <> 'uploads_held')`

// UploadHold implements ports.UploadHolds. A job is named before an item: it is what
// `jobs list` shows.
func (s *Store) UploadHold(ctx context.Context) (domain.UploadHold, error) {
	var hold domain.UploadHold
	var since string
	err := s.db.QueryRowContext(ctx, `SELECT job, item, message, at FROM (
			SELECT 0 AS rank, id AS job, identifier AS item, error_message AS message, updated_at AS at FROM jobs WHERE `+spamHeld+`
			UNION ALL SELECT 1, '', identifier, message, refused_at FROM refused_uploads WHERE holds = 1)
		ORDER BY rank, at, job, item LIMIT 1`).Scan(&hold.Job, &hold.Item, &hold.Message, &since)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.UploadHold{}, nil
	}
	if err == nil {
		hold.Since, err = parseTime(since)
	}
	if err != nil {
		return domain.UploadHold{}, fmt.Errorf("look for a hold of the uploads: %w", err)
	}
	return hold, nil
}

// UnsentFootage lists what is recorded and not on archive.org yet, for each stream.
func (s *Store) UnsentFootage(ctx context.Context) (footage []domain.UnsentFootage, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT jobs.id, state IN ('leased', 'downloading', 'uploading', 'verifying'),
			COUNT(*), SUM(size), SUM(julianday(ended_at) - julianday(live_segments.started_at)) * 86400
		FROM live_segments JOIN jobs ON jobs.id = job_id
		WHERE uploaded_at = '' AND state <> 'cancelled'
		GROUP BY jobs.id ORDER BY jobs.id`)
	if err != nil {
		return nil, fmt.Errorf("measure unsent footage: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var one domain.UnsentFootage
		var seconds float64
		if err := rows.Scan(&one.Job, &one.Recording, &one.Segments, &one.Bytes, &seconds); err != nil {
			return nil, fmt.Errorf("read unsent footage: %w", err)
		}
		one.Length = time.Duration(math.Round(seconds)) * time.Second
		footage = append(footage, one)
	}
	return footage, rows.Err()
}

// LiveJobProgressed starts a new series of attempts for a running job, like an uploaded
// segment does: a run that is cut off afterwards is the first of it.
func (s *Store) LiveJobProgressed(ctx context.Context, jobID string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE jobs SET attempts = MIN(attempts, 1) WHERE id = ?`, jobID); err != nil {
		return fmt.Errorf("note progress of live job: %w", err)
	}
	return nil
}
