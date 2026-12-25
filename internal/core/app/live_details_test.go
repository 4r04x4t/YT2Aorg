package app

import (
	"bytes"
	"context"
	"encoding/json"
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
	liveInfoFile = "live1.info.json"
	liveText     = "live1.description"
	livePicture  = "live1.webp"
	visitor      = "203.0.113.7" // what the site writes into its answers
)

// scrubbing removes the visitor's address and nothing else.
type scrubbing struct{ fakeItems }

func (scrubbing) Scrub(raw []byte) ([]byte, error) {
	return bytes.ReplaceAll(raw, []byte(visitor), []byte("-")), nil
}

// livePageOf is the page of the stream as yt-dlp describes it.
func livePageOf(t *testing.T, title, availability, liveStatus string) domain.Info {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"id": "live1", "extractor": "youtube", "webpage_url": liveURL, "title": title, "description": "About " + title,
		"availability": availability, "live_status": liveStatus, "url": "https://media.example/?ip=" + visitor,
	})
	if err != nil {
		t.Fatal(err)
	}
	info, err := domain.ParseInfo(raw)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// scriptedDetails gives its answers in order and repeats the last one.
type scriptedDetails struct {
	b       *liveBench
	answers []detailsAnswer
	// segments is how many segments the archive had at each request.
	segments []int
}

type detailsAnswer struct {
	info    domain.Info
	picture string // no thumbnail when empty
	err     error
}

func (d *scriptedDetails) Details(_ context.Context, request ports.DetailsRequest) (ports.Download, error) {
	next := d.answers[min(len(d.segments), len(d.answers)-1)]
	count := 0
	for _, name := range d.b.archive.sent {
		if strings.HasSuffix(name, ".mkv") {
			count++
		}
	}
	d.segments = append(d.segments, count)
	if request.Timeout <= 0 || request.URL != liveURL {
		d.b.t.Errorf("request = %+v", request)
	}
	if next.err != nil {
		return ports.Download{}, next.err
	}
	found := ports.Download{Info: next.info}
	for name, content := range map[string]string{
		liveInfoFile: string(next.info.Raw), liveText: *next.info.Description, livePicture: next.picture,
	} {
		if content == "" {
			continue
		}
		path := filepath.Join(request.Dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			return ports.Download{}, err
		}
		found.Files = append(found.Files, domain.File{Name: name, Path: path, Size: int64(len(content))})
	}
	return found, nil
}

// newDetailsBench has a stream that the site calls "Start" while it runs.
func newDetailsBench(t *testing.T, answers ...detailsAnswer) (*liveBench, *scriptedDetails) {
	b := newLiveBench(t)
	details := &scriptedDetails{b: b, answers: answers}
	b.adjust = func(a *LiveArchiver) { a.Details, a.Items, a.Chat = details, scrubbing{}, domain.ChatOff }
	b.site.answers = []siteAnswer{{info: livePageOf(t, "Start", "public", "is_live")}}
	return b, details
}

// wantDetails checks the files next to the footage. "" means that there is none.
func (b *liveBench) wantDetails(title, picture string) {
	b.t.Helper()
	item := b.archive.items[liveID]
	var info struct{ Title string }
	if raw := item[liveInfoFile]; json.Unmarshal([]byte(raw), &info) != nil || info.Title != title || strings.Contains(raw, visitor) {
		b.t.Errorf("info.json = %q, want that of %q without the visitor's address", raw, title)
	}
	if item[liveText] != "About "+title || item[livePicture] != picture {
		b.t.Errorf("description = %q, thumbnail = %q; want those of %q and %q", item[liveText], item[livePicture], title, picture)
	}
	if _, exists := item[livePicture]; exists && picture == "" {
		b.t.Error("the item has an empty thumbnail")
	}
}

func TestLiveItemGetsTheFinalDetails(t *testing.T) {
	b, details := newDetailsBench(t, detailsAnswer{info: livePageOf(t, "End", "public", "was_live"), picture: "end"})
	b.site.answers = append(b.site.answers, siteAnswer{info: livePageOf(t, "Almost", "public", "was_live")})
	b.recorder.plays(segments("one", "two"))
	result := b.run(Options{})
	b.want(result, StatusDone, nil)
	b.wantDetails("End", "end")
	if len(details.segments) != 1 || details.segments[0] != 2 || len(b.waits) != 0 || len(result.Warnings) != 0 {
		t.Errorf("requested after %v segments, waits = %v, warnings = %v", details.segments, b.waits, result.Warnings)
	}
	b.wantCleaned()
}

// Another start of the job must not write the files a second time, because the
// page has changed by then.
func TestLiveDetailsAreWrittenOnce(t *testing.T) {
	broken := errors.New("HTTP 503 SlowDown")
	for name, fail := range map[string]map[string][]error{
		"not sent":     {"append": {broken}},
		"not verified": {"verify": {nil, broken}},
	} {
		t.Run(name, func(t *testing.T) {
			b, details := newDetailsBench(t,
				detailsAnswer{info: livePageOf(t, "End", "public", "was_live"), picture: "end"},
				detailsAnswer{info: livePageOf(t, "Edited later", "public", "was_live"), picture: "edited"})
			b.tries = 1
			b.site.answers = []siteAnswer{{info: livePageOf(t, "Start", "public", "was_live")}}
			b.archive.fails = fail
			b.recorder.plays(segments("one"))
			b.want(b.run(Options{}), StatusFailed, broken)
			b.want(b.run(Options{}), StatusDone, nil)
			b.wantDetails("End", "end")
			if len(details.segments) != 1 || len(b.recorder.requests) != 1 {
				t.Errorf("%d looks at the page and %d recordings", len(details.segments), len(b.recorder.requests))
			}
			sent := 0
			for _, file := range b.archive.sent {
				if file == liveInfoFile {
					sent++
				}
			}
			if sent != 1 {
				t.Errorf("info.json was sent %d times", sent)
			}
			b.wantCleaned()
		})
	}
}

// The creator deletes or closes the video right after the stream. What was public
// is archived, and nothing else.
func TestLiveDetailsOfAStreamThatIsGone(t *testing.T) {
	for name, final := range map[string]detailsAnswer{
		"deleted":      {err: domain.ErrUnavailable},
		"members only": {err: domain.ErrMembersOnly},
		"members only, with their session": {
			info: livePageOf(t, "Secret", "subscriber_only", "was_live"), picture: "secret"},
		"private": {info: livePageOf(t, "Secret", "private", "was_live"), picture: "secret"},
		"another video": {info: func() domain.Info {
			info := livePageOf(t, "Secret", "public", "was_live")
			info.ID = "live2"
			return info
		}(), picture: "secret"},
	} {
		t.Run(name, func(t *testing.T) {
			b, details := newDetailsBench(t,
				detailsAnswer{info: livePageOf(t, "During", "public", "is_live"), picture: "during"}, final)
			b.site.answers = append(b.site.answers, siteAnswer{info: livePageOf(t, "Middle", "public", "is_live")})
			b.recorder.plays(segments("one", "two", "three"))
			b.want(b.run(Options{}), StatusDone, nil)
			b.wantDetails("Middle", "during")
			// The thumbnail is fetched once while the stream runs.
			if len(details.segments) != 2 || details.segments[0] != 1 || details.segments[1] != 3 {
				t.Errorf("requested after %v segments", details.segments)
			}
			if len(b.warnings) != 1 || len(b.waits) != 0 {
				t.Errorf("warnings = %v, waits = %v", b.warnings, b.waits)
			}
			b.wantCleaned()
		})
	}
}

func TestLiveDetailsSurviveARestart(t *testing.T) {
	b, _ := newDetailsBench(t, detailsAnswer{err: domain.ErrUnavailable})
	lost := errors.New("connection lost")
	b.recorder.plays(interrupted(lost, "one"))
	b.want(b.run(Options{}), StatusFailed, lost)
	b.site.then(refused(domain.ErrUnavailable))
	b.leaveBehind("two")
	b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
		if err := r.handOver(2, false); err != nil {
			return ports.LiveRecordResult{}, err
		}
		<-r.ctx.Done()
		return ports.LiveRecordResult{}, r.ctx.Err()
	})
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantDetails("Start", "")
}

// After a long stream the site's answer can be larger than the memory. The last
// one of a normal size is good enough then.
func TestLiveDetailsSkipAnEndlessPage(t *testing.T) {
	b, _ := newDetailsBench(t, detailsAnswer{err: domain.ErrUnavailable})
	endless := livePageOf(t, "Endless", "public", "post_live")
	endless.Raw = append(bytes.TrimSuffix(endless.Raw, []byte("}")), []byte(`,"x":"`+strings.Repeat("x", maxLivePage)+`"}`)...)
	b.site.answers = append(b.site.answers, siteAnswer{info: endless})
	b.recorder.plays(segments("one"))
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantDetails("Start", "")
}

func TestLiveDetailsAreTriedAgain(t *testing.T) {
	offline := errors.New("no route to host")
	b, details := newDetailsBench(t, detailsAnswer{err: offline}, detailsAnswer{err: offline},
		detailsAnswer{info: livePageOf(t, "End", "public", "was_live"), picture: "end"})
	b.site.answers = []siteAnswer{{info: livePageOf(t, "Start", "public", "was_live")}}
	b.recorder.plays(segments("one"))
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantDetails("End", "end")
	if len(details.segments) != 3 || len(b.waits) != 2 {
		t.Errorf("%d requests, waits = %v", len(details.segments), b.waits)
	}

	// But not for hours: another stream may be waiting for the worker.
	b, _ = newDetailsBench(t, detailsAnswer{err: offline})
	b.site.answers = []siteAnswer{{info: livePageOf(t, "Start", "public", "was_live")}}
	b.recorder.plays(segments("one"))
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantDetails("Start", "")
	var waited time.Duration
	for _, wait := range b.waits {
		waited += wait
	}
	if waited == 0 || waited > liveDetailsPatience {
		t.Errorf("waited %s", waited)
	}
}

// A bot check costs the final details, not the finished recording. The site is
// left alone, and the queue learns about it.
func TestLiveDetailsStopAtABotCheck(t *testing.T) {
	b, details := newDetailsBench(t, detailsAnswer{err: domain.ErrBotCheck})
	b.site.answers = []siteAnswer{{info: livePageOf(t, "Start", "public", "was_live")}}
	b.recorder.plays(segments("one"))
	result := b.run(Options{})
	b.want(result, StatusDone, nil)
	b.wantDetails("Start", "")
	if len(details.segments) != 1 || !result.botChecked() {
		t.Errorf("%d requests, warnings = %v", len(details.segments), result.Warnings)
	}
}

// The user asked to complete an item that has an info.json already. It stays.
func TestLiveDetailsReplaceNothing(t *testing.T) {
	b, _ := newDetailsBench(t, detailsAnswer{info: livePageOf(t, "End", "public", "was_live"), picture: "end"})
	b.site.answers = []siteAnswer{{info: livePageOf(t, "Start", "public", "was_live")}}
	b.archive.foreign = &domain.ExistingItem{Identifier: liveID}
	b.archive.items[liveID] = map[string]string{liveInfoFile: "earlier"}
	b.recorder.plays(segments("one"))
	b.want(b.run(Options{FillIncomplete: true}), StatusDone, nil)
	b.wantArchived(map[string]string{segmentName(1): "one", liveInfoFile: "earlier", liveText: "About End", livePicture: "end"})
	if len(b.waits) != 0 {
		t.Errorf("waited %v for an answer that does not change", b.waits)
	}

	// When nothing new is left there is nothing to send.
	b, _ = newDetailsBench(t, detailsAnswer{info: livePageOf(t, "End", "public", "was_live"), picture: "end"})
	b.archive.foreign = &domain.ExistingItem{Identifier: liveID}
	taken := map[string]string{liveInfoFile: "earlier", liveText: "earlier", livePicture: "earlier"}
	b.archive.items[liveID] = taken
	b.recorder.plays(segments("one"))
	b.want(b.run(Options{FillIncomplete: true}), StatusDone, nil)
	taken[segmentName(1)] = "one"
	b.wantArchived(taken)
}

// Without proof that the item is this job's, nothing is added to it.
func TestLiveDetailsNeverGoToAnotherItem(t *testing.T) {
	b, details := newDetailsBench(t, detailsAnswer{info: livePageOf(t, "End", "public", "was_live"), picture: "end"})
	b.archive.items[liveID] = map[string]string{"owner.mkv": "foreign"}
	state, err := json.Marshal(liveState{VideoID: "live1", Extractor: "youtube", Identifier: liveID, URL: liveURL, Ended: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.MkdirAll(b.dir(), 0o700), os.WriteFile(filepath.Join(b.dir(), liveStateFile), state, 0o600)); err != nil {
		t.Fatal(err)
	}
	b.run(Options{})
	b.wantArchived(map[string]string{"owner.mkv": "foreign"})
	if len(details.segments) != 0 {
		t.Error("the page was looked at for nothing")
	}
}

// A file that disappeared from the disk does not keep the job from its end.
func TestLiveDetailsMayDisappear(t *testing.T) {
	b, _ := newDetailsBench(t, detailsAnswer{info: livePageOf(t, "End", "public", "was_live"), picture: "end"})
	b.site.answers = []siteAnswer{{info: livePageOf(t, "Start", "public", "was_live")}}
	b.tries = 1
	broken := errors.New("HTTP 503 SlowDown")
	b.archive.fails["append"] = []error{broken}
	b.recorder.plays(segments("one"))
	b.want(b.run(Options{}), StatusFailed, broken)
	if err := os.Remove(filepath.Join(b.dir(), liveDetailsDir, liveFinal, livePicture)); err != nil {
		t.Fatal(err)
	}
	b.warnings = nil
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantDetails("End", "")
	if len(b.warnings) != 1 || !strings.Contains(b.warnings[0].Error(), livePicture) {
		t.Errorf("warnings = %v", b.warnings)
	}
}

// The address of a channel shows whatever runs there. A picture of another stream is no
// picture of this one, also when nothing else can be fetched later.
func TestEarlyThumbnailOfAnotherStreamIsNotUsed(t *testing.T) {
	other := livePageOf(t, "Next stream", "public", "is_live")
	other.ID = "live2"
	b, details := newDetailsBench(t, detailsAnswer{info: other, picture: "next"}, detailsAnswer{err: domain.ErrNotLive})
	b.site.answers = append(b.site.answers, siteAnswer{info: livePageOf(t, "Middle", "public", "is_live")})
	b.recorder.plays(segments("one", "two", "three"))
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantDetails("Middle", "")
	if len(details.segments) != 2 || len(b.warnings) != 2 {
		t.Errorf("requested after %v segments, warnings = %v", details.segments, b.warnings)
	}
	b.wantCleaned()
}
