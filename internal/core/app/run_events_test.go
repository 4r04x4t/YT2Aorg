package app

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
)

// told lists the kinds of events with their numbers.
func told(events []Event) (list []string) {
	for _, e := range events {
		text := string(e.Kind)
		if e.Position > 0 {
			text += fmt.Sprintf(" %d/%d", e.Position, e.Of)
		}
		if e.Total > 0 {
			text += fmt.Sprintf(" of %d", e.Total)
		}
		list = append(list, text)
	}
	return list
}

// A large channel is read for minutes. Nobody should think that the program hangs.
func TestLongRunSaysWhatItDoes(t *testing.T) {
	e, archive := indexEnv(5)
	archive.hold(videoID(1), videoID(3))
	a := e.indexed(t, archive)
	a.Pause = a.AnnouncedPause(2*time.Second, 2*time.Second)
	waited := time.Now()
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if _, err := a.ArchiveMany(ctx, []string{"https://www.youtube.com/@example/shorts", channelURL}, Options{Collection: "c"}); err == nil || time.Since(waited) > 2*time.Second {
		t.Fatalf("err = %v after %s", err, time.Since(waited))
	}
	want := []string{"listing", "listing", "found of 5", "searching of 5", "archived of 5",
		"checking 1/5", "downloading 1/5", "uploading 1/5", "verifying 1/5", "done 1/5", "checking 3/5", "pausing"}
	if got := told(e.events); !slices.Equal(got, want) {
		t.Errorf("events = %q\nwant     %q", got, want)
	}
	if last := e.events[len(e.events)-1]; last.Wait != 2*time.Second {
		t.Errorf("pause = %s", last.Wait)
	}
}

func TestShortRunIsQuiet(t *testing.T) {
	e := newEnv()
	a := e.archiver(t)
	a.Pause = a.AnnouncedPause(0, 0)
	if _, err := a.ArchiveMany(t.Context(), []string{videoURL}, Options{}); err != nil {
		t.Fatal(err)
	}
	if got := told(e.events); !slices.Equal(got, []string{"checking", "downloading", "uploading", "verifying", "done"}) {
		t.Errorf("events = %q", got)
	}
}

// `jobs add` prints its result at the end, so it says what it does as well.
func TestSubmitSaysWhatItDoes(t *testing.T) {
	e, archive := indexEnv(5)
	submit, _ := submitter(t, e, archive)
	var events []Event
	options := Options{Collection: "c", OnEvent: func(event Event) { events = append(events, event) }}
	if _, err := submit.Submit(t.Context(), []string{videoURL, channelURL}, options, 0, 0); err != nil {
		t.Fatal(err)
	}
	if got := told(events); !slices.Equal(got, []string{"listing", "found of 5", "searching of 5"}) {
		t.Errorf("events = %q", got)
	}
}

// A plan must not use up the requests that archiving needs: only the first page is
// read, and the rest is planned from the listing.
func TestPlanOfAChannelReadsOnePage(t *testing.T) {
	for name, tc := range map[string]struct {
		details bool
		pages   int
	}{"from the listing": {false, 1}, "with all details": {true, 5}} {
		t.Run(name, func(t *testing.T) {
			e, archive := indexEnv(7)
			archive.hold(videoID(0), videoID(3))
			a := e.indexed(t, archive)
			report, err := a.ArchiveMany(t.Context(), []string{channelURL}, Options{DryRun: true, PlanDetails: tc.details})
			if err != nil {
				t.Fatal(err)
			}
			if got := len(e.resolver.probed); got != tc.pages {
				t.Errorf("%d pages were read, want %d", got, tc.pages)
			}
			if report.FromListing != 5-tc.pages || report.Count(StatusPlanned) != 5 || report.Count(StatusSkipped) != 2 || len(report.Results) != 7 {
				t.Errorf("%d from the listing, results %v", report.FromListing, statuses(report))
			}
			second := report.Results[2]
			if second.Identifier != "youtube-"+videoID(2) || second.Title == "" || (second.Metadata != nil) != tc.details {
				t.Errorf("second video = %+v", second)
			}
			if len(e.downloader.downloaded) != 0 {
				t.Error("a dry run downloaded something")
			}
		})
	}
}

// The plan of a few videos stays complete.
func TestPlanOfAFewVideosReadsAllPages(t *testing.T) {
	e, archive := indexEnv(3)
	report, err := e.indexed(t, archive).ArchiveMany(t.Context(), []string{channelURL}, Options{DryRun: true})
	if err != nil || len(e.resolver.probed) != 3 || report.FromListing != 0 {
		t.Errorf("%d pages, %d from the listing, %v", len(e.resolver.probed), report.FromListing, err)
	}
}
