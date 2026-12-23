package sqlstore

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// AddPendingChannelItems stores a complete feed or listing before it is
// forgotten. A video keeps its row, and so its state, however often it is found.
func (s *Store) AddPendingChannelItems(
	ctx context.Context,
	channel domain.Channel,
	items []ports.ChannelFeedItem,
	reopen ...string,
) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("add pending items: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := requireRegistration(ctx, tx, channel); err != nil {
		return 0, err
	}
	now, settled := s.now().UTC(), 0
	for _, item := range items {
		pending, err := addPendingItem(ctx, tx, channel.ID, item, now, reopen)
		if err != nil {
			return 0, err
		}
		if !pending {
			settled++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("add pending items: commit: %w", err)
	}
	return settled, nil
}

// addPendingItem reports whether the video still waits for a final state.
func addPendingItem(
	ctx context.Context,
	tx *sql.Tx,
	channelID string,
	item ports.ChannelFeedItem,
	now time.Time,
	reopen []string,
) (bool, error) {
	key := item.ID
	if key == "" {
		key = item.URL
	}
	observation := domain.ChannelObservation{
		ChannelID: channelID, VideoID: key, URL: item.URL, Title: item.Title,
		Availability: ports.ObservationPending, PublishedAt: item.PublishedAt,
	}
	previous, found, err := findObservation(ctx, tx, observation)
	if err != nil {
		return false, err
	}
	if found {
		if previous.PublishedAt.IsZero() && !item.PublishedAt.IsZero() {
			// A listing found it first. The date does not count as a look.
			if _, err := tx.ExecContext(ctx, `UPDATE channel_observations SET published_at = ?
				WHERE channel_id = ? AND video_id = ?`, timeValue(item.PublishedAt), channelID, key); err != nil {
				return false, fmt.Errorf("add pending items: publication date: %w", err)
			}
		}
		if !slices.Contains(reopen, previous.Availability) {
			return slices.Contains(openStates(), previous.Availability), nil
		}
		// A reopened video starts over, including its age.
		if _, err := tx.ExecContext(ctx, `DELETE FROM channel_observations
			WHERE channel_id = ? AND video_id = ?`, channelID, key); err != nil {
			return false, fmt.Errorf("add pending items: reopen: %w", err)
		}
	}
	return true, writeObservation(ctx, tx, observation, now, false)
}

// openStates returns the states of a video that still waits for a decision.
func openStates() []string {
	return []string{
		ports.ObservationPending, ports.ObservationOverLimit,
		ports.ObservationUpcoming, ports.ObservationLive, ports.ObservationPostLive,
	}
}

// ListOpenObservations returns the videos that may need another look, in the
// order they were found.
func (s *Store) ListOpenObservations(
	ctx context.Context,
	channelID string,
	since time.Time,
) ([]domain.ChannelObservation, error) {
	args := []any{channelID}
	for _, state := range openStates() {
		args = append(args, state)
	}
	// Stored times are UTC with a fixed width, so they compare as text.
	rows, err := s.db.QueryContext(ctx, `SELECT `+observationColumns+` FROM channel_observations
		WHERE channel_id = ? AND (
			availability IN (?, ?, ?, ?, ?)
			OR published_at >= ?
			OR (created_at >= ? AND availability NOT IN ('', 'public', 'unlisted')))
		ORDER BY rowid`, append(args, timeValue(since), timeValue(since))...)
	if err != nil {
		return nil, fmt.Errorf("list open observations: %w", err)
	}
	return collectObservations("list open observations", rows)
}

func collectObservations(operation string, rows *sql.Rows) ([]domain.ChannelObservation, error) {
	defer func() { _ = rows.Close() }()
	var observations []domain.ChannelObservation
	for rows.Next() {
		observation, err := scanObservation(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", operation, err)
		}
		observations = append(observations, observation)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	return observations, nil
}

// CountObservations returns the number of videos per state.
func (s *Store) CountObservations(ctx context.Context, channelID string) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT availability, COUNT(*) FROM channel_observations
		WHERE channel_id = ? GROUP BY availability`, channelID)
	if err != nil {
		return nil, fmt.Errorf("count observations: %w", err)
	}
	defer func() { _ = rows.Close() }()
	counts := make(map[string]int)
	for rows.Next() {
		var (
			state string
			count int
		)
		if err := rows.Scan(&state, &count); err != nil {
			return nil, fmt.Errorf("count observations: %w", err)
		}
		counts[state] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count observations: %w", err)
	}
	return counts, nil
}
