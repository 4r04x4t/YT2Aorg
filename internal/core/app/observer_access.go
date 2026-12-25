package app

import (
	"context"
	"errors"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// visitVideo asks the site for a video, with a login session of the channel's
// owner where one is needed and wanted. It returns the metadata also of a video
// that may not be archived, so that the ledger knows its state. A video that
// waits for a session, or whose existence is all the site admits, is an error;
// see channelScan.probeFailed.
func (s *channelScan) visitVideo(ctx context.Context, id, url string) (domain.Info, error) {
	o := s.observer
	found, err := o.Access.Visit(access.Visitor{
		Owner: domain.OwnerOf(s.channel.UserID), Source: s.channel.ID,
	}).Look(ctx, url, o.Fetch, o.Resolver.Probe)
	if err != nil && (found.Info.ID == "" || errors.Is(err, domain.ErrSessionNeeded)) {
		return domain.Info{}, err
	}
	s.mayArchive[id] = err == nil
	if err != nil && found.Info.Availability == "" {
		// The site does not say it, but it was found out.
		found.Info.Availability = found.Decision.Audience.String()
	}
	return found.Info, nil
}

// closed reports that the site shows a video only to some, and that nobody has
// chosen to archive such videos of this channel.
func (s *channelScan) closed(video domain.ChannelObservation, info domain.Info) bool {
	return restrictedVideo(info.Availability) && !s.mayArchive[video.VideoID]
}

// dealtWith is the state of a video that needs no job any more. One that only some
// can see, but this channel archives, does not count as restricted: it would be
// looked at again and again.
func (s *channelScan) dealtWith(video domain.ChannelObservation, info domain.Info) string {
	if restrictedVideo(info.Availability) && s.mayArchive[video.VideoID] {
		return observerLoginState
	}
	return info.Availability
}

// reachableSince returns when a session or a choice was last changed that may
// open videos of the channel. Closed videos that were looked at before then are
// due again. A problem with the lookup only means that they wait longer.
func (s *channelScan) reachableSince(ctx context.Context) time.Time {
	at, err := s.observer.Access.ChangedAt(ctx, domain.OwnerOf(s.channel.UserID), s.channel.URL)
	if err != nil && s.observer.OnErr != nil {
		s.observer.OnErr(err)
	}
	return at
}
