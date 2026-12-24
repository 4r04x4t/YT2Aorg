package app

import (
	"context"
	"errors"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// noteExtras records with a finished job what was archived next to its video,
// and what is missing.
func (d *Dispatcher) noteExtras(job *domain.Job, result Result) {
	job.Extras = result.Extras
	var gaps []error
	for _, warning := range result.Warnings {
		var extra *ExtraWarning
		if !errors.As(warning, &extra) || !extra.minor() {
			gaps = append(gaps, warning)
		}
	}
	if len(gaps) == 0 {
		return
	}
	job.ErrorKind = ExtrasIncompleteKind
	job.ErrorMessage = safeJobError(*job, errors.Join(gaps...), d.RuntimeFetch)
}

// pauseAfterExtras pauses the site when it asked for a bot check while the
// extras were fetched. The job itself goes on: its video is downloaded.
func (d *Dispatcher) pauseAfterExtras(ctx context.Context, job domain.Job, result Result) {
	if result.botChecked() && !errors.Is(result.Err, domain.ErrBotCheck) {
		d.pauseSite(ctx, job.URL, d.botCheckRetryAt(1))
	}
}
