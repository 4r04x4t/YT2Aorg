package app

import (
	"context"
	"slices"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// uploadPendingKind is the error kind of a job that waits for archive.org to
// process what an earlier attempt sent.
const uploadPendingKind = "upload_pending"

// uploadProof gives a run the job's evidence for the item it creates. save
// stores a change of the job under the job's lease, so it fails as soon as
// another worker owns the job, and then no further file is sent.
func (d *Dispatcher) uploadProof(job domain.Job, save func(context.Context, domain.UploadJournal) error) *UploadProof {
	proof := &UploadProof{OwnItem: job.Options.OwnItem, Unfinished: job.Options.Unfinished, Resend: job.Options.Resend, Save: save, Now: d.now}
	if job.Options.Upload != nil {
		proof.Journal = *job.Options.Upload
	}
	return proof
}

// beginJournal notes in a job that starts for the first time that it has sent
// nothing yet. Then an item that appears later is somebody else's.
func beginJournal(job *domain.Job) {
	if job.Kind != domain.JobLive && job.Options.Upload == nil && job.Identifier == "" {
		job.Options.Upload = &domain.UploadJournal{}
	}
}

// hasItem reports a job that has begun an item, or completes one that the user named.
func hasItem(job domain.Job) bool {
	return job.Options.Upload != nil && job.Options.Upload.Identifier != "" || job.Options.OwnItem != ""
}

// unverifiedItem is the item that an earlier attempt may have created without a
// record of it, or "".
func unverifiedItem(job domain.Job) string {
	if job.Options.Upload != nil && job.Options.Upload.Identifier == "" {
		return ""
	}
	return job.Identifier
}

// movedOn reports that the archive has confirmed a video or audio file for the first
// time. Side files do not count: every attempt sends them again until the video is
// there, so a job that never gets the video through would never end. After the last
// file there is nothing left to try.
func movedOn(before *domain.UploadJournal, now domain.UploadJournal) bool {
	if now.Delivered() {
		return false
	}
	return slices.ContainsFunc(now.Files, func(file domain.SentFile) bool {
		if !file.Accepted || !domain.IsMediaFile(file.Name) {
			return false
		}
		return before == nil || !slices.ContainsFunc(before.Files, func(old domain.SentFile) bool {
			return old.Accepted && old.Name == file.Name
		})
	})
}

// uploadDelivered reports whether archive.org has accepted everything the job
// sent, or at least got it. Such a job only has to look at its item, so it gets one more run after
// its last attempt was cut off. It cannot repeat that forever: a run that has to
// send something again starts a new upload.
func uploadDelivered(job domain.Job) bool {
	return job.Options.Upload != nil && job.Options.Upload.SentWhole()
}

// awaitArchive puts a job back into the queue until archive.org may have
// processed what an earlier attempt sent. That is not a failed attempt;
// UploadProof limits the time.
func (d *Dispatcher) awaitArchive(ctx context.Context, job domain.Job, result Result, retryAt time.Time) error {
	job.Identifier = first(result.Identifier, job.Identifier)
	job.ErrorKind = uploadPendingKind
	job.ErrorMessage = safeJobError(job, result.Err, d.RuntimeFetch)
	return d.deferJob(ctx, job, retryAt)
}

// keepUploadProof returns options with the evidence of the options they
// replace. Whoever changes a job's options does not know about its uploads.
func keepUploadProof(options, replaced domain.JobOptions) domain.JobOptions {
	options.Upload, options.OwnItem = replaced.Upload, replaced.OwnItem
	options.Resend, options.Unfinished = replaced.Resend, replaced.Unfinished
	return options
}
