package app

import (
	"context"
	"errors"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// visitFor opens the visit of one attempt: the site is asked on behalf of the
// owner of the job, whose login sessions may be used.
func (d *Dispatcher) visitFor(job domain.Job) *access.Visit {
	return d.Access.Visit(access.Visitor{
		Owner: domain.OwnerOf(job.UserID), Source: job.Options.Source,
		Session: job.Options.Session, BotChecked: job.Options.BotChecked,
		Seen: access.Seen{Audience: job.Options.SeenAudience, AgeLimit: job.Options.SeenAge},
	})
}

// rememberVisit stores in the job what its next attempt must know.
func rememberVisit(job *domain.Job, visit *access.Visit) {
	trace := visit.Trace()
	job.Options.Session, job.Options.BotChecked = trace.Session, trace.BotChecked
	job.Options.SeenAudience, job.Options.SeenAge = trace.Seen.Audience, trace.Seen.AgeLimit
}

// needsSession ends the run of a job that no login session of its user could
// help. It waits until the user adds one, or, when one that fits only rests,
// until that may be used again. Neither is a failed attempt.
func (d *Dispatcher) needsSession(ctx context.Context, job domain.Job, cause error) error {
	var needed *domain.SessionNeededError
	if errors.As(cause, &needed) && needed.RestsUntil.After(d.now()) {
		return d.deferJob(ctx, job, needed.RestsUntil)
	}
	job.State = domain.JobNeedsSession
	return d.complete(ctx, &job)
}
