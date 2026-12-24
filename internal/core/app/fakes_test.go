package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// fakeResolver returns fixed entries and infos keyed by URL.
type fakeResolver struct {
	mu         sync.Mutex
	entries    map[string][]ports.Entry
	entriesErr error
	infos      map[string]domain.Info
	probeErr   map[string]error
	probed     []string
}

func (f *fakeResolver) Entries(_ context.Context, url string, _ domain.FetchOptions) ([]ports.Entry, error) {
	if f.entriesErr != nil {
		return nil, f.entriesErr
	}
	return f.entries[url], nil
}

func (f *fakeResolver) Probe(_ context.Context, url string, _ domain.FetchOptions) (domain.Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.probed = append(f.probed, url)
	if err := f.probeErr[url]; err != nil {
		return domain.Info{}, err
	}
	info, ok := f.infos[url]
	if !ok {
		return domain.Info{}, errors.New("no such video")
	}
	return info, nil
}

// fakeDownloader writes a media file and an info.json into dir.
type fakeDownloader struct {
	mu         sync.Mutex
	infos      map[string]domain.Info
	err        map[string]error
	downloaded []string
	dirs       []string
}

func (f *fakeDownloader) Download(_ context.Context, url, dir string, _ domain.FetchOptions) (ports.Download, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.downloaded = append(f.downloaded, url)
	f.dirs = append(f.dirs, dir)
	if err := f.err[url]; err != nil {
		return ports.Download{}, err
	}
	info := f.infos[url]
	media := filepath.Join(dir, info.ID+".webm")
	infoPath := filepath.Join(dir, info.ID+".info.json")
	if err := os.WriteFile(media, []byte("media"), 0o600); err != nil {
		return ports.Download{}, err
	}
	if err := os.WriteFile(infoPath, info.Raw, 0o600); err != nil {
		return ports.Download{}, err
	}
	return ports.Download{Info: info, Files: []domain.File{
		{Name: info.ID + ".webm", Path: media, Size: 5},
		{Name: info.ID + ".info.json", Path: infoPath, Size: int64(len(info.Raw))},
	}}, nil
}

// fakeArchive records uploads and answers Find from a set of identifiers.
type fakeArchive struct {
	mu        sync.Mutex
	existing  map[string]domain.ExistingItem
	findErr   error
	uploadErr error
	verifyErr error
	uploaded  []domain.Item
	// infoAtUpload holds the info.json content seen at upload time.
	infoAtUpload map[string]string
}

func (f *fakeArchive) Find(_ context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	if f.findErr != nil {
		return domain.ExistingItem{}, false, f.findErr
	}
	item, ok := f.existing[testIdentifier(info)]
	return item, ok, nil
}

func (f *fakeArchive) Upload(_ context.Context, item domain.Item) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.uploadErr != nil {
		return f.uploadErr
	}
	if f.infoAtUpload == nil {
		f.infoAtUpload = map[string]string{}
	}
	for _, file := range item.Files {
		if filepath.Ext(file.Name) == ".json" {
			data, err := os.ReadFile(file.Path)
			if err != nil {
				return err
			}
			f.infoAtUpload[item.Identifier] = string(data)
		}
	}
	f.uploaded = append(f.uploaded, item)
	return nil
}

func (f *fakeArchive) UploadWithRetryCharge(ctx context.Context, item domain.Item, _ func(context.Context, int64) error) error {
	return f.Upload(ctx, item)
}

func (f *fakeArchive) Append(_ context.Context, item domain.Item) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploaded = append(f.uploaded, item)
	return f.uploadErr
}

func (f *fakeArchive) Verify(context.Context, domain.Item) error { return f.verifyErr }

func (f *fakeArchive) Present(context.Context, domain.Item) (bool, error) { return false, nil }

// fakeDisk reports a fixed amount of free space, optionally per directory.
type fakeDisk struct {
	free   uint64
	err    error
	perDir map[string]uint64
}

func (f fakeDisk) Free(dir string) (uint64, error) {
	if v, ok := f.perDir[dir]; ok {
		return v, nil
	}
	return f.free, f.err
}

// fakeItems is a minimal ItemFactory.
type fakeItems struct{ scrubErr error }

func testIdentifier(info domain.Info) string { return info.Extractor + "-" + info.ID }

func (fakeItems) Identifier(info domain.Info) string { return testIdentifier(info) }

func (fakeItems) Metadata(info domain.Info, collection string, custom map[string][]string) domain.Metadata {
	m := domain.Metadata{}
	m.Set("title", info.Title)
	m.Set("collection", collection)
	for k, v := range custom {
		m.Set(k, v...)
	}
	return m
}

func (f fakeItems) Scrub(_ []byte) ([]byte, error) {
	if f.scrubErr != nil {
		return nil, f.scrubErr
	}
	return []byte(`{"scrubbed":true}`), nil
}
