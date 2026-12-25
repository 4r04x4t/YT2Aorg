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

// UploadHold implements ports.UploadHolds.
func (m refusalMemory) UploadHold(ctx context.Context) (hold domain.UploadHold, err error) {
	err = m.with(ctx, func(store *sqlstore.Store) error {
		hold, err = store.UploadHold(ctx)
		return err
	})
	return hold, err
}

func (m refusalMemory) RememberRefusal(ctx context.Context, refusal domain.Refusal) error {
	return m.with(ctx, func(store *sqlstore.Store) error { return store.RememberRefusal(ctx, refusal) })
}

// sentMemory keeps in the same place what commands have sent, and reads there what jobs
// have.
type sentMemory struct{ jobList refusalMemory }

func (m sentMemory) SentUploads(ctx context.Context, identifier, except string) (sent []domain.SentUpload, err error) {
	err = m.jobList.with(ctx, func(store *sqlstore.Store) error {
		sent, err = store.SentUploads(ctx, identifier, except)
		return err
	})
	return sent, err
}

func (m sentMemory) NoteSentUpload(ctx context.Context, journal domain.UploadJournal) error {
	return m.jobList.with(ctx, func(store *sqlstore.Store) error { return store.NoteSentUpload(ctx, journal) })
}

func (m sentMemory) ForgetSentUpload(ctx context.Context, identifier string) error {
	return m.jobList.with(ctx, func(store *sqlstore.Store) error { return store.ForgetSentUpload(ctx, identifier) })
}

func (m refusalMemory) with(ctx context.Context, use func(*sqlstore.Store) error) error {
	store, err := sqlstore.Open(ctx, m.path)
	if err != nil {
		return err
	}
	return errors.Join(use(store), store.Close())
}
