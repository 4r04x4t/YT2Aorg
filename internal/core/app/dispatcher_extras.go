package app

import (
	"context"
	"errors"
	"slices"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// RecordingIncompleteKind is the ErrorKind of a finished job whose recording lacks
// the end of the stream.
const RecordingIncompleteKind = "recording_incomplete"

// noteExtras records with a finished job what was archived next to its video,
// and what is missing.
func (d *Dispatcher) noteExtras(job *domain.Job, result Result) {
	job.Extras, job.ExtrasNoted = result.Extras, true
	if gaps := result.missingExtras(); gaps != nil {
		job.ErrorKind = ExtrasIncompleteKind
		if errors.Is(gaps, ErrLiveEndMissed) {
			job.ErrorKind = RecordingIncompleteKind
		}
		job.ErrorMessage = safeJobError(*job, gaps, d.RuntimeFetch)
	}
}

// missingExtras joins the warnings that are worth a look at the job, or returns
// nil.
func (r *Result) missingExtras() error {
	return errors.Join(slices.DeleteFunc(slices.Clone(r.Warnings), func(warning error) bool {
		var extra *ExtraWarning
		return errors.As(warning, &extra) && extra.minor()
	})...)
}

// pauseAfterExtras pauses the site when it asked for a bot check while the
// extras were fetched. The job itself goes on: its video is downloaded.
func (d *Dispatcher) pauseAfterExtras(ctx context.Context, job domain.Job, result Result) {
	if result.botChecked() && !errors.Is(result.Err, domain.ErrBotCheck) {
		until, free := afterBotCheck(ctx, d.Routes, job.Options.Fetch.Route, job.URL, d.botCheckRetryAt(job.URL, 1))
		if !free {
			d.pauseSite(ctx, job.URL, until)
		}
	}
}
