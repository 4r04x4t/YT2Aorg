package app

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// roomyDisk is a disk on which only the downloads that wait for another attempt take
// room.
type roomyDisk struct {
	dir  string
	size uint64
	// weight is what one byte of such a download takes here.
	weight uint64
}

func (d roomyDisk) Free(string) (uint64, error) { return less(d.size, d.weight*keptBytes(d.dir)), nil }

// waitingDownload is a queue whose first job has downloaded a broadcast that it could
// not upload yet. other is the next video.
func waitingDownload(t *testing.T, disk roomyDisk) (d *Dispatcher, clock *testClock, first, other domain.Job) {
	t.Helper()
	e, clock := newEnv(), newTestClock()
	e.resolver.infos[broadcastURL(1)] = pastBroadcast(1, twitchStreamID, clock.now().Add(-24*time.Hour))
	e.downloader.infos[broadcastURL(1)] = e.resolver.infos[broadcastURL(1)]
	setInfo(e, func(info *domain.Info) { info.Availability, info.FilesizeApprox = "public", 5000 })
	store := openDispatchStore(t, clock.now)
	first = mustDispatchEnqueue(t, store, domain.Job{URL: broadcastURL(1)})
	clock.advance(time.Second)
	other = mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
	a := e.archiver(t)
	a.Items = realNames{}
	disk.dir = a.WorkDir
	d = &Dispatcher{Store: store, Owner: "worker", Now: clock.now, Kinds: []domain.JobKind{domain.JobVideo},
		Jitter: func(time.Duration) time.Duration { return 0 }, Downloaded: KeptDownloads{WorkDir: a.WorkDir}.Ready,
		RunnerFactory: func(_ context.Context, _ domain.Job, onEvent func(Event)) (ArchiveJobRunner, error) {
			a.OnEvent = onEvent
			return a, nil
		}}
	a.Disk = fakeDisk{free: math.MaxInt64}
	e.archive.uploadErr = errors.New("archive.org is down")
	mustDispatch(t, d)
	e.archive.uploadErr = nil
	a.Disk, a.ReserveBytes = disk, 1000
	if job := mustGetJob(t, store, first.ID); job.State != domain.JobQueued || keptBytes(a.WorkDir) == 0 {
		t.Fatalf("job = %s, %s", job.State, job.ErrorMessage)
	}
	return d, clock, first, other
}

// A full disk holds the queue, but not the job whose download fills it: nothing else
// would ever make room.
func TestFullDiskDoesNotHoldAFinishedDownload(t *testing.T) {
	d, clock, first, other := waitingDownload(t, roomyDisk{size: 10_000, weight: 1_000})
	store := d.Store
	mustDispatch(t, d)
	if job := mustGetJob(t, store, other.ID); job.ErrorKind != "disk_full" || job.State != domain.JobQueued {
		t.Fatalf("job = %s, %s", job.State, job.ErrorMessage)
	}
	clock.advance(40 * time.Second) // the next try of the queue is not due yet
	mustDispatch(t, d)
	if job := mustGetJob(t, store, first.ID); job.State != domain.JobDone {
		t.Fatalf("job = %s, %s", job.State, job.ErrorMessage)
	}
	clock.advance(time.Minute)
	mustDispatch(t, d)
	if job := mustGetJob(t, store, other.ID); job.State != domain.JobDone {
		t.Errorf("job = %s, %s", job.State, job.ErrorMessage)
	}
}

// A video that has no room only because of such a download waits for it. One that is
// too large anyway stops.
func TestVideoWaitsForTheRoomOfAFinishedDownload(t *testing.T) {
	d, clock, first, other := waitingDownload(t, roomyDisk{size: 6_050, weight: 1})
	store := d.Store
	mustDispatch(t, d)
	job := mustGetJob(t, store, other.ID)
	if job.State != domain.JobQueued || job.ErrorKind != "needs_space" || job.Attempts != 0 || !job.NotBefore.After(clock.now()) {
		t.Fatalf("job = %s, %s after %d attempts", job.State, job.ErrorMessage, job.Attempts)
	}
	clock.advance(time.Minute)
	mustDispatch(t, d)
	if job := mustGetJob(t, store, first.ID); job.State != domain.JobDone {
		t.Fatalf("job = %s, %s", job.State, job.ErrorMessage)
	}
	clock.advance(time.Hour)
	mustDispatch(t, d)
	if job := mustGetJob(t, store, other.ID); job.State != domain.JobDone {
		t.Errorf("job = %s, %s", job.State, job.ErrorMessage)
	}

	d, _, _, other = waitingDownload(t, roomyDisk{size: 5_500, weight: 1})
	mustDispatch(t, d)
	if job := mustGetJob(t, d.Store, other.ID); job.State != domain.JobBlocked || job.ErrorKind != "needs_space" {
		t.Errorf("too large: job = %s, %s", job.State, job.ErrorMessage)
	}
}
