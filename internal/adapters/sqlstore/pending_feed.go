package sqlstore

import (
	"context"
	"fmt"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// AddPendingChannelItems persists a complete feed batch before its validators advance.
func (s *Store) AddPendingChannelItems(ctx context.Context, channel domain.Channel, items []ports.ChannelFeedItem) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin pending feed batch: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := checkChannelSnapshot(ctx, tx, channel); err != nil {
		return err
	}
	for _, item := range items {
		if item.Key() == "" {
			continue
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO channel_pending_items
			(channel_id, item_key, video_id, url, title, published_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(channel_id, item_key) DO UPDATE SET
				video_id = excluded.video_id, url = excluded.url, title = excluded.title,
				published_at = excluded.published_at, updated_at = excluded.updated_at`,
			channel.ID, item.Key(), item.ID, item.URL, item.Title,
			timeValue(item.PublishedAt), timeValue(item.UpdatedAt))
		if err != nil {
			return fmt.Errorf("save pending feed item: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit pending feed batch: %w", err)
	}
	return nil
}

// ListPendingChannelItems returns unprocessed items in discovery order.
func (s *Store) ListPendingChannelItems(ctx context.Context, channelID string, afterSequence int64) ([]ports.PendingChannelItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT sequence, video_id, url, title, published_at, updated_at
		FROM channel_pending_items WHERE channel_id = ? AND sequence > ? ORDER BY sequence LIMIT ?`,
		channelID, afterSequence, maxListLimit)
	if err != nil {
		return nil, fmt.Errorf("list pending feed items: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var items []ports.PendingChannelItem
	for rows.Next() {
		var pending ports.PendingChannelItem
		item := &pending.Item
		var published, updated string
		if err := rows.Scan(&pending.Sequence, &item.ID, &item.URL, &item.Title, &published, &updated); err != nil {
			return nil, fmt.Errorf("scan pending feed item: %w", err)
		}
		item.PublishedAt, err = parseTime(published)
		if err != nil {
			return nil, fmt.Errorf("decode pending feed publication time: %w", err)
		}
		item.UpdatedAt, err = parseTime(updated)
		if err != nil {
			return nil, fmt.Errorf("decode pending feed update time: %w", err)
		}
		items = append(items, pending)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read pending feed items: %w", err)
	}
	return items, nil
}

// RemovePendingChannelItem acknowledges one successfully processed item.
func (s *Store) RemovePendingChannelItem(ctx context.Context, channel domain.Channel, item ports.ChannelFeedItem) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin pending feed acknowledgement: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := checkChannelSnapshot(ctx, tx, channel); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM channel_pending_items
		WHERE channel_id = ? AND item_key = ? AND video_id = ? AND url = ? AND title = ?
			AND published_at = ? AND updated_at = ?`, channel.ID, item.Key(), item.ID,
		item.URL, item.Title, timeValue(item.PublishedAt), timeValue(item.UpdatedAt)); err != nil {
		return fmt.Errorf("remove pending feed item: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit pending feed acknowledgement: %w", err)
	}
	return nil
}
