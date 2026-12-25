package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

var _ ports.CollectionChanger = (*Store)(nil)

// ChangeCollection implements ports.CollectionChanger.
func (s *Store) ChangeCollection(ctx context.Context, change domain.CollectionChange) (int, error) {
	if change.To == "" {
		return 0, errors.New("change collection: the new one is missing")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("change collection: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	ids, err := jobsOfCollection(ctx, tx, change)
	if err != nil {
		return 0, fmt.Errorf("change collection: %w", err)
	}
	for _, id := range ids {
		if err := changeOptions(ctx, tx, id, func(options *domain.JobOptions) bool {
			options.Collection = change.To
			return true
		}); err != nil {
			return 0, fmt.Errorf("change collection: %w", err)
		}
		// What the refusal of the old collection stopped, or keeps waiting, runs again.
		if _, err := tx.ExecContext(ctx, `UPDATE jobs SET state = 'queued', attempts = 0, not_before = '',
				lease_owner = '', lease_expires = '', error_kind = '', error_message = '', finished_at = '', updated_at = ?
			WHERE id = ? AND error_kind = 'archive_access'`, timeValue(s.now()), id); err != nil {
			return 0, fmt.Errorf("change collection: queue job: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("change collection: commit: %w", err)
	}
	return len(ids), nil
}

// jobsOfCollection returns the jobs that change applies to: those that wait or were
// stopped, and of which archive.org holds nothing yet. An item keeps the collection
// that it was made with.
func jobsOfCollection(ctx context.Context, tx *sql.Tx, change domain.CollectionChange) (ids []string, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, options, error_kind FROM jobs
		WHERE state IN ('queued', 'blocked', 'failed', 'needs_session') AND NOT EXISTS (
			SELECT 1 FROM live_segments WHERE job_id = jobs.id AND uploaded_at <> '')`)
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, raw, kind string
		if err := rows.Scan(&id, &raw, &kind); err != nil {
			return nil, fmt.Errorf("list jobs: %w", err)
		}
		var options domain.JobOptions
		if err := json.Unmarshal([]byte(raw), &options); err != nil {
			return nil, fmt.Errorf("decode options of job %s: %w", id, err)
		}
		switch {
		case options.Collection != change.From, change.Source != "" && options.Source != change.Source,
			change.Job != "" && id != change.Job, options.OwnItem != "":
			continue
		case options.Upload != nil && slices.ContainsFunc(options.Upload.Files, func(f domain.SentFile) bool { return f.Accepted || f.Listed }):
			continue
		case options.Upload != nil && len(options.Upload.Files) > 0 && kind != "archive_access":
			continue // nobody knows yet whether the first file arrived
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
