package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// ofRefusedJob selects, from refused_uploads, the memory of a job's item.
const ofRefusedJob = `identifier = (SELECT identifier FROM jobs
	WHERE id = ? AND error_kind IN ('archive_spam', 'archive_refused'))`

// Refusal returns what is remembered about an upload to the item.
func (s *Store) Refusal(ctx context.Context, identifier string) (domain.Refusal, bool, error) {
	refusal := domain.Refusal{Identifier: identifier}
	err := s.db.QueryRowContext(ctx, `SELECT spam, message FROM refused_uploads WHERE identifier = ?`,
		identifier).Scan(&refusal.Spam, &refusal.Message)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return domain.Refusal{}, false, nil
	case err != nil:
		return domain.Refusal{}, false, fmt.Errorf("read refused uploads: %w", err)
	}
	return refusal, true, nil
}

// RememberRefusal stores a refusal that just happened. One of the spam check
// holds the queue.
func (s *Store) RememberRefusal(ctx context.Context, refusal domain.Refusal) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO refused_uploads (identifier, spam, holds, message, refused_at)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT(identifier) DO UPDATE SET spam = excluded.spam,
			holds = excluded.holds, message = excluded.message, refused_at = excluded.refused_at`,
		refusal.Identifier, boolValue(refusal.Spam), boolValue(refusal.Spam), refusal.Message,
		timeValue(s.now().UTC()))
	if err != nil {
		return fmt.Errorf("remember refused upload: %w", err)
	}
	return nil
}

// actOnRefusal runs statement for a name that is no job: the item identifier of
// a refusal. It reports domain.ErrJobNotFound when nothing is stored under it.
func (s *Store) actOnRefusal(ctx context.Context, statement, identifier string) error {
	result, err := s.db.ExecContext(ctx, statement, identifier)
	if err != nil {
		return fmt.Errorf("change refused upload: %w", err)
	}
	return requireRows("change refused upload", result, domain.ErrJobNotFound)
}
