package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// SentEarlierError reports a video of which a command or another job has sent files that
// archive.org took, or may have, and does not list. Nothing is sent before it does, or
// before the owner asks for it.
type SentEarlierError struct {
	Identifier string
	// Job is the job that sent them, "" for a command.
	Job string
	// Err is an *UploadPendingError while the files may be on their way, and
	// domain.ErrUploadUnlisted when archive.org had long enough.
	Err error
}

// Error implements error.
func (e *SentEarlierError) Error() string {
	who := "an earlier yt2aorg command"
	if e.Job != "" {
		who = "job " + e.Job
	}
	var pending *UploadPendingError
	if errors.As(e.Err, &pending) {
		return fmt.Sprintf("%s sent this video, and archive.org does not list it yet: %s", who, pending.Reason)
	}
	return fmt.Sprintf("%s sent this video, and archive.org still does not list it: %v", who, e.Err)
}

// Unwrap returns why the files are missing.
func (e *SentEarlierError) Unwrap() error { return e.Err }

// sentEarlier returns an error while something that others have sent to the item is not
// listed. item is what the archive says about the video.
func (a *Archiver) sentEarlier(ctx context.Context, identifier string, item existingState, opts Options) error {
	if a.Sent == nil || opts.DryRun {
		return nil
	}
	uploads, err := a.Sent.SentUploads(ctx, identifier, opts.KeepAs)
	if err != nil {
		return fmt.Errorf("look for an earlier upload: %w", err) // then nothing is sent either
	}
	var listed []domain.ArchivedFile
	if item.identifier == identifier {
		listed = item.originals
	}
	for _, upload := range uploads {
		others := &UploadProof{Journal: upload.Journal, Now: a.now}
		if opts.Proof != nil {
			others.Journal, others.Now = upload.Journal.SentAfter(opts.Proof.Resend), opts.Proof.Now
		}
		missing := others.unlisted(identifier, listed)
		switch {
		case missing == nil:
		case upload.Goes && opts.KeepAs == "":
			return &ItemBusyError{Job: upload.Job, SentAt: others.lastSent()}
		default:
			return &SentEarlierError{Identifier: identifier, Job: upload.Job, Err: missing}
		}
	}
	return nil
}

func (a *Archiver) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// planCommand is the plan of an upload that belongs to no job. What it sends is noted
// for the next command or job.
func (a *Archiver) planCommand(res *Result, files []domain.File, item existingState) (sending, error) {
	plan := sending{verify: files, create: true}
	for _, file := range files {
		same, err := holdsFile(item.originals, file)
		if err != nil {
			return sending{}, fmt.Errorf("compare %s with the item: %w", file.Name, err)
		}
		if !same && !slices.Contains(item.files, file.Name) {
			plan.files = append(plan.files, file)
		}
	}
	if a.Sent != nil {
		plan.steps = a.commandSteps(res.Identifier, len(plan.files))
	}
	return plan, nil
}

func (a *Archiver) commandSteps(identifier string, files int) ports.UploadSteps {
	journal := &UploadProof{Now: a.now, Save: a.Sent.NoteSentUpload}
	return journal.steps(domain.UploadJournal{Identifier: identifier}, files)
}

// forgetSent ends what a command remembers of its upload, when err says that the archive
// lists everything or has stored nothing.
func (a *Archiver) forgetSent(ctx context.Context, identifier string, opts Options, err error) {
	if a.Sent == nil || opts.Proof != nil || err != nil && !errors.Is(err, domain.ErrNothingUploaded) {
		return
	}
	if err := a.Sent.ForgetSentUpload(context.WithoutCancel(ctx), identifier); err != nil {
		a.Warn(fmt.Sprintf("the next command may wait for this video: %v", err))
	}
}
