package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	gb = 1_000_000_000
	tb = 1000 * gb
)

// sizedDownloader stands for yt-dlp with files whose size the metadata does
// not tell: over the limit it fails for lack of space. Nothing of that size is
// written.
type sizedDownloader struct {
	*fakeDownloader
	sizes map[string]int64
	mu    sync.Mutex
	limit []int64
}

func (d *sizedDownloader) Download(ctx context.Context, url, dir string, o domain.FetchOptions) (ports.Download, error) {
	d.mu.Lock()
	d.limit = append(d.limit, o.MaxFilesize)
	d.mu.Unlock()
	if o.MaxFilesize > 0 && d.sizes[url] > o.MaxFilesize {
		return ports.Download{}, fmt.Errorf("%w: the media is larger than the limit", domain.ErrNeedsSpace)
	}
	return d.fakeDownloader.Download(ctx, url, dir, o)
}

// TestArchiveUnknownSizeUsesTheRoomThereIs checks the limit for a video whose
// size the site does not tell.
func TestArchiveUnknownSizeUsesTheRoomThereIs(t *testing.T) {
	reset := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	two := []domain.Format{{FormatID: "v"}, {FormatID: "a"}}
	for _, tt := range []struct {
		name    string
		size    int64
		free    uint64
		reserve uint64
		maxWork uint64
		budget  *fakeBudget
		formats []domain.Format
		// protocol is how yt-dlp gets the media; "" when it does not say.
		protocol string
		workers  int
		limits   []int64
		status   Status
		err      error
	}{
		{name: "3 GB on a large disk", size: 3 * gb, free: tb, reserve: gb, limits: []int64{tb - gb}, status: StatusDone},
		{name: "storage cap", size: 300 * gb, free: tb, maxWork: 500 * gb, limits: []int64{500 * gb}, status: StatusDone},
		{name: "merging needs the room twice", size: 200 * gb, free: tb, maxWork: 500 * gb, formats: two,
			limits: []int64{250 * gb}, status: StatusDone},
		{name: "plain file", size: 300 * gb, free: tb, maxWork: 500 * gb, protocol: "https",
			limits: []int64{500 * gb}, status: StatusDone},
		{name: "repairing a stream needs the room twice", size: 200 * gb, free: tb, maxWork: 500 * gb, protocol: "m3u8_native",
			limits: []int64{250 * gb}, status: StatusDone},
		{name: "small disk, small file", size: gb / 2, free: 2 * gb, reserve: gb, limits: []int64{gb}, status: StatusDone},
		{name: "larger than the room", size: 3 * gb, free: 3 * gb, reserve: gb, limits: []int64{2 * gb},
			status: StatusBlocked, err: domain.ErrNeedsSpace},
		{name: "no room at all", size: 1, free: gb, reserve: gb, status: StatusFailed, err: domain.ErrNeedsSpace},
		{name: "data cap covers download and upload", size: 40 * gb, free: tb,
			budget: &fakeBudget{remaining: 100 * gb, limited: true}, limits: []int64{50 * gb}, status: StatusDone},
		{name: "too large for the data cap", size: 60 * gb, free: tb,
			budget: &fakeBudget{remaining: 100 * gb, limited: true, resetAt: reset},
			limits: []int64{50 * gb}, status: StatusBlocked, err: domain.ErrDataCap},
		{name: "data cap used up", size: 1, free: tb,
			budget: &fakeBudget{limited: true, resetAt: reset}, status: StatusBlocked, err: domain.ErrDataCap},
		{name: "several workers start with a share", size: gb, free: tb, workers: 3, limits: []int64{2 * gb}, status: StatusDone},
		{name: "several workers, large file", size: 3 * gb, free: tb, workers: 3, limits: []int64{2 * gb, tb}, status: StatusDone},
		{name: "several workers, less room than a share", size: 2 * gb, free: gb, workers: 3, limits: []int64{gb},
			status: StatusBlocked, err: domain.ErrNeedsSpace},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv()
			setInfo(e, func(i *domain.Info) {
				i.FilesizeApprox, i.RequestedFormats = 0, tt.formats
				if tt.protocol != "" {
					i.Raw = []byte(`{"protocol":"` + tt.protocol + `"}`)
				}
			})
			a := e.archiver(t)
			a.Disk = fakeDisk{free: tt.free}
			a.ReserveBytes, a.MaxWorkBytes, a.Workers = tt.reserve, tt.maxWork, tt.workers
			if tt.budget != nil {
				a.Budget = tt.budget
			}
			dl := &sizedDownloader{fakeDownloader: e.downloader, sizes: map[string]int64{videoURL: tt.size}}
			a.Downloader = dl
			rep, err := a.Archive(t.Context(), videoURL, Options{})
			if err != nil {
				t.Fatal(err)
			}
			res := rep.Results[0]
			if res.Status != tt.status || !errors.Is(res.Err, tt.err) {
				t.Errorf("result = %s, %v; want %s, %v", res.Status, res.Err, tt.status, tt.err)
			}
			if fmt.Sprint(dl.limit) != fmt.Sprint(tt.limits) {
				t.Errorf("limits = %v, want %v", dl.limit, tt.limits)
			}
			if tt.err == domain.ErrDataCap {
				checkWaitsUntil(t, res.Err, reset)
			}
			if len(tt.limits) > 0 && tt.err != nil {
				checkExplainsLimit(t, res.Err, tt.err)
			}
			if a.claims.total != 0 || a.claims.data != 0 || a.claims.exclusive != 0 {
				t.Errorf("claims left behind: %+v", &a.claims)
			}
		})
	}
}

// checkWaitsUntil verifies that a job without room in the data cap goes on in
// the next period.
func checkWaitsUntil(t *testing.T, err error, reset time.Time) {
	t.Helper()
	var retry *dataCapRetryError
	if !errors.As(err, &retry) || !retry.retryAt.Equal(reset) {
		t.Errorf("err = %v, want one that waits for the next period", err)
	}
}

// checkExplainsLimit verifies what the user reads about a download that was
// larger than its limit.
func checkExplainsLimit(t *testing.T, err, want error) {
	t.Helper()
	if !strings.Contains(err.Error(), "larger than the limit") {
		t.Errorf("error %q does not say what happened", err)
	}
	if want == domain.ErrNeedsSpace && !strings.Contains(err.Error(), "does not tell the size") {
		t.Errorf("error %q does not explain the limit", err)
	}
}

// TestFailedDownloadOfUnknownSizeKeepsItsError covers failures that have
// nothing to do with the size: the job must not wait for the next period of
// the data cap, and no second download may start.
func TestFailedDownloadOfUnknownSizeKeepsItsError(t *testing.T) {
	for _, workers := range []int{1, 3} {
		t.Run(fmt.Sprintf("workers=%d", workers), func(t *testing.T) {
			e := newEnv()
			setInfo(e, func(i *domain.Info) { i.FilesizeApprox = 0 })
			e.downloader.err = map[string]error{videoURL: fmt.Errorf("%w: fragment 6 not found", domain.ErrIncompleteDownload)}
			a := e.archiver(t)
			a.Workers, a.Disk = workers, fakeDisk{free: tb}
			a.Budget = &fakeBudget{remaining: 500 * gb, limited: true, resetAt: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}
			rep, err := a.Archive(t.Context(), videoURL, Options{})
			if err != nil {
				t.Fatal(err)
			}
			res := rep.Results[0]
			if res.Status != StatusFailed || !errors.Is(res.Err, domain.ErrIncompleteDownload) || errors.Is(res.Err, domain.ErrDataCap) {
				t.Errorf("result = %s, %v; want the download's own failure", res.Status, res.Err)
			}
			if n := len(e.downloader.downloaded); n != 1 {
				t.Errorf("%d downloads, want 1", n)
			}
		})
	}
}

// repairingDownloader writes a stream and then a repaired copy of it, as
// yt-dlp does for HLS. It stops when its context ends.
type repairingDownloader struct {
	*fakeDownloader
	size int
	runs int
}

func (d *repairingDownloader) Download(ctx context.Context, url, dir string, o domain.FetchOptions) (ports.Download, error) {
	d.runs++
	names := []string{filepath.Join(dir, "stream.mp4"), filepath.Join(dir, "stream.temp.mp4")}
	for _, name := range names {
		if err := os.WriteFile(name, make([]byte, d.size), 0o600); err != nil {
			return ports.Download{}, err
		}
		select {
		case <-ctx.Done():
			return ports.Download{}, errors.New("yt-dlp was killed")
		case <-time.After(5 * watchInterval):
		}
	}
	for _, name := range names {
		if err := os.Remove(name); err != nil {
			return ports.Download{}, err
		}
	}
	return d.fakeDownloader.Download(ctx, url, dir, o)
}

// TestRepairedStreamFitsItsShare checks that a stream within its share is not
// stopped, and fetched again, because of the repaired copy.
func TestRepairedStreamFitsItsShare(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv()
		setInfo(e, func(i *domain.Info) { i.FilesizeApprox, i.Raw = 0, []byte(`{"protocol":"m3u8_native"}`) })
		a := e.archiver(t)
		a.Workers, a.UnknownSize, a.Disk = 2, 2000, fakeDisk{free: 100_000}
		dl := &repairingDownloader{fakeDownloader: e.downloader, size: 1500}
		a.Downloader = dl
		rep, err := a.Archive(t.Context(), videoURL, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if rep.Results[0].Status != StatusDone || dl.runs != 1 {
			t.Errorf("%s after %d downloads (%v), want done after 1", rep.Results[0].Status, dl.runs, rep.Results[0].Err)
		}
	})
}

// TestDirSizeCountsOpenFiles matters on Windows, where a directory listing may
// show an old size until the writing process closes the file.
func TestDirSizeCountsOpenFiles(t *testing.T) {
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "stream.part")) //nolint:gosec // G304: the test's own directory
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	for want := int64(100_000); want <= 300_000; want += 100_000 {
		if _, err := f.Write(make([]byte, 100_000)); err != nil {
			t.Fatal(err)
		}
		if got, err := dirSize(dir); err != nil || got != want {
			t.Errorf("dirSize = %d, %v; want %d", got, err, want)
		}
	}
}

// TestArchiveUnknownSizeRunsAlone checks that a video that needs all the room
// waits for the others, and that new ones wait for it.
func TestArchiveUnknownSizeRunsAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &Archiver{WorkDir: "work", Workers: 3, Disk: fakeDisk{free: tb}}
		known := domain.Info{Filesize: 100 * gb}
		first, err := a.claim(t.Context(), known, domain.StreamsMux)
		if err != nil {
			t.Fatal(err)
		}
		var (
			mu    sync.Mutex
			order []string
			wg    sync.WaitGroup
		)
		hold := func(name string, take func() (claim, error)) {
			wg.Go(func() {
				cl, err := take()
				if err != nil {
					t.Errorf("%s: %v", name, err)
					return
				}
				mu.Lock()
				order = append(order, name)
				mu.Unlock()
				time.Sleep(time.Minute)
				a.release(cl)
			})
			synctest.Wait()
		}
		hold("whole", func() (claim, error) { return a.claimWhole(t.Context(), domain.Info{}, domain.StreamsMux) })
		hold("known", func() (claim, error) { return a.claim(t.Context(), known, domain.StreamsMux) })
		hold("unknown", func() (claim, error) { return a.claim(t.Context(), domain.Info{}, domain.StreamsMux) })
		if len(order) != 0 {
			t.Errorf("%v did not wait for the running download", order)
		}
		start := time.Now()
		a.release(first)
		wg.Wait()
		if len(order) != 3 || order[0] != "whole" || time.Since(start) != 2*time.Minute {
			t.Errorf("order = %v after %v, want the waiting video alone, then the others together", order, time.Since(start))
		}
	})
}

func TestClaimWholeCancelledFreesTheOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &Archiver{WorkDir: "work", Workers: 2, Disk: fakeDisk{free: tb}}
		info := domain.Info{Filesize: gb}
		first, err := a.claim(t.Context(), info, domain.StreamsMux)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		wg.Go(func() {
			if _, err := a.claimWhole(ctx, domain.Info{}, domain.StreamsMux); !errors.Is(err, context.Canceled) {
				t.Errorf("err = %v, want context.Canceled", err)
			}
		})
		synctest.Wait()
		wg.Go(func() {
			cl, err := a.claim(t.Context(), info, domain.StreamsMux)
			if err != nil {
				t.Errorf("claim after the cancelled one: %v", err)
				return
			}
			a.release(cl)
		})
		synctest.Wait()
		cancel()
		wg.Wait()
		a.release(first)
	})
}

// growingDownloader writes a chunk per second, as a fragmented stream does,
// until it has written total or is stopped.
type growingDownloader struct {
	*fakeDownloader
	chunk, total int
	written      int
}

func (d *growingDownloader) Download(ctx context.Context, url, dir string, o domain.FetchOptions) (ports.Download, error) {
	f, err := os.Create(filepath.Join(dir, "stream.part")) //nolint:gosec // G304: the test's own directory
	if err != nil {
		return ports.Download{}, err
	}
	defer func() { _ = f.Close() }()
	for ; d.written < d.total; d.written += d.chunk {
		if _, err := f.Write(make([]byte, d.chunk)); err != nil {
			return ports.Download{}, err
		}
		select {
		case <-ctx.Done():
			return ports.Download{}, errors.New("yt-dlp was killed")
		case <-time.After(time.Second):
		}
	}
	return d.fakeDownloader.Download(ctx, url, dir, o)
}

// TestArchiveStopsUnknownSizeThatOutgrowsTheRoom covers streams that yt-dlp
// does not limit itself.
func TestArchiveStopsUnknownSizeThatOutgrowsTheRoom(t *testing.T) {
	for _, tt := range []struct {
		total  int
		status Status
	}{{total: 900, status: StatusDone}, {total: 100_000, status: StatusBlocked}} {
		t.Run(fmt.Sprint(tt.total), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEnv()
				setInfo(e, func(i *domain.Info) { i.FilesizeApprox = 0 })
				a := e.archiver(t)
				a.Disk = fakeDisk{free: 1000}
				dl := &growingDownloader{fakeDownloader: e.downloader, chunk: 100, total: tt.total}
				a.Downloader = dl
				rep, err := a.Archive(t.Context(), videoURL, Options{})
				if err != nil {
					t.Fatal(err)
				}
				res := rep.Results[0]
				if res.Status != tt.status {
					t.Fatalf("result = %s, %v; want %s", res.Status, res.Err, tt.status)
				}
				if tt.status == StatusBlocked && !errors.Is(res.Err, domain.ErrNeedsSpace) {
					t.Errorf("err = %v, want ErrNeedsSpace", res.Err)
				}
				if dl.written > 1300 {
					t.Errorf("wrote %d bytes into room for 1000", dl.written)
				}
				if left, _ := os.ReadDir(a.WorkDir); len(left) != 0 {
					t.Errorf("work directory not empty: %v", left)
				}
			})
		})
	}
}

func TestDownloadWithinKeepsCancellation(t *testing.T) {
	e := newEnv()
	a := e.archiver(t)
	ctx, cancel := context.WithCancel(t.Context())
	a.Downloader = cancellingDownloader{Downloader: e.downloader, cancel: cancel}
	_, err := a.downloadWithin(ctx, videoURL, t.TempDir(), Options{maxDownload: 1})
	if !errors.Is(err, context.Canceled) || errors.Is(err, domain.ErrNeedsSpace) {
		t.Errorf("err = %v, want the cancellation", err)
	}
}
