package app

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	// listingGrace is how long the archive may take to list a file it accepted,
	// and to compute its checksum. After that the job stops waiting.
	listingGrace = 24 * time.Hour
	// answerGrace is how long a video whose upload was cut off before the answer
	// may still turn up. It is long because a second video cannot be taken back,
	// and only a new download with another file name has to wait.
	answerGrace = 2 * time.Hour
	// The next look at the archive comes after as much time as has already
	// passed, within these limits.
	minListingWait = time.Minute
	maxListingWait = 30 * time.Minute
)

// UploadPendingError reports that archive.org has not finished processing what
// an earlier attempt of the same job sent, so nobody can tell yet what is
// missing. The job should run again at RetryAt.
type UploadPendingError struct {
	RetryAt time.Time
	// Reason names what is awaited.
	Reason string
	// Cause is why the archive could not be asked, if that is the reason.
	Cause error
}

// Unwrap returns the cause.
func (e *UploadPendingError) Unwrap() error { return e.Cause }

// Error implements error.
func (e *UploadPendingError) Error() string {
	return "archive.org is still processing an earlier upload of this job: " + e.Reason
}

// awaitListing returns an error while an item that is not listed holds a file
// that the archive accepted, see unlisted.
func (p *UploadProof) awaitListing(identifier string) error {
	return p.unlisted(identifier, nil)
}

// unlisted returns an error for a file that the archive accepted and the item
// does not list: an UploadPendingError while it may still appear, and
// domain.ErrUploadUnlisted afterwards. Such a file is not sent again until the
// user asks for a retry, which clears its time (domain.UploadJournal.Retried).
// A file that was listed before and is gone only has to be waited for.
func (p *UploadProof) unlisted(identifier string, listed []domain.ArchivedFile) error {
	if !p.sentTo(identifier) {
		return nil
	}
	var lost error
	for _, sent := range p.Journal.Awaited(listed) {
		if pending := p.pending(sent.At, sent.Name+" is not listed yet"); pending != nil {
			return pending
		}
		if !sent.Listed && !sent.At.IsZero() {
			lost = fmt.Errorf("%w: %s", domain.ErrUploadUnlisted, sent.Name)
			if sent.Unanswered {
				lost = fmt.Errorf("%w (it was sent whole, and the answer to it was lost)", lost)
			}
		}
	}
	return lost
}

// awaitMedia returns an UploadPendingError when files hold media, but media
// with another name, whose upload was cut off before the answer, may still turn
// up. Both together would leave the item with two videos.
func (p *UploadProof) awaitMedia(files []domain.File) error {
	named := func(name string) bool {
		return slices.ContainsFunc(files, func(f domain.File) bool { return f.Name == name })
	}
	if !slices.ContainsFunc(files, func(f domain.File) bool { return domain.IsMediaFile(f.Name) }) {
		return nil
	}
	for _, sent := range slices.Backward(p.Journal.Files) {
		if !domain.IsMediaFile(sent.Name) || named(sent.Name) {
			continue
		}
		if until := sent.At.Add(answerGrace); p.Now().Before(until) {
			return &UploadPendingError{RetryAt: until, Reason: "the upload of " + sent.Name + " was cut off and may still arrive"}
		}
	}
	return nil
}

// lastSent is the time of the latest upload that somebody still waits for.
func (p *UploadProof) lastSent() time.Time {
	var last time.Time
	for _, sent := range p.Journal.Files {
		if sent.At.After(last) {
			last = sent.At
		}
	}
	return last
}

// unanswered explains that the archive could not be asked about the item. After
// a complete upload that is only another reason to wait.
func (p *UploadProof) unanswered(err error) error {
	if !p.Journal.SentWhole() {
		return err
	}
	if pending := p.pending(p.lastSent(), err.Error()); pending != nil {
		pending.Cause = err
		return pending
	}
	return err
}

// observe records what a look at the item has shown. Later attempts need to know
// which files were there, and since when they wait for the others.
func (p *UploadProof) observe(ctx context.Context, identifier string, existing domain.ExistingItem) error {
	if !p.sentTo(identifier) || existing.Identifier != "" && existing.Identifier != identifier {
		return nil
	}
	journal, changed := p.Journal.Observe(existing.Originals, p.Now())
	if !changed {
		return nil
	}
	p.Journal = journal
	return p.Save(ctx, journal)
}

// pending returns the wait for the listing of what was sent at since, or nil
// when the archive has had enough time.
func (p *UploadProof) pending(since time.Time, reason string) *UploadPendingError {
	now := p.Now()
	waited := now.Sub(since)
	if waited >= listingGrace {
		return nil
	}
	return &UploadPendingError{RetryAt: now.Add(min(max(waited, minListingWait), maxListingWait)), Reason: reason}
}
