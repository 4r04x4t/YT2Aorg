package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	twitchStreamID  = "316000000001"
	twitchStreamURL = "https://www.twitch.tv/example_streamer?stream=" + twitchStreamID
	twitchItem      = "twitch:stream-" + twitchStreamID
	twitchKeptURL   = "https://www.twitch.tv/videos/2966000003"
)

// twitchBench is a liveBench for a stream that Twitch does not keep at first.
type twitchBench struct {
	*liveBench
	// kept are the answers to the question for a past broadcast. The last one
	// repeats; none means "there is none".
	kept    []keptAnswer
	asked   []domain.Info
	handed  []string
	began   time.Time
	blocked bool // the job for the past broadcast exists and is blocked
	handErr error
	extras  ports.ExtrasFetcher
	chat    domain.ChatMode
}

type keptAnswer struct {
	address string
	err     error
	rate    float64 // in kbit/s
}

func (b *twitchBench) KeptVideo(_ context.Context, stream domain.Info, _ domain.FetchOptions) (domain.Info, bool, error) {
	b.asked = append(b.asked, stream)
	if len(b.kept) == 0 {
		return domain.Info{}, false, nil
	}
	next := b.kept[0]
	if len(b.kept) > 1 {
		b.kept = b.kept[1:]
	}
	return domain.Info{WebpageURL: next.address, Tbr: next.rate, Duration: 3600, LiveStatus: "is_live", Raw: []byte(`{"protocol":"m3u8_native"}`)}, next.address != "", next.err
}

func (b *twitchBench) Entries(ctx context.Context, url string, opts domain.FetchOptions) ([]ports.Entry, error) {
	return b.site.Entries(ctx, url, opts)
}

func (b *twitchBench) Probe(ctx context.Context, url string, opts domain.FetchOptions) (domain.Info, error) {
	return b.site.Probe(ctx, url, opts)
}

// runningTwitch began at 10:22; the bench begins at 12:00.
func runningTwitch() siteAnswer {
	return siteAnswer{info: domain.Info{
		ID: twitchStreamID, Extractor: "twitch:stream", Title: "What the stream is called", WebpageURL: twitchStreamURL,
		StreamID: twitchStreamID, LiveStatus: "is_live", IsLive: true,
		ReleaseTimestamp: time.Date(2026, 12, 10, 10, 22, 0, 0, time.UTC).Unix(),
	}}
}

func offline() siteAnswer { return refused(domain.ErrNotLive) }

func newTwitchBench(t *testing.T) *twitchBench {
	b := &twitchBench{liveBench: newLiveBench(t)}
	b.job.URL = twitchStreamURL
	b.site.answers = []siteAnswer{runningTwitch()}
	return b
}

func (b *twitchBench) run(options Options) Result {
	b.t.Helper()
	runner := b.runner()
	runner.Resolver, runner.Extras, runner.ExtrasTimeout, runner.Chat = b, b.extras, twitchChatTime, b.chat
	runner.HandOver = func(_ context.Context, address string, began time.Time) (bool, error) {
		if _, err := os.Stat(b.dir()); b.last() > 0 && err != nil {
			b.t.Errorf("the recording was deleted before the other job existed: %v", err)
		}
		b.handed, b.began = append(b.handed, address), began
		return !b.blocked && b.handErr == nil, b.handErr
	}
	return b.runWith(runner, options)
}

func (b *twitchBench) last() int {
	segments, err := b.store.ListLiveSegments(b.t.Context(), b.job.ID)
	if err != nil {
		b.t.Fatal(err)
	}
	return len(segments)
}

func (b *twitchBench) wantItem(want ...string) {
	b.t.Helper()
	got := b.archive.items[twitchItem]
	for i, content := range want {
		if got[segmentName(i+1)] != content {
			b.t.Errorf("segment %d is %q, want %q", i+1, got[segmentName(i+1)], content)
		}
	}
	if len(got) != len(want) {
		b.t.Errorf("item holds %v, want %d files", got, len(want))
	}
}

func (b *twitchBench) wantHandedOver(result Result) {
	b.t.Helper()
	if !errors.Is(result.Err, ErrLiveHandedOver) || result.Status == StatusDone || result.ItemURL != "" {
		b.t.Fatalf("result %s, %v, %q", result.Status, result.Err, result.ItemURL)
	}
	if len(b.handed) != 1 || b.handed[0] != twitchKeptURL {
		b.t.Errorf("handed over %v", b.handed)
	}
	if len(b.archive.items) > 0 || b.archive.count("upload")+b.archive.count("append") > 0 {
		b.t.Errorf("something was published: %v", b.archive.items)
	}
	b.wantCleaned()
}

func TestTwitchStreamIsRecordedWhenTwitchDoesNotKeepIt(t *testing.T) {
	b := newTwitchBench(t)
	b.recorder.plays(segments("one", "two"))
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantItem("one", "two")
	b.wantCleaned()
	// Before the recording and before the first upload; then it stays.
	if len(b.asked) != 2 || b.asked[0].ID != twitchStreamID || len(b.handed) > 0 {
		t.Errorf("asked %d times, handed over %v", len(b.asked), b.handed)
	}
}

func TestTwitchRecordingIsHandedOver(t *testing.T) {
	kept, none := keptAnswer{address: twitchKeptURL}, keptAnswer{}
	noAnswer := keptAnswer{err: errors.New("connection refused")}
	stopped := errors.New("connection reset")
	t.Run("before it begins", func(t *testing.T) {
		b := newTwitchBench(t)
		b.kept = []keptAnswer{kept}
		b.wantHandedOver(b.run(Options{}))
		if len(b.recorder.requests) > 0 {
			t.Error("the stream was recorded, too")
		}
		if want := time.Unix(runningTwitch().info.ReleaseTimestamp, 0); !b.began.Equal(want) {
			t.Errorf("began %s, want %s", b.began, want)
		}
	})
	t.Run("the stream was over before the job ran", func(t *testing.T) {
		b := newTwitchBench(t)
		b.site.answers = []siteAnswer{offline()}
		b.kept = []keptAnswer{kept}
		b.wantHandedOver(b.run(Options{}))
		if len(b.asked) != 1 || b.asked[0].ID != twitchStreamID || b.asked[0].WebpageURL != twitchStreamURL {
			t.Errorf("asked for %+v", b.asked)
		}
	})
	t.Run("before the first upload", func(t *testing.T) {
		b := newTwitchBench(t)
		b.kept = []keptAnswer{none, kept}
		b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
			if err := r.deliver(1, "one"); !errors.Is(err, ErrLiveHandedOver) {
				t.Errorf("the recorder was told %v", err)
				return ports.LiveRecordResult{}, err
			}
			return ports.LiveRecordResult{}, errors.New("stopped")
		})
		b.wantHandedOver(b.run(Options{}))
	})
	t.Run("no answer at first", func(t *testing.T) {
		b := newTwitchBench(t)
		b.tries = 1
		b.kept = []keptAnswer{noAnswer, noAnswer, kept}
		b.recorder.plays(segments("one", "two"))
		b.wantHandedOver(b.run(Options{}))
	})
	t.Run("after a restart with segments that wait", func(t *testing.T) {
		b := newTwitchBench(t)
		b.tries = 1
		b.kept = []keptAnswer{none, noAnswer, noAnswer, kept}
		b.recorder.plays(interrupted(stopped, "one"))
		b.want(b.run(Options{}), StatusFailed, stopped)
		if len(b.archive.items) > 0 || len(b.localFiles()) != 1 {
			t.Fatalf("item %v, on disk %v", b.archive.items, b.localFiles())
		}
		b.wantHandedOver(b.run(Options{}))
	})
	t.Run("a segment of the run before is about to be uploaded", func(t *testing.T) {
		b := newTwitchBench(t)
		b.tries = 1
		b.kept = []keptAnswer{none, noAnswer, noAnswer, none, kept}
		b.recorder.plays(interrupted(stopped, "one"), func(r *recording) (ports.LiveRecordResult, error) {
			r.wantStopped()
			return ports.LiveRecordResult{}, r.ctx.Err()
		})
		b.want(b.run(Options{}), StatusFailed, stopped)
		b.wantHandedOver(b.run(Options{}))
	})
	t.Run("in a run that cannot record any more", func(t *testing.T) {
		b := newTwitchBench(t)
		b.tries = 1
		b.kept = []keptAnswer{none, noAnswer, kept}
		b.recorder.plays(interrupted(stopped, "one"))
		b.wantHandedOver(b.run(Options{}))
	})
}

func TestTwitchRecordingStays(t *testing.T) {
	kept, none := keptAnswer{address: twitchKeptURL}, keptAnswer{}
	noAnswer := keptAnswer{err: errors.New("connection refused")}
	t.Run("after the first upload", func(t *testing.T) {
		b := newTwitchBench(t)
		b.kept = []keptAnswer{none, none, kept}
		b.recorder.plays(segments("one", "two"))
		b.want(b.run(Options{}), StatusDone, nil)
		b.wantItem("one", "two")
	})
	t.Run("when the other job is blocked", func(t *testing.T) {
		b := newTwitchBench(t)
		b.kept, b.blocked = []keptAnswer{kept}, true
		b.recorder.plays(segments("one", "two"))
		b.want(b.run(Options{}), StatusDone, nil)
		b.wantItem("one", "two")
	})
	t.Run("when the other job cannot be created", func(t *testing.T) {
		b := newTwitchBench(t)
		b.tries = 1
		b.kept, b.handErr = []keptAnswer{kept}, errors.New("database is locked")
		b.recorder.plays(segments("one", "two"))
		b.want(b.run(Options{}), StatusDone, nil)
		b.wantItem("one", "two")
	})
	for name, answer := range map[string]keptAnswer{
		"when nobody can tell": noAnswer, "after a bot check": {err: domain.ErrBotCheck},
	} {
		t.Run(name, func(t *testing.T) {
			b := newTwitchBench(t)
			b.tries = 2
			b.kept = []keptAnswer{answer}
			held := 0
			b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
				result, err := segments("one", "two")(r)
				held = len(b.localFiles())
				return result, err
			})
			b.want(b.run(Options{}), StatusDone, nil)
			b.wantItem("one", "two")
			if errors.Is(answer.err, domain.ErrBotCheck) && len(b.asked) != 5 {
				t.Errorf("asked %d times, want once at each occasion while a segment can wait, and twice at the end", len(b.asked))
			}
			if held != 2 {
				t.Errorf("%d segments waited for an answer while the stream was running, want 2", held)
			}
			b.wantCleaned()
		})
	}
	t.Run("an upload whose answer was lost", func(t *testing.T) {
		b := newTwitchBench(t)
		b.tries = 1
		b.kept = []keptAnswer{none, none, kept}
		b.archive.fail("upload", errors.New("connection reset"))
		b.recorder.plays(segments("one", "two"))
		b.run(Options{})
		if len(b.handed) > 0 {
			t.Error("the item may exist already, but the recording was handed over")
		}
	})
	t.Run("in a dry run", func(t *testing.T) {
		b := newTwitchBench(t)
		b.kept = []keptAnswer{kept}
		b.want(b.run(Options{DryRun: true}), StatusPlanned, nil)
		b.site.then(offline())
		b.want(b.run(Options{DryRun: true}), StatusSkipped, domain.ErrNotLive)
		if len(b.asked)+len(b.handed) > 0 {
			t.Error("a dry run changed the queue")
		}
	})
	t.Run("on other sites", func(t *testing.T) {
		b := newTwitchBench(t)
		b.kept = []keptAnswer{kept}
		b.job.URL, b.site.answers = liveURL, []siteAnswer{running()}
		b.recorder.plays(segments("one"))
		b.want(b.run(Options{}), StatusDone, nil)
		if len(b.asked) > 0 {
			t.Error("asked for the past broadcast of another site")
		}
	})
}

// A stream that is over is one that the site refuses: the rules of
// live_access.go decide what may be published.
func TestTwitchStreamIsOver(t *testing.T) {
	stopped := errors.New("connection reset")
	t.Run("before it was recorded", func(t *testing.T) {
		b := newTwitchBench(t)
		b.site.answers = []siteAnswer{offline()}
		b.want(b.run(Options{}), StatusSkipped, domain.ErrNotLive)
		if len(b.recorder.requests) > 0 || len(b.archive.items) > 0 {
			t.Error("something was recorded or published")
		}
	})
	t.Run("at the last segment", func(t *testing.T) {
		b := newTwitchBench(t)
		b.site.answers = []siteAnswer{runningTwitch(), runningTwitch(), offline()}
		b.recorder.plays(segments("one", "two"))
		b.want(b.run(Options{}), StatusDone, nil)
		b.wantItem("one", "two")
	})
	t.Run("while the server was off", func(t *testing.T) {
		b := newTwitchBench(t)
		b.recorder.plays(interrupted(stopped, "one"), onlyLeftovers(domain.ErrNotLive, false, 2))
		b.want(b.run(Options{}), StatusFailed, stopped)
		b.leaveBehind("two")
		b.site.then(offline())
		b.waits = nil
		result := b.run(Options{})
		b.want(result, StatusDone, nil)
		b.wantItem("one", "two")
		if len(b.waits) == 0 || b.waits[0] != liveGoneCheck {
			t.Errorf("waited %v; one offline answer is not enough", b.waits)
		}
		// The metadata of the first run is still there.
		if got := b.recorder.requests[1].Info; got.ID != twitchStreamID || got.ReleaseTimestamp != runningTwitch().info.ReleaseTimestamp ||
			result.Title != "What the stream is called" {
			t.Errorf("info %+v, title %q", got, result.Title)
		}
	})
}

func TestRecordingNote(t *testing.T) {
	at := func(text string) time.Time {
		when, err := time.Parse("2006-01-02 15:04", text)
		if err != nil {
			t.Fatal(err)
		}
		return when
	}
	const reason = "because Twitch keeps no public past broadcast of it."
	for name, tc := range map[string]struct {
		captured string
		started  string
		coverage liveCoverage
		tooLarge bool
		want     string
	}{
		"past broadcast without room": {"2026-12-23 14:05", "2026-12-23 10:22", liveCoverage{Known: true}, true,
			"Recorded while it was live, from 2026-12-23 14:05 UTC. The stream had begun at 10:22 UTC; the first 3 h 43 min are missing, " +
				"because the past broadcast was too large for the computer that recorded it."},
		"hours": {"2026-12-23 14:05", "2026-12-23 10:22", liveCoverage{Known: true}, false,
			"Recorded while it was live, from 2026-12-23 14:05 UTC. The stream had begun at 10:22 UTC; the first 3 h 43 min are missing, " + reason},
		"minutes, over midnight": {"2026-12-23 00:05", "2026-12-22 23:50", liveCoverage{Known: true}, false,
			"Recorded while it was live, from 2026-12-23 00:05 UTC. The stream had begun at 2026-12-22 23:50 UTC; the first 15 min are missing, " + reason},
		"at once": {"2026-12-23 10:22", "2026-12-23 10:22", liveCoverage{Known: true}, false,
			"Recorded while it was live, from 2026-12-23 10:22 UTC. The first moments may be missing, " + reason},
		"start unknown": {"2026-12-23 10:22", "", liveCoverage{Known: true}, false,
			"Recorded while it was live, from 2026-12-23 10:22 UTC. What was before is missing, " + reason},
		"nothing proved": {"", "2026-12-23 10:22", liveCoverage{}, false,
			"Recorded while it was live. The stream had begun at 2026-12-23 10:22 UTC; its beginning is missing, " + reason},
		"from the beginning": {"2026-12-23 10:22", "2026-12-23 10:22", liveCoverage{Known: true, FromStart: true}, false,
			"Recorded while it was live, from 2026-12-23 10:22 UTC."},
	} {
		started := int64(0)
		if tc.started != "" {
			started = at(tc.started).Unix()
		}
		if tc.captured != "" {
			tc.coverage.FirstCapturedAt = at(tc.captured)
		}
		if got := recordingNote(tc.coverage, started, tc.tooLarge); got != tc.want {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, tc.want)
		}
	}
}

// archive.org takes the metadata only with the first upload.
func TestTwitchNoteIsPartOfTheFirstUpload(t *testing.T) {
	b := newTwitchBench(t)
	b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
		segment := r.closed(1, "one")
		segment.CoverageKnown, segment.CapturedAt = true, segment.StartedAt
		err := r.onSegment(r.ctx, segment)
		return ports.LiveRecordResult{Ended: err == nil, CoverageKnown: true, FirstCapturedAt: segment.CapturedAt}, err
	})
	archive := &metadataArchive{contentArchive: b.archive}
	runner := b.runner()
	runner.Resolver, runner.Archive, runner.Chat = b, archive, domain.ChatOff
	report, err := runner.ArchiveMany(t.Context(), []string{b.job.URL}, Options{Meta: map[string][]string{"notes": {"Mine."}}})
	if err != nil {
		t.Fatal(err)
	}
	b.want(report.Results[0], StatusDone, nil)
	for _, metadata := range []domain.Metadata{archive.created, report.Results[0].Metadata} {
		if notes := metadata["notes"]; len(notes) != 2 || notes[0] != "Mine." || !strings.Contains(notes[1], "the first 1 h 38 min are missing") {
			t.Errorf("notes %q", notes)
		}
	}
}

type metadataArchive struct {
	*contentArchive
	created domain.Metadata
}

func (a *metadataArchive) Upload(ctx context.Context, item domain.Item) error {
	a.created = item.Metadata
	return a.contentArchive.Upload(ctx, item)
}

// withReport ends a recording like the recorder of a direct stream, which writes
// a report next to the segments.
func withReport(report string, contents ...string) func(*recording) (ports.LiveRecordResult, error) {
	return func(r *recording) (ports.LiveRecordResult, error) {
		result, err := segments(contents...)(r)
		name := twitchStreamID + ".recording.json"
		result.Files = append(result.Files, domain.File{Name: name, Path: r.write(name, report), Size: int64(len(report))})
		return result, err
	}
}

func TestRecordingReportIsPublishedWithoutAChat(t *testing.T) {
	const report = `{"from_start":false,"advertising":"unknown","gaps":[]}`
	for _, chat := range []domain.ChatMode{"", domain.ChatOff, domain.ChatMessages} {
		b := newTwitchBench(t)
		fetcher := &broadcastChat{lines: chatLine}
		b.chat, b.extras = chat, fetcher
		b.recorder.plays(withReport(report, "one"))
		b.want(b.run(Options{}), StatusDone, nil)
		if got := b.archive.items[twitchItem]; len(got) != 2 || got[twitchStreamID+".recording.json"] != report {
			t.Errorf("chat %q: item %v", chat, got)
		}
		if len(fetcher.requests) > 0 {
			t.Errorf("chat %q: a direct stream has no chat replay to ask for", chat)
		}
		if len(b.warnings) > 0 {
			t.Errorf("chat %q: warnings %v", chat, b.warnings)
		}
		b.wantCleaned()
	}
	// The recorder returns no files when the site has ended the stream.
	b := newTwitchBench(t)
	b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
		if _, err := withReport(report, "one")(r); err != nil {
			return ports.LiveRecordResult{}, err
		}
		b.site.then(offline())
		return ports.LiveRecordResult{}, domain.ErrNotLive
	})
	b.want(b.run(Options{}), StatusDone, nil)
	if got := b.archive.items[twitchItem]; got[twitchStreamID+".recording.json"] != report {
		t.Errorf("after a refusal: item %v", got)
	}
}

// twitchChatTime is the configured extras_timeout of the tests.
const twitchChatTime = 2 * time.Hour

// broadcastChat answers like the fetcher for Twitch chats.
type broadcastChat struct {
	requests []ports.ChatReplayRequest
	lines    string
	err      error
}

func (c *broadcastChat) Comments(context.Context, ports.CommentsRequest) (string, error) {
	return "", errors.New("Twitch has no comments")
}

func (c *broadcastChat) ChatReplay(_ context.Context, request ports.ChatReplayRequest) (string, error) {
	c.requests = append(c.requests, request)
	if c.lines == "" {
		return "", c.err
	}
	path := filepath.Join(request.Dir, "chat.live_chat.json")
	return path, errors.Join(os.WriteFile(path, []byte(c.lines), 0o600), c.err)
}

// want verifies the requests for the chat of a finished broadcast.
func (c *broadcastChat) want(t *testing.T, count int, id string) {
	t.Helper()
	if c == nil {
		return
	}
	if len(c.requests) != count {
		t.Errorf("%d requests for the chat, want %d", len(c.requests), count)
	}
	for _, request := range c.requests {
		if request.Info.ID != id || request.Info.LiveStatus != "was_live" || request.Info.IsLive || request.Timeout != twitchChatTime {
			t.Errorf("request %+v", request)
		}
	}
}

// With twitch.live: record, a running past broadcast is recorded. Its chat can
// be fetched after the end.
func TestChatOfARecordedBroadcast(t *testing.T) {
	const id, item = "v2966000003", "twitch:vod-v2966000003"
	video := func(status string) siteAnswer {
		return siteAnswer{info: domain.Info{
			ID: id, Extractor: "twitch:vod", Title: "Invented title", WebpageURL: twitchKeptURL, LiveStatus: status, IsLive: status == "is_live",
			StreamID: twitchStreamID, ReleaseTimestamp: runningTwitch().info.ReleaseTimestamp,
		}}
	}
	for name, tc := range map[string]struct {
		chat     domain.ChatMode
		fetcher  *broadcastChat
		files    int
		warnings int
		requests int
	}{
		"fetched":        {domain.ChatMessages, &broadcastChat{lines: chatLine}, 3, 0, 1},
		"cut":            {domain.ChatMessages, &broadcastChat{lines: chatLine, err: errors.New("cut")}, 3, 1, 1},
		"refused":        {domain.ChatMessages, &broadcastChat{err: errors.New("refused")}, 1, 1, 1},
		"nobody wrote":   {domain.ChatMessages, &broadcastChat{}, 1, 0, 1},
		"not wanted":     {domain.ChatOff, &broadcastChat{lines: chatLine}, 1, 0, 0},
		"not configured": {domain.ChatMessages, nil, 1, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			b := newTwitchBench(t)
			b.job.URL, b.chat = twitchKeptURL, tc.chat
			b.site.answers = []siteAnswer{video("is_live"), video("post_live")}
			if tc.fetcher != nil {
				b.extras = tc.fetcher
			}
			b.recorder.plays(segments("one"))
			b.want(b.run(Options{}), StatusDone, nil)
			if got := b.archive.items[item]; len(got) != tc.files || got[segmentName(1)] != "one" ||
				tc.files > 1 && got[id+".live_chat.json"] != chatLine {
				t.Errorf("item %v, want %d files", got, tc.files)
			}
			if len(b.warnings) != tc.warnings {
				t.Errorf("warnings %v", b.warnings)
			}
			if len(b.asked) > 0 {
				t.Error("asked for the past broadcast of a past broadcast")
			}
			b.wantCleaned()
			tc.fetcher.want(t, tc.requests, id)
		})
	}
}
