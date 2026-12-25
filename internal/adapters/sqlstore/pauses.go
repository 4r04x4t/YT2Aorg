package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

var (
	_ ports.SitePauseStore = (*Store)(nil)
	_ ports.PauseMarkStore = (*Store)(nil)
)

// SitePauses implements ports.SitePauseStore.
func (s *Store) SitePauses(ctx context.Context) ([]domain.SitePause, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT site, not_before, updated_at FROM site_cooldowns
		WHERE julianday(not_before) > julianday(?) ORDER BY not_before, site`, timeValue(s.now().UTC()))
	if err != nil {
		return nil, fmt.Errorf("list site pauses: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var pauses []domain.SitePause
	for rows.Next() {
		var pause domain.SitePause
		var raw, since string
		if err := rows.Scan(&pause.Site, &raw, &since); err != nil {
			return nil, fmt.Errorf("list site pauses: %w", err)
		}
		if pause.Until, err = parseTime(raw); err == nil {
			pause.Since, err = parseTime(since)
		}
		if err != nil {
			return nil, fmt.Errorf("decode pause of %s: %w", pause.Site, err)
		}
		pauses = append(pauses, pause)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list site pauses: %w", err)
	}
	return pauses, nil
}

// EndSitePause implements ports.SitePauseStore. The row of a pause stays until
// somebody ends it, so its end is not forgotten while no server runs.
func (s *Store) EndSitePause(ctx context.Context, site string) (pause domain.SitePause, ended bool, err error) {
	var raw string
	err = s.db.QueryRowContext(ctx, `DELETE FROM site_cooldowns
		WHERE site = ? AND julianday(not_before) <= julianday(?) RETURNING not_before`,
		site, timeValue(s.now().UTC())).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.SitePause{}, false, nil
	}
	var until time.Time
	if err == nil {
		until, err = parseTime(raw)
	}
	if err != nil {
		return domain.SitePause{}, false, fmt.Errorf("end pause of %s: %w", site, err)
	}
	return domain.SitePause{Site: site, Until: until}, true, nil
}

// The time of the last change of a pause that was told ends with +00:00 instead of Z.
// It is the same time, so nothing is lost by it, and no other change writes it so.
const toldPause = `updated_at LIKE '%+00:00'`

// PauseTold implements ports.PauseMarkStore.
func (s *Store) PauseTold(ctx context.Context, site string) (told bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT `+toldPause+` FROM site_cooldowns WHERE site = ?`, site).Scan(&told)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("read pause of %s: %w", site, err)
	}
	return told, nil
}

// MarkPauseTold implements ports.PauseMarkStore.
func (s *Store) MarkPauseTold(ctx context.Context, site string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE site_cooldowns SET updated_at = rtrim(updated_at, 'Z') || '+00:00'
		WHERE site = ? AND updated_at LIKE '%Z'`, site); err != nil {
		return fmt.Errorf("mark pause of %s: %w", site, err)
	}
	return nil
}
