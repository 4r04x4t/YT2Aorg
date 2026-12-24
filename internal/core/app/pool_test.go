package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const bulkURL = "https://www.youtube.com/playlist?list=PLbulk"

func TestClaimsRejectArithmeticOverflow(t *testing.T) {
	t.Run("transfer estimate", func(t *testing.T) {
		a := &Archiver{WorkDir: "work", Disk: fakeDisk{free: math.MaxUint64}}
		if _, err := a.claim(t.Context(), domain.Info{Filesize: math.MaxInt64}, domain.StreamsSeparate); err == nil {
			t.Fatal("unrepresentable transfer estimate was accepted")
		}
	})
	t.Run("format estimate", func(t *testing.T) {
		a := &Archiver{WorkDir: "work", Disk: fakeDisk{free: math.MaxUint64}}
		info := domain.Info{RequestedFormats: []domain.Format{{Filesize: math.MaxInt64}, {Filesize: 1}}}
		if _, err := a.claim(t.Context(), info, domain.StreamsSeparate); !errors.Is(err, domain.ErrInvalidInfo) {
			t.Fatalf("claim err = %v, want invalid info", err)
		}
	})
	t.Run("storage limit", func(t *testing.T) {
		a := &Archiver{MaxWorkBytes: 10}
		if err := a.checkStorageCap(5, math.MaxUint64); err == nil {
			t.Fatal("wrapped storage claim was accepted")
		}
	})
	t.Run("reserve and disk", func(t *testing.T) {
		a := &Archiver{WorkDir: "work", Disk: fakeDisk{free: math.MaxUint64}, ReserveBytes: 100}
		if _, err := a.chooseDir(need{disk: math.MaxUint64 - 50}, nil); !errors.Is(err, domain.ErrNeedsSpace) {
			t.Fatalf("chooseDir err = %v, want needs space", err)
		}
	})
	t.Run("pending disk", func(t *testing.T) {
		a := &Archiver{WorkDir: "work", Disk: fakeDisk{free: math.MaxUint64}}
		if _, err := a.chooseDir(need{disk: 10}, map[string]uint64{"work": math.MaxUint64 - 5}); !errors.Is(err, errWait) {
			t.Fatalf("chooseDir err = %v, want wait", err)
		}
	})
	for _, tt := range []struct {
		name    string
		total   uint64
		data    int64
		request need
	}{
		{"total disk", math.MaxUint64 - 1, 0, need{disk: 2, data: 2}},
		{"total data", 0, math.MaxInt64 - 1, need{disk: 1, data: 2}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := &Archiver{WorkDir: "work", Disk: fakeDisk{free: math.MaxUint64}}
			a.claims.disk = map[string]uint64{}
			a.claims.changed = make(chan struct{})
			a.claims.total, a.claims.data = tt.total, tt.data
			_, _, err := a.tryClaim(t.Context(), tt.request)
			if !errors.Is(err, errWait) {
				t.Fatalf("tryClaim err = %v, want wait", err)
			}
			if a.claims.total != tt.total || a.claims.data != tt.data {
				t.Fatalf("pending claims changed: disk=%d data=%d", a.claims.total, a.claims.data)
			}
		})
	}
}

// bulkEnv returns an env whose bulkURL expands to n videos of 100 bytes.
func bulkEnv(n int) *env {
	e := newEnv()
	var entries []ports.Entry
	for i := range n {
		id := fmt.Sprintf("vid%08d", i)
		url := "https://www.youtube.com/watch?v=" + id
		info := testInfo(id, url)
		e.resolver.infos[url] = info
		e.downloader.infos[url] = info
		entries = append(entries, ports.Entry{ID: id, Extractor: "youtube", URL: url})
	}
	e.resolver.entries[bulkURL] = entries
	return e
}

// slowDownloader tracks how many downloads run at the same time.
type slowDownloader struct {
	*fakeDownloader
	active, peak atomic.Int32
}

func (d *slowDownloader) Download(ctx context.Context, url, dir string, o domain.FetchOptions) (ports.Download, error) {
	n := d.active.Add(1)
	for {
		p := d.peak.Load()
		if n <= p || d.peak.CompareAndSwap(p, n) {
			break
		}
	}
	time.Sleep(20 * time.Millisecond)
	defer d.active.Add(-1)
	return d.fakeDownloader.Download(ctx, url, dir, o)
}

func TestArchiveWorkersRunInParallelAndKeepOrder(t *testing.T) {
	e := bulkEnv(6)
	a := e.archiver(t)
	a.Workers = 3
	dl := &slowDownloader{fakeDownloader: e.downloader}
	a.Downloader = dl
	rep, err := a.Archive(context.Background(), bulkURL, Options{Collection: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Count(StatusDone) != 6 {
		t.Fatalf("done = %d: %+v", rep.Count(StatusDone), rep)
	}
	for i, r := range rep.Results {
		if want := fmt.Sprintf("youtube-vid%08d", i); r.Identifier != want {
			t.Errorf("result %d = %s, want %s (order must follow the list)", i, r.Identifier, want)
		}
	}
	if p := dl.peak.Load(); p < 2 || p > 3 {
		t.Errorf("peak parallel downloads = %d, want 2..3", p)
	}
}

func TestArchiveWorkersWaitForDiskInsteadOfOverbooking(t *testing.T) {
	e := bulkEnv(4)
	e.disk.free = 150 // room for one 100-byte video at a time
	a := e.archiver(t)
	a.Disk = e.disk
	a.Workers = 3
	dl := &slowDownloader{fakeDownloader: e.downloader}
	a.Downloader = dl
	rep, err := a.Archive(context.Background(), bulkURL, Options{Collection: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Count(StatusDone) != 4 {
		t.Fatalf("results = %+v", rep.Results)
	}
	if p := dl.peak.Load(); p != 1 {
		t.Errorf("peak parallel downloads = %d, want 1 (disk fits one video)", p)
	}
}

func TestArchiveWorkersRespectStorageAndDataCaps(t *testing.T) {
	e := bulkEnv(4)
	a := e.archiver(t)
	a.Workers = 4
	a.MaxWorkBytes = 250 // two 100-byte videos at most
	dl := &slowDownloader{fakeDownloader: e.downloader}
	a.Downloader = dl
	rep, err := a.Archive(context.Background(), bulkURL, Options{Collection: "c"})
	if err != nil || rep.Count(StatusDone) != 4 {
		t.Fatalf("rep = %+v err = %v", rep, err)
	}
	if p := dl.peak.Load(); p > 2 {
		t.Errorf("peak = %d, storage cap allows 2", p)
	}
}

func TestArchiveWaitForSpaceCancelled(t *testing.T) {
	e := bulkEnv(2)
	e.disk.free = 150
	a := e.archiver(t)
	a.Disk = e.disk
	a.Workers = 2
	ctx, cancel := context.WithCancel(context.Background())
	blocker := &blockingDownloader{fakeDownloader: e.downloader, started: make(chan struct{}), release: make(chan struct{})}
	a.Downloader = blocker
	done := make(chan error, 1)
	go func() {
		_, err := a.Archive(ctx, bulkURL, Options{Collection: "c"})
		done <- err
	}()
	<-blocker.started
	time.Sleep(20 * time.Millisecond) // second worker is now waiting for space
	cancel()
	close(blocker.release)
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// blockingDownloader blocks the first download until release is closed.
type blockingDownloader struct {
	*fakeDownloader
	once             sync.Once
	started, release chan struct{}
}

func (d *blockingDownloader) Download(ctx context.Context, url, dir string, o domain.FetchOptions) (ports.Download, error) {
	d.once.Do(func() { close(d.started); <-d.release })
	return d.fakeDownloader.Download(ctx, url, dir, o)
}

func TestArchiveWorkersStopAfterBotCheck(t *testing.T) {
	e := bulkEnv(5)
	first := e.resolver.entries[bulkURL][0].URL
	e.resolver.probeErr = map[string]error{first: domain.ErrBotCheck}
	a := e.archiver(t)
	a.Workers = 1
	rep, err := a.Archive(context.Background(), bulkURL, Options{Collection: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Count(StatusBlocked) != 5 || len(e.downloader.downloaded) != 0 {
		t.Fatalf("blocked = %d downloaded = %v", rep.Count(StatusBlocked), e.downloader.downloaded)
	}
}

func TestArchiveUsesRAMDirWhenItFits(t *testing.T) {
	tests := []struct {
		name    string
		ramFree uint64
		size    int64
		wantRAM bool
	}{
		{name: "fits", ramFree: 10_000, size: 100, wantRAM: true},
		{name: "too small", ramFree: 120, size: 100, wantRAM: false},
		{name: "unknown size stays on disk", ramFree: 10_000, size: 0, wantRAM: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv()
			setInfo(e, func(i *domain.Info) { i.FilesizeApprox = tt.size })
			a := e.archiver(t)
			a.RAMDir = t.TempDir()
			a.ReserveBytes = 50
			a.UnknownSize = 100
			e.disk.perDir = map[string]uint64{a.RAMDir: tt.ramFree}
			a.Disk = e.disk
			rep, err := a.Archive(context.Background(), videoURL, Options{})
			if err != nil || rep.Results[0].Status != StatusDone {
				t.Fatalf("rep = %+v err = %v", rep, err)
			}
			gotRAM := strings.HasPrefix(e.downloader.dirs[0], filepath.Clean(a.RAMDir))
			if gotRAM != tt.wantRAM {
				t.Errorf("download dir %s, want RAM = %v", e.downloader.dirs[0], tt.wantRAM)
			}
		})
	}
}

// countingArchive tracks concurrent uploads.
type countingArchive struct {
	*fakeArchive
	active, peak atomic.Int32
}

func (c *countingArchive) Upload(ctx context.Context, item domain.Item) error {
	n := c.active.Add(1)
	for {
		p := c.peak.Load()
		if n <= p || c.peak.CompareAndSwap(p, n) {
			break
		}
	}
	time.Sleep(20 * time.Millisecond)
	defer c.active.Add(-1)
	return c.fakeArchive.Upload(ctx, item)
}

func TestArchiveUploadSlots(t *testing.T) {
	e := bulkEnv(6)
	a := e.archiver(t)
	a.Workers = 3
	a.Uploads = 1
	store := &countingArchive{fakeArchive: e.archive}
	a.Store = store
	rep, err := a.Archive(context.Background(), bulkURL, Options{Collection: "c"})
	if err != nil || rep.Count(StatusDone) != 6 {
		t.Fatalf("rep = %+v err = %v", rep, err)
	}
	if p := store.peak.Load(); p != 1 {
		t.Errorf("peak uploads = %d, want 1", p)
	}
}

func TestAcquireUploadCancelled(t *testing.T) {
	a := &Archiver{Uploads: 1}
	release, err := a.acquireUpload(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.acquireUpload(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	release()
}
