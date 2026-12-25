package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// backfillState is the observer's part of the JSON in channels.options. It
// lives next to the user's policy because it needs no schema change; rows
// written before it existed simply lack the key.
type backfillState struct {
	Checks map[string]string `json:"backfill_checks"`
}

// ListChannelBackfillChecks returns when each section that was listed once is
// due to be listed again.
func (s *Store) ListChannelBackfillChecks(ctx context.Context, channelID string) (map[string]time.Time, error) {
	var options string
	err := s.db.QueryRowContext(ctx, `SELECT options FROM channels WHERE id = ?`, channelID).Scan(&options)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list channel backfill checks: %w", domain.ErrChannelNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("list channel backfill checks: %w", err)
	}
	var state backfillState
	if err := json.Unmarshal([]byte(options), &state); err != nil {
		return nil, fmt.Errorf("decode channel backfill checks: %w", err)
	}
	checks := make(map[string]time.Time, len(state.Checks))
	for section, raw := range state.Checks {
		if checks[section], err = parseTime(raw); err != nil {
			return nil, fmt.Errorf("decode channel backfill check: %w", err)
		}
	}
	return checks, nil
}

// SetChannelBackfillCheck records that the videos of a section are stored and
// when to list it again. It changes no other option, and nothing at all when
// the channel was registered again meanwhile.
func (s *Store) SetChannelBackfillCheck(
	ctx context.Context,
	channel domain.Channel,
	section string,
	next time.Time,
) error {
	if strings.TrimSpace(section) == "" || next.IsZero() {
		return errors.New("set channel backfill check: section and next scan are required")
	}
	result, err := s.db.ExecContext(ctx, `UPDATE channels
		SET options = json_patch(options, json_object('backfill_checks', json_object(?, ?)))
		WHERE id = ? AND created_at = ?`, section, timeValue(next), channel.ID, timeValue(channel.CreatedAt))
	if err != nil {
		return fmt.Errorf("set channel backfill check: %w", err)
	}
	return requireRows("set channel backfill check", result, domain.ErrChannelNotFound)
}
