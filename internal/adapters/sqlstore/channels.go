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
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const channelColumns = `id, url, collection, options, auto, paused, user_id,
	chat_id, feed_etag, feed_last_modified, next_check, last_checked,
	daily_date, daily_video_count, daily_byte_count, created_at, updated_at,
	generation, policy_revision`

const observationColumns = `channel_id, video_id, url, title, availability,
	published_at, created_at, updated_at`

// UpsertChannel creates or updates one watched source without changing its
// original creation timestamp.
func (s *Store) UpsertChannel(ctx context.Context, channel domain.Channel) error {
	return s.writeChannel(ctx, channel, true)
}

// CreateChannel registers a source without replacing an existing owner or policy.
func (s *Store) CreateChannel(ctx context.Context, channel domain.Channel) error {
	return s.writeChannel(ctx, channel, false)
}

func (s *Store) writeChannel(ctx context.Context, channel domain.Channel, upsert bool) error {
	if strings.TrimSpace(channel.ID) == "" || strings.TrimSpace(channel.URL) == "" ||
		strings.TrimSpace(channel.Collection) == "" {
		return errors.New("upsert channel: id, url and collection are required")
	}
	options, err := json.Marshal(channel.Options)
	if err != nil {
		return fmt.Errorf("upsert channel: encode options: %w", err)
	}
	now := s.now().UTC()
	generation, err := newID()
	if err != nil {
		return fmt.Errorf("create channel generation: %w", err)
	}
	conflict := ` ON CONFLICT(id) DO NOTHING`
	if upsert {
		conflict = ` ON CONFLICT(id) DO UPDATE SET
			url = excluded.url,
			collection = excluded.collection,
			options = excluded.options,
			auto = excluded.auto,
			paused = excluded.paused,
			user_id = excluded.user_id,
			chat_id = excluded.chat_id,
			feed_etag = excluded.feed_etag,
			feed_last_modified = excluded.feed_last_modified,
			next_check = excluded.next_check,
			last_checked = excluded.last_checked,
			daily_date = excluded.daily_date,
			daily_video_count = excluded.daily_video_count,
			daily_byte_count = excluded.daily_byte_count,
			updated_at = excluded.updated_at`
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO channels (`+channelColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`+conflict,
		channel.ID, channel.URL, channel.Collection, string(options),
		boolValue(channel.Auto), boolValue(channel.Paused), channel.UserID, channel.ChatID,
		channel.FeedETag, channel.FeedLastModified, timeValue(channel.NextCheck),
		timeValue(channel.LastChecked), channel.DailyDate, channel.DailyVideoCount,
		channel.DailyByteCount, timeValue(now), timeValue(now), generation, 0)
	if err != nil {
		return fmt.Errorf("upsert channel: %w", err)
	}
	if !upsert {
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("create channel: %w", err)
		}
		if affected == 0 {
			return domain.ErrChannelExists
		}
	}
	return nil
}

// GetChannel returns one channel or ErrChannelNotFound.
func (s *Store) GetChannel(ctx context.Context, id string) (domain.Channel, error) {
	channel, err := scanChannel(s.db.QueryRowContext(ctx,
		`SELECT `+channelColumns+` FROM channels WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Channel{}, fmt.Errorf("%w: %s", domain.ErrChannelNotFound, id)
	}
	if err != nil {
		return domain.Channel{}, fmt.Errorf("get channel: %w", err)
	}
	return channel, nil
}

// ListChannels returns channels matching filter in newest-first order.
func (s *Store) ListChannels(
	ctx context.Context,
	filter domain.ChannelFilter,
	page domain.ChannelPage,
) ([]domain.Channel, error) {
	limit, offset, err := normalizeChannelPage(page)
	if err != nil {
		return nil, err
	}
	query := `SELECT ` + channelColumns + ` FROM channels WHERE 1 = 1`
	var args []any
	if filter.AutoOnly {
		query += " AND auto = 1"
	}
	if filter.ExcludePaused {
		query += " AND paused = 0"
	}
	if filter.UserID != 0 {
		query += " AND user_id = ?"
		args = append(args, filter.UserID)
	}
	if filter.Query != "" {
		query += " AND (id LIKE ? OR url LIKE ? OR collection LIKE ?)"
		needle := "%" + filter.Query + "%"
		args = append(args, needle, needle, needle)
	}
	query += " ORDER BY created_at DESC, id LIMIT ? OFFSET ?"
	args = append(args, limit, offset)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list channels: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var channels []domain.Channel
	for rows.Next() {
		channel, err := scanChannel(rows)
		if err != nil {
			return nil, fmt.Errorf("list channels: %w", err)
		}
		channels = append(channels, channel)
	}
	return channels, rows.Err()
}

// DeleteChannel removes a channel and its observations.
func (s *Store) DeleteChannel(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM channels WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete channel: %w", err)
	}
	return requireRows("delete channel", result, domain.ErrChannelNotFound)
}

// UpsertObservation records a public video state. It reports whether the
// video is new or any user-visible metadata changed.
func (s *Store) UpsertObservation(
	ctx context.Context,
	observation domain.ChannelObservation,
) (bool, error) {
	return s.upsertObservation(ctx, nil, observation)
}

// UpsertChannelObservation records an observation only for the current channel policy.
func (s *Store) UpsertChannelObservation(
	ctx context.Context, channel domain.Channel, observation domain.ChannelObservation,
) (bool, error) {
	if channel.ID != observation.ChannelID {
		return false, errors.New("upsert channel observation: channel mismatch")
	}
	return s.upsertObservation(ctx, &channel, observation)
}

func (s *Store) upsertObservation(
	ctx context.Context, channel *domain.Channel, observation domain.ChannelObservation,
) (bool, error) {
	if observation.ChannelID == "" || observation.VideoID == "" || observation.URL == "" {
		return false, errors.New("upsert observation: channel, video and URL are required")
	}
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("upsert observation: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if channel != nil {
		if err := checkChannelSnapshot(ctx, tx, *channel); err != nil {
			return false, err
		}
	} else {
		if err := requireChannel(ctx, tx, observation.ChannelID); err != nil {
			return false, err
		}
	}
	previous, found, err := findObservation(ctx, tx, observation)
	if err != nil {
		return false, err
	}
	changed := !found || observationChanged(previous, observation)
	if changed {
		if err := writeObservation(ctx, tx, observation, now, found); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("upsert observation: commit: %w", err)
	}
	return changed, nil
}

func requireChannel(ctx context.Context, tx *sql.Tx, id string) error {
	var exists int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM channels WHERE id = ?`, id).Scan(&exists)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return domain.ErrChannelNotFound
	case err != nil:
		return fmt.Errorf("upsert observation: find channel: %w", err)
	default:
		return nil
	}
}

func findObservation(
	ctx context.Context,
	tx *sql.Tx,
	observation domain.ChannelObservation,
) (domain.ChannelObservation, bool, error) {
	previous, err := scanObservation(tx.QueryRowContext(ctx,
		`SELECT `+observationColumns+` FROM channel_observations
		 WHERE channel_id = ? AND video_id = ?`, observation.ChannelID, observation.VideoID))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return domain.ChannelObservation{}, false, nil
	case err != nil:
		return domain.ChannelObservation{}, false,
			fmt.Errorf("upsert observation: find previous: %w", err)
	default:
		return previous, true, nil
	}
}

func observationChanged(previous, next domain.ChannelObservation) bool {
	return previous.URL != next.URL || previous.Title != next.Title ||
		previous.Availability != next.Availability ||
		!previous.PublishedAt.Equal(next.PublishedAt)
}

func writeObservation(
	ctx context.Context,
	tx *sql.Tx,
	observation domain.ChannelObservation,
	now time.Time,
	exists bool,
) error {
	if !exists {
		_, err := tx.ExecContext(ctx, `INSERT INTO channel_observations (`+observationColumns+`)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			observation.ChannelID, observation.VideoID, observation.URL, observation.Title,
			observation.Availability, timeValue(observation.PublishedAt), timeValue(now), timeValue(now))
		if err != nil {
			return fmt.Errorf("upsert observation: insert: %w", err)
		}
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE channel_observations
		SET url = ?, title = ?, availability = ?, published_at = ?, updated_at = ?
		WHERE channel_id = ? AND video_id = ?`,
		observation.URL, observation.Title, observation.Availability,
		timeValue(observation.PublishedAt), timeValue(now),
		observation.ChannelID, observation.VideoID)
	if err != nil {
		return fmt.Errorf("upsert observation: update: %w", err)
	}
	return nil
}

// GetObservation returns one last-seen video state.
func (s *Store) GetObservation(
	ctx context.Context,
	channelID, videoID string,
) (domain.ChannelObservation, error) {
	observation, err := scanObservation(s.db.QueryRowContext(ctx,
		`SELECT `+observationColumns+` FROM channel_observations
		 WHERE channel_id = ? AND video_id = ?`, channelID, videoID))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ChannelObservation{}, fmt.Errorf(
			"%w: %s/%s", domain.ErrObservationNotFound, channelID, videoID)
	}
	if err != nil {
		return domain.ChannelObservation{}, fmt.Errorf("get observation: %w", err)
	}
	return observation, nil
}

// ListObservations returns the latest observed video states for a channel.
func (s *Store) ListObservations(
	ctx context.Context,
	channelID string,
	page domain.ChannelPage,
) ([]domain.ChannelObservation, error) {
	limit, offset, err := normalizeChannelPage(page)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+observationColumns+` FROM channel_observations
		 WHERE channel_id = ? ORDER BY julianday(updated_at) DESC, video_id LIMIT ? OFFSET ?`,
		channelID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list observations: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var observations []domain.ChannelObservation
	for rows.Next() {
		observation, err := scanObservation(rows)
		if err != nil {
			return nil, fmt.Errorf("list observations: %w", err)
		}
		observations = append(observations, observation)
	}
	return observations, rows.Err()
}

func scanChannel(row rowScanner) (domain.Channel, error) {
	var (
		channel domain.Channel
		options string
		auto    int
		paused  int
		times   [4]string
	)
	err := row.Scan(
		&channel.ID, &channel.URL, &channel.Collection, &options, &auto, &paused,
		&channel.UserID, &channel.ChatID, &channel.FeedETag, &channel.FeedLastModified,
		&times[0], &times[1], &channel.DailyDate, &channel.DailyVideoCount,
		&channel.DailyByteCount, &times[2], &times[3], &channel.Generation, &channel.PolicyRevision)
	if err != nil {
		return domain.Channel{}, err
	}
	channel.Auto = auto != 0
	channel.Paused = paused != 0
	if err := json.Unmarshal([]byte(options), &channel.Options); err != nil {
		return domain.Channel{}, fmt.Errorf("decode channel %s options: %w", channel.ID, err)
	}
	values := []*time.Time{&channel.NextCheck, &channel.LastChecked, &channel.CreatedAt, &channel.UpdatedAt}
	for i, raw := range times {
		value, err := parseTime(raw)
		if err != nil {
			return domain.Channel{}, fmt.Errorf("decode channel %s time: %w", channel.ID, err)
		}
		*values[i] = value
	}
	return channel, nil
}

func scanObservation(row rowScanner) (domain.ChannelObservation, error) {
	var (
		observation domain.ChannelObservation
		times       [3]string
	)
	err := row.Scan(
		&observation.ChannelID, &observation.VideoID, &observation.URL,
		&observation.Title, &observation.Availability, &times[0], &times[1], &times[2])
	if err != nil {
		return domain.ChannelObservation{}, err
	}
	values := []*time.Time{&observation.PublishedAt, &observation.CreatedAt, &observation.UpdatedAt}
	for i, raw := range times {
		value, err := parseTime(raw)
		if err != nil {
			return domain.ChannelObservation{}, fmt.Errorf(
				"decode observation %s/%s time: %w",
				observation.ChannelID, observation.VideoID, err)
		}
		*values[i] = value
	}
	return observation, nil
}

func boolValue(value bool) int {
	if value {
		return 1
	}
	return 0
}

func normalizeChannelPage(page domain.ChannelPage) (int, int, error) {
	return normalizePage(domain.JobPage(page))
}

var _ ports.ChannelStore = (*Store)(nil)
