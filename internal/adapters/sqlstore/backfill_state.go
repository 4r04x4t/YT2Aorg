package sqlstore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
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
func (s *Store) SetChannelBackfillCheck(ctx context.Context, channel domain.Channel, section string, next time.Time) error {
	if strings.TrimSpace(channel.ID) == "" || strings.TrimSpace(section) == "" || next.IsZero() {
		return errors.New("set channel backfill check: channel, section and next scan are required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin backfill schedule: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := checkChannelSnapshot(ctx, tx, channel); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO channel_backfill_state(channel_id, section, next_scan)
		VALUES (?, ?, ?) ON CONFLICT(channel_id, section) DO UPDATE SET
			next_scan = MAX(channel_backfill_state.next_scan, excluded.next_scan)`,
		channel.ID, section, timeValue(next))
	if err != nil {
		return fmt.Errorf("set channel backfill check: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit backfill schedule: %w", err)
	}
	return nil
}
