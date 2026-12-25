package app

import (
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// itemBusyKind is the error kind of a job that waits because another program on this
	// computer has its item.
	itemBusyKind = "item_busy"
	// itemBusyRecheck is how long such a job waits before it looks again.
	itemBusyRecheck = time.Minute
)

// ItemBusyError reports a video that another program on this computer is archiving, or
// has sent to archive.org, which does not list it yet.
type ItemBusyError struct {
	// Job is the job that has the video, "" for a command.
	Job string
	// SentAt is zero while it is still at work.
	SentAt time.Time
}

// Error implements error.
func (e *ItemBusyError) Error() string {
	who := "another yt2aorg command"
	if e.Job != "" {
		who = "job " + e.Job
	}
	if e.SentAt.IsZero() {
		return who + " is archiving this video already"
	}
	return fmt.Sprintf("%s sent this video at %s, and archive.org does not list it yet", who, e.SentAt.UTC().Format(time.RFC3339))
}

// claimItem reserves an item among the programs of this computer. The claim is nil when
// nobody keeps such claims.
func (a *Archiver) claimItem(identifier string, opts Options) (ports.ItemClaim, error) {
	if a.Claims == nil || opts.DryRun {
		return nil, nil //nolint:nilnil // documented above
	}
	claim, holder, err := a.Claims.Claim(identifier, opts.KeepAs)
	if err != nil {
		// Without the claims it works as it does on two computers.
		a.Warn(fmt.Sprintf("another yt2aorg may archive the same video: %v", err))
		return nil, nil //nolint:nilnil // documented above
	}
	if claim == nil {
		return nil, &ItemBusyError{Job: holder}
	}
	return claim, nil
}

// notElsewhere returns an *ItemBusyError when another program is at work on the video of
// entry, before its site is asked. That one will be done with it first.
func (a *Archiver) notElsewhere(entry ports.Entry, identifier string, opts Options) error {
	if _, known := KnownLink(entry.URL); !known || a.items.inUse(identifier) {
		return nil
	}
	claim, err := a.claimItem(identifier, opts)
	if claim != nil {
		claim.Release()
	}
	return err
}

// sentByOthers returns an *ItemBusyError when somebody else has sent the video to an item
// that is not listed yet. The journal of a job knows about its own files, and a command
// that is repeated completes what it began.
func sentByOthers(claim ports.ItemClaim, opts Options, now time.Time) error {
	if claim == nil {
		return nil
	}
	sent := claim.Sent()
	if sent.At.IsZero() || sent.Job == opts.KeepAs || now.Sub(sent.At) >= listingGrace {
		return nil
	}
	return &ItemBusyError{Job: sent.Job, SentAt: sent.At}
}

// noteSending notes for the other programs that files are on their way.
func (a *Archiver) noteSending(opts Options) {
	if opts.claimed == nil {
		return
	}
	if err := opts.claimed.SetSent(domain.SentItem{Job: opts.KeepAs, At: time.Now().UTC()}); err != nil {
		a.Warn(fmt.Sprintf("another yt2aorg may send the same video: %v", err))
	}
}

// noteSent forgets the note when archive.org lists the item, or when nothing was sent.
func noteSent(opts Options, err error) {
	if opts.claimed != nil && (err == nil || errors.Is(err, domain.ErrNothingUploaded)) {
		_ = opts.claimed.SetSent(domain.SentItem{}) // a note that stays costs a wait
	}
}
