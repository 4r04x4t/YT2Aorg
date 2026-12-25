package wire

import (
	"context"
	"errors"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// refusalMemory keeps what archive.org refused in the job database, which also
// commands without the queue open for it. It is asked before an upload only, so
// it opens the database each time.
type refusalMemory struct{ path string }

func (m refusalMemory) Refusal(ctx context.Context, identifier string) (refusal domain.Refusal, found bool, err error) {
	err = m.with(ctx, func(store *sqlstore.Store) error {
		refusal, found, err = store.Refusal(ctx, identifier)
		return err
	})
	return refusal, found, err
}

func (m refusalMemory) RememberRefusal(ctx context.Context, refusal domain.Refusal) error {
	return m.with(ctx, func(store *sqlstore.Store) error { return store.RememberRefusal(ctx, refusal) })
}

func (m refusalMemory) with(ctx context.Context, use func(*sqlstore.Store) error) error {
	store, err := sqlstore.Open(ctx, m.path)
	if err != nil {
		return err
	}
	return errors.Join(use(store), store.Close())
}
