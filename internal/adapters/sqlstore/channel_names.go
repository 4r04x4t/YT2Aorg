package sqlstore

import (
	"context"
	"fmt"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// NameChannel stores what a channel calls itself, for the registration that
// channel was read from. It touches nothing else, so that it cannot undo a
// change of the settings.
func (s *Store) NameChannel(ctx context.Context, channel domain.Channel, name string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE channels SET options = json_set(options, '$.name', ?)
		WHERE id = ? AND created_at = ?`, name, channel.ID, timeValue(channel.CreatedAt)); err != nil {
		return fmt.Errorf("name channel: %w", err)
	}
	return nil
}
