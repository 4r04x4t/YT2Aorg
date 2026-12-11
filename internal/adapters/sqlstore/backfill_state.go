package sqlstore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ListChannelBackfillChecks returns the next scan time for each completed section.
func (s *Store) ListChannelBackfillChecks(ctx context.Context, channelID string) (map[string]time.Time, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT section, next_scan FROM channel_backfill_state WHERE channel_id = ?`, channelID)
	if err != nil {
		return nil, fmt.Errorf("list channel backfill checks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	checks := make(map[string]time.Time)
	for rows.Next() {
		var section, raw string
		if err := rows.Scan(&section, &raw); err != nil {
			return nil, fmt.Errorf("scan channel backfill check: %w", err)
		}
		next, err := parseTime(raw)
		if err != nil {
			return nil, fmt.Errorf("decode channel backfill check: %w", err)
		}
		checks[section] = next
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read channel backfill checks: %w", err)
	}
	return checks, nil
}

// SetChannelBackfillCheck records a successfully persisted section scan.
func (s *Store) SetChannelBackfillCheck(ctx context.Context, channelID, section string, next time.Time) error {
	if strings.TrimSpace(channelID) == "" || strings.TrimSpace(section) == "" || next.IsZero() {
		return errors.New("set channel backfill check: channel, section and next scan are required")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO channel_backfill_state(channel_id, section, next_scan)
		VALUES (?, ?, ?) ON CONFLICT(channel_id, section) DO UPDATE SET
			next_scan = MAX(channel_backfill_state.next_scan, excluded.next_scan)`,
		channelID, section, timeValue(next))
	if err != nil {
		return fmt.Errorf("set channel backfill check: %w", err)
	}
	return nil
}
