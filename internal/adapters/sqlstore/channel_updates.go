package sqlstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// UpdateChannelPolicy replaces what the user decides about a channel and when
// it is checked next. Owner, feed validators, daily counters and, inside
// options, the backfill progress and the name stay.
func (s *Store) UpdateChannelPolicy(ctx context.Context, channel domain.Channel) error {
	if strings.TrimSpace(channel.Collection) == "" {
		return errors.New("update channel policy: collection is required")
	}
	options, err := json.Marshal(channel.Options)
	if err != nil {
		return fmt.Errorf("update channel policy: encode options: %w", err)
	}
	result, err := s.db.ExecContext(ctx, `UPDATE channels
		SET collection = ?, auto = ?, paused = ?, next_check = ?, updated_at = ?,
			options = json_patch(?, json_object('backfill_checks',
				json_extract(options, '$.backfill_checks'), 'name', json_extract(options, '$.name')))
		WHERE id = ?`,
		channel.Collection, boolValue(channel.Auto), boolValue(channel.Paused),
		timeValue(channel.NextCheck), timeValue(s.now()), string(options), channel.ID)
	if err != nil {
		return fmt.Errorf("update channel policy: %w", err)
	}
	return requireRows("update channel policy", result, domain.ErrChannelNotFound)
}

// UpdateChannelScan persists scan state without touching owner or policy, and
// never brings back a removed channel or writes to one that was registered
// again meanwhile. next_check is only replaced while it is the value the scan
// has seen: a command that changed the schedule wins.
func (s *Store) UpdateChannelScan(ctx context.Context, channel domain.Channel, seen time.Time) error {
	result, err := s.db.ExecContext(ctx, `UPDATE channels
		SET feed_etag = ?, feed_last_modified = ?,
			next_check = CASE WHEN next_check = ? THEN ? ELSE next_check END,
			last_checked = ?, daily_date = ?, daily_video_count = ?, daily_byte_count = ?,
			updated_at = ?
		WHERE id = ? AND created_at = ?`,
		channel.FeedETag, channel.FeedLastModified, timeValue(seen), timeValue(channel.NextCheck),
		timeValue(channel.LastChecked), channel.DailyDate, channel.DailyVideoCount, channel.DailyByteCount,
		timeValue(s.now()), channel.ID, timeValue(channel.CreatedAt))
	if err != nil {
		return fmt.Errorf("update channel scan: %w", err)
	}
	return requireRows("update channel scan", result, domain.ErrChannelNotFound)
}

// SetChannelPaused changes only the pause state.
func (s *Store) SetChannelPaused(ctx context.Context, id string, paused bool) error {
	result, err := s.db.ExecContext(ctx, `UPDATE channels SET paused = ?, updated_at = ? WHERE id = ?`,
		boolValue(paused), timeValue(s.now()), id)
	if err != nil {
		return fmt.Errorf("set channel pause: %w", err)
	}
	return requireRows("set channel pause", result, domain.ErrChannelNotFound)
}
