package app

import (
	"context"
	"errors"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// failingResolver fails Entries for chosen URLs and counts calls.
type failingResolver struct {
	*fakeResolver
	fail  map[string]error
	calls []string
}

type accessCapturingResolver struct {
	*fakeResolver
	entriesFetch map[string]domain.FetchOptions
	probeFetch   map[string]domain.FetchOptions
}

func (r *accessCapturingResolver) Entries(ctx context.Context, url string, fetch domain.FetchOptions) ([]ports.Entry, error) {
	r.entriesFetch[url] = fetch
	return r.fakeResolver.Entries(ctx, url, fetch)
}

func (r *accessCapturingResolver) Probe(ctx context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
	r.probeFetch[url] = fetch
	return r.fakeResolver.Probe(ctx, url, fetch)
}

type accessCapturingDownloader struct {
	*fakeDownloader
	fetch map[string]domain.FetchOptions
}

func (d *accessCapturingDownloader) Download(ctx context.Context, url, dir string, fetch domain.FetchOptions) (ports.Download, error) {
	d.fetch[url] = fetch
	return d.fakeDownloader.Download(ctx, url, dir, fetch)
}

func TestArchiveManySelectsFetchOptionsPerVideo(t *testing.T) {
	e := newEnv()
	archiver := e.archiver(t)
	resolver := &accessCapturingResolver{fakeResolver: e.resolver, entriesFetch: map[string]domain.FetchOptions{}, probeFetch: map[string]domain.FetchOptions{}}
	downloader := &accessCapturingDownloader{fakeDownloader: e.downloader, fetch: map[string]domain.FetchOptions{}}
	archiver.Resolver, archiver.Downloader = resolver, downloader
	opts := Options{
		Collection: "collection",
		Fetch:      domain.FetchOptions{CookiesFile: "machine", Proxy: "http://machine"},
		FetchForURL: func(_ context.Context, url string, base domain.FetchOptions) (domain.FetchOptions, error) {
			if url == videoURL {
				base.CookiesFile, base.CookieData, base.Proxy = "", []byte("first-secret"), "http://first"
				base.AgeVerified = true
			}
			return base, nil
		},
	}
	info := e.resolver.infos[videoURL]
	info.AgeLimit = 18
	e.resolver.infos[videoURL] = info
	report, err := archiver.ArchiveMany(t.Context(), []string{videoURL, video2URL}, opts)
	if err != nil || report.Count(StatusDone) != 2 {
		t.Fatalf("report statuses=%v err=%v", statuses(report), err)
	}
	for _, captured := range []map[string]domain.FetchOptions{resolver.entriesFetch, resolver.probeFetch, downloader.fetch} {
		first, second := captured[videoURL], captured[video2URL]
		if string(first.CookieData) != "first-secret" || first.Proxy != "http://first" || !first.AgeVerified {
			t.Fatal("first video did not receive its selected access")
		}
		if len(second.CookieData) != 0 || second.CookiesFile != "machine" || second.Proxy != "http://machine" || second.AgeVerified {
			t.Fatal("access leaked to the second video")
		}
	}
}

func TestArchiveManyReportsAccessSelectionFailure(t *testing.T) {
	e := newEnv()
	archiver := e.archiver(t)
	wantErr := errors.New("access store failed")
	report, err := archiver.ArchiveMany(t.Context(), []string{videoURL, video2URL}, Options{
		FetchForURL: func(_ context.Context, url string, fetch domain.FetchOptions) (domain.FetchOptions, error) {
			if url == videoURL {
				return domain.FetchOptions{}, wantErr
			}
			return fetch, nil
		},
	})
	if err != nil || len(report.Results) != 2 || !errors.Is(report.Results[0].Err, wantErr) ||
		report.Results[0].Status != StatusFailed || report.Results[1].Status != StatusDone {
		t.Fatalf("report statuses=%v err=%v", statuses(report), err)
	}
}

func (r *failingResolver) Entries(ctx context.Context, url string, o domain.FetchOptions) ([]ports.Entry, error) {
	r.calls = append(r.calls, url)
	if err := r.fail[url]; err != nil {
		return nil, err
	}
	return r.fakeResolver.Entries(ctx, url, o)
}

func TestArchiveManySpansLinks(t *testing.T) {
	e := newEnv()
	a := e.archiver(t)
	pauses := 0
	a.Pause = func(context.Context) error { pauses++; return nil }
	// videoURL appears alone and inside channelURL: archived once.
	rep, err := a.ArchiveMany(context.Background(), []string{videoURL, channelURL}, Options{Collection: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep); len(got) != 2 || rep.Count(StatusDone) != 2 {
		t.Fatalf("statuses = %v", got)
	}
	if pauses != 1 {
		t.Errorf("pauses = %d, want 1 between the two videos", pauses)
	}
}

func TestArchiveManyContinuesAfterUnresolvableLink(t *testing.T) {
	e := newEnv()
	r := &failingResolver{fakeResolver: e.resolver, fail: map[string]error{"bad": domain.ErrUnavailable}}
	a := e.archiver(t)
	a.Resolver = r
	rep, err := a.ArchiveMany(context.Background(), []string{"bad", videoURL}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	got := statuses(rep)
	if len(got) != 2 || got[0] != StatusFailed || got[1] != StatusDone {
		t.Fatalf("statuses = %v", got)
	}
}

func TestArchiveManyStopsContactingSiteAfterBotCheck(t *testing.T) {
	e := newEnv()
	r := &failingResolver{fakeResolver: e.resolver, fail: map[string]error{"first": domain.ErrBotCheck}}
	a := e.archiver(t)
	a.Resolver = r
	rep, err := a.ArchiveMany(context.Background(), []string{"first", videoURL, channelURL}, Options{Collection: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Count(StatusBlocked) != 3 || len(r.calls) != 1 || len(e.downloader.downloaded) != 0 {
		t.Fatalf("blocked=%d calls=%v downloads=%v", rep.Count(StatusBlocked), r.calls, e.downloader.downloaded)
	}
}

func TestArchiveManyBotCheckDuringVideoStopsLaterLinks(t *testing.T) {
	e := newEnv()
	e.resolver.probeErr = map[string]error{videoURL: domain.ErrBotCheck}
	rep, err := e.archiver(t).ArchiveMany(context.Background(), []string{videoURL, video2URL}, Options{Collection: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Count(StatusBlocked) != 2 || len(e.resolver.probed) != 1 {
		t.Fatalf("rep = %v probed = %v", statuses(rep), e.resolver.probed)
	}
}

func TestArchiveManyNeedsCollectionForSeveralVideos(t *testing.T) {
	e := newEnv()
	if _, err := e.archiver(t).ArchiveMany(context.Background(), []string{videoURL, video2URL}, Options{}); !errors.Is(err, ErrCollectionRequired) {
		t.Fatalf("err = %v", err)
	}
	// The same video twice is one video.
	if _, err := e.archiver(t).ArchiveMany(context.Background(), []string{videoURL, videoURL}, Options{}); err != nil {
		t.Fatalf("err = %v", err)
	}
}

func TestArchiveManyCancelled(t *testing.T) {
	e := newEnv()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.archiver(t).ArchiveMany(ctx, []string{videoURL}, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	r := &failingResolver{fakeResolver: e.resolver, fail: map[string]error{"x": context.Canceled}}
	a := e.archiver(t)
	a.Resolver = r
	ctx2, cancel2 := context.WithCancel(context.Background())
	r.fail["x"] = errors.New("killed")
	cancel2()
	if _, err := a.ArchiveMany(ctx2, []string{"x"}, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestArchiveManyEntryWithoutID(t *testing.T) {
	e := newEnv()
	e.resolver.entries["noid"] = []ports.Entry{{URL: videoURL, Extractor: "generic"}}
	rep, err := e.archiver(t).ArchiveMany(context.Background(), []string{"noid"}, Options{})
	if err != nil || len(rep.Results) != 1 {
		t.Fatalf("rep = %+v err = %v", rep, err)
	}
}
