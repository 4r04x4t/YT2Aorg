package app

import (
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

// Broadcast is what a lookup told about the stream behind a video, on a site that
// keeps its streams as videos for some time.
type Broadcast struct {
	// AwaitsEnd marks a stream that still runs and that the site keeps as a video.
	// The job archives all of it after the end.
	AwaitsEnd bool
	// FromNow marks a stream that runs and of which the site keeps no video. Only
	// what comes now can be recorded.
	FromNow bool
	// Began is when the stream began; zero when it is unknown, and for a video that
	// the site does not delete by itself.
	Began time.Time
}

func broadcastOf(info domain.Info) Broadcast {
	running := info.LiveStatus == "is_live"
	if running && twitch.IsStream(info) {
		return Broadcast{FromNow: true, Began: twitch.BroadcastOfInfo(info).StartedAt}
	}
	return Broadcast{AwaitsEnd: running && info.KeptBySite, Began: BroadcastStart(info)}
}

// BroadcastStartOf returns when the stream behind an entry of the preview began,
// and the zero time for all that is not a past broadcast.
func (p *Preview) BroadcastStartOf(entry ports.Entry) time.Time {
	video := p.Videos[entry.URL]
	switch {
	case video.Kind == domain.JobLive || entry.Kind == domain.JobLive:
		return time.Time{}
	case !video.Began.IsZero():
		return video.Began
	default:
		return entry.StartedAt
	}
}

// Deletion says when the site deletes the oldest past broadcast of a preview that is
// not archived yet, and when that one began. The archived ones still tell how long the
// channel keeps them. The deletion is zero when nothing is deleted.
func (p *Preview) Deletion(now time.Time) (oldest time.Time, deletion twitch.Deletion) {
	var shown time.Time
	for _, entry := range p.Entries {
		began := p.BroadcastStartOf(entry)
		if began.IsZero() || entry.Running || p.Videos[entry.URL].AwaitsEnd {
			continue
		}
		if shown.IsZero() || began.Before(shown) {
			shown = began
		}
		if !p.Archived.Has(entry.URL) && (oldest.IsZero() || began.Before(oldest)) {
			oldest = began
		}
	}
	return oldest, twitch.DeletionOf(oldest, shown, now)
}

// NobodyKeeps reports that a preview leads to something that its site deletes and
// that the chosen collection does not keep either.
func (p *Preview) NobodyKeeps(collection string) bool {
	var addresses []string
	for _, entry := range p.Entries {
		if !p.Archived.Has(entry.URL) {
			addresses = append(addresses, entry.URL)
		}
	}
	return NobodyKeeps(collection, addresses...)
}
