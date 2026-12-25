package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

var (
	// ErrListingTimeout reports a channel or playlist that was not read completely. A
	// large one takes minutes, because the site delivers it page by page.
	ErrListingTimeout = fmt.Errorf("the channel or list was not read in time: %w", context.DeadlineExceeded)
	// ErrListingBusy reports that another channel is being read for a long time.
	ErrListingBusy = errors.New("another channel or list is being read")
)

// ListingGate lets one long listing be read at a time. The ChannelManager is one, so
// that links and new channels take turns.
type ListingGate interface {
	ReserveLookup(ctx context.Context) (release func(), err error)
}

// IsListing reports a link to a channel or a playlist, which can hold thousands of
// videos.
func IsListing(target links.Target) bool {
	return target.Kind == links.KindChannel || target.Kind == links.KindPlaylist
}

// listingTime is how long the listing of target may take. A channel gets the time that
// adding it would get, unless that kept every other link waiting.
func (i *Intake) listingTime(target links.Target) time.Duration {
	bounds := i.Bounds()
	if IsListing(target) && bounds.Lookups > 1 {
		return channelLookupFactor * bounds.LookupTimeout
	}
	return bounds.LookupTimeout
}

// reserveListing lets one channel or playlist be read at a time, so that the links to
// single videos are still answered meanwhile.
func (i *Intake) reserveListing(ctx context.Context, target links.Target) (release func(), err error) {
	if !IsListing(target) || i.Listings == nil {
		return func() {}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, i.Bounds().LookupTimeout)
	defer cancel()
	release, err = i.Listings.ReserveLookup(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, ErrListingBusy
	}
	return release, err
}

// list lists the videos behind target, which does not name a single video: that
// one needs no listing, which would only be a second request for its page.
func (i *Intake) list(ctx context.Context, actor Actor, target links.Target) (resolvedLink, error) {
	listCtx, cancel := context.WithTimeout(ctx, i.listingTime(target))
	defer cancel()
	if err := i.checkLink(listCtx, actor, target.Canonical); err != nil {
		return resolvedLink{}, err
	}
	entries, err := i.resolverFor(actor).Entries(listCtx, target.Canonical, i.Defaults.Fetch)
	if err != nil && IsListing(target) && listCtx.Err() != nil && ctx.Err() == nil {
		return resolvedLink{}, ErrListingTimeout
	}
	if video := i.notStarted(err); video != nil {
		return resolvedLink{entries: []ports.Entry{{URL: target.Canonical}}, lookedUp: target.Canonical, video: video}, nil
	}
	switch {
	case err != nil:
		return resolvedLink{}, err
	case len(entries) == 0:
		return resolvedLink{}, errors.New("no videos found")
	}
	entries = append([]ports.Entry(nil), entries...)
	for at, entry := range entries {
		// Every form of a link, such as /shorts/, must find the same job.
		if canonical, ok := links.SingleVideo(entry.URL); ok {
			entries[at].URL = canonical
		}
	}
	return resolvedLink{entries: entries}, nil
}

// runningStreams describes the listed streams that still run. When the list does
// not say what to do with one, only a look at its video tells whether the job
// waits for the end or records it. A channel has at most one of them.
func (i *Intake) runningStreams(ctx context.Context, actor Actor, entries []ports.Entry) map[string]VideoState {
	states := make(map[string]VideoState)
	for _, entry := range entries {
		switch {
		case !entry.Running:
		case entry.Kind == domain.JobLive:
			target, _ := links.Twitch(entry.URL)
			states[entry.URL] = VideoState{Kind: domain.JobLive, Broadcast: Broadcast{
				FromNow: target.Kind == links.TwitchStream, Began: entry.StartedAt,
			}}
		default:
			state := VideoState{Kind: domain.JobVideo, Broadcast: Broadcast{AwaitsEnd: true}}
			if info, err := i.resolverFor(actor).Probe(ctx, entry.URL, i.Defaults.Fetch); err == nil {
				if note, err := i.accessNote(ctx, actor, entry.URL, info, nil); err == nil {
					state = i.stateOf(info, note)
				}
			}
			states[entry.URL] = state
		}
	}
	return states
}
