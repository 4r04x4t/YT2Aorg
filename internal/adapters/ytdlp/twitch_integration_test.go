//go:build integration

package ytdlp

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

// These tests run the real yt-dlp and ffmpeg against a loopback server that
// answers like Twitch:
//
//	go test -tags integration -run IntegrationTwitch ./internal/adapters/ytdlp/

const (
	localChannel  = "https://www.twitch.tv/" + localLogin
	localArchives = localChannel + "/videos?filter=archives&sort=time"
)

func storedVideos(now time.Time) []*localVideo {
	return []*localVideo{
		{id: "2960000002", streamID: "315000000002", started: now.Add(-24 * time.Hour), length: 60, picture: true},
		{id: "2955000001", streamID: "315000000001", started: now.Add(-72 * time.Hour), length: 60, picture: true},
	}
}

func runningStream(now time.Time, backlog, total int) *localStream {
	return &localStream{id: twitchStream, kind: "live", started: now.Add(-time.Duration(backlog*siteFragment) * time.Second),
		clock: now, backlog: backlog, total: total}
}

func TestIntegrationTwitch(t *testing.T) {
	media := makeLiveMedia(t, siteLength)
	makeIrregularMedia(t, media)
	t.Run("group", func(t *testing.T) {
		for name, test := range map[string]func(*testing.T, string){
			"links": twitchLinks, "running and kept": twitchKept, "kept for subscribers": twitchKeptForSubscribers, "problems": twitchProblems, "video and clip": twitchVideoAndClip, "download": twitchDownload,
			"direct stream": twitchDirect, "next stream": twitchNextStream, "offline for a moment": twitchOffline,
			"growing broadcast": twitchGrowing, "advertising": twitchAdvertising, "new clock": twitchNewClock,
			"unexpected playlist": twitchUnexpectedPlaylist, "whole job": twitchWholeJob, "handed over": twitchHandOver, "growing broadcast, interrupted": twitchGrowingInterrupted,
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				test(t, media)
			})
		}
	})
}

func names(entries []ports.Entry) string {
	list := make([]string, len(entries))
	for i, entry := range entries {
		list[i] = entry.Extractor + " " + entry.ID
	}
	return strings.Join(list, ", ")
}

func twitchLinks(t *testing.T, media string) {
	site := newLocalTwitch(t, media)
	now := time.Now()
	site.videos = storedVideos(now)
	resolver := twitch.Resolver{Site: site.runner(t)}
	for link, want := range map[string]string{
		localArchives: "twitch:vod v2955000001, twitch:vod v2960000002",
		localChannel:  "twitch:vod v2955000001, twitch:vod v2960000002",
		localChannel + "/clips?filter=clips&range=all":     "twitch:clips BraveKudu-TiZ_-ix",
		localChannel + "/videos?filter=collections":        "twitch:vod v2955000001",
		"https://www.twitch.tv/collections/o9zZer3IQBhTJw": "twitch:vod v2955000001",
	} {
		entries, err := resolver.Entries(t.Context(), link, domain.FetchOptions{})
		if err != nil || names(entries) != want {
			t.Errorf("%s: %s, %v; want %s", link, names(entries), err, want)
		}
		if link == localArchives && len(entries) == 2 &&
			(entries[0].StreamID != "315000000001" || entries[0].StartedAt.Unix() != now.Add(-72*time.Hour).Unix() || !entries[0].Expires) {
			t.Errorf("entry %+v", entries[0])
		}
	}

}

func twitchVideoAndClip(t *testing.T, media string) {
	site := newLocalTwitch(t, media)
	site.videos = storedVideos(time.Now())
	resolver := twitch.Resolver{Site: site.runner(t)}
	info, err := resolver.Probe(t.Context(), "https://www.twitch.tv/videos/2960000002?t=5s", domain.FetchOptions{})
	if err != nil || info.ID != "v2960000002" || info.DisplayID != "v2960000002" || info.LiveStatus != "was_live" || info.Availability != "public" ||
		info.StreamID != "315000000002" || info.WebpageURL != "https://www.twitch.tv/videos/2960000002" || info.Duration != 60 {
		t.Errorf("video %+v, %v", info, err)
	}
	clip, err := resolver.Probe(t.Context(), localChannel+"/clip/BraveKudu-TiZ_-ix", domain.FetchOptions{})
	if err != nil || clip.DisplayID != "BraveKudu-TiZ_-ix" || clip.ID != "3207364882" || clip.WebpageURL != "https://clips.twitch.tv/BraveKudu-TiZ_-ix" {
		t.Errorf("clip %+v, %v", clip, err)
	}
}

func twitchKept(t *testing.T, media string) {
	site := newLocalTwitch(t, media)
	now := time.Now()
	site.stream = runningStream(now, 15, 3000)
	kept := &localVideo{id: "2966000003", streamID: twitchStream, started: site.stream.started, stream: site.stream}
	site.videos = append([]*localVideo{kept}, storedVideos(now)...)
	resolver := twitch.Resolver{Site: site.runner(t)}

	entries, err := resolver.Entries(t.Context(), localChannel, domain.FetchOptions{})
	if err != nil || names(entries) != "twitch:vod v2955000001, twitch:vod v2960000002, twitch:vod v2966000003" ||
		!entries[2].Running || entries[2].Kind != "" {
		t.Fatalf("kept: %+v, %v", entries, err)
	}
	info, err := resolver.Probe(t.Context(), localChannel, domain.FetchOptions{})
	if err != nil || info.ID != "v2966000003" || !info.KeptBySite || info.LiveStatus != "is_live" || info.Title != "Invented title 2966000003" ||
		info.StreamID != twitchStream || info.ReleaseTimestamp != site.stream.started.Unix() {
		t.Errorf("kept: %+v, %v", info, err)
	}
	if asked := site.asked("gql StreamMetadata"); asked > 0 {
		t.Errorf("the channel was asked %d times although the video had answered", asked)
	}

}

// Only subscribers can watch the past broadcast of the running stream.
func twitchKeptForSubscribers(t *testing.T, media string) {
	site := newLocalTwitch(t, media)
	now := time.Now()
	site.stream = runningStream(now, 15, 3000)
	kept := &localVideo{id: "2966000003", streamID: twitchStream, started: site.stream.started, stream: site.stream, subscribers: true}
	site.videos = append([]*localVideo{kept}, storedVideos(now)...)
	resolver := twitch.Resolver{Site: site.runner(t)}
	address := localChannel + "?stream=" + twitchStream
	entries, err := resolver.Entries(t.Context(), localChannel, domain.FetchOptions{})
	if err != nil || names(entries) != "twitch:vod v2955000001, twitch:vod v2960000002, twitch:stream "+twitchStream ||
		entries[2].Kind != domain.JobLive || entries[2].URL != address {
		t.Errorf("for subscribers: %+v, %v", entries, err)
	}
	info, err := resolver.Probe(t.Context(), address, domain.FetchOptions{})
	if err != nil || info.ID != twitchStream || info.KeptBySite || info.Title != "What the stream is called" || info.WebpageURL != address ||
		info.ReleaseTimestamp != site.stream.started.Unix() {
		t.Errorf("direct: %+v, %v", info, err)
	}
	if _, found, err := resolver.KeptVideo(t.Context(), info, domain.FetchOptions{}); found || err != nil {
		t.Errorf("a broadcast for subscribers was found: %v %v", found, err)
	}
	site.mu.Lock()
	kept.subscribers = false
	site.mu.Unlock()
	video, found, err := resolver.KeptVideo(t.Context(), info, domain.FetchOptions{})
	requirePublicVideo(t, video, found, err)
	anotherStreamIsNotLive(t, site, resolver)
}

func requirePublicVideo(t *testing.T, video domain.Info, found bool, err error) {
	t.Helper()
	if !found || err != nil || video.WebpageURL != "https://www.twitch.tv/videos/2966000003" || !video.KeptBySite {
		t.Errorf("the public broadcast was not found: %q %v %v", video.WebpageURL, found, err)
	}
}

// Another number in the link is another stream, and a rerun is none.
func anotherStreamIsNotLive(t *testing.T, site *localTwitch, resolver twitch.Resolver) {
	t.Helper()
	if _, err := resolver.Probe(t.Context(), localChannel+"?stream=1234567", domain.FetchOptions{}); !errors.Is(err, domain.ErrNotLive) {
		t.Errorf("another number: %v", err)
	}
	site.mu.Lock()
	site.stream.kind, site.videos = "rerun", storedVideos(time.Now())
	site.mu.Unlock()
	if _, err := resolver.Probe(t.Context(), localChannel+"/live", domain.FetchOptions{}); !errors.Is(err, domain.ErrNotLive) {
		t.Errorf("rerun: %v", err)
	}
}

// yt-dlp's own messages, whatever the version that is installed says.
func twitchProblems(t *testing.T, media string) {
	site := newLocalTwitch(t, media)
	site.videos = storedVideos(time.Now())
	site.videos[0].subscribers = true
	resolver := twitch.Resolver{Site: site.runner(t)}
	for link, want := range map[string]error{
		"https://www.twitch.tv/videos/2960000002": domain.ErrMembersOnly,
		"https://www.twitch.tv/videos/1":          domain.ErrUnavailable,
		localChannel + "/live":                    domain.ErrNotLive,
		"https://www.twitch.tv/nobody_at_all":     domain.ErrUnavailable,
	} {
		if _, err := resolver.Probe(t.Context(), link, domain.FetchOptions{}); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", link, err, want)
		}
	}
	runner := site.runner(t)
	if _, err := runner.Probe(t.Context(), "https://www.twitch.tv/nobody_at_all", domain.FetchOptions{}); !errors.Is(err, domain.ErrUnavailable) {
		t.Errorf("unknown channel: %v", err)
	}
}

func twitchDownload(t *testing.T, media string) {
	site := newLocalTwitch(t, media)
	site.videos = storedVideos(time.Now())
	download, err := site.runner(t).Download(t.Context(), "https://www.twitch.tv/videos/2960000002", t.TempDir(), domain.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]bool{}
	for _, file := range download.Files {
		files[file.Name] = file.Size > 0
	}
	if !files["v2960000002.mp4"] || !files["v2960000002.info.json"] {
		t.Errorf("files %v", files)
	}
	if got := twitch.BroadcastOfInfo(download.Info); got.StreamID != "315000000002" {
		t.Errorf("the info.json does not tell the stream: %+v", got)
	}
}

// recordTwitch prepares the recording of the running stream.
func recordTwitch(t *testing.T, site *localTwitch) *realRecording {
	t.Helper()
	limits := defaultLiveLimits()
	limits.poll, limits.retryFirst = 50*time.Millisecond, time.Second
	limits.offline, limits.startPoll = 4*time.Second, 2*time.Second
	return &realRecording{
		t: t, limits: limits, kept: t.TempDir(), runner: site.runner(t),
		request: ports.LiveRecordRequest{
			JobID: "job", ID: twitchStream, URL: localChannel + "?stream=" + twitchStream, Dir: t.TempDir(),
			SegmentDuration: 10 * time.Second, ResumeSequence: 1,
			Info: domain.Info{ID: twitchStream, Extractor: "twitch:stream", ReleaseTimestamp: site.stream.started.Unix()},
		},
	}
}

// checkRecorded verifies the segments like checkMedia, for a recording that need
// not have the whole stream.
func (r *realRecording) checkRecorded(atLeast float64) {
	r.t.Helper()
	total := 0.0
	for index, segment := range r.taken {
		content, err := r.runner.inspectLive(r.t.Context(), segment.Path)
		if err != nil {
			r.t.Fatal(err)
		}
		if segment.Sequence != index+1 || content.video == nil || content.audio == nil {
			r.t.Fatalf("segment %d of %d: video %v, audio %v", segment.Sequence, index+1, content.video, content.audio)
		}
		if length := segment.EndedAt.Sub(segment.StartedAt).Seconds(); math.Abs(content.longest()-length) > 0.3 {
			r.t.Errorf("segment %d is %.2f s long, reported %.2f", segment.Sequence, content.longest(), length)
		}
		total += content.shortest()
		r.checkSync(segment, content.shortest())
	}
	if total < atLeast {
		r.t.Errorf("recorded %.1f s, want at least %.1f", total, atLeast)
	}
}

func twitchDirect(t *testing.T, media string) {
	site := newLocalTwitch(t, media)
	stream := runningStream(time.Now(), 10, 30)
	stream.waiting = true
	site.stream = stream
	recording := recordTwitch(t, site)
	result := recording.mustRecord()
	if !result.Ended || result.LiveFromStart || len(result.Files) != 1 {
		t.Errorf("result %+v", result)
	}
	recording.checkRecorded(34) // 20 segments of 2 seconds are new, and the window has some more
	if report := readReport(t, result); report.Advertising != "removed" || len(report.Gaps) != 0 || report.StreamStartedAt.Unix() != stream.started.Unix() {
		t.Errorf("report %+v", report)
	}
	if site.asked("gql FilterableVideoTower_Videos") > 0 {
		t.Error("yt-dlp looked for a video to record instead")
	}
}

// The next stream of the channel begins as soon as this one is over.
func twitchNextStream(t *testing.T, media string) {
	site := newLocalTwitch(t, media)
	site.stream = runningStream(time.Now(), 10, 20)
	site.stream.next = &localStream{id: twitchNext, kind: "live", started: time.Now(), total: 60}
	recording := recordTwitch(t, site)
	result := recording.mustRecord()
	if !result.Ended {
		t.Errorf("result %+v", result)
	}
	recording.checkRecorded(14)
	if site.asked("live "+twitchStream+"/") == 0 || site.asked("live "+twitchNext+"/") > 0 {
		t.Errorf("%d requests for the media of the next stream", site.asked("live "+twitchNext+"/"))
	}
	// Whatever happens between two rounds: a download never touches it.
	rec := &liveRecorder{request: recording.request}
	out, err := recording.runner.runSession(t.Context(), runCall{dir: t.TempDir(), args: append(append(
		liveMediaArgs(exactFormat("1080p60"), false, liveHole{}.patience()), rec.onlyThisStream()...), livePipeOutput()...)},
		recording.request.URL, domain.FetchOptions{})
	if err != nil || len(out) > 0 || site.asked("live "+twitchNext+"/") > 0 {
		t.Errorf("downloaded %d bytes of the next stream, %v", len(out), err)
	}
}

func twitchOffline(t *testing.T, media string) {
	site := newLocalTwitch(t, media)
	site.stream = runningStream(time.Now(), 8, 30)
	site.stream.away, site.stream.back, site.stream.waiting = 15, 20, true
	recording := recordTwitch(t, site)
	recording.limits.offline = 20 * time.Second
	result := recording.mustRecord()
	if !result.Ended || result.CoverageKnown {
		t.Errorf("result %+v", result)
	}
	recording.checkRecorded(14 + 18)
	gaps := readReport(t, result).Gaps
	if len(gaps) != 1 || gaps[0].Reason != "missing" || math.Abs(gaps[0].Length-10) > 0.3 {
		t.Errorf("gaps %+v, want one of 10 seconds: the clock of the stream tells it exactly", gaps)
	}
}

func readReport(t *testing.T, result ports.LiveRecordResult) recordingReport {
	t.Helper()
	if len(result.Files) != 1 {
		t.Fatalf("files %+v", result.Files)
	}
	data, err := os.ReadFile(result.Files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	var report recordingReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	return report
}

func recordLocalBroadcast(t *testing.T, media string, backlog, total int) (*localTwitch, *realRecording) {
	site := newLocalTwitch(t, media)
	site.stream = runningStream(time.Now(), backlog, total)
	site.videos = []*localVideo{{id: "2966000003", streamID: twitchStream, started: site.stream.started, stream: site.stream}}
	recording := recordTwitch(t, site)
	recording.request.ID, recording.request.URL = "v2966000003", "https://www.twitch.tv/videos/2966000003"
	recording.request.Info.ID, recording.request.Info.Extractor = "v2966000003", "twitch:vod"
	return site, recording
}

func twitchGrowing(t *testing.T, media string) {
	site, recording := recordLocalBroadcast(t, media, 15, 30)
	recording.take = func(domain.LiveSegment) {
		site.mu.Lock()
		defer site.mu.Unlock()
		site.videos[0].picture = !site.stream.live()
	}
	result := recording.mustRecord()
	if !result.Ended || !result.CoverageKnown || !result.LiveFromStart || result.FirstCapturedAt.Unix() != site.stream.started.Unix() {
		t.Errorf("result %+v", result)
	}
	recording.checkMedia()
}

func twitchGrowingInterrupted(t *testing.T, media string) {
	site, recording := recordLocalBroadcast(t, media, 10, 30)
	ctx, cancel := context.WithCancel(t.Context())
	recording.take = func(segment domain.LiveSegment) {
		site.mu.Lock()
		site.videos[0].picture = !site.stream.live()
		site.mu.Unlock()
		if segment.Sequence == 2 {
			cancel()
		}
	}
	if _, err := recording.record(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v", err)
	}
	result := recording.mustRecord()
	if !result.Ended || !result.LiveFromStart {
		t.Errorf("result %+v", result)
	}
	recording.checkMedia()
}
