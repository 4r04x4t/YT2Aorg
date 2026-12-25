package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const liveSegmentColumns = `job_id, sequence, name, path, size,
	started_at, ended_at, created_at, uploaded_at`

// SaveLiveSegment records a closed segment. Already-uploaded sequences are
// immutable, so a restart cannot replace an upload checkpoint.
func (s *Store) SaveLiveSegment(ctx context.Context, segment domain.LiveSegment) error {
	if segment.JobID == "" || segment.Sequence < 1 || strings.TrimSpace(segment.Name) == "" ||
		segment.StartedAt.IsZero() || segment.EndedAt.IsZero() ||
		segment.EndedAt.Before(segment.StartedAt) {
		return errors.New("save live segment: job, positive sequence, name and valid times are required")
	}
	now := s.now().UTC()
	result, err := s.db.ExecContext(ctx, `INSERT INTO live_segments (`+liveSegmentColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, '')
		ON CONFLICT(job_id, sequence) DO UPDATE SET
			name = excluded.name,
			path = excluded.path,
			size = excluded.size,
			started_at = excluded.started_at,
			ended_at = excluded.ended_at
		WHERE live_segments.uploaded_at = ''`,
		segment.JobID, segment.Sequence, segment.Name, segment.Path, segment.Size,
		timeValue(segment.StartedAt), timeValue(segment.EndedAt), timeValue(now))
	if err != nil {
		if foreignKeyError(err) {
			return fmt.Errorf("%w: %s", domain.ErrJobNotFound, segment.JobID)
		}
		return fmt.Errorf("save live segment: %w", err)
	}
	_, _ = result.RowsAffected()
	return nil
}

// GetLiveSegment returns one checkpoint or ErrLiveSegmentNotFound.
func (s *Store) GetLiveSegment(
	ctx context.Context,
	jobID string,
	sequence int,
) (domain.LiveSegment, error) {
	segment, err := scanLiveSegment(s.db.QueryRowContext(ctx,
		`SELECT `+liveSegmentColumns+` FROM live_segments
		 WHERE job_id = ? AND sequence = ?`, jobID, sequence))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.LiveSegment{}, fmt.Errorf(
			"%w: %s/%d", domain.ErrLiveSegmentNotFound, jobID, sequence)
	}
	if err != nil {
		return domain.LiveSegment{}, fmt.Errorf("get live segment: %w", err)
	}
	return segment, nil
}

// ListLiveSegments returns all checkpoints in stream order.
func (s *Store) ListLiveSegments(ctx context.Context, jobID string) ([]domain.LiveSegment, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+liveSegmentColumns+` FROM live_segments
		 WHERE job_id = ? ORDER BY sequence`, jobID)
	if err != nil {
		return nil, fmt.Errorf("list live segments: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var segments []domain.LiveSegment
	for rows.Next() {
		segment, err := scanLiveSegment(rows)
		if err != nil {
			return nil, fmt.Errorf("list live segments: %w", err)
		}
		segments = append(segments, segment)
	}
	return segments, rows.Err()
}

// MarkLiveSegmentUploaded durably records a completed append. Repeated calls
// keep the original timestamp.
func (s *Store) MarkLiveSegmentUploaded(
	ctx context.Context,
	jobID string,
	sequence int,
	uploadedAt time.Time,
) error {
	if uploadedAt.IsZero() {
		uploadedAt = s.now()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("mark live segment uploaded: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(ctx, `UPDATE live_segments
		SET uploaded_at = ?, path = ''
		WHERE job_id = ? AND sequence = ? AND uploaded_at = ''`,
		timeValue(uploadedAt), jobID, sequence)
	if err != nil {
		return fmt.Errorf("mark live segment uploaded: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("mark live segment uploaded: %w", err)
	}
	if affected != 1 {
		_ = tx.Rollback() // the store has one connection
		_, err = s.GetLiveSegment(ctx, jobID, sequence)
		return err
	}
	// What was achieved counts at once: a run that is cut off afterwards is the
	// first of a new series.
	if _, err := tx.ExecContext(ctx, `UPDATE jobs SET attempts = MIN(attempts, 1) WHERE id = ?`, jobID); err != nil {
		return fmt.Errorf("mark live segment uploaded: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("mark live segment uploaded: %w", err)
	}
	return nil
}

// NextLiveSegmentSequence returns the next resume-safe stream sequence.
func (s *Store) NextLiveSegmentSequence(ctx context.Context, jobID string) (int, error) {
	var next int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(
		(SELECT MIN(sequence) FROM live_segments WHERE job_id = ? AND uploaded_at = ''),
		(SELECT COALESCE(MAX(sequence), 0) + 1 FROM live_segments WHERE job_id = ?),
		1
	)`, jobID, jobID).Scan(&next); err != nil {
		return 0, fmt.Errorf("next live segment: %w", err)
	}
	return next, nil
}

func scanLiveSegment(row rowScanner) (domain.LiveSegment, error) {
	var (
		segment domain.LiveSegment
		times   [4]string
	)
	err := row.Scan(
		&segment.JobID, &segment.Sequence, &segment.Name, &segment.Path,
		&segment.Size, &times[0], &times[1], &times[2], &times[3])
	if err != nil {
		return domain.LiveSegment{}, err
	}
	values := []*time.Time{&segment.StartedAt, &segment.EndedAt, &segment.CreatedAt, &segment.UploadedAt}
	for i, raw := range times {
		parsed, err := parseTime(raw)
		if err != nil {
			return domain.LiveSegment{}, fmt.Errorf("decode live segment %s/%d: %w",
				segment.JobID, segment.Sequence, err)
		}
		*values[i] = parsed
	}
	return segment, nil
}

func foreignKeyError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "FOREIGN KEY")
}

var _ ports.LiveSegmentStore = (*Store)(nil)
