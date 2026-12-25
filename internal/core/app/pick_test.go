package app

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// longChannel makes channelURL a channel with count videos and returns their
// addresses.
func (e *env) longChannel(count int) []string {
	var urls []string
	e.resolver.entries[channelURL] = nil
	for i := range count {
		info := testInfo(fmt.Sprintf("channel%04d", i), fmt.Sprintf("https://www.youtube.com/watch?v=channel%04d", i))
		info.Duration = 90
		e.resolver.infos[info.WebpageURL], e.downloader.infos[info.WebpageURL] = info, info
		e.resolver.entries[channelURL] = append(e.resolver.entries[channelURL],
			ports.Entry{ID: info.ID, Extractor: "youtube", URL: info.WebpageURL, Title: info.Title})
		urls = append(urls, info.WebpageURL)
	}
	return urls
}

func (e *env) hasArchived(urls ...string) {
	for _, url := range urls {
		id := "youtube-" + url[len(url)-11:]
		e.archive.existing[id] = domain.ExistingItem{Identifier: id, HasMedia: true}
	}
}

// The same command, given again and again, works through a long channel. It
// never opens the page of a video that is archived already or that lies behind
// the limit, because each request brings a bot check closer.
func TestLimitGoesOnWhereTheLastRunEnded(t *testing.T) {
	e := newEnv()
	urls := e.longChannel(7)
	e.hasArchived(urls[0], urls[2])
	opts := Options{Collection: "mine", Limit: 2}

	report, err := e.archiver(t).ArchiveMany(t.Context(), []string{channelURL, videoURL}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Status{StatusSkipped, StatusDone, StatusSkipped, StatusDone}; !slices.Equal(statuses(report), want) {
		t.Errorf("statuses = %v, want %v", statuses(report), want)
	}
	if want := (Unseen{Links: 1, Videos: 3}); report.Unseen != want {
		t.Errorf("unseen = %+v, want %+v", report.Unseen, want)
	}
	if want := []string{urls[1], urls[3]}; !slices.Equal(e.resolver.probed, want) {
		t.Errorf("opened %v, want %v", e.resolver.probed, want)
	}

	e.hasArchived(urls[1], urls[3])
	e.resolver.probed = nil
	if _, err := e.archiver(t).ArchiveMany(t.Context(), []string{channelURL, videoURL}, opts); err != nil {
		t.Fatal(err)
	}
	if want := []string{urls[4], urls[5]}; !slices.Equal(e.resolver.probed, want) {
		t.Errorf("the second run opened %v, want %v", e.resolver.probed, want)
	}
}

// A channel is a list even when it has one video today.
func TestReportCountsLists(t *testing.T) {
	e := newEnv()
	e.longChannel(1)
	for _, tt := range []struct {
		links []string
		want  int
	}{{[]string{channelURL, videoURL}, 1}, {[]string{videoURL, video2URL}, 0}} {
		report, err := e.archiver(t).ArchiveMany(t.Context(), tt.links, Options{Collection: "mine", DryRun: true})
		if err != nil || report.Lists != tt.want {
			t.Errorf("%v: %d lists, %v; want %d", tt.links, report.Lists, err, tt.want)
		}
	}
}

// A plan must say what cannot work, or the user finds out after hours.
func TestPlanFindsVideosThatDoNotFit(t *testing.T) {
	e := newEnv()
	info := e.resolver.infos[videoURL]
	info.Filesize = 1 << 50
	e.resolver.infos[videoURL] = info
	a := e.archiver(t)
	report, err := a.ArchiveMany(t.Context(), []string{videoURL, video2URL}, Options{Collection: "mine", DryRun: true})
	if err != nil || len(report.Results) != 2 {
		t.Fatalf("report = %+v, %v", report, err)
	}
	if huge := report.Results[0]; huge.Status != StatusFailed || !errors.Is(huge.Err, domain.ErrNeedsSpace) || huge.Size != 1<<50 {
		t.Errorf("the huge video: %+v", huge)
	}
	if other := report.Results[1]; other.Status != StatusPlanned || a.claims.total != 0 {
		t.Errorf("the other video: %+v, %d bytes are still held", other, a.claims.total)
	}
}

// Where an item is decides whether it stays.
func TestSkippedVideosNameTheirCollections(t *testing.T) {
	e := newEnv()
	e.archive.existing["youtube-aaaaaaaaaaa"] = domain.ExistingItem{Identifier: "youtube-aaaaaaaaaaa", HasMedia: true, Collections: []string{"test_collection"}}
	report, err := e.archiver(t).ArchiveMany(t.Context(), []string{videoURL}, Options{DryRun: true})
	if err != nil || len(report.Results) != 1 || !slices.Equal(report.Results[0].Collections, []string{"test_collection"}) {
		t.Errorf("report = %+v, %v", report, err)
	}
}

func TestLimitedPlanTellsLengthAndSize(t *testing.T) {
	e := newEnv()
	e.longChannel(3)
	report, err := e.archiver(t).ArchiveMany(t.Context(), []string{channelURL}, Options{Collection: "mine", Limit: 2, DryRun: true})
	if err != nil || len(report.Results) != 2 {
		t.Fatalf("report = %+v, %v", report, err)
	}
	if report.Taken != 2 {
		t.Errorf("the limit counts %d videos, want 2", report.Taken)
	}
	for _, r := range report.Results {
		if r.Status != StatusPlanned || r.Duration != 90*time.Second || r.Size != 100 {
			t.Errorf("result = %+v, want a plan with length and size", r)
		}
	}
	if len(e.downloader.downloaded)+len(e.archive.uploaded) != 0 {
		t.Error("a plan downloaded or uploaded something")
	}
}

// With a limit the ID in the address is enough to ask the archive.
func TestPickDoesNotOpenYouTubeLinks(t *testing.T) {
	e := newEnv()
	e.hasArchived(videoURL)
	delete(e.resolver.entries, videoURL)
	delete(e.resolver.entries, video2URL)
	picked, err := e.archiver(t).Pick(t.Context(), []string{videoURL, "https://youtu.be/bbbbbbbbbbb?si=x"}, Options{Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(picked.Videos) != 1 || picked.Videos[0].URL != video2URL {
		t.Errorf("picked %+v, want only %s", picked.Videos, video2URL)
	}
	if len(picked.Report.Results) != 1 || !errors.Is(picked.Report.Results[0].Err, domain.ErrAlreadyArchived) {
		t.Errorf("report = %+v, want the archived video", picked.Report)
	}
}

func TestPickReportsLinksThatLeadNowhere(t *testing.T) {
	e := newEnv()
	const empty, gone = "https://videos.example/empty", "https://videos.example/gone"
	e.resolver.entries[empty] = []ports.Entry{}
	picked, err := e.archiver(t).Pick(t.Context(), []string{empty, gone, videoURL}, Options{Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(picked.Report); !slices.Equal(got, []Status{StatusFailed, StatusFailed}) || len(picked.Videos) != 1 {
		t.Errorf("report = %+v, videos = %+v", picked.Report, picked.Videos)
	}
}

// A long channel is mostly archived when a list goes on. Its videos are looked for
// together, and no further than needed: the search is for a hundred at first.
func TestPickSearchesALongChannelTogether(t *testing.T) {
	e, archive := indexEnv(1000)
	for n := range 250 {
		archive.hold(videoID(n))
	}
	archive.unsure = map[string]bool{"youtube-" + videoID(251): true}
	picked, err := e.indexed(t, archive).Pick(t.Context(), []string{channelURL}, Options{Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, video := range picked.Videos {
		got = append(got, video.ID)
	}
	if want := []string{videoID(250), videoID(251), videoID(252)}; !slices.Equal(got, want) {
		t.Errorf("picked %v, want %v", got, want)
	}
	if want := []int{100, 200}; !slices.Equal(archive.searches, want) || len(archive.finds) != 3 {
		t.Errorf("searched for %v videos together and %d alone", archive.searches, len(archive.finds))
	}
	if len(picked.Report.Results) != 250 || picked.Report.Unseen.Videos != 747 || len(e.resolver.probed) != 0 {
		t.Errorf("%d archived, unseen %+v, opened %v", len(picked.Report.Results), picked.Report.Unseen, e.resolver.probed)
	}
}

// A stream that has to be recorded is no video yet. It takes no place of the limit, and
// neither a plan nor the queue takes it.
func TestPickAndPlanLeaveRunningStreamsOut(t *testing.T) {
	e, archive := indexEnv(6)
	stream := ports.Entry{ID: "s1", Extractor: "twitch:stream", URL: "https://www.twitch.tv/someone?stream=1", Kind: domain.JobLive}
	e.resolver.entries[channelURL] = append([]ports.Entry{stream}, e.resolver.entries[channelURL]...)
	picked, err := e.indexed(t, archive).Pick(t.Context(), []string{channelURL}, Options{Limit: 5})
	if err != nil || len(picked.Videos) != 5 || picked.Videos[0].ID != videoID(0) || picked.Report.Taken != 5 {
		t.Errorf("picked %+v, %v", picked, err)
	}
	plan, err := e.indexed(t, archive).ArchiveMany(t.Context(), []string{channelURL}, Options{DryRun: true, Limit: 5})
	if err != nil || plan.Count(StatusPlanned) != 5 || plan.Taken != 5 || !slices.Equal(e.resolver.probed, []string{watch(videoID(0))}) {
		t.Errorf("plan = %+v, %v; opened %v", plan, err, e.resolver.probed)
	}
	for name, report := range map[string]Report{"queue": picked.Report, "plan": plan} {
		if len(report.Results) == 0 || report.Results[0].Status != StatusSkipped || !errors.Is(report.Results[0].Err, ErrLiveNotFinished) {
			t.Errorf("%s: %+v; want the stream first, with the reason", name, report.Results)
		}
	}
}

// A plan from the listing tells the lengths that the listing has.
func TestPlanFromTheListingTellsLengths(t *testing.T) {
	e, archive := indexEnv(6)
	for i := range e.resolver.entries[channelURL] {
		e.resolver.entries[channelURL][i].Duration = time.Duration(i) * time.Minute
	}
	plan, err := e.indexed(t, archive).ArchiveMany(t.Context(), []string{channelURL}, Options{DryRun: true, Limit: 5})
	if err != nil || plan.FromListing != 4 || plan.Taken != 5 || plan.Unseen.Videos != 1 {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	for i, r := range plan.Results {
		if r.Listed != (i > 0) || i > 0 && (r.Duration != time.Duration(i)*time.Minute || r.Size != 0) {
			t.Errorf("video %d: %+v", i, r)
		}
	}
}

// When archive.org does not answer, the video is not taken for archived.
func TestPickKeepsVideosWhoseLookupFails(t *testing.T) {
	e := newEnv()
	e.archive.findErr = errors.New("503")
	picked, err := e.archiver(t).Pick(t.Context(), []string{videoURL}, Options{Limit: 1})
	if err != nil || len(picked.Videos) != 1 {
		t.Errorf("picked %+v, %v; want the video", picked, err)
	}
}
