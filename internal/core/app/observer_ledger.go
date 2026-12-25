package app

import (
	"slices"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	observerDay = 24 * time.Hour
	// observerRecheckFor is how long a video that is dealt with is still looked
	// at now and then, to notice that it was removed, restricted or released.
	observerRecheckFor = 30 * observerDay
	// observerRecordedState is stored for a recorded stream. Live jobs publish
	// public streams only.
	observerRecordedState = "public"
	// observerLoginState is stored for an archived video that only signed-in
	// users see.
	observerLoginState = "login"
	// observerOlderMark precedes the section of a video that only a backfill
	// asked for.
	observerOlderMark = "older-"
)

// The ledger has no column for the live status, for a next look or for the
// origin of a video. All follow from what is there: Availability holds the
// state, UpdatedAt the last look and CreatedAt the discovery, and the newest job
// for the video's address says what became of a stream. PublishedAt is known
// for a video that the feed has named. A video that the listing of a section
// named carries that section in the fragment of its stored YouTube address:
// watch?v=ID#playlists, or watch?v=ID#older-playlists when it was already there
// at the first listing. Requests and jobs never use that address; see
// channelScan.address.

// markListed adds the origin to the videos that a section of a channel listed.
func markListed(items []ports.ChannelFeedItem, section links.Section, older bool) []ports.ChannelFeedItem {
	if section == "" {
		return items
	}
	mark := "#" + string(section)
	if older {
		mark = "#" + observerOlderMark + string(section)
	}
	marked := slices.Clone(items)
	for i := range marked {
		marked[i].URL += mark
	}
	return marked
}

// listedIn returns the section whose listing named the video, or nothing for a
// video from the feed or from a source without sections.
func listedIn(channel domain.Channel, video domain.ChannelObservation) (section links.Section, older bool) {
	_, mark, listed := strings.Cut(video.URL, "#")
	if !listed || !channelIDURL(channel.ID) {
		return "", false
	}
	name, older := strings.CutPrefix(mark, observerOlderMark)
	return links.Section(name), older
}

// sectionOffers reports whether the settings still ask for a video because of
// the section that listed it: the section is selected and, for an older video,
// the backfill is on. A stream that is under way is not an older video.
func sectionOffers(channel domain.Channel, video domain.ChannelObservation) bool {
	section, older := listedIn(channel, video)
	underWay := streamVideo(video.Availability) || video.Availability == ports.ObservationPostLive
	return section != "" && sectionSelected(channel, section) &&
		(!older || channel.Options.Backfill || underWay)
}

// dormantVideo reports a video that waits for nothing but a change of the
// settings: a backfill was switched off or its section is no longer selected.
// It keeps its place in the ledger and costs no request.
func dormantVideo(channel domain.Channel, video domain.ChannelObservation) bool {
	if _, ok := TwitchLogin(channel); ok {
		return !twitchSelected(channel, video)
	}
	section, _ := listedIn(channel, video)
	return section != "" && video.PublishedAt.IsZero() && !sectionOffers(channel, video)
}

func channelSections(channel domain.Channel) []links.Section {
	sections := make([]links.Section, 0, len(channel.Options.Sections))
	for _, name := range channel.Options.Sections {
		if section, ok := links.ParseSection(name); ok {
			sections = append(sections, section)
		}
	}
	if len(sections) == 0 {
		return links.DefaultSections()
	}
	return sections
}

func sectionSelected(channel domain.Channel, section links.Section) bool {
	return slices.Contains(channelSections(channel), section)
}

func streamVideo(state string) bool {
	return state == ports.ObservationUpcoming || state == ports.ObservationLive
}

// waitingVideo reports a state in which a video still needs a job.
func waitingVideo(state string) bool {
	return state == ports.ObservationPending || state == ports.ObservationOverLimit
}

// openVideo reports a state without a final decision.
func openVideo(state string) bool {
	return waitingVideo(state) || state == ports.ObservationPostLive || streamVideo(state)
}

// restrictedVideo reports a video that is known but not public.
func restrictedVideo(state string) bool {
	switch state {
	case "subscriber_only", "premium_only", "needs_auth", "private", ports.ObservationUnavailable:
		return true
	default:
		return false
	}
}

func observedJobRunning(job domain.Job) bool {
	switch job.State {
	case domain.JobLeased, domain.JobDownloading, domain.JobUploading, domain.JobVerifying:
		return true
	default:
		return false
	}
}

func observedJobUnfinished(job domain.Job) bool {
	return observedJobAtWork(job) || job.State == domain.JobBlocked || job.State == domain.JobNeedsSession
}

// observedJobAtWork reports a job that runs or will run by itself.
func observedJobAtWork(job domain.Job) bool {
	return observedJobRunning(job) || job.State == domain.JobQueued
}

// nextVideoLook returns when a video is worth another request; ok is false when it
// never is. The waits grow with the age the video had at the last look, so a
// video that keeps failing costs less and less.
func nextVideoLook(video domain.ChannelObservation, job domain.Job) (at time.Time, ok bool) {
	age := video.UpdatedAt.Sub(video.CreatedAt)
	var wait time.Duration
	switch state := video.Availability; {
	case state == ports.ObservationUnselected, state == ports.ObservationOlder:
		return time.Time{}, false
	case state == ports.ObservationPending:
		wait = min(age/2, observerDay)
	case state == ports.ObservationPostLive:
		wait = openVideoWait(time.Hour, age)
	case streamVideo(state) && job.State == domain.JobQueued && job.NotBefore.After(video.UpdatedAt):
		// A scheduled stream: the start may move, more likely so when it is near.
		wait = boundedWait(job.NotBefore.Sub(video.UpdatedAt)/2, 30*time.Minute, 12*time.Hour)
	case state == ports.ObservationOverLimit:
		wait = boundedWait(age, observerDay, 7*observerDay)
	case streamVideo(state):
		wait = openVideoWait(30*time.Minute, age)
	case restrictedVideo(state):
		wait = boundedWait(age, 6*time.Hour, 7*observerDay)
	default:
		wait = boundedWait(age, observerDay, 7*observerDay)
	}
	return video.UpdatedAt.Add(wait), true
}

// openVideoWait slows down for streams that stay open for more than a week, such as
// a broadcast that never ends.
func openVideoWait(wait, age time.Duration) time.Duration {
	if age > 7*observerDay {
		return observerDay
	}
	return wait
}

func boundedWait(wait, shortest, longest time.Duration) time.Duration {
	return min(max(wait, shortest), longest)
}

// sortVideosByUrgency puts running and scheduled streams first, then new uploads,
// also those that were not public yet, then the backlog, then the repeated looks
// at videos that are dealt with.
func sortVideosByUrgency(videos []domain.ChannelObservation) {
	rank := func(video domain.ChannelObservation) int {
		switch {
		case streamVideo(video.Availability), video.Availability == ports.ObservationPostLive:
			return 0
		case video.Availability != ports.ObservationPending && !restrictedVideo(video.Availability):
			return 3
		case !video.PublishedAt.IsZero():
			return 1
		case video.Availability == ports.ObservationPending:
			return 2
		default:
			return 3
		}
	}
	slices.SortStableFunc(videos, func(a, b domain.ChannelObservation) int { return rank(a) - rank(b) })
}
