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

// TransferStore is a queue that can take over jobs of another one.
type TransferStore interface {
	ports.JobStore
	// Import stores a job as it is, in place of one with the same ID.
	Import(ctx context.Context, job domain.Job) error
	ports.SitePauseStore
	PauseSite(ctx context.Context, site string, until time.Time) error
	// Refusals lists the uploads that are remembered as refused.
	Refusals(ctx context.Context) ([]domain.RememberedRefusal, error)
	// ImportRefusal remembers one of another queue, unless this one knows as
	// late a refusal of the same item.
	ImportRefusal(ctx context.Context, refusal domain.RememberedRefusal) error
	// CommandUploads lists what commands have sent and archive.org did not list yet.
	CommandUploads(ctx context.Context) ([]domain.UploadJournal, error)
	// ImportCommandUpload remembers one of another queue, unless this one knows the item.
	ImportCommandUpload(ctx context.Context, journal domain.UploadJournal) error
}

// TakeOver brings into own what only another queue knows: the uploads that were
// cut off there, each with the record that proves whose item it is, the uploads
// that archive.org refused, and the sites that want to be left alone. Everything else can be found out again from the
// links and from archive.org. It returns the number of these uploads.
//
// Both queues may hold the same job when they come from the same copy. The one
// that was changed last counts.
func TakeOver(ctx context.Context, own, other TransferStore) (uploads int, err error) {
	if err := takeWarnings(ctx, own, other); err != nil {
		return 0, err
	}
	mine, err := unfinishedJobs(ctx, own)
	if err != nil {
		return 0, err
	}
	theirs, err := unfinishedJobs(ctx, other)
	if err != nil {
		return 0, err
	}
	for _, job := range mine {
		if err := refresh(ctx, own, other, job); err != nil {
			return 0, err
		}
	}
	for _, job := range theirs {
		if !beganUpload(job) || job.Kind == domain.JobLive {
			continue
		}
		known, err := own.Get(ctx, job.ID)
		if err == nil { // refreshed above
			if known.State != domain.JobDone && known.State != domain.JobSkipped {
				uploads++
			}
			continue
		}
		if !errors.Is(err, domain.ErrJobNotFound) {
			return uploads, err
		}
		taken, err := takeUpload(ctx, own, mine, job)
		if err != nil {
			return uploads, err
		}
		if taken {
			uploads++
		}
	}
	return uploads, nil
}

// takeWarnings brings over what must not be done: the sites to leave alone and
// the uploads not to send.
func takeWarnings(ctx context.Context, own, other TransferStore) error {
	if err := takePauses(ctx, own, other); err != nil {
		return err
	}
	if err := takeRefusals(ctx, own, other); err != nil {
		return err
	}
	return takeCommandUploads(ctx, own, other)
}

func takeCommandUploads(ctx context.Context, own, other TransferStore) error {
	journals, err := other.CommandUploads(ctx)
	if err != nil {
		return err
	}
	for _, journal := range journals {
		if err := own.ImportCommandUpload(ctx, journal); err != nil {
			return err
		}
	}
	return nil
}

func takePauses(ctx context.Context, own, other TransferStore) error {
	pauses, err := other.SitePauses(ctx)
	if err != nil {
		return err
	}
	for _, pause := range pauses {
		if err := own.PauseSite(ctx, pause.Site, pause.Until); err != nil {
			return err
		}
	}
	return nil
}

func takeRefusals(ctx context.Context, own, other TransferStore) error {
	refusals, err := other.Refusals(ctx)
	if err != nil {
		return err
	}
	for _, refusal := range refusals {
		if err := own.ImportRefusal(ctx, refusal); err != nil {
			return err
		}
	}
	return nil
}

// refresh replaces a job of own by what became of it in the other queue.
func refresh(ctx context.Context, own, other TransferStore, job domain.Job) error {
	newer, err := other.Get(ctx, job.ID)
	if errors.Is(err, domain.ErrJobNotFound) || err == nil && !newer.UpdatedAt.After(job.UpdatedAt) {
		return nil
	}
	if err != nil {
		return err
	}
	return own.Import(ctx, released(newer))
}

// takeUpload imports a job that began an upload, unless own knows more about its
// video: that it is archived, or an upload of its own.
func takeUpload(ctx context.Context, own TransferStore, mine []domain.Job, job domain.Job) (bool, error) {
	finished, err := own.List(ctx, domain.JobFilter{States: []domain.JobState{domain.JobDone, domain.JobSkipped}, Query: job.URL}, domain.JobPage{})
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(finished, func(known domain.Job) bool { return known.URL == job.URL }) {
		return false, nil
	}
	for _, known := range mine {
		switch {
		case known.URL != job.URL || known.State == domain.JobFailed && !beganUpload(known) || known.State == domain.JobCancelled:
		case beganUpload(known):
			return false, nil
		default:
			if err := own.Cancel(ctx, known.ID); err != nil && !errors.Is(err, domain.ErrJobNotFound) {
				return false, fmt.Errorf("replace job %s: %w", known.ID, err)
			}
		}
	}
	return true, own.Import(ctx, released(job))
}

// released returns job as the queue of a computer that is gone would have left
// it: a worker there cannot go on with it.
func released(job domain.Job) domain.Job {
	switch job.State {
	case domain.JobLeased, domain.JobDownloading, domain.JobUploading, domain.JobVerifying:
		job.State, job.Attempts, job.NotBefore = domain.JobQueued, max(job.Attempts-1, 0), time.Time{}
	}
	job.LeaseOwner, job.LeaseExpires = "", time.Time{}
	return job
}
