package twitch

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	login    = "example_streamer"
	channel  = "https://www.twitch.tv/" + login
	archives = channel + "/videos?filter=archives&sort=time"
	streamID = "316000000001"
	earlier  = "318000000001" // the stream of the finished broadcast
)

// begun is when the running stream began, and now a bit more than four hours
// later, as in the real answers of 2026-12-23.
var (
	begun = time.Unix(1798021352, 0).UTC()
	now   = begun.Add(14766 * time.Second)
)

// site answers like yt-dlp and counts the calls.
type site struct {
	t      *testing.T
	lists  map[string][]ports.Entry
	probes map[string]any // a domain.Info, an error, or a []any with one answer after the other
	// playlists are the lists of the pieces, by the ID of the broadcast.
	playlists map[string]Playlist
	pieces    []string // broadcasts whose list was asked for
	calls     []string
	cookies   []string // calls that carried the cookies file
}

// Playlist fails for a broadcast without a list, as when the media server refuses it.
func (s *site) Playlist(_ context.Context, info domain.Info, opts domain.FetchOptions) (Playlist, error) {
	s.pieces = append(s.pieces, info.ID)
	if hasLogin(opts) {
		s.cookies = append(s.cookies, "pieces "+info.ID)
	}
	list, ok := s.playlists[info.ID]
	if !ok {
		return Playlist{}, errors.New("status 403")
	}
	return list, nil
}

func (s *site) note(call string, opts domain.FetchOptions) {
	s.calls = append(s.calls, call)
	if hasLogin(opts) {
		s.cookies = append(s.cookies, call)
	}
}

func (s *site) Entries(ctx context.Context, url string, opts domain.FetchOptions) ([]ports.Entry, error) {
	return s.EntriesUpTo(ctx, url, opts, 0)
}

func (s *site) EntriesUpTo(_ context.Context, url string, opts domain.FetchOptions, n int) ([]ports.Entry, error) {
	s.note(fmt.Sprintf("list %d %s", n, url), opts)
	entries, ok := s.lists[url]
	if !ok {
		s.t.Errorf("unexpected listing of %s", url)
	}
	if n > 0 && len(entries) > n {
		entries = entries[:n]
	}
	return slices.Clone(entries), nil
}

func (s *site) Probe(_ context.Context, url string, opts domain.FetchOptions) (domain.Info, error) {
	s.note("probe "+url, opts)
	answer, ok := s.probes[url]
	if several, isList := answer.([]any); isList {
		answer = several[0]
		if len(several) > 1 {
			s.probes[url] = several[1:]
		}
	}
	switch answer := answer.(type) {
	case domain.Info:
		return answer, nil
	case error:
		return domain.Info{}, answer
	}
	if !ok {
		s.t.Errorf("unexpected probe of %s", url)
	}
	return domain.Info{}, errors.New("unexpected probe")
}

func (s *site) want(calls ...string) {
	s.t.Helper()
	if !slices.Equal(s.calls, calls) {
		s.t.Errorf("asked\n  %s\nwant\n  %s", strings.Join(s.calls, "\n  "), strings.Join(calls, "\n  "))
	}
}

func videoURL(id string) string { return "https://www.twitch.tv/videos/" + id }

// folderOf is the directory that Twitch stores a broadcast in.
func folderOf(stream string, began time.Time) string {
	return fmt.Sprintf("https://d3stzm2eumvgb4.cloudfront.net/402d8c972894f35bd268_%s_%s_%d", login, stream, began.Unix())
}

// vod is what yt-dlp tells about a stored broadcast. Its address names the
// stream when stream is set.
func vod(id, stream string, began time.Time, length time.Duration, live bool) domain.Info {
	info := domain.Info{
		ID: "v" + id, DisplayID: "v" + id, Extractor: ExtractorVideo, Title: "Invented title",
		WebpageURL: videoURL(id), OriginalURL: videoURL(id) + "?t=1h2m", Uploader: "Example_Streamer",
		LiveStatus: "was_live", WasLive: true, Duration: length.Seconds(),
	}
	if live {
		info.LiveStatus, info.IsLive = "is_live", true
		info.Title += " 2026-12-23 15:39"
	}
	address := "https://elsewhere.invalid/index-dvr.m3u8"
	if stream != "" {
		address = folderOf(stream, began) + "/chunked/index-dvr.m3u8"
	}
	info.Raw = fmt.Appendf(nil, `{"uploader_id":%q,"timestamp":%d,"formats":[{"url":%q}]}`, login, began.Unix()+7, address)
	return info
}

func liveStream(id string, began time.Time) domain.Info {
	about := "What the stream is called"
	return domain.Info{
		ID: id, DisplayID: login, Extractor: ExtractorStream, Title: "Example_Streamer (live) 2026-12-23 15:39",
		Description: &about, WebpageURL: channel, OriginalURL: channel, Uploader: "Example_Streamer",
		LiveStatus: "is_live", IsLive: true,
		Raw: fmt.Appendf(nil, `{"uploader_id":%q,"timestamp":%d}`, login, began.Unix()),
	}
}

// listed is an entry as the adapter returns it: with what the picture tells.
func listed(id, stream string, began time.Time) ports.Entry {
	entry := ports.Entry{ID: "v" + id, Extractor: ExtractorVideo, URL: videoURL(id), Title: "Invented title"}
	if stream == "" {
		entry.Running = true
		return entry
	}
	entry.StreamID, entry.StartedAt = stream, began
	return entry
}

const (
	newID, midID, oldID = "2966000003", "2960000002", "2955000001"
)

func pastEntries() []ports.Entry {
	return []ports.Entry{
		listed(midID, earlier, begun.Add(-24*time.Hour)),
		listed(oldID, "317000000009", begun.Add(-72*time.Hour)),
	}
}

func newSite(t *testing.T) *site {
	return &site{t: t, lists: map[string][]ports.Entry{archives: pastEntries()}, probes: map[string]any{
		channel: notLive(),
	}}
}

func notLive() error { return fmt.Errorf("yt-dlp: %w", domain.ErrNotLive) }

func (s *site) resolver() Resolver { return Resolver{Site: s, Now: func() time.Time { return now }} }

func ids(entries []ports.Entry) string {
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.ID
	}
	return strings.Join(names, " ")
}

func TestOtherSitesAreLeftAlone(t *testing.T) {
	const url = "https://video.example/watch"
	s := newSite(t)
	s.lists[url] = []ports.Entry{{ID: "1", Extractor: "example", URL: url}}
	s.probes[url] = domain.Info{ID: "1", Extractor: "example", WebpageURL: url, LiveStatus: "is_live"}
	opts := domain.FetchOptions{CookiesFile: "cookies.txt"}
	entries, err := s.resolver().Entries(t.Context(), url, opts)
	if err != nil || ids(entries) != "1" {
		t.Errorf("entries %v %v", entries, err)
	}
	info, err := s.resolver().Probe(t.Context(), url, opts)
	if err != nil || info.KeptBySite || info.WebpageURL != url {
		t.Errorf("info %+v %v", info, err)
	}
	s.want("list 0 "+url, "probe "+url)
	if len(s.cookies) != 2 {
		t.Errorf("the cookies file was only used for %v", s.cookies)
	}
}

// Links that name one video say everything a listing would.
func TestSingleVideosAreListedWithoutARequest(t *testing.T) {
	for link, want := range map[string]ports.Entry{
		"https://m.twitch.tv/videos/2960000002?t=1h2m": {ID: "v2960000002", Extractor: ExtractorVideo, URL: videoURL(midID)},
		"https://www.twitch.tv/example_streamer/clip/BraveKudu-TiZ_-ix": {
			ID: "BraveKudu-TiZ_-ix", Extractor: ExtractorClip, URL: "https://clips.twitch.tv/BraveKudu-TiZ_-ix",
		},
		channel + "?stream=" + streamID: {
			ID: streamID, Extractor: ExtractorStream, URL: channel + "?stream=" + streamID, Kind: domain.JobLive, StreamID: streamID,
		},
	} {
		s := newSite(t)
		entries, err := s.resolver().Entries(t.Context(), link, domain.FetchOptions{})
		if err != nil || len(entries) != 1 || entries[0] != want {
			t.Errorf("%s: %+v %v", link, entries, err)
		}
		s.want()
	}
}

func TestPastBroadcastsAreListedOldestFirst(t *testing.T) {
	s := newSite(t)
	s.lists[archives] = slices.Insert(pastEntries(), 0, listed(newID, "", time.Time{}))
	entries, err := s.resolver().Entries(t.Context(), archives, domain.FetchOptions{CookiesFile: "cookies.txt"})
	if err != nil || ids(entries) != "v"+oldID+" v"+midID+" v"+newID {
		t.Fatalf("entries %v %v", ids(entries), err)
	}
	for _, entry := range entries {
		if !entry.Expires || entry.Kind != "" || entry.Running != (entry.ID == "v"+newID) || entry.StartedAt.IsZero() != entry.Running {
			t.Errorf("%+v", entry)
		}
	}
	s.want("list 0 " + archives)
	if len(s.cookies) > 0 {
		t.Errorf("a public list was asked for with the cookies file")
	}
}

// The picture of a highlight names the stream that it was cut from.
func TestOtherListsStayAsListed(t *testing.T) {
	for _, link := range []string{
		channel + "/videos?filter=highlights&sort=time",
		channel + "/videos?filter=all&sort=time",
		channel + "/clips?filter=clips&range=all",
	} {
		s := newSite(t)
		s.lists[link] = append(pastEntries(), listed("2900000000", "", time.Time{}))
		entries, err := s.resolver().Entries(t.Context(), link, domain.FetchOptions{})
		if err != nil || ids(entries) != "v"+midID+" v"+oldID+" v2900000000" {
			t.Fatalf("%s: %v %v", link, ids(entries), err)
		}
		for _, entry := range entries {
			if entry.Expires || entry.StreamID != "" || !entry.StartedAt.IsZero() || entry.Running {
				t.Errorf("%s: %+v", link, entry)
			}
		}
		s.want("list 0 " + link)
		if _, err := s.resolver().Probe(t.Context(), link, domain.FetchOptions{}); !errors.Is(err, domain.ErrUnsupportedURL) {
			t.Errorf("%s as one video: %v", link, err)
		}
	}
}

// runningCase is one state of a channel, seen through the link to the channel,
// the one to /live and a probe.
type runningCase struct {
	name   string
	site   func(*site)
	record bool // twitch.live: record

	want     string // the last entry of the channel, "" when nothing runs
	kind     domain.JobKind
	entries  int // of the channel
	kept     bool
	probes   []string // after the listing
	started  time.Time
	stream   string
	problems error
	settled  bool // the newest past broadcast turned out to be over
}

func runningCases() []runningCase {
	direct := channel + "?stream=" + streamID
	addNew := func(s *site, entry ports.Entry, info any) {
		s.lists[archives] = slices.Insert(s.lists[archives], 0, entry)
		if info != nil {
			s.probes[entry.URL] = info
		}
	}
	long := now.Sub(begun)
	started := begun
	return []runningCase{
		{name: "offline", entries: 2, probes: []string{channel}, problems: domain.ErrNotLive},
		{
			name: "kept as a past broadcast", want: videoURL(newID), entries: 3, kept: true, started: started, stream: streamID,
			site: func(s *site) {
				addNew(s, listed(newID, "", time.Time{}), vod(newID, streamID, begun, long-9*time.Second, true))
			},
			probes: []string{videoURL(newID)},
		},
		{
			name: "kept, but every stream is to be recorded", record: true, kind: domain.JobLive,
			want: videoURL(newID), entries: 3, started: started, stream: streamID,
			site: func(s *site) {
				addNew(s, listed(newID, "", time.Time{}), vod(newID, streamID, begun, long, true))
			},
			probes: []string{videoURL(newID)},
		},
		{
			name: "no past broadcast", want: direct, kind: domain.JobLive, entries: 3, started: started, stream: streamID,
			site:   func(s *site) { s.probes[channel] = liveStream(streamID, begun) },
			probes: []string{channel},
		},
		{
			name: "no video at all", want: direct, kind: domain.JobLive, entries: 1, started: started, stream: streamID,
			site: func(s *site) {
				s.lists[archives] = nil
				s.probes[channel] = liveStream(streamID, begun)
			},
			probes: []string{channel},
		},
		{
			// Twitch lets a channel keep its past broadcasts for subscribers.
			name: "past broadcast for subscribers only", want: direct, kind: domain.JobLive, entries: 3, started: started, stream: streamID,
			site: func(s *site) {
				addNew(s, listed(newID, "", time.Time{}), fmt.Errorf("yt-dlp: %w", domain.ErrMembersOnly))
				s.probes[channel] = liveStream(streamID, begun)
			},
			probes: []string{videoURL(newID), channel},
		},
		{
			// Each lost connection makes the broadcast shorter than the time since
			// its start.
			name: "past broadcast 20 minutes short", want: videoURL(newID), entries: 3, kept: true, started: started, stream: streamID,
			site: func(s *site) {
				addNew(s, listed(newID, "", time.Time{}), vod(newID, streamID, begun, long-20*time.Minute, true))
				s.probes[channel] = liveStream(streamID, begun)
			},
			probes: []string{videoURL(newID), channel},
		},
		{
			name: "short one whose address does not name the stream", want: videoURL(newID), entries: 3, kept: true, started: started, stream: streamID,
			site: func(s *site) {
				addNew(s, listed(newID, "", time.Time{}), vod(newID, "", begun, long-20*time.Minute, true))
				s.probes[channel] = liveStream(streamID, begun)
			},
			probes: []string{videoURL(newID), channel},
		},
		{
			name: "picture appears while the stream runs", want: videoURL(newID), entries: 3, kept: true, started: started, stream: streamID,
			site: func(s *site) {
				addNew(s, listed(newID, streamID, begun), vod(newID, streamID, begun, long, false))
				s.probes[channel] = liveStream(streamID, begun)
			},
			probes: []string{channel, videoURL(newID)},
		},
		{
			name: "picture appears, for subscribers only", want: direct, kind: domain.JobLive, entries: 3, started: started, stream: streamID,
			site: func(s *site) {
				addNew(s, listed(newID, streamID, begun), fmt.Errorf("yt-dlp: %w", domain.ErrMembersOnly))
				s.probes[channel] = liveStream(streamID, begun)
			},
			probes: []string{channel, videoURL(newID)},
		},
		{
			// The stream before has ended, and its picture is not there yet.
			name: "the newest broadcast is the one before", want: direct, kind: domain.JobLive, entries: 4, started: started, stream: streamID,
			settled: true,
			site: func(s *site) {
				addNew(s, listed(newID, "", time.Time{}), vod(newID, "315000000007", begun.Add(-3*time.Hour), 2*time.Hour, true))
				s.probes[channel] = liveStream(streamID, begun)
			},
			probes: []string{videoURL(newID), channel},
		},
		{
			name: "the video disappears", want: direct, kind: domain.JobLive, entries: 4, started: started, stream: streamID,
			site: func(s *site) {
				addNew(s, listed(newID, "", time.Time{}), fmt.Errorf("yt-dlp: %w", domain.ErrUnavailable))
				s.probes[channel] = liveStream(streamID, begun)
			},
			probes: []string{videoURL(newID), channel},
		},
		{
			// Nobody else can watch it, but the past broadcasts are still there.
			name: "stream for subscribers only", entries: 2, probes: []string{channel}, problems: domain.ErrMembersOnly,
			site: func(s *site) { s.probes[channel] = fmt.Errorf("yt-dlp: %w", domain.ErrMembersOnly) },
		},
		{
			name: "rerun", entries: 2, probes: []string{channel}, problems: domain.ErrNotLive,
			site: func(s *site) {
				rerun := liveStream(streamID, begun)
				rerun.LiveStatus, rerun.IsLive = "not_live", false
				s.probes[channel] = rerun
			},
		},
	}
}

// prepare returns the site of a case and the calls that it takes, after the
// listing.
func (tc runningCase) prepare(t *testing.T, listing string) (*site, Resolver, []string) {
	s := newSite(t)
	if tc.site != nil {
		tc.site(s)
	}
	calls := []string{listing}
	for _, url := range tc.probes {
		calls = append(calls, "probe "+url)
	}
	resolver := s.resolver()
	resolver.RecordRunning = tc.record
	return s, resolver, calls
}

func TestChannel(t *testing.T) {
	for _, tc := range runningCases() {
		t.Run(tc.name, func(t *testing.T) {
			s, resolver, calls := tc.prepare(t, "list 0 "+archives)
			entries, err := resolver.Entries(t.Context(), channel, domain.FetchOptions{CookiesFile: "cookies.txt"})
			if err != nil || len(entries) != tc.entries {
				t.Fatalf("entries %s, %v", ids(entries), err)
			}
			s.want(calls...)
			if len(calls) > 3 || len(s.cookies) > 0 {
				t.Errorf("one check of a channel may cost three calls and no login: %d calls, cookies in %v", len(calls), s.cookies)
			}
			tc.checkEntries(t, entries)
		})
	}
}

func (tc runningCase) checkEntries(t *testing.T, entries []ports.Entry) {
	t.Helper()
	for i, id := range []string{oldID, midID} {
		if len(entries) > 1 && (entries[i].Running || entries[i].ID != "v"+id || !entries[i].Expires) {
			t.Errorf("entry %d: %+v", i, entries[i])
		}
	}
	if len(entries) == 4 && (entries[2].ID != "v"+newID || entries[2].Running == tc.settled) {
		t.Errorf("the broadcast that is over: %+v", entries[2])
	}
	if tc.want == "" {
		return
	}
	if last := entries[len(entries)-1]; last.URL != tc.want || last.Kind != tc.kind || !last.Running {
		t.Errorf("running: %+v, want %s %q", last, tc.want, tc.kind)
	}
}

func TestProbeOfAChannelTellsWhatRunsNow(t *testing.T) {
	for _, tc := range runningCases() {
		for _, link := range []string{channel, channel + "/live"} {
			t.Run(tc.name+strings.TrimPrefix(link, channel), func(t *testing.T) {
				s, resolver, calls := tc.prepare(t, "list 1 "+archives)
				info, err := resolver.Probe(t.Context(), link, domain.FetchOptions{CookiesFile: "cookies.txt"})
				s.want(calls...)
				if tc.problems != nil {
					if !errors.Is(err, tc.problems) {
						t.Errorf("error %v, want %v", err, tc.problems)
					}
					return
				}
				if err != nil || info.WebpageURL != tc.want || info.KeptBySite != tc.kept || info.LiveStatus != "is_live" || info.StreamID != tc.stream {
					t.Errorf("info %+v, %v", info, err)
				}
				if info.ReleaseTimestamp != tc.started.Unix() {
					t.Errorf("began at %d, want %d", info.ReleaseTimestamp, tc.started.Unix())
				}
				if strings.Contains(info.Title, "2026") || strings.Contains(info.Title, "(live)") {
					t.Errorf("title %q", info.Title)
				}
			})
		}
	}
}

// The link to /live lists only what runs now.
func TestLiveLinkListsWhatRunsNow(t *testing.T) {
	for _, tc := range runningCases() {
		s, resolver, calls := tc.prepare(t, "list 1 "+archives)
		entries, err := resolver.Entries(t.Context(), channel+"/live", domain.FetchOptions{})
		s.want(calls...)
		if tc.problems != nil {
			if !errors.Is(err, tc.problems) || len(entries) > 0 {
				t.Errorf("%s: %v, %v", tc.name, entries, err)
			}
			continue
		}
		if err != nil || len(entries) != 1 || entries[0].URL != tc.want || entries[0].Kind != tc.kind {
			t.Errorf("%s: %+v, %v", tc.name, entries, err)
		}
	}
}

// A bot check must not be answered with more questions, and a site that does
// not answer is not a channel that is offline.
func TestChannelProblemsAreReported(t *testing.T) {
	down := errors.New("connection refused")
	for name, tc := range map[string]struct {
		video, channel error
		want           error
		calls          int
	}{
		"bot check at the video":   {domain.ErrBotCheck, nil, domain.ErrBotCheck, 2},
		"bot check at the channel": {domain.ErrUnavailable, domain.ErrBotCheck, domain.ErrBotCheck, 3},
		"no answer":                {domain.ErrUnavailable, down, down, 3},
	} {
		s := newSite(t)
		s.lists[archives] = slices.Insert(pastEntries(), 0, listed(newID, "", time.Time{}))
		s.probes[videoURL(newID)] = tc.video
		s.probes[channel] = tc.channel
		if _, err := s.resolver().Entries(t.Context(), channel, domain.FetchOptions{}); !errors.Is(err, tc.want) || len(s.calls) != tc.calls {
			t.Errorf("%s: %v after %v", name, err, s.calls)
		}
	}
}

func TestProbeOfOneStream(t *testing.T) {
	link := channel + "?stream=" + streamID
	s := newSite(t)
	s.probes[link] = []any{liveStream(streamID, begun), liveStream("999000000001", now), notLive()}
	info, err := s.resolver().Probe(t.Context(), link, domain.FetchOptions{CookiesFile: "cookies.txt"})
	if err != nil || info.ID != streamID || info.StreamID != streamID || info.WebpageURL != link || info.KeptBySite {
		t.Errorf("running: %+v %v", info, err)
	}
	if info.Title != "What the stream is called" || info.OriginalURL != link {
		t.Errorf("title %q, link %s", info.Title, info.OriginalURL)
	}
	for _, state := range []string{"the next stream", "offline"} {
		if _, err := s.resolver().Probe(t.Context(), link, domain.FetchOptions{}); !errors.Is(err, domain.ErrNotLive) {
			t.Errorf("%s: %v", state, err)
		}
	}
	s.want("probe "+link, "probe "+link, "probe "+link)
	if len(s.cookies) > 0 {
		t.Error("a direct stream was asked for with the cookies file")
	}
}

// Without a number, every stream of a channel would get the same item.
func TestStreamWithoutANumberIsRefused(t *testing.T) {
	s := newSite(t)
	s.probes[channel] = liveStream(login, begun)
	if _, err := s.resolver().Probe(t.Context(), channel, domain.FetchOptions{}); !errors.Is(err, domain.ErrInvalidInfo) {
		t.Errorf("error %v", err)
	}
}

// The four rows of "finishing a probe", with a fixed clock.
func TestStateOfAVideo(t *testing.T) {
	long := now.Sub(begun)
	open, ended := &Playlist{Length: time.Hour}, &Playlist{Length: time.Hour, Ended: true}
	for name, tc := range map[string]struct {
		info   domain.Info
		record bool
		list   *Playlist // nil when it cannot be read
		status string
		kept   bool
		asked  bool // for the list
	}{
		"running":                       {info: vod(newID, streamID, begun, long-9*time.Second, true), status: "is_live", kept: true},
		"running, to be recorded":       {info: vod(newID, streamID, begun, long, true), record: true, status: "is_live"},
		"just begun, without a length":  {info: vod(newID, streamID, now.Add(-time.Minute), 0, true), status: "is_live", kept: true},
		"over, but without a picture":   {info: vod(newID, streamID, begun, long-time.Hour, true), list: ended, status: "was_live", asked: true},
		"without a picture or an end":   {info: vod(newID, streamID, begun, long-time.Hour, true), list: open, status: "post_live", asked: true},
		"without a picture or a list":   {info: vod(newID, streamID, begun, long-time.Hour, true), status: "post_live", asked: true},
		"picture before the end":        {info: vod(newID, streamID, begun, long-5*time.Minute, false), status: "post_live"},
		"picture, but many dropouts":    {info: vod(newID, streamID, begun, long-time.Hour, false), list: open, status: "post_live", asked: true},
		"finished":                      {info: vod(newID, streamID, begun, long-16*time.Minute, false), list: ended, status: "was_live", asked: true},
		"finished, but without a list":  {info: vod(newID, streamID, begun, long-16*time.Minute, false), status: "was_live", asked: true},
		"finished three days ago":       {info: vod(newID, streamID, begun.Add(-72*time.Hour), time.Hour, false), status: "was_live"},
		"highlight made a minute ago":   {info: vod(newID, "", now.Add(-10*time.Minute), 9*time.Minute, false), status: "was_live"},
		"finished, of unknown length":   {info: vod(newID, streamID, begun, 0, false), list: ended, status: "was_live", asked: true},
		"without a picture, days later": {info: vod(newID, streamID, begun.Add(-50*time.Hour), time.Hour, true), status: "was_live"},
		"no length, two hours old":      {info: vod(newID, streamID, now.Add(-2*time.Hour), 0, true), list: open, status: "post_live", asked: true},
	} {
		s := newSite(t)
		s.probes[videoURL(newID)] = tc.info
		if tc.list != nil {
			s.playlists = map[string]Playlist{"v" + newID: *tc.list}
		}
		resolver := s.resolver()
		resolver.RecordRunning = tc.record
		info, err := resolver.Probe(t.Context(), "https://www.twitch.tv/videos/"+newID+"?t=1h2m", domain.FetchOptions{CookiesFile: "cookies.txt"})
		if err != nil || info.LiveStatus != tc.status || info.KeptBySite != tc.kept || info.IsLive != (tc.status == "is_live") {
			t.Errorf("%s: %s, live %v, kept %v, %v", name, info.LiveStatus, info.IsLive, info.KeptBySite, err)
		}
		if info.WebpageURL != videoURL(newID) || info.OriginalURL != videoURL(newID) || info.Title != "Invented title" {
			t.Errorf("%s: %s %s %q", name, info.WebpageURL, info.OriginalURL, info.Title)
		}
		s.want("probe " + videoURL(newID))
		if (len(s.pieces) > 0) != tc.asked {
			t.Errorf("%s: asked for the pieces of %v", name, s.pieces)
		}
		if len(s.cookies) > 0 {
			t.Errorf("%s: the login was used for %v", name, s.cookies)
		}
	}
}

// A file that is shorter than the broadcast must not be archived. What counts is
// the list of its pieces once that has an end: Twitch rounds the length.
func TestCheckLength(t *testing.T) {
	const length = 6 * time.Hour
	video := vod(newID, streamID, begun.Add(-72*time.Hour), length, false)
	for name, tc := range map[string]struct {
		info domain.Info
		list *Playlist
		file time.Duration
		cut  bool
	}{
		"whole":                               {info: video, file: length},
		"a little shorter":                    {info: video, file: length - 3*time.Minute},
		"cut off":                             {info: video, file: length - 5*time.Minute, cut: true},
		"cut off, list without an end":        {info: video, list: &Playlist{Length: time.Hour}, file: time.Hour, cut: true},
		"all pieces, but Twitch says more":    {info: video, list: &Playlist{Length: 5 * time.Hour, Ended: true}, file: 5 * time.Hour},
		"Twitch said less, and some are gone": {info: video, list: &Playlist{Length: 7 * time.Hour, Ended: true}, file: length, cut: true},
		"short and cut off":                   {info: vod(newID, streamID, begun, 28*time.Second, false), file: 10 * time.Second, cut: true},
		"of unknown length":                   {info: vod(newID, streamID, begun, 0, false), file: time.Hour},
		"file of unknown length":              {info: video},
		"another site":                        {info: domain.Info{ID: "x", Extractor: "youtube", Duration: 3600}, file: time.Minute},
	} {
		s := newSite(t)
		if tc.list != nil {
			s.playlists = map[string]Playlist{tc.info.ID: *tc.list}
		}
		err := s.resolver().CheckLength(t.Context(), tc.info, tc.file, domain.FetchOptions{CookiesFile: "cookies.txt"})
		if errors.Is(err, domain.ErrIncompleteDownload) != tc.cut || !tc.cut && err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if len(s.cookies) > 0 {
			t.Errorf("%s: the login was used", name)
		}
	}
}

func TestLoginIsUsedOnlyForSubscriberVideos(t *testing.T) {
	refused := fmt.Errorf("yt-dlp: %w", domain.ErrMembersOnly)
	url := videoURL(midID)
	for name, tc := range map[string]struct {
		cookies      string
		answers      []any
		availability string
		err          error
		calls        int
		withLogin    int
	}{
		"public":              {"cookies.txt", []any{vod(midID, earlier, begun, time.Hour, false)}, "public", nil, 1, 0},
		"for subscribers":     {"cookies.txt", []any{refused, vod(midID, earlier, begun, time.Hour, false)}, "subscriber_only", nil, 2, 1},
		"not subscribed":      {"cookies.txt", []any{refused, refused}, "", domain.ErrMembersOnly, 2, 1},
		"without a login":     {"", []any{refused}, "", domain.ErrMembersOnly, 1, 0},
		"gone":                {"cookies.txt", []any{domain.ErrUnavailable}, "", domain.ErrUnavailable, 1, 0},
		"asked too much":      {"cookies.txt", []any{domain.ErrBotCheck}, "", domain.ErrBotCheck, 1, 0},
		"refused at the next": {"cookies.txt", []any{refused, domain.ErrBotCheck}, "", domain.ErrBotCheck, 2, 1},
	} {
		s := newSite(t)
		s.probes[url] = tc.answers
		info, err := s.resolver().Probe(t.Context(), url, domain.FetchOptions{CookiesFile: tc.cookies})
		if !errors.Is(err, tc.err) || tc.err == nil && err != nil || info.Availability != tc.availability {
			t.Errorf("%s: %q %v", name, info.Availability, err)
		}
		if len(s.calls) != tc.calls || len(s.cookies) != tc.withLogin {
			t.Errorf("%s: %d calls, %d with the login", name, len(s.calls), len(s.cookies))
		}
	}
}

func TestKeptVideo(t *testing.T) {
	long := now.Sub(begun)
	stream := liveStream(streamID, begun)
	stream.WebpageURL, stream.ReleaseTimestamp = channel+"?stream="+streamID, begun.Unix()
	// A job that was restarted knows only what it had saved.
	restarted := domain.Info{ID: streamID, Extractor: ExtractorStream, WebpageURL: stream.WebpageURL, ReleaseTimestamp: begun.Unix()}
	down := errors.New("connection refused")
	for name, tc := range map[string]struct {
		newest ports.Entry
		answer any
		record bool
		found  bool
		err    error
		probes int
	}{
		"none":                      {},
		"running":                   {newest: listed(newID, "", time.Time{}), answer: vod(newID, streamID, begun, long, true), found: true, probes: 1},
		"running, tied by its date": {newest: listed(newID, "", time.Time{}), answer: vod(newID, "", begun, long, true), found: true, probes: 1},
		"running, of another date":  {newest: listed(newID, "", time.Time{}), answer: vod(newID, "", begun.Add(-time.Hour), long, true), probes: 1},
		"finished":                  {newest: listed(newID, streamID, begun), answer: vod(newID, streamID, begun, time.Hour, false), found: true, probes: 1},
		"another video of the time": {newest: listed(newID, "", time.Time{}), answer: vod(newID, "", begun, time.Minute, false), probes: 1},
		"of the stream before":      {newest: listed(newID, "315000000007", begun)},
		"for subscribers":           {newest: listed(newID, "", time.Time{}), answer: domain.ErrMembersOnly, probes: 1},
		"finished, for subscribers": {newest: listed(newID, streamID, begun), answer: domain.ErrMembersOnly, probes: 1},
		"deleted":                   {newest: listed(newID, "", time.Time{}), answer: domain.ErrUnavailable, probes: 1},
		"no answer":                 {newest: listed(newID, "", time.Time{}), answer: down, err: down, probes: 1},
		"running, but recorded":     {newest: listed(newID, "", time.Time{}), answer: vod(newID, streamID, begun, long, true), record: true, probes: 1},
		"finished, was recorded":    {newest: listed(newID, streamID, begun), answer: vod(newID, streamID, begun, time.Hour, false), record: true, found: true, probes: 1},
	} {
		for _, info := range []domain.Info{stream, restarted} {
			s := newSite(t)
			if tc.newest.ID != "" {
				s.lists[archives] = slices.Insert(pastEntries(), 0, tc.newest)
				s.probes[tc.newest.URL] = tc.answer
			}
			resolver := s.resolver()
			resolver.RecordRunning = tc.record
			s.playlists = map[string]Playlist{"v" + newID: {Ended: true, Length: time.Hour}}
			kept, found, err := resolver.KeptVideo(t.Context(), info, domain.FetchOptions{CookiesFile: "cookies.txt"})
			if found != tc.found || !errors.Is(err, tc.err) || tc.err == nil && err != nil {
				t.Errorf("%s: %v %v", name, found, err)
			}
			if found {
				wantKept(t, name, kept)
			}
			if len(s.calls) != 1+tc.probes || s.calls[0] != "list 5 "+archives || len(s.cookies) > 0 {
				t.Errorf("%s: asked %v, with cookies %v", name, s.calls, s.cookies)
			}
		}
	}
}

func wantKept(t *testing.T, name string, kept domain.Info) {
	t.Helper()
	if kept.WebpageURL != videoURL(newID) || kept.KeptBySite != kept.IsLive || kept.Duration == 0 {
		t.Errorf("%s: %+v", name, kept)
	}
}

// Only a direct recording can have a video that it does not know about.
func TestPastBroadcastHasNoOtherVideo(t *testing.T) {
	long := now.Sub(begun)
	s := newSite(t)
	if _, found, err := s.resolver().KeptVideo(t.Context(), vod(newID, streamID, begun, long, true), domain.FetchOptions{}); found || err != nil {
		t.Errorf("a past broadcast: %v %v", found, err)
	}
	s.want()
}

// A stored login is used like the cookies file, and never for a public video.
func TestStoredLoginIsUsedOnlyForSubscriberVideos(t *testing.T) {
	refused, stored := fmt.Errorf("yt-dlp: %w", domain.ErrMembersOnly), domain.SessionRef{ID: "s1", Owner: domain.OwnerOf(7)}
	var given []domain.SessionRef
	fetch := func(answers ...error) func(domain.FetchOptions) (string, error) {
		given = nil
		return func(opts domain.FetchOptions) (string, error) {
			given = append(given, opts.Session)
			return "video", answers[len(given)-1]
		}
	}
	if _, login, err := WithLoginIfNeeded(domain.FetchOptions{Session: stored}, fetch(nil)); login || err != nil || len(given) != 1 || !given[0].IsZero() {
		t.Errorf("public: login %v, %v, asked with %v", login, err, given)
	}
	if _, login, err := WithLoginIfNeeded(domain.FetchOptions{Session: stored}, fetch(refused, nil)); !login || err != nil || len(given) != 2 || given[1] != stored {
		t.Errorf("for subscribers: login %v, %v, asked with %v", login, err, given)
	}
}

// A stream for subscribers is never recorded. The login that the resolver was given was
// not used, so nobody may take it for one that Twitch has refused.
func TestStreamForSubscribersDoesNotBlameTheLogin(t *testing.T) {
	refused := fmt.Errorf("yt-dlp: %w", domain.ErrMembersOnly)
	address := channel + "?stream=" + streamID
	for name, opts := range map[string]domain.FetchOptions{
		"no login": {}, "cookies": {CookiesFile: "cookies.txt"}, "stored login": {Session: domain.SessionRef{ID: "s1", Owner: domain.OwnerOf(7)}},
	} {
		s := newSite(t)
		s.lists[archives], s.probes[channel], s.probes[address] = nil, refused, refused
		_, stream := s.resolver().Probe(t.Context(), address, opts)
		_, running := s.resolver().Probe(t.Context(), channel, opts)
		_, live := s.resolver().Entries(t.Context(), channel+"/live", opts)
		for what, err := range map[string]error{"stream": stream, "channel": running, "live": live} {
			if !errors.Is(err, domain.ErrMembersOnly) || errors.Is(err, domain.ErrLoginUnused) != (name != "no login") {
				t.Errorf("%s, %s: %v", name, what, err)
			}
		}
		if len(s.cookies) > 0 {
			t.Errorf("%s: the login was used for %v", name, s.cookies)
		}
	}
}
