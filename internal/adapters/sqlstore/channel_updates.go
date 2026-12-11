package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// UpdateChannelPolicy changes policy only if the caller's snapshot is current.
func (s *Store) UpdateChannelPolicy(ctx context.Context, channel domain.Channel) error {
	options, err := json.Marshal(channel.Options)
	if err != nil {
		return fmt.Errorf("encode channel policy: %w", err)
	}
	result, err := s.db.ExecContext(ctx, `UPDATE channels SET collection = ?, options = ?,
		auto = ?, paused = ?, policy_revision = policy_revision + 1, updated_at = ?
		WHERE id = ? AND generation = ? AND policy_revision = ?`,
		channel.Collection, string(options), boolValue(channel.Auto), boolValue(channel.Paused),
		timeValue(s.now()), channel.ID, channel.Generation, channel.PolicyRevision)
	if err != nil {
		return fmt.Errorf("update channel policy: %w", err)
	}
	return s.checkChannelUpdate(ctx, channel.ID, result)
}

// UpdateChannelScan persists scan state without modifying owner or policy.
func (s *Store) UpdateChannelScan(ctx context.Context, channel domain.Channel) error {
	result, err := s.db.ExecContext(ctx, `UPDATE channels SET feed_etag = ?, feed_last_modified = ?,
		next_check = ?, last_checked = ?, daily_date = ?, daily_video_count = ?, daily_byte_count = ?,
		updated_at = ? WHERE id = ? AND generation = ? AND policy_revision = ?`,
		channel.FeedETag, channel.FeedLastModified, timeValue(channel.NextCheck), timeValue(channel.LastChecked),
		channel.DailyDate, channel.DailyVideoCount, channel.DailyByteCount, timeValue(s.now()),
		channel.ID, channel.Generation, channel.PolicyRevision)
	if err != nil {
		return fmt.Errorf("update channel scan: %w", err)
	}
	return s.checkChannelUpdate(ctx, channel.ID, result)
}

// SetChannelPaused changes only the pause state, invalidating stale policy snapshots.
func (s *Store) SetChannelPaused(ctx context.Context, id string, paused bool) error {
	result, err := s.db.ExecContext(ctx, `UPDATE channels SET paused = ?,
		policy_revision = policy_revision + 1, updated_at = ? WHERE id = ?`,
		boolValue(paused), timeValue(s.now()), id)
	if err != nil {
		return fmt.Errorf("set channel pause: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("set channel pause: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: %s", domain.ErrChannelNotFound, id)
	}
	return nil
}

// SetChannelPausedIfCurrent changes pause state only for the authorized snapshot.
func (s *Store) SetChannelPausedIfCurrent(ctx context.Context, channel domain.Channel, paused bool) error {
	result, err := s.db.ExecContext(ctx, `UPDATE channels SET paused = ?,
		policy_revision = policy_revision + 1, updated_at = ?
		WHERE id = ? AND generation = ? AND policy_revision = ?`,
		boolValue(paused), timeValue(s.now()), channel.ID, channel.Generation, channel.PolicyRevision)
	if err != nil {
		return fmt.Errorf("set channel pause: %w", err)
	}
	return s.checkChannelUpdate(ctx, channel.ID, result)
}

// DeleteChannelIfCurrent deletes only the authorized channel registration.
func (s *Store) DeleteChannelIfCurrent(ctx context.Context, channel domain.Channel) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM channels
		WHERE id = ? AND generation = ? AND policy_revision = ?`,
		channel.ID, channel.Generation, channel.PolicyRevision)
	if err != nil {
		return fmt.Errorf("delete channel: %w", err)
	}
	return s.checkChannelUpdate(ctx, channel.ID, result)
}

func (s *Store) checkChannelUpdate(ctx context.Context, id string, result sql.Result) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check channel update: %w", err)
	}

	if affected != 0 {
		return nil
	}
	var exists int
	err = s.db.QueryRowContext(ctx, `SELECT 1 FROM channels WHERE id = ?`, id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s", domain.ErrChannelNotFound, id)
	}
	if err != nil {
		return fmt.Errorf("check channel existence: %w", err)
	}
	return fmt.Errorf("%w: %s", domain.ErrChannelChanged, id)
}

func checkChannelSnapshot(ctx context.Context, tx *sql.Tx, channel domain.Channel) error {
	var generation string
	var revision int64
	err := tx.QueryRowContext(ctx, `SELECT generation, policy_revision FROM channels WHERE id = ?`, channel.ID).
		Scan(&generation, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s", domain.ErrChannelNotFound, channel.ID)
	}
	if err != nil {
		return fmt.Errorf("check channel snapshot: %w", err)
	}
	if generation != channel.Generation || revision != channel.PolicyRevision {
		return fmt.Errorf("%w: %s", domain.ErrChannelChanged, channel.ID)
	}
	return nil
}
