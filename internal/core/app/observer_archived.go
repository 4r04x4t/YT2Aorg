package app

import (
	"context"
	"fmt"
	"maps"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// observerSearchVideos is how many waiting videos are looked for together.
	observerSearchVideos = 100
	// observerSearchAgain is when the archive is asked again about a video that
	// still waits, for example because of a daily limit. Its job asks anyway.
	observerSearchAgain = observerDay
	// observerSearchTimeout bounds one search with its follow-up questions.
	observerSearchTimeout = 5 * time.Minute
	// observerLookTime ends the looks of one check, so that the pauses between them
	// do not keep the other channels waiting.
	observerLookTime = 30 * time.Minute

	// observerUnasked is stored for a video that was dealt with without asking its
	// site: nobody knows its availability.
	observerUnasked = ""
)

// settleArchived ends the look at the first of videos when archive.org has it. The
// site is not asked, so neither its pauses nor the daily limits matter. The videos
// that come next are looked for at the same time.
func (s *channelScan) settleArchived(ctx context.Context, videos []domain.ChannelObservation) (settled bool, err error) {
	video := videos[0]
	if s.observer.Archived.Archive == nil || !waitingVideo(video.Availability) {
		return false, nil
	}
	if !s.searched[video.VideoID] {
		err = s.searchArchive(ctx, videos)
	}
	if !s.held[video.VideoID] || s.stop {
		return false, err
	}
	s.skip(video)
	return true, s.record(ctx, video, observerUnasked)
}

// searchArchive looks for the waiting videos at the front of videos.
func (s *channelScan) searchArchive(ctx context.Context, videos []domain.ChannelObservation) error {
	now := s.observer.now()
	s.observer.forgetSearches(now)
	var wanted []domain.ChannelObservation
	var entries []ports.Entry
	for _, video := range videos {
		if len(wanted) == observerSearchVideos {
			break
		}
		if !waitingVideo(video.Availability) || s.searched[video.VideoID] || s.looked[video.VideoID] || dormantVideo(s.channel, video) {
			continue
		}
		s.searched[video.VideoID] = true
		if _, recently := s.observer.searchedAt[s.address(video)]; recently {
			continue
		}
		wanted = append(wanted, video)
		entries = append(entries, ports.Entry{ID: video.VideoID, URL: s.address(video), Title: video.Title})
	}
	if len(wanted) == 0 {
		return nil
	}
	items, err := observerRequest(ctx, observerSearchTimeout, func(ctx context.Context) (map[int]domain.ExistingItem, error) {
		return s.observer.Archived.Among(ctx, entries)
	})
	for i, video := range wanted {
		if _, archived := items[i]; archived {
			s.held[video.VideoID] = true
		} else if err == nil {
			s.observer.searchedAt[s.address(video)] = now
		}
	}
	if ctx.Err() != nil {
		s.stop = true
		return nil
	}
	if err != nil {
		return fmt.Errorf("look for archived videos: %w", err)
	}
	return nil
}

// forgetSearches drops the answers that are too old. All of them are lost with the
// process, which costs a few more searches.
func (o *Observer) forgetSearches(now time.Time) {
	if o.searchedAt == nil {
		o.searchedAt = make(map[string]time.Time)
	}
	maps.DeleteFunc(o.searchedAt, func(_ string, at time.Time) bool { return now.Sub(at) >= observerSearchAgain })
}

// pause keeps the distance between two videos before a look at the next one, which
// the downloads of the same site keep as well. It returns false when the scan has
// to end.
func (s *channelScan) pause(ctx context.Context, url string) bool {
	o := s.observer
	if o.Pacer == nil || o.Pause == nil {
		return true
	}
	if o.now().Sub(s.began) >= observerLookTime {
		s.more = true
		return false
	}
	if err := o.Pacer.wait(ctx, siteKey(url), o.Pause); err != nil {
		s.stop = true
		return false
	}
	return true
}
