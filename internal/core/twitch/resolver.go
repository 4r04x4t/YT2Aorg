package twitch

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	statusLive     = "is_live"
	statusPostLive = "post_live"
	statusWasLive  = "was_live"
	// forSubscribers is yt-dlp's availability of a video that needs a paid login, and
	// forEverybody that of one that needs none. yt-dlp says neither for Twitch.
	forSubscribers = "subscriber_only"
	forEverybody   = "public"

	// newestLooked is how many of the newest past broadcasts are compared with a
	// stream that is being recorded.
	newestLooked = 5
	// sameStart is how far apart a stream and its past broadcast may be dated.
	sameStart = 5 * time.Minute
)

// Site is what the resolver asks: yt-dlp, which lists the newest videos first.
type Site interface {
	ports.Resolver
	// EntriesUpTo returns only the first n entries of a listing.
	EntriesUpTo(ctx context.Context, url string, opts domain.FetchOptions, n int) ([]ports.Entry, error)
}

// Resolver finds out for Twitch what yt-dlp does not tell: whether a running
// stream is kept as a past broadcast, which is then archived after the end, or
// has to be recorded. Links to other sites are passed on unchanged.
//
// Twitch is asked without the user's login. Only a single video that Twitch
// refuses to everybody else is asked for again with it, and is then marked as
// one for subscribers. Everything else is marked as public, because everybody gets
// it. A stream that is only for subscribers is never recorded.
type Resolver struct {
	Site Site
	// RecordRunning says that running streams are recorded even when Twitch
	// keeps them.
	RecordRunning bool
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
}

var _ ports.Resolver = Resolver{}

// Entries implements ports.Resolver. Past broadcasts come oldest first, because
// Twitch deletes them in that order.
func (r Resolver) Entries(ctx context.Context, url string, opts domain.FetchOptions) ([]ports.Entry, error) {
	target, ok := links.Twitch(url)
	if !ok {
		return r.Site.Entries(ctx, url, opts)
	}
	given := opts
	opts = withoutLogin(opts)
	if entry, single := entryOf(target); single {
		return []ports.Entry{entry}, nil
	}
	switch {
	case target.Kind == links.TwitchStream:
		return []ports.Entry{directEntry(target.Login, target.ID)}, nil
	case target.Section == links.TwitchBroadcasts:
		entries, err := r.broadcasts(ctx, target.Login, opts)
		slices.Reverse(entries)
		return entries, err
	case target.Section == links.TwitchLive:
		entries, err := r.live(ctx, target.Login, opts)
		return entries, loginUnused(given, err)
	case isChannel(target):
		return r.channel(ctx, target.Login, opts)
	}
	entries, err := r.Site.Entries(ctx, target.Canonical, opts)
	for i := range entries {
		// The picture of a highlight tells about the stream that it was cut from.
		entries[i].Running, entries[i].StreamID, entries[i].StartedAt = false, "", time.Time{}
	}
	return entries, err
}

// KnownVideo returns the entry of a link that names one video or clip of Twitch.
// Nobody has to be asked for it.
func KnownVideo(url string) (ports.Entry, bool) {
	target, _ := links.Twitch(url)
	return entryOf(target)
}

func entryOf(target links.TwitchTarget) (ports.Entry, bool) {
	switch target.Kind {
	case links.TwitchVideo:
		return ports.Entry{ID: "v" + target.ID, Extractor: ExtractorVideo, URL: target.Canonical}, true
	case links.TwitchClip:
		return ports.Entry{ID: target.ID, Extractor: ExtractorClip, URL: target.Canonical}, true
	default:
		return ports.Entry{}, false
	}
}

// Probe implements ports.Resolver. A link to a channel stands for the stream that
// runs there now; domain.ErrNotLive means that there is none.
func (r Resolver) Probe(ctx context.Context, url string, opts domain.FetchOptions) (domain.Info, error) {
	target, ok := links.Twitch(url)
	switch {
	case !ok:
		return r.Site.Probe(ctx, url, opts)
	case target.Kind == links.TwitchVideo, target.Kind == links.TwitchClip:
		info, login, err := WithLoginIfNeeded(opts, func(opts domain.FetchOptions) (domain.Info, error) {
			return r.Site.Probe(ctx, target.Canonical, opts)
		})
		if err != nil {
			return domain.Info{}, err
		}
		return r.Describe(ctx, info, login, opts), nil
	case target.Kind == links.TwitchStream:
		info, err := r.stream(ctx, target, withoutLogin(opts))
		return info, loginUnused(opts, err)
	case isChannel(target), target.Section == links.TwitchLive:
		newest, err := r.Site.EntriesUpTo(ctx, archivesOf(target.Login), withoutLogin(opts), 1)
		if err != nil {
			return domain.Info{}, err
		}
		now, err := r.runsNow(ctx, target.Login, newest, withoutLogin(opts))
		return now.info, loginUnused(opts, err)
	}
	return domain.Info{}, fmt.Errorf("%w: %s is a list, not a single video", domain.ErrUnsupportedURL, url)
}

// WithLoginIfNeeded fetches without the user's login first, and with it only
// when Twitch wants a subscriber. login reports that it was needed: what was
// fetched is not public then. An expired login never gets in the way of a
// public video like this.
func WithLoginIfNeeded[T any](opts domain.FetchOptions, fetch func(domain.FetchOptions) (T, error)) (result T, login bool, err error) {
	result, err = fetch(withoutLogin(opts))
	if !hasLogin(opts) || !errors.Is(err, domain.ErrMembersOnly) {
		return result, false, err
	}
	result, err = fetch(opts)
	return result, true, err
}

func hasLogin(opts domain.FetchOptions) bool { return opts.CookiesFile != "" || !opts.Session.IsZero() }

func withoutLogin(opts domain.FetchOptions) domain.FetchOptions {
	opts.CookiesFile, opts.Session = "", domain.SessionRef{}
	return opts
}

// loginUnused adds to the refusal of a stream that the login was not used, so that
// nobody takes the login for one that Twitch refused.
func loginUnused(opts domain.FetchOptions, err error) error {
	if hasLogin(opts) && errors.Is(err, domain.ErrMembersOnly) {
		return fmt.Errorf("%w: %w", domain.ErrLoginUnused, err)
	}
	return err
}

// Describe completes the metadata of a video or clip as yt-dlp returned it. login
// reports that it was fetched with the user's login. Metadata of other sites
// stays as it is.
func (r Resolver) Describe(ctx context.Context, info domain.Info, login bool, opts domain.FetchOptions) domain.Info {
	if !FromHere(info.Extractor) || IsStream(info) {
		return info
	}
	info.Availability = forEverybody
	if login {
		info.Availability = forSubscribers
	}
	if target, ok := links.Twitch(info.WebpageURL); ok {
		info.WebpageURL, info.OriginalURL = target.Canonical, target.Canonical
	}
	if IsVideo(info) {
		info = r.state(ctx, info, nil, opts)
	}
	return info
}

// state decides whether a video is complete. running is the stream that runs
// now and that the video is known to be a copy of, or nil. The list of the pieces
// is read only when the times leave it open.
func (r Resolver) state(ctx context.Context, info domain.Info, running *domain.Info, opts domain.FetchOptions) domain.Info {
	broadcast := BroadcastOfInfo(info)
	live := info.LiveStatus == statusLive
	if live {
		info.Title = PlainTitle(info)
	}
	if running != nil {
		broadcast.StreamID, broadcast.StartedAt = running.ID, time.Unix(running.ReleaseTimestamp, 0)
	}
	info.StreamID = broadcast.StreamID
	growing := r.growing(broadcast.StartedAt, info, live)
	switch {
	case running != nil, live && growing:
		info.LiveStatus, info.IsLive, info.KeptBySite = statusLive, true, !r.RecordRunning
	case growing && broadcast.StreamID != "", r.unfinished(ctx, info, broadcast, opts):
		// The end is so close that Twitch may not have written it yet, or a stream
		// that lost its connection for a while goes on. It is asked again later.
		info.LiveStatus, info.IsLive = statusPostLive, false
	case live: // only the preview picture is missing
		info.LiveStatus, info.IsLive, info.WasLive = statusWasLive, false, true
	default:
		return info
	}
	if !broadcast.StartedAt.IsZero() {
		info.ReleaseTimestamp = broadcast.StartedAt.Unix()
	}
	return info
}

// unfinished reports whether more pieces of a broadcast may come although start
// and length say that it ended a while ago: each loss of the connection makes a
// broadcast shorter than the time that has passed.
func (r Resolver) unfinished(ctx context.Context, info domain.Info, broadcast Broadcast, opts domain.FetchOptions) bool {
	live := info.LiveStatus == statusLive
	if !r.mayRun(broadcast.StartedAt) || !live && broadcast.StreamID == "" {
		return false
	}
	if list := r.list(ctx, info, opts); list != nil {
		return !list.Ended
	}
	return live // without an answer, yt-dlp's word counts
}

// growing reports whether the broadcast may still be written. One that has just
// begun has no length yet.
func (r Resolver) growing(started time.Time, info domain.Info, live bool) bool {
	length := time.Duration(info.Duration * float64(time.Second))
	if live && length == 0 {
		length = time.Nanosecond
	}
	return StillGrowing(started, length, r.now())
}

// startedAt is when yt-dlp appended the current time to the title.
var startedAt = regexp.MustCompile(` \d{4}-\d{2}-\d{2} \d{2}:\d{2}$`)

// PlainTitle returns the title that the streamer gave. yt-dlp appends the time of
// the request to the title of everything that runs, and calls a direct stream
// by the name of its channel.
func PlainTitle(info domain.Info) string {
	if IsStream(info) && info.Description != nil && strings.TrimSpace(*info.Description) != "" {
		return *info.Description
	}
	title := info.Title
	if info.LiveStatus == statusLive || info.IsLive {
		title = startedAt.ReplaceAllString(title, "")
	}
	if IsStream(info) {
		title = strings.TrimSuffix(title, " (live)")
	}
	return title
}

// stream asks for one broadcast of a channel. yt-dlp does not read the number in
// the link and answers with whatever runs now.
func (r Resolver) stream(ctx context.Context, target links.TwitchTarget, opts domain.FetchOptions) (domain.Info, error) {
	info, err := r.direct(ctx, target.Login, target.Canonical, opts)
	if err == nil && info.ID != target.ID {
		return domain.Info{}, fmt.Errorf("%w: the channel shows its stream %s now", domain.ErrNotLive, info.ID)
	}
	return info, err
}

// direct asks a channel for the stream that runs now.
func (r Resolver) direct(ctx context.Context, login, url string, opts domain.FetchOptions) (domain.Info, error) {
	info, err := r.Site.Probe(ctx, url, opts)
	switch {
	case err != nil:
		return domain.Info{}, err
	case !IsStream(info):
		return domain.Info{}, fmt.Errorf("%w: %s is a %s, not a stream", domain.ErrInvalidInfo, url, info.Extractor)
	case info.LiveStatus != statusLive:
		// A rerun looks like a stream, but it is an old video.
		return domain.Info{}, fmt.Errorf("%w: the channel shows a rerun", domain.ErrNotLive)
	}
	address := links.TwitchStreamURL(login, info.ID)
	if target, ok := links.Twitch(address); !ok || target.Kind != links.TwitchStream {
		return domain.Info{}, fmt.Errorf("%w: Twitch does not tell the number of the stream", domain.ErrInvalidInfo)
	}
	info.Title, info.StreamID, info.Availability = PlainTitle(info), info.ID, forEverybody
	info.WebpageURL, info.OriginalURL = address, address
	if started := BroadcastOfInfo(info).StartedAt; !started.IsZero() {
		info.ReleaseTimestamp = started.Unix()
	}
	return info, nil
}

func directEntry(login, id string) ports.Entry {
	return ports.Entry{
		ID: id, Extractor: ExtractorStream, URL: links.TwitchStreamURL(login, id), Kind: domain.JobLive, StreamID: id,
	}
}

func isChannel(target links.TwitchTarget) bool {
	return target.Kind == links.TwitchChannel && target.Canonical == links.TwitchSectionURL(target.Login, links.TwitchBroadcasts)
}

// archivesOf is the list of the past broadcasts of a channel.
func archivesOf(login string) string {
	return links.TwitchSectionURL(login, links.TwitchBroadcasts) + "/videos?filter=archives&sort=time"
}

// broadcasts lists the past broadcasts, newest first.
func (r Resolver) broadcasts(ctx context.Context, login string, opts domain.FetchOptions) ([]ports.Entry, error) {
	entries, err := r.Site.Entries(ctx, archivesOf(login), opts)
	for i := range entries {
		entries[i].Expires = true
	}
	return entries, err
}

// channel lists the past broadcasts and what runs now. A stream that only
// subscribers can watch is not listed, because it cannot be recorded.
func (r Resolver) channel(ctx context.Context, login string, opts domain.FetchOptions) ([]ports.Entry, error) {
	entries, err := r.broadcasts(ctx, login, opts)
	if err != nil {
		return nil, err
	}
	now, err := r.runsNow(ctx, login, entries, opts)
	if err != nil && !errors.Is(err, domain.ErrNotLive) && !errors.Is(err, domain.ErrMembersOnly) {
		return nil, err
	}
	switch {
	case now.kept:
		entries[0] = now.entry
	case now.newest.ID != "":
		entries[0] = now.newest
	case now.closed:
		entries = entries[1:]
	}
	slices.Reverse(entries)
	if err == nil && !now.kept {
		entries = append(entries, now.entry)
	}
	return entries, nil
}

// live lists only what runs now.
func (r Resolver) live(ctx context.Context, login string, opts domain.FetchOptions) ([]ports.Entry, error) {
	newest, err := r.Site.EntriesUpTo(ctx, archivesOf(login), opts, 1)
	if err != nil {
		return nil, err
	}
	now, err := r.runsNow(ctx, login, newest, opts)
	if err != nil {
		return nil, err
	}
	return []ports.Entry{now.entry}, nil
}

// current is the stream that runs on a channel now.
type current struct {
	info  domain.Info
	entry ports.Entry
	// kept reports that the newest past broadcast is a public copy of the stream.
	kept bool
	// closed reports that it is a copy that only subscribers can watch.
	closed bool
	// newest is the newest past broadcast with what a question about it told, when
	// it has turned out not to run any more.
	newest ports.Entry
}

// runsNow finds out what runs on a channel. listed are its past broadcasts, newest
// first. domain.ErrNotLive means that nothing does.
func (r Resolver) runsNow(ctx context.Context, login string, listed []ports.Entry, opts domain.FetchOptions) (current, error) {
	var now current
	newest := &candidate{}
	if len(listed) > 0 {
		newest.entry = listed[0]
	}
	if newest.entry.Running {
		if err := r.look(ctx, newest, opts); err != nil {
			return now, err
		}
		if newest.answered {
			if info := r.state(ctx, newest.info, nil, opts); info.LiveStatus == statusLive {
				return r.keptBroadcast(newest.entry, info), nil
			}
		}
		now.closed = newest.closed
	}
	stream, err := r.direct(ctx, login, links.TwitchSectionURL(login, links.TwitchBroadcasts), opts)
	if err != nil {
		now.closed = false // it ends just now, and may be archived like the others
		return now, err
	}
	if !now.closed && newest.entry.ID != "" {
		same, err := r.copyOf(ctx, newest, stream, opts)
		if err != nil {
			return now, err
		}
		if same {
			return r.keptBroadcast(newest.entry, r.state(ctx, newest.info, &stream, opts)), nil
		}
		now.closed = newest.closed
		if newest.answered {
			now.newest = settled(newest)
		}
	}
	now.info, now.entry = stream, directEntry(login, stream.ID)
	now.entry.Running, now.entry.Title = true, stream.Title
	now.entry.StartedAt = time.Unix(stream.ReleaseTimestamp, 0).UTC()
	return now, nil
}

func (r Resolver) keptBroadcast(entry ports.Entry, info domain.Info) current {
	entry.Running = true
	if r.RecordRunning {
		entry.Kind = domain.JobLive
	}
	target, _ := links.Twitch(entry.URL)
	info.WebpageURL, info.OriginalURL = target.Canonical, target.Canonical
	return current{info: info, entry: entry, kept: true}
}

// settled is the entry of a broadcast whose stream is over.
func settled(newest *candidate) ports.Entry {
	entry := newest.entry
	broadcast := BroadcastOfInfo(newest.info)
	entry.Running, entry.StreamID, entry.StartedAt = false, broadcast.StreamID, broadcast.StartedAt
	return entry
}

// candidate is a past broadcast that may be a copy of a running stream.
type candidate struct {
	entry ports.Entry
	info  domain.Info
	// asked reports a question about it, and answered that it was answered.
	asked, answered bool
	// closed reports that only subscribers can watch it.
	closed bool
}

// look asks about a past broadcast once. Only an error that says nothing about
// this one is returned.
func (r Resolver) look(ctx context.Context, video *candidate, opts domain.FetchOptions) error {
	if video.asked {
		return nil
	}
	info, err := r.Site.Probe(ctx, video.entry.URL, opts)
	if err != nil && (errors.Is(err, domain.ErrBotCheck) || ctx.Err() != nil) {
		return err
	}
	video.asked, video.info, video.answered = true, info, err == nil
	video.closed = errors.Is(err, domain.ErrMembersOnly)
	return nil
}

// copyOf reports whether a past broadcast is a public copy of the stream.
func (r Resolver) copyOf(ctx context.Context, video *candidate, stream domain.Info, opts domain.FetchOptions) (bool, error) {
	if video.entry.StreamID != "" && video.entry.StreamID != stream.ID {
		return false, nil
	}
	if err := r.look(ctx, video, opts); err != nil || !video.answered {
		return false, err
	}
	return sameStream(video.info, stream.ID, stream.ReleaseTimestamp), nil
}

// sameStream compares the numbers. When the address of the video does not tell
// its number, only one that still runs and began at the same time counts.
func sameStream(video domain.Info, id string, started int64) bool {
	broadcast := BroadcastOfInfo(video)
	if broadcast.StreamID != "" {
		return broadcast.StreamID == id
	}
	return video.LiveStatus == statusLive && started > 0 && !broadcast.StartedAt.IsZero() &&
		broadcast.StartedAt.Sub(time.Unix(started, 0)).Abs() <= sameStart
}

// CheckChannel reports whether Twitch knows a channel: domain.ErrUnavailable means
// that it does not.
func (r Resolver) CheckChannel(ctx context.Context, login string, opts domain.FetchOptions) error {
	_, err := r.Site.EntriesUpTo(ctx, archivesOf(login), withoutLogin(opts), 1)
	return err
}

// KeptVideo looks for a public past broadcast of a stream that is recorded
// directly. It may appear in the list only some time after the stream began. An
// error means that the question was not answered.
func (r Resolver) KeptVideo(ctx context.Context, stream domain.Info, opts domain.FetchOptions) (kept domain.Info, found bool, err error) {
	target, ok := links.Twitch(stream.WebpageURL)
	if !ok || target.Kind != links.TwitchStream || !IsStream(stream) {
		return domain.Info{}, false, nil
	}
	opts = withoutLogin(opts)
	entries, err := r.Site.EntriesUpTo(ctx, archivesOf(target.Login), opts, newestLooked)
	if err != nil {
		return domain.Info{}, false, err
	}
	for _, entry := range entries {
		if entry.StreamID != "" && entry.StreamID != target.ID {
			continue
		}
		info, err := r.Site.Probe(ctx, entry.URL, opts)
		switch {
		case errors.Is(err, domain.ErrMembersOnly), errors.Is(err, domain.ErrUnavailable):
			continue
		case err != nil:
			return domain.Info{}, false, err
		case !sameStream(info, target.ID, stream.ReleaseTimestamp):
			continue
		}
		info = r.Describe(ctx, info, false, opts)
		if running := info.LiveStatus == statusLive || info.LiveStatus == statusPostLive; r.RecordRunning && running {
			return domain.Info{}, false, nil // the recording goes on until the end
		}
		return info, true, nil
	}
	return domain.Info{}, false, nil
}

func (r Resolver) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}
