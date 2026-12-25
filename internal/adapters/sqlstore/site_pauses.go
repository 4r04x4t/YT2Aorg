package sqlstore

import (
	"context"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// ResumeSite implements ports.SiteResumeStore. The row stays until EndSitePause, so
// that the users who were told about the pause also hear about its end. The routes that
// rest for the site may be used again.
func (s *Store) ResumeSite(ctx context.Context, site string) error {
	now := timeValue(s.now().UTC())
	if _, err := s.db.ExecContext(ctx, `UPDATE site_cooldowns SET not_before = ?
		WHERE site = ? AND julianday(not_before) > julianday(?)`, now, site, now); err != nil {
		return fmt.Errorf("end site cooldown: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM route_rests WHERE site = ?`, site); err != nil {
		return fmt.Errorf("end rests of routes: %w", err)
	}
	return nil
}

// StartWaitingJobs implements ports.SiteResumeStore.
func (s *Store) StartWaitingJobs(ctx context.Context, now time.Time, match func(url string) bool) ([]string, error) {
	waiting, err := s.botCheckedJobs(ctx, now, match)
	if err != nil {
		return nil, err
	}
	for _, id := range waiting {
		if _, err := s.db.ExecContext(ctx, `UPDATE jobs SET not_before = ?, updated_at = ?
			WHERE id = ? AND state = 'queued' AND error_kind IN ('bot_check', 'rate_limited')`,
			timeValue(now), timeValue(s.now()), id); err != nil {
			return nil, fmt.Errorf("start waiting job: %w", err)
		}
	}
	return waiting, nil
}

func (s *Store) botCheckedJobs(ctx context.Context, now time.Time, match func(url string) bool) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, url FROM jobs
		WHERE state = 'queued' AND error_kind IN ('bot_check', 'rate_limited') AND julianday(not_before) > julianday(?)`, timeValue(now))
	if err != nil {
		return nil, fmt.Errorf("list waiting jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id, url string
		if err := rows.Scan(&id, &url); err != nil {
			return nil, fmt.Errorf("list waiting jobs: %w", err)
		}
		if match(url) {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

var _ ports.SiteResumeStore = (*Store)(nil)
