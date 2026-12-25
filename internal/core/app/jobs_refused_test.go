package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// checkingSite answers with one error per link, and notes every request.
type checkingSite struct {
	fakeResolver
	errs  map[string]error
	asked []string
}

func (s *checkingSite) Probe(ctx context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
	s.asked = append(s.asked, url)
	if err := s.errs[url]; err != nil {
		return domain.Info{}, err
	}
	return s.fakeResolver.Probe(ctx, url, fetch)
}

func (s *checkingSite) Entries(ctx context.Context, url string, fetch domain.FetchOptions) ([]ports.Entry, error) {
	s.asked = append(s.asked, url)
	if err := s.errs[url]; err != nil {
		return nil, err
	}
	return s.fakeResolver.Entries(ctx, url, fetch)
}

const (
	goodLink    = "https://www.youtube.com/watch?v=aaaaaaaaaaa"
	checkedLink = "https://www.youtube.com/watch?v=bbbbbbbbbbb"
	lastLink    = "https://www.youtube.com/watch?v=ccccccccccc"
	goneLink    = "https://www.youtube.com/watch?v=ddddddddddd"
	channelLink = "https://www.youtube.com/@invented/videos"
	otherLink   = "https://example.test/one"
)

func newCheckingSite() *checkingSite {
	return &checkingSite{errs: map[string]error{}, fakeResolver: fakeResolver{
		infos: map[string]domain.Info{goodLink: {ID: "aaaaaaaaaaa", Title: "Known title"}, checkedLink: {}, lastLink: {}, goneLink: {}},
		entries: map[string][]ports.Entry{
			channelLink: {{ID: "eeeeeeeeeee", Extractor: "youtube", URL: "https://www.youtube.com/watch?v=eeeeeeeeeee", Title: "Listed title"},
				{ID: "fffffffffff", Extractor: "youtube", URL: "https://www.youtube.com/watch?v=fffffffffff"}},
			otherLink: {{ID: "one", Extractor: "generic", URL: otherLink}},
		},
	}}
}

func addresses(jobs []domain.Job) (urls []string) {
	for _, job := range jobs {
		urls = append(urls, job.URL)
	}
	return urls
}

// The advice after a bot check is to give the links to the server, which waits by
// itself. So a bot check must not keep them out of the queue, and after it nobody
// asks the site again.
func TestSubmitQueuesTheLinksThatMeetABotCheck(t *testing.T) {
	t.Parallel()
	clock, site := newTestClock(), newCheckingSite()
	store := openDispatchStore(t, clock.now)
	site.errs[checkedLink] = fmt.Errorf("yt-dlp: %w", domain.ErrBotCheck)
	submitter := JobSubmitter{Store: store, Resolver: site, Now: clock.now}
	options := Options{Collection: "x"}

	jobs, err := submitter.Submit(t.Context(), []string{goodLink, checkedLink, lastLink, channelLink, otherLink}, options, 0, 0)
	var refused *UnqueuedLinksError
	if !errors.As(err, &refused) || len(refused.Links) != 1 || refused.Links[0].URL != channelLink {
		t.Fatalf("refused: %v", err)
	}
	var paused *SitePausedError
	if !errors.As(refused.Links[0].Err, &paused) || paused.Site != "youtube.com" || !paused.Until.After(clock.now()) || !errors.Is(err, domain.ErrBotCheck) {
		t.Errorf("the channel is refused because of %v", refused.Links[0].Err)
	}
	if want := []string{goodLink, checkedLink, lastLink, otherLink}; !slices.Equal(addresses(jobs), want) {
		t.Errorf("queued %q, want %q", addresses(jobs), want)
	}
	if want := []string{goodLink, checkedLink, otherLink, otherLink}; !slices.Equal(site.asked, want) {
		t.Errorf("asked %q, want %q", site.asked, want)
	}
	if until, ok, err := store.PausedUntil(t.Context(), "youtube.com"); err != nil || !ok || !until.Equal(paused.Until) {
		t.Errorf("the pause is not kept: %v, %v, %v", until, ok, err)
	}

}

// A channel cannot be read during the pause, whoever began it.
func TestSubmitRefusesAChannelDuringThePause(t *testing.T) {
	t.Parallel()
	clock, site := newTestClock(), newCheckingSite()
	store := openDispatchStore(t, clock.now)
	if err := store.PauseSite(t.Context(), "youtube.com", clock.now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	submitter, options := JobSubmitter{Store: store, Resolver: site, Now: clock.now}, Options{Collection: "x"}
	var paused *SitePausedError
	if _, err := submitter.Submit(t.Context(), []string{channelLink}, options, 0, 0); !errors.As(err, &paused) || len(site.asked) > 0 {
		t.Errorf("a channel during the pause: %v after %q", err, site.asked)
	}
	clock.advance(24 * time.Hour)
	if jobs, err := submitter.Submit(t.Context(), []string{channelLink}, options, 0, 0); err != nil || len(jobs) != 2 {
		t.Errorf("after the pause: %d jobs, %v", len(jobs), err)
	}
}

// One dead link must not throw away a whole list.
func TestSubmitNamesTheLinksThatItCannotQueue(t *testing.T) {
	t.Parallel()
	store, site := openDispatchStore(t, time.Now), newCheckingSite()
	site.errs[goneLink] = fmt.Errorf("yt-dlp: %w", domain.ErrUnavailable)
	jobs, err := JobSubmitter{Store: store, Resolver: site}.Submit(t.Context(), []string{goneLink, goodLink}, Options{Collection: "x"}, 0, 0)
	var refused *UnqueuedLinksError
	if !errors.As(err, &refused) || len(refused.Links) != 1 || refused.Links[0].URL != goneLink || !errors.Is(err, domain.ErrUnavailable) {
		t.Errorf("refused: %v", err)
	}
	if !slices.Equal(addresses(jobs), []string{goodLink}) || jobs[0].Options.Title != "Known title" {
		t.Errorf("queued %+v", jobs)
	}

	ctx, stop := context.WithCancel(t.Context())
	site.errs[goodLink] = context.Canceled
	stop()
	if _, err := (JobSubmitter{Store: store, Resolver: site}).Submit(ctx, []string{goodLink}, Options{}, 0, 0); !errors.Is(err, context.Canceled) || errors.As(err, &refused) {
		t.Errorf("a stopped command: %v", err)
	}
}

// A list needs a collection. Reading it first can take minutes.
func TestSubmitAsksForACollectionFirst(t *testing.T) {
	t.Parallel()
	for _, links := range [][]string{{channelLink}, {goodLink, lastLink}, {"https://www.youtube.com/playlist?list=PL0000000000000001"}} {
		site := newCheckingSite()
		_, err := JobSubmitter{Store: openDispatchStore(t, time.Now), Resolver: site}.Submit(t.Context(), links, Options{}, 0, 0)
		if !errors.Is(err, ErrCollectionRequired) || len(site.asked) > 0 {
			t.Errorf("%q: %v after %q", links, err, site.asked)
		}
	}
	site := newCheckingSite()
	jobs, err := JobSubmitter{Store: openDispatchStore(t, time.Now), Resolver: site}.Submit(t.Context(), []string{goodLink, goodLink}, Options{}, 0, 0)
	if err != nil || len(jobs) != 1 {
		t.Errorf("one video: %d jobs, %v", len(jobs), err)
	}
}
