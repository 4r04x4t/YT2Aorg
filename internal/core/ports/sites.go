package ports

import (
	"context"
	"time"
)

// SiteResumeStore ends the pauses that follow a bot check before their time.
type SiteResumeStore interface {
	SitePauseStore
	// ResumeSite ends the pause of a site now. EndSitePause still tells one caller
	// about it, as at the end of every pause.
	ResumeSite(ctx context.Context, site string) error
	// StartWaitingJobs makes the waiting jobs whose link matches runnable now,
	// when a bot check is what they wait for. It returns their IDs.
	StartWaitingJobs(ctx context.Context, now time.Time, match func(url string) bool) ([]string, error)
}
