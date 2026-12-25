package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// fullDisk is a disk of which not even the reserve is free.
func fullDisk() *changingDisk {
	disk := &changingDisk{}
	disk.free.Store(999)
	return disk
}

// No video fits, so no page is read and the rest of a list is not started.
func TestFullDiskStopsTheRun(t *testing.T) {
	e := newEnv()
	e.archive.existing["youtube-aaaaaaaaaaa"] = domain.ExistingItem{Identifier: "youtube-aaaaaaaaaaa", HasMedia: true}
	const third = "https://www.youtube.com/watch?v=ccccccccccc"
	a := e.archiver(t)
	a.Disk, a.ReserveBytes = fullDisk(), 1000
	report, err := a.ArchiveMany(t.Context(), []string{videoURL, video2URL, third}, Options{Collection: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if got := report.Results[0].Status; got != StatusSkipped {
		t.Errorf("archived video = %s", got)
	}
	for i, result := range report.Results[1:] {
		if !errors.Is(result.Err, domain.ErrDiskFull) || !errors.Is(result.Err, domain.ErrNeedsSpace) || errors.Is(result.Err, ErrNotAttempted) != (i == 1) {
			t.Errorf("video %d = %s, %v", i+2, result.Status, result.Err)
		}
	}
	if e.contacts() != 0 {
		t.Errorf("the site was asked about %v", e.resolver.probed)
	}
}

// A download in progress gives its room back, so the next video waits for it.
func TestFullDiskWhileAnotherVideoIsInWork(t *testing.T) {
	a := &Archiver{Disk: fullDisk(), ReserveBytes: 1000, WorkDir: "/work"}
	if err := a.checkDisk(); !errors.Is(err, domain.ErrDiskFull) {
		t.Errorf("err = %v", err)
	}
	a.claims.init()
	a.claims.add("/work", need{disk: 5})
	if err := a.checkDisk(); err != nil {
		t.Errorf("err = %v", err)
	}
}

// The jobs of a server whose disk is full keep their attempts. The site is left
// alone, and everything goes on when there is room again.
func TestFullDiskHoldsTheQueue(t *testing.T) {
	e := newEnv()
	setInfo(e, func(info *domain.Info) { info.Availability = "public" })
	clock, disk := newTestClock(), fullDisk()
	store := openDispatchStore(t, clock.now)
	jobs := []domain.Job{mustDispatchEnqueue(t, store, domain.Job{URL: videoURL, ChatID: 5})}
	clock.advance(time.Second)
	jobs = append(jobs, mustDispatchEnqueue(t, store, domain.Job{URL: video2URL}))
	pauses, chat := 0, &messageNotifier{}
	d := Dispatcher{Store: store, Owner: "worker", MaxAttempts: 2, Now: clock.now, Pacer: &SitePacer{}, Notifier: chat,
		Pause: func(context.Context) error { pauses++; return nil },
		RunnerFactory: func(_ context.Context, _ domain.Job, onEvent func(Event)) (ArchiveJobRunner, error) {
			a := e.archiver(t)
			a.Disk, a.ReserveBytes, a.OnEvent = disk, 1000, onEvent
			return a, nil
		}}
	for range 10 {
		mustDispatch(t, &d)
		if handled, err := d.DispatchNext(t.Context()); handled || err != nil {
			t.Fatalf("a second job ran while the disk is full: %t, %v", handled, err)
		}
		clock.advance(time.Minute)
	}
	// The first try creates the message, which then says what is wrong.
	told := chat.take()
	if want := videoURL + " queued disk_full"; len(told) != 11 || !strings.Contains(told[0], " leased") || told[1] != want || told[10] != want {
		t.Errorf("the chat was told %q", told)
	}
	if e.contacts() != 0 || pauses != 0 {
		t.Errorf("%d requests to the site, %d pauses", e.contacts(), pauses)
	}
	first := mustGetJob(t, store, jobs[0].ID)
	if first.State != domain.JobQueued || first.Attempts != 0 || first.ErrorKind != "disk_full" {
		t.Errorf("job = %s, %d attempts, %s", first.State, first.Attempts, first.ErrorKind)
	}
	disk.free.Store(1 << 30)
	for _, job := range jobs {
		mustDispatch(t, &d)
		if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobDone {
			t.Errorf("job = %s, %s", stored.State, stored.ErrorMessage)
		}
	}
}

// A video that is too large for this disk stays too large. Its page is not read
// again until somebody has made room.
func TestVideoTooLargeForTheDiskIsBlocked(t *testing.T) {
	e := newEnv()
	setInfo(e, func(info *domain.Info) { info.Availability, info.FilesizeApprox = "public", 5000 })
	store := openDispatchStore(t, time.Now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
	d := Dispatcher{Store: store, Owner: "worker", RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
		a := e.archiver(t)
		a.Disk, a.ReserveBytes = fakeDisk{free: 4000}, 1000
		return a, nil
	}}
	mustDispatch(t, &d)
	if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobBlocked || stored.ErrorKind != "needs_space" || len(e.resolver.probed) != 1 {
		t.Errorf("job = %s, %s after %d looks", stored.State, stored.ErrorKind, len(e.resolver.probed))
	}
}
