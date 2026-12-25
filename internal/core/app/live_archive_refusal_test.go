package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// realItems runs one attempt with the production rules for names and
// addresses.
func (b *liveBench) realItems(change func(*LiveArchiver)) Result {
	b.t.Helper()
	runner := b.runner()
	runner.Items = realItems{}
	if change != nil {
		change(runner)
	}
	report, err := runner.ArchiveMany(b.t.Context(), []string{b.job.URL}, Options{})
	if err != nil || len(report.Results) != 1 {
		b.t.Fatalf("report = %+v, err = %v", report, err)
	}
	return report.Results[0]
}

// Keys that archive.org rejects, or a collection it refuses, do not get better
// within a run. What is not recorded now is lost, so the recording goes on and
// the footage waits on disk.
func TestLiveRefusedAccessDoesNotEndTheRecording(t *testing.T) {
	for name, refusal := range map[string]error{"keys": domain.ErrArchiveKeys, "collection": domain.ErrArchiveAccess} {
		t.Run(name, func(t *testing.T) {
			b := newLiveBench(t)
			b.archive.fails["upload"] = slices.Repeat([]error{fmt.Errorf("%w: HTTP 403", refusal)}, 3)
			b.recorder.plays(segments("one", "two"))
			b.want(b.run(Options{}), StatusBlocked, refusal)
			if len(b.waits) != 0 || b.archive.count("upload") != 3 {
				t.Errorf("waited %v and tried %d uploads; want one try per segment and one at the end",
					b.waits, b.archive.count("upload"))
			}
			if got := b.localFiles(); got[segmentName(1)] != "one" || got[segmentName(2)] != "two" {
				t.Fatalf("local files = %v, want the whole recording", got)
			}

			// After the repair the footage is uploaded and nothing is recorded again.
			b.want(b.run(Options{}), StatusDone, nil)
			b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two"})
			b.wantCleaned()
		})
	}
}

// An item with the name of this stream that comes from another video cannot
// become this job's.
func TestLiveStopsWhenItsItemNameIsTaken(t *testing.T) {
	b := newLiveBench(t)
	b.archive.fails["find"] = []error{nil, domain.ErrIdentifierTaken}
	b.recorder.plays(segments("one", "two"))
	b.want(b.run(Options{}), StatusBlocked, domain.ErrIdentifierTaken)
	if len(b.waits) != 0 || b.archive.count("upload")+b.archive.count("append") != 0 {
		t.Errorf("waited %v and sent %v", b.waits, b.archive.sent)
	}
	if b.localFiles()[segmentName(1)] != "one" {
		t.Errorf("local files = %v, want the recording", b.localFiles())
	}
}

// An upload that archive.org turned down before it stored anything creates no
// item, so an item that appears later is somebody else's.
func TestLiveRefusedUploadCreatesNoItem(t *testing.T) {
	refused := errors.Join(domain.ErrArchiveAccess, domain.ErrNothingUploaded)
	b := newLiveBench(t)
	b.archive.fails["upload"] = []error{refused, refused}
	b.recorder.plays(segments("one"))
	b.want(b.run(Options{}), StatusBlocked, domain.ErrArchiveAccess)

	b.archive.items[liveID] = map[string]string{segmentName(1): "one"}
	b.want(b.run(Options{}), StatusBlocked, domain.ErrItemOwnershipUnverified)

	// A lost answer to an earlier upload still counts.
	b = newLiveBench(t)
	b.tries = 1
	b.archive.fails["upload"] = []error{errors.New("connection reset"), refused}
	b.recorder.plays(segments("one"))
	b.run(Options{})
	b.archive.items[liveID] = map[string]string{segmentName(1): "one"}
	b.want(b.run(Options{}), StatusDone, nil)
}

// `yt2aorg jobs retry --item-is-mine` also completes the item of a stream.
func TestLiveJobCompletesAnItemTheUserClaims(t *testing.T) {
	for name, tt := range map[string]struct {
		item  string
		files map[string]string
		want  int
	}{
		"item with other footage": {liveID, map[string]string{"earlier.mkv": "footage"}, 2},
		"item with this file":     {liveID, map[string]string{segmentName(1): "one"}, 1},
		"item of another name":    {"another-item", map[string]string{"earlier.mkv": "footage"}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			b := newLiveBench(t)
			b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
				b.archive.items[liveID] = tt.files
				return segments("one")(r)
			}, segments())
			b.want(b.run(Options{}), StatusBlocked, domain.ErrItemOwnershipUnverified)

			result := b.run(Options{FillIncomplete: true, Proof: &UploadProof{OwnItem: tt.item, Now: time.Now}})
			if tt.want == 0 {
				b.want(result, StatusBlocked, domain.ErrItemOwnershipUnverified)
				return
			}
			b.want(result, StatusDone, nil)
			if got := b.archive.items[liveID]; len(got) != tt.want || got[segmentName(1)] != "one" {
				t.Errorf("item = %v", got)
			}
		})
	}
}

// Custom metadata gets the names that archive.org uses, as for videos.
func TestLiveNormalizesCustomMetadata(t *testing.T) {
	b := newLiveBench(t)
	b.recorder.plays(segments("one"))
	result := b.run(Options{Meta: map[string][]string{" My--Field ": {"value"}}})
	b.want(result, StatusDone, nil)
	if got := result.Metadata["my_field"]; !slices.Equal(got, []string{"value"}) {
		t.Errorf("metadata = %v", result.Metadata)
	}
}

// askedLiveArchive remembers the addresses it was asked about.
type askedLiveArchive struct {
	*contentArchive
	asked []domain.Info
}

func (a *askedLiveArchive) Find(ctx context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	a.asked = append(a.asked, info)
	return a.contentArchive.Find(ctx, info)
}

func otherSite(page, id string) siteAnswer {
	info := testInfo(id, page)
	info.Extractor, info.Availability, info.LiveStatus = "generic", "public", "is_live"
	info.Raw, _ = json.Marshal(map[string]string{"id": id, "extractor": "generic", "webpage_url": page})
	return siteAnswer{info: info}
}

// A stream of an unknown site is asked for with the address its item carries,
// never with a token from its link, and an item with the same public address is
// no proof that this stream is archived.
func TestLiveStreamOfAnUnknownSite(t *testing.T) {
	const page = "https://site.example/player.php?token=film1"
	b := newLiveBench(t)
	b.tries = 1 // the job's own link leads to this page of another site
	b.site.answers = []siteAnswer{otherSite(page, "player")}
	b.archive.fails["upload"] = slices.Repeat([]error{errors.New("HTTP 503 SlowDown")}, 2)
	b.recorder.plays(segments("one"))
	store := &askedLiveArchive{contentArchive: b.archive}
	useStore := func(a *LiveArchiver) { a.Archive = store }
	if result := b.realItems(useStore); result.Status != StatusFailed {
		t.Fatalf("result = %+v, want a failed upload", result)
	}
	for _, info := range store.asked {
		if info.OriginalURL != page {
			t.Errorf("the other address of the item is %q, want the full one", info.OriginalURL)
		}
	}
	before := len(store.asked)
	// The next run knows the stream only from its work directory.
	b.want(b.realItems(useStore), StatusDone, nil)
	if len(store.asked) == before {
		t.Fatal("the second run did not ask the archive")
	}
	for _, info := range store.asked {
		if info.WebpageURL != "https://site.example/player.php" {
			t.Errorf("asked for %q", info.WebpageURL)
		}
	}

	b = newLiveBench(t)
	b.site.answers = []siteAnswer{otherSite(page, "player")}
	b.archive.foreign = &domain.ExistingItem{Identifier: "generic-player", HasMedia: true}
	b.want(b.realItems(nil), StatusBlocked, domain.ErrItemUncertain)
	if len(b.recorder.requests) != 0 {
		t.Error("recorded although the user has to decide")
	}
}

// A direct link whose signature would name the public item is refused before
// archive.org is asked.
func TestLiveRefusesPrivateLink(t *testing.T) {
	const secret = "4f1c9b7a2e8d4c6fa0b1c2d3e4f50617" // #nosec G101 -- invented
	b := newLiveBench(t)
	b.site.answers = []siteAnswer{otherSite("https://media.example/get?name=live&token="+secret, "get?name=live&token="+secret)}
	result := b.realItems(nil)
	b.want(result, StatusBlocked, domain.ErrPrivateLink)
	if len(b.archive.calls)+len(b.recorder.requests) != 0 || strings.Contains(result.Identifier+result.Err.Error(), secret) {
		t.Errorf("calls = %v, result = %+v", b.archive.calls, result)
	}
}
