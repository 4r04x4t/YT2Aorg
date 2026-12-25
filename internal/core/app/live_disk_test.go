package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// changingDisk is a disk whose free space the test changes.
type changingDisk struct{ free atomic.Uint64 }

func (d *changingDisk) Free(string) (uint64, error) { return d.free.Load(), nil }

func liveDisk(free, reserve, limit uint64) (*Archiver, *changingDisk) {
	disk := &changingDisk{}
	disk.free.Store(free)
	return &Archiver{Disk: disk, WorkDir: "work", ReserveBytes: reserve, MaxWorkBytes: limit, UnknownSize: 100}, disk
}

func (b *liveBench) limit(archiver *Archiver) {
	b.disk = archiver.LiveDisk()
	b.disk.interval = time.Millisecond
}

// setSize creates a sparse file, so that large footage costs no time.
func setSize(t *testing.T, path string, size int64) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600) // #nosec G304 -- test directory
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(file.Truncate(size), file.Close()); err != nil {
		t.Fatal(err)
	}
}

// untilStopped records more and more until the recording is stopped. The last
// file stays on disk, as after a clean stop of ffmpeg.
func untilStopped(before func(*recording)) func(*recording) (ports.LiveRecordResult, error) {
	return func(r *recording) (ports.LiveRecordResult, error) {
		before(r)
		open := filepath.Join(r.request.Dir, segmentName(r.request.ResumeSequence+1))
		tooLong := time.After(time.Minute)
		for size := int64(1); ; size++ {
			select {
			case <-tooLong:
				r.t.Error("the recording was not stopped")
				return ports.LiveRecordResult{}, errors.New("not stopped")
			case <-r.ctx.Done():
				return ports.LiveRecordResult{}, errors.New("signal: killed")
			case <-time.After(time.Millisecond):
				setSize(r.t, open, size<<19)
			}
		}
	}
}

func TestLiveRecordingStopsAtTheDiskLimits(t *testing.T) {
	for _, tc := range []struct {
		name  string
		limit uint64
		full  func(*changingDisk)
	}{
		{name: "free space reserve", full: func(d *changingDisk) { d.free.Store(999) }},
		{name: "storage cap", limit: 250, full: func(*changingDisk) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newLiveBench(t)
			archiver, disk := liveDisk(10_000, 1_000, tc.limit)
			b.limit(archiver)
			b.recorder.plays(untilStopped(func(r *recording) {
				if err := r.deliver(1, "one"); err != nil {
					t.Error(err)
				}
				tc.full(disk)
			}), func(r *recording) (ports.LiveRecordResult, error) {
				return ports.LiveRecordResult{Ended: true}, r.deliver(2, "two")
			})
			result := b.run(Options{})
			b.want(result, StatusFailed, domain.ErrNeedsSpace)
			if !result.MadeProgress || b.localFiles()[segmentName(2)] == "" {
				t.Fatalf("result = %+v, files = %v; want progress and the open segment kept", result, b.localFiles())
			}
			if archiver.claims.total != 0 {
				t.Errorf("%d bytes stay claimed", archiver.claims.total)
			}
			// The next run hands over the kept segment although the disk is
			// still full, because that is what frees it.
			b.want(b.run(Options{}), StatusDone, nil)
			b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two"})
			b.wantCleaned()
		})
	}
}

func TestLiveRecordingDoesNotStartWithoutRoom(t *testing.T) {
	b := newLiveBench(t)
	archiver, _ := liveDisk(1_100, 1_000, 0)
	b.limit(archiver)
	b.want(b.run(Options{}), StatusFailed, domain.ErrNeedsSpace)
	if len(b.recorder.requests) != 0 {
		t.Error("recording started")
	}
}

// Waiting segments may be what fills the disk, so they are uploaded even when
// there is no room to record.
func TestLiveFullDiskDoesNotKeepWaitingSegments(t *testing.T) {
	b := newLiveBench(t)
	b.tries = 1
	stopped, broken := errors.New("connection reset"), errors.New("HTTP 503 SlowDown")
	b.archive.fails["present"] = []error{broken, broken}
	b.recorder.plays(interrupted(stopped, "one"))
	b.want(b.run(Options{}), StatusFailed, stopped)
	archiver, _ := liveDisk(1_100, 1_000, 0)
	b.limit(archiver)
	result := b.run(Options{})
	b.want(result, StatusFailed, domain.ErrNeedsSpace)
	b.wantArchived(map[string]string{segmentName(1): "one"})
	if !result.MadeProgress || len(b.localFiles()) != 0 {
		t.Errorf("result = %+v, local files = %v", result, b.localFiles())
	}
}

func TestLiveUploadOfOldFootageDoesNotTripTheGuard(t *testing.T) {
	archiver, disk := liveDisk(10, 1_000, 5)
	claim := &liveClaim{disk: archiver.LiveDisk(), dir: t.TempDir(), low: 1 << 40}
	write := func(size int64) {
		t.Helper()
		setSize(t, filepath.Join(claim.dir, "a.mkv"), size)
	}
	for _, size := range []int64{90 << 20, 90 << 20, 50 << 20, 50<<20 + 4096} {
		write(size)
		if err := claim.check(); err != nil {
			t.Fatalf("directory shrinks to %d bytes: %v", size, err)
		}
	}
	write(52 << 20)
	if err := claim.check(); !errors.Is(err, domain.ErrNeedsSpace) {
		t.Fatalf("directory grows on a full disk: %v", err)
	}
	disk.free.Store(10_000)
	if err := claim.check(); !errors.Is(err, domain.ErrNeedsSpace) {
		t.Fatalf("directory is above the storage cap: %v", err)
	}
	claim.dir = filepath.Join(claim.dir, "missing")
	if err := claim.check(); err != nil {
		t.Fatalf("an unreadable size stops the recording: %v", err)
	}
}

func TestLiveClaimGrowsWithTheRecording(t *testing.T) {
	archiver, _ := liveDisk(1<<40, 0, 10<<20)
	claim, err := archiver.LiveDisk().claim(t.Context(), t.TempDir(), domain.Info{}, time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := claim.check(); err != nil {
		t.Fatal(err)
	}
	setSize(t, filepath.Join(claim.dir, "a.mkv"), 8<<20)
	if err := claim.check(); err != nil || archiver.claims.total != 8<<20 {
		t.Fatalf("claimed %d bytes, %v; want the size of the waiting footage", archiver.claims.total, err)
	}
	claim.release()
	if archiver.claims.total != 0 {
		t.Fatalf("%d bytes stay claimed", archiver.claims.total)
	}
}

func TestLiveClaimIsSharedWithDownloads(t *testing.T) {
	archiver, _ := liveDisk(10_000, 0, 300)
	live, err := archiver.LiveDisk().claim(t.Context(), t.TempDir(), domain.Info{}, time.Minute, nil)
	if err != nil || live.size != 200 {
		t.Fatalf("claim = %+v, %v; want two segments of the assumed size", live, err)
	}
	if _, _, err := archiver.tryClaim(t.Context(), need{disk: 101, known: true}); !errors.Is(err, errWait) {
		t.Fatalf("a download that does not fit next to the recording: %v", err)
	}

	// A second recording waits like a download does, and stops waiting when
	// its job is cancelled.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := archiver.LiveDisk().claim(ctx, t.TempDir(), domain.Info{}, time.Minute, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait = %v", err)
	}
	started := make(chan error, 1)
	go func() {
		second, err := archiver.LiveDisk().claim(t.Context(), t.TempDir(), domain.Info{}, time.Minute, nil)
		if err == nil {
			second.release()
		}
		started <- err
	}()
	live.release()
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	if archiver.claims.total != 0 || archiver.claims.disk[archiver.WorkDir] != 0 {
		t.Fatalf("claims left: %+v", &archiver.claims)
	}
}

// A stream may run for days. Without a storage cap, downloads of unknown size
// use the rest of the disk instead of waiting for its end.
func TestLiveRecordingDoesNotBlockDownloadsOfUnknownSize(t *testing.T) {
	archiver, _ := liveDisk(1<<40, 1<<30, 0)
	archiver.Workers = 1
	live, err := archiver.LiveDisk().claim(t.Context(), t.TempDir(), domain.Info{Tbr: 5000}, 45*time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	for _, info := range []domain.Info{{}, {FilesizeApprox: 10 << 20}} {
		video, err := archiver.claim(ctx, info, domain.StreamsMux)
		if err != nil {
			t.Fatalf("download of %d bytes next to a live recording: %v", info.FilesizeApprox, err)
		}
		if free := uint64(1<<40 - 1<<30); video.disk > free-live.size {
			t.Errorf("download may take %d bytes, more than the recording leaves", video.disk)
		}
		archiver.release(video)
	}
	live.release()
	if archiver.claims.total != 0 || archiver.claims.disk[archiver.WorkDir] != 0 {
		t.Fatalf("claims left: %+v", &archiver.claims)
	}
}

func TestLiveDiskEstimate(t *testing.T) {
	archiver, _ := liveDisk(0, 0, 0)
	for _, tc := range []struct {
		name  string
		info  domain.Info
		limit uint64
		want  uint64
	}{
		{name: "one format", info: domain.Info{Tbr: 8, FilesizeApprox: 5}, want: 2 * 60_000},
		{name: "separate formats", info: domain.Info{RequestedFormats: []domain.Format{{Tbr: 8}, {Tbr: 4}}}, want: 2 * 90_000},
		{name: "unknown bitrate", want: 200},
		{name: "never above the storage cap", info: domain.Info{Tbr: 8}, limit: 70_000, want: 70_000},
	} {
		archiver.MaxWorkBytes = tc.limit
		if got := archiver.LiveDisk().estimate(tc.info, time.Minute); got != tc.want {
			t.Errorf("%s: %d bytes, want %d", tc.name, got, tc.want)
		}
	}
	archiver.UnknownSize = 0
	if got := archiver.LiveDisk().estimate(domain.Info{}, time.Minute); got != 70_000 {
		t.Errorf("default size above the cap: %d", got)
	}
}
