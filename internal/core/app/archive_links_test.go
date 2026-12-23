package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// sourceArchive is an archive that lists every verified upload under its
// identifier together with its source, like the real client does.
type sourceArchive struct {
	*fakeArchive
	mu      sync.Mutex
	pending map[string]string
	listed  map[string]string
}

func newSourceArchive(f *fakeArchive) *sourceArchive {
	return &sourceArchive{fakeArchive: f, pending: map[string]string{}, listed: map[string]string{}}
}

func (s *sourceArchive) Find(_ context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := testIdentifier(info)
	source, ok := s.listed[id]
	switch {
	case !ok:
		return domain.ExistingItem{}, false, nil
	case source != info.WebpageURL:
		return domain.ExistingItem{}, false, fmt.Errorf("%w: %s", domain.ErrIdentifierTaken, id)
	}
	return domain.ExistingItem{Identifier: id, HasMedia: true}, true, nil
}

func (s *sourceArchive) Upload(ctx context.Context, item domain.Item) error {
	s.mu.Lock()
	s.pending[item.Identifier] = item.Metadata.Get("originalurl")
	s.mu.Unlock()
	return s.fakeArchive.Upload(ctx, item)
}

func (s *sourceArchive) Verify(ctx context.Context, item domain.Item) error {
	if err := s.fakeArchive.Verify(ctx, item); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listed[item.Identifier] = s.pending[item.Identifier]
	return nil
}

// sourceItems adds the source to the metadata, as the real factory does.
type sourceItems struct{ fakeItems }

func (i sourceItems) Metadata(info domain.Info, collection string, custom map[string][]string) domain.Metadata {
	m := i.fakeItems.Metadata(info, collection, custom)
	m.Set("originalurl", info.WebpageURL)
	return m
}

// addVideo makes link lead to one video.
func (e *env) addVideo(link, extractor, id string) {
	info := testInfo(id, link)
	info.Extractor = extractor
	e.resolver.entries[link] = []ports.Entry{{ID: id, Extractor: extractor, URL: link}}
	e.resolver.infos[link] = info
	e.downloader.infos[link] = info
}

var clipLinks = []string{"https://a.example/media/clip.mp4", "https://b.example/other/clip.mp4"}

func clipEnv() *env {
	e := newEnv()
	for _, link := range clipLinks {
		e.addVideo(link, "generic", "clip")
	}
	return e
}

// TestArchiveManyReportsDifferentVideosWithOneFileName covers two links whose
// videos get the same ID and item name: the second must neither vanish from
// the report, nor count as archived, nor be uploaded into the first's item.
func TestArchiveManyReportsDifferentVideosWithOneFileName(t *testing.T) {
	for _, workers := range []int{1, 2} {
		t.Run(fmt.Sprintf("workers=%d", workers), func(t *testing.T) {
			e := clipEnv()
			a := e.archiver(t)
			a.Workers = workers
			a.Store = newSourceArchive(e.archive)
			a.Items = sourceItems{}
			rep, err := a.ArchiveMany(t.Context(), clipLinks, Options{Collection: "c"})
			if err != nil {
				t.Fatal(err)
			}
			if len(rep.Results) != 2 {
				t.Fatalf("2 links gave %d results: %+v", len(rep.Results), rep.Results)
			}
			if rep.Count(StatusDone) != 1 || rep.Count(StatusBlocked) != 1 || len(e.archive.uploaded) != 1 {
				t.Fatalf("statuses = %v, uploads = %d; want one done, one blocked", statuses(rep), len(e.archive.uploaded))
			}
			for i, res := range rep.Results {
				if res.URL != clipLinks[i] {
					t.Errorf("result %d is for %s, want %s", i, res.URL, clipLinks[i])
				}
				if res.Status == StatusBlocked && !errors.Is(res.Err, domain.ErrIdentifierTaken) {
					t.Errorf("blocked because of %v, want ErrIdentifierTaken", res.Err)
				}
			}
		})
	}
}

// TestArchiveKeepsOtherVideoOutOfUnverifiedItem covers an upload that the
// archive does not list yet: the lookup finds nothing, but writing would
// replace the first video's file.
func TestArchiveKeepsOtherVideoOutOfUnverifiedItem(t *testing.T) {
	e := clipEnv()
	e.archive.verifyErr = errors.New("not listed in time")
	a := e.archiver(t)
	a.Store = newSourceArchive(e.archive)
	a.Items = sourceItems{}
	rep, err := a.ArchiveMany(t.Context(), clipLinks, Options{Collection: "c"})
	if err != nil {
		t.Fatal(err)
	}
	// The archive will tell later whose item it is, so the second video is not
	// given up either.
	if got := statuses(rep); len(got) != 2 || got[0] != StatusFailed || got[1] != StatusFailed ||
		!errors.Is(rep.Results[1].Err, ErrItemPending) {
		t.Fatalf("results = %+v", rep.Results)
	}
	if len(e.archive.uploaded) != 1 {
		t.Errorf("uploads = %d, want 1", len(e.archive.uploaded))
	}
	// The same video may be tried again.
	e.archive.verifyErr = nil
	rep, err = a.ArchiveMany(t.Context(), clipLinks[:1], Options{Collection: "c"})
	if err != nil || rep.Count(StatusDone) != 1 {
		t.Errorf("repeated upload of the same video: %+v, %v", rep.Results, err)
	}
}

// TestArchiveSettlesConflictWithFullMetadata covers a listing whose extractor
// name differs from the video's: a conflict for the listed name is not one
// for the video.
func TestArchiveSettlesConflictWithFullMetadata(t *testing.T) {
	e := newEnv()
	link := "https://b.example/watch/clip"
	e.addVideo(link, "bsite", "clip")
	e.resolver.entries[link][0].Extractor = "generic"
	store := newSourceArchive(e.archive)
	store.listed["generic-clip"] = "https://a.example/clip"
	a := e.archiver(t)
	a.Store = store
	rep, err := a.ArchiveMany(t.Context(), []string{link}, Options{})
	if err != nil || rep.Count(StatusDone) != 1 {
		t.Fatalf("results = %+v, err = %v; want done", rep.Results, err)
	}
	if rep.Results[0].Err != nil {
		t.Errorf("finished video carries error %v", rep.Results[0].Err)
	}
}

// cleaningItems publishes addresses without their query, as the real factory
// does for tokens.
type cleaningItems struct{ sourceItems }

func (i cleaningItems) Metadata(info domain.Info, collection string, custom map[string][]string) domain.Metadata {
	info.WebpageURL, _, _ = strings.Cut(info.WebpageURL, "?")
	return i.sourceItems.Metadata(info, collection, custom)
}

// TestArchiveComparesPublishedAddress covers a link with a token: the item
// lists the address without it, and must still be recognised as the same one.
func TestArchiveComparesPublishedAddress(t *testing.T) {
	e := newEnv()
	links := []string{"https://b.example/clip.mp4?token=first", "https://b.example/clip.mp4?token=second"}
	for _, link := range links {
		e.addVideo(link, "generic", "clip")
	}
	a := e.archiver(t)
	a.Store = newSourceArchive(e.archive)
	a.Items = cleaningItems{}
	e.archive.verifyErr = errors.New("not listed in time")
	for i, want := range []Status{StatusFailed, StatusDone, StatusSkipped} {
		rep, err := a.ArchiveMany(t.Context(), links[i%2:i%2+1], Options{})
		if err != nil || len(rep.Results) != 1 || rep.Results[0].Status != want {
			t.Fatalf("run %d: results = %+v, err = %v; want %s", i+1, rep.Results, err, want)
		}
		e.archive.verifyErr = nil
	}
}

func TestArchiveManyAccountsForEveryLink(t *testing.T) {
	const (
		channel = "https://www.youtube.com/@example"
		other   = "https://www.youtube.com/@other"
	)
	section := func(base, name string) string { return base + "/" + name }
	missing := map[string]error{
		section(channel, "shorts"): fmt.Errorf("yt-dlp: %w", domain.ErrSectionMissing),
		section(other, "videos"):   domain.ErrSectionMissing,
		section(other, "shorts"):   domain.ErrSectionMissing,
	}
	for _, tt := range []struct {
		name string
		urls []string
		want []Status
		errs []error
	}{
		{"missing and empty sections",
			[]string{section(channel, "videos"), section(channel, "shorts"), section(channel, "streams")},
			[]Status{StatusDone, StatusDone, StatusSkipped, StatusSkipped},
			[]error{nil, nil, domain.ErrSectionMissing, ErrNoVideos}},
		{"order does not matter",
			[]string{section(channel, "shorts"), section(channel, "videos")},
			[]Status{StatusSkipped, StatusDone, StatusDone},
			[]error{domain.ErrSectionMissing, nil, nil}},
		{"nothing at all in one of two channels",
			[]string{section(channel, "videos"), section(other, "videos"), section(other, "shorts")},
			[]Status{StatusDone, StatusDone, StatusFailed, StatusFailed},
			[]error{nil, nil, domain.ErrSectionMissing, domain.ErrSectionMissing}},
		{"only a missing section", []string{section(channel, "shorts")},
			[]Status{StatusFailed}, []error{domain.ErrSectionMissing}},
		{"empty playlist", []string{"https://www.youtube.com/playlist?list=PLempty", videoURL},
			[]Status{StatusFailed, StatusDone}, []error{ErrNoVideos, nil}},
		{"link given twice", []string{videoURL, videoURL},
			[]Status{StatusDone, StatusSkipped}, []error{nil, ErrListedElsewhere}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv()
			a := e.archiver(t)
			a.Resolver = &failingResolver{fakeResolver: e.resolver, fail: missing}
			rep, err := a.ArchiveMany(t.Context(), tt.urls, Options{Collection: "c"})
			if err != nil {
				t.Fatal(err)
			}
			if got := statuses(rep); fmt.Sprint(got) != fmt.Sprint(tt.want) {
				t.Fatalf("statuses = %v, want %v", got, tt.want)
			}
			for i, res := range rep.Results {
				if !errors.Is(res.Err, tt.errs[i]) || res.URL == "" {
					t.Errorf("result %d: url %q, err %v; want %v", i, res.URL, res.Err, tt.errs[i])
				}
			}
		})
	}
}

func TestEntryKey(t *testing.T) {
	a := ports.Entry{ID: "video", Extractor: "generic", URL: "https://a.example/video.mp4"}
	b := ports.Entry{ID: "video", Extractor: "generic", URL: "https://b.example/video.mp4"}
	if entryKey(a) == entryKey(b) {
		t.Error("different links with one file name share a key")
	}
	first := ports.Entry{ID: "page-1", Extractor: "html5", URL: "https://a.example/page"}
	second := ports.Entry{ID: "page-2", Extractor: "html5", URL: "https://a.example/page"}
	if entryKey(first) == entryKey(second) {
		t.Error("two videos of one page share a key")
	}
	watch := ports.Entry{ID: "aaaaaaaaaaa", Extractor: "youtube", URL: videoURL}
	short := ports.Entry{ID: "aaaaaaaaaaa", Extractor: "youtube", URL: "https://www.youtube.com/shorts/aaaaaaaaaaa"}
	if entryKey(watch) != entryKey(short) {
		t.Error("two links of one YouTube video have different keys")
	}
}
