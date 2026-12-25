package app

import (
	"context"
	"errors"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestKeyAnswerTellsWhatTheArchiveSaid(t *testing.T) {
	t.Parallel()

	archiver := &Archiver{}
	wantEqual(t, "before the first question", archiver.KeyAnswer(), "")
	archiver.keys.accepted = true
	wantEqual(t, "accepted", archiver.KeyAnswer(), KeysAccepted)
	archiver.keys.accepted, archiver.keys.rejected = false, errors.New("refused")
	wantEqual(t, "rejected", archiver.KeyAnswer(), KeysRejected)
	// A job that asks archive.org holds the lock for up to 30 seconds; a page
	// must not wait for it.
	archiver.keys.mu.Lock()
	wantEqual(t, "while a job asks", archiver.KeyAnswer(), "")
	archiver.keys.mu.Unlock()
	archiver.ForgetKeyCheck()
	wantEqual(t, "after new keys", archiver.KeyAnswer(), "")
}

func TestKeysDeskKnowsTheAnswerToTheLastUpload(t *testing.T) {
	t.Parallel()

	keys, held, answer := &vault{place: ports.KeyPlace{Present: true}}, &hold{}, ""
	desk := &KeysDesk{Vault: keys, Hold: held, Answer: func() string { return answer }}
	wantEqual(t, "nobody asked yet", desk.state().State, KeysUnknown)
	answer = KeysAccepted
	wantEqual(t, "a video was uploaded", desk.state().State, KeysAccepted)
	desk.last, answer = KeysAccepted, KeysRejected
	wantEqual(t, "the next upload was refused", desk.state().State, KeysRejected)
	answer, held.state = KeysAccepted, ProblemArchiveKeys
	wantEqual(t, "during a hold", desk.state().State, KeysRejected)
	keys.place.Present = false
	wantEqual(t, "without keys", desk.state().State, KeysMissing)
}

// replacingArchive refuses an upload after the keys were replaced.
type replacingArchive struct {
	*fakeArchive
	replace func()
	uploads int
}

func (r *replacingArchive) Upload(ctx context.Context, item domain.Item) error {
	r.uploads++
	if r.replace != nil {
		r.replace()
		r.replace = nil
		return domain.ErrArchiveKeys
	}
	return r.fakeArchive.Upload(ctx, item)
}

// The refusal of an upload that still used the old keys says nothing about the
// new ones: the page must not call them rejected, and the next job runs.
func TestRefusalOfTheOldKeysDoesNotCount(t *testing.T) {
	t.Parallel()

	e := newEnv()
	archiver := e.archiver(t)
	store := &replacingArchive{fakeArchive: e.archive, replace: archiver.ForgetKeyCheck}
	archiver.Store = store
	report, err := archiver.ArchiveMany(t.Context(), []string{videoURL}, Options{})
	wantErr(t, "first run", err, nil)
	wantEqual(t, "status", report.Results[0].Status, StatusFailed)
	wantErr(t, "result", report.Results[0].Err, errKeysReplaced)
	wantEqual(t, "a problem of the keys", errors.Is(report.Results[0].Err, domain.ErrArchiveKeys), false)
	wantEqual(t, "answer about the new keys", archiver.KeyAnswer(), "")

	report, err = archiver.ArchiveMany(t.Context(), []string{videoURL}, Options{})
	wantErr(t, "second run", err, nil)
	wantEqual(t, "status with the new keys", report.Results[0].Status, StatusDone)
	wantEqual(t, "uploads", store.uploads, 2)

	store.replace = func() {}
	e.archive.existing = nil
	report, err = archiver.ArchiveMany(t.Context(), []string{videoURL}, Options{})
	wantErr(t, "third run", err, nil)
	wantErr(t, "a refusal of the present keys", report.Results[0].Err, domain.ErrArchiveKeys)
	wantEqual(t, "answer about the present keys", archiver.KeyAnswer(), KeysRejected)
}
