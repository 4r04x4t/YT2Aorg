package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	defaultPendingPreviews = 5
	defaultQueuedJobs      = 100
	defaultEntriesPerLink  = 50
	defaultLookups         = 2
	defaultLookupTimeout   = 30 * time.Second
	defaultPreviewTTL      = 15 * time.Minute
)

var (
	// ErrNotReady reports a server whose setup is not complete, so that it cannot
	// look up links yet.
	ErrNotReady = errors.New("the server is not set up yet")
	// ErrPreviewLimit reports a user who has as many open previews as allowed.
	ErrPreviewLimit = errors.New("too many open previews")
	// ErrPreviewExpired reports a preview that does not exist any more, never
	// existed, or belongs to somebody else.
	ErrPreviewExpired = errors.New("the preview has expired")
	// ErrPreviewFinished reports a preview that was archived or discarded.
	ErrPreviewFinished = errors.New("the preview was already used")
	// ErrPreviewBusy reports a preview that is being archived right now.
	ErrPreviewBusy = errors.New("the preview is being archived")
	// ErrQueueLimit reports a user who has as many unfinished jobs as allowed.
	ErrQueueLimit = errors.New("too many unfinished jobs")
	// ErrCollectionInvalid reports a name that cannot be a collection.
	ErrCollectionInvalid = errors.New("this cannot be the name of a collection")
)

// LinkPolicy validates one link before anything asks its site.
type LinkPolicy interface {
	Validate(ctx context.Context, url string, admin bool) error
}

// IntakeLimits bound what one user, and all users together, may ask of the
// server. Zero values select the defaults.
type IntakeLimits struct {
	// Previews and QueuedJobs are the open previews and unfinished jobs per user.
	Previews, QueuedJobs int
	// EntriesPerLink bounds the videos behind one link.
	EntriesPerLink int
	// Lookups run at the same time for all users together.
	Lookups int
	// LookupTimeout bounds one lookup, PreviewTTL the life of a preview.
	LookupTimeout, PreviewTTL time.Duration
}

// withDefaults replaces every limit that is not positive.
func (l IntakeLimits) withDefaults() IntakeLimits {
	number := func(value, fallback int) int {
		if value > 0 {
			return value
		}
		return fallback
	}
	return IntakeLimits{
		Previews:       number(l.Previews, defaultPendingPreviews),
		QueuedJobs:     number(l.QueuedJobs, defaultQueuedJobs),
		EntriesPerLink: number(l.EntriesPerLink, defaultEntriesPerLink),
		Lookups:        number(l.Lookups, defaultLookups),
		LookupTimeout:  positiveOr(l.LookupTimeout, defaultLookupTimeout),
		PreviewTTL:     positiveOr(l.PreviewTTL, defaultPreviewTTL),
	}
}

// Intake turns links into previews and previews into jobs. The bot and the web
// interface share one, so that together they stay within the limits.
type Intake struct {
	Store    ports.JobStore
	Resolver ports.Resolver
	// Policy checks links; nil allows every link.
	Policy LinkPolicy
	// Archived finds the videos that archive.org has already, without a request to
	// their site.
	Archived ArchivedVideos
	// Access uses the login sessions of the actor for lookups, and tells what a job
	// will do with a video that is not for everybody. nil knows no sessions.
	Access *access.Guard
	// Listings lets one channel or playlist be read at a time; nil sets no limit.
	Listings ListingGate
	// Defaults are the options of new jobs.
	Defaults domain.JobOptions
	Limits   IntakeLimits
	// CanLookUp is false while the program that looks up links is missing; nil
	// means that it is there.
	CanLookUp func() bool
	// Routes, when set, tells after a bot check whether another route is left.
	Routes SiteRoutes
	Now    func() time.Time

	once  sync.Once
	slots chan struct{}

	// queueMu makes counting a user's jobs and adding new ones one step.
	queueMu sync.Mutex

	mu       sync.Mutex
	previews map[string]*Preview
	// finished holds the tokens of previews that were archived or discarded, so
	// that a second click is not told that the preview expired.
	finished     map[string]time.Time
	reservations map[int64]int
}

// Ready reports whether links can be looked up.
func (i *Intake) Ready() bool { return i.CanLookUp == nil || i.CanLookUp() }

// Bounds returns the limits in force.
func (i *Intake) Bounds() IntakeLimits { return i.Limits.withDefaults() }

// ReserveLookup waits for one of the lookup places that all users share.
func (i *Intake) ReserveLookup(ctx context.Context) (release func(), err error) {
	i.once.Do(func() { i.slots = make(chan struct{}, i.Bounds().Lookups) })
	select {
	case i.slots <- struct{}{}:
		return func() { <-i.slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// checkLink applies the link policy.
func (i *Intake) checkLink(ctx context.Context, actor Actor, url string) error {
	if i.Policy == nil {
		return nil
	}
	return i.Policy.Validate(ctx, url, actor.Admin())
}

func (i *Intake) now() time.Time {
	if i.Now != nil {
		return i.Now().UTC()
	}
	return time.Now().UTC()
}

func cloneJobOptions(options domain.JobOptions) domain.JobOptions {
	options.Meta = cloneJobMetadata(options.Meta)
	return options
}

// ValidCollection reports whether name can be the identifier of an Internet
// Archive collection.
func ValidCollection(name string) bool { return validChannelCollection(name) == nil }
