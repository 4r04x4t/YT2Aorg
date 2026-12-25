package app

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// partChecker answers for the parts of a server and counts how often it looked.
type partChecker struct {
	mu      sync.Mutex
	missing map[string]bool
	looks   map[string]int
}

func (p *partChecker) check(_ context.Context, known map[string]ReadinessItem) []ReadinessItem {
	p.mu.Lock()
	defer p.mu.Unlock()
	var items []ReadinessItem
	for _, id := range []string{PartArchiveKeys, PartYtDlp, PartDeno, PartFFmpeg} {
		item, ok := known[id]
		if !ok {
			p.looks[id]++
			item = ReadinessItem{ID: id, OK: !p.missing[id], Required: id != PartDeno}
		}
		items = append(items, item)
	}
	return items
}

func (p *partChecker) set(id string, missing bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.missing[id] = missing
}

func (p *partChecker) count(id string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.looks[id]
}

func TestReadinessOpensOnce(t *testing.T) {
	t.Parallel()

	parts := &partChecker{missing: map[string]bool{PartYtDlp: true, PartDeno: true}, looks: map[string]int{}}
	var reports atomic.Int32
	gate := &Readiness{Every: time.Millisecond, Check: parts.check, OnChange: func(ReadinessReport) { reports.Add(1) }}
	wantEqual(t, "lookups before the first look", gate.CanLookUp(), true)
	wantEqual(t, "open before the first look", gate.Open(), false)
	waiting := make(chan error, 100)
	for range cap(waiting) {
		go func() { waiting <- gate.WaitReady(t.Context()) }()
	}
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan error)
	go func() { ended <- gate.Run(ctx) }()
	waitFor(t, "several looks", func() bool { return parts.count(PartYtDlp) > 3 })
	wantEqual(t, "lookups without yt-dlp", gate.CanLookUp(), false)
	wantEqual(t, "open without yt-dlp", gate.Open(), false)
	wantEqual(t, "missing", strings.Join(gate.Report().Missing(), " "), PartYtDlp)
	wantEqual(t, "looks at a part that was fine", parts.count(PartFFmpeg), 1)

	parts.set(PartYtDlp, false)
	for range cap(waiting) {
		wantErr(t, "wait", <-waiting, nil)
	}
	wantEqual(t, "open", gate.Open(), true)
	waitFor(t, "two reported changes", func() bool { return reports.Load() == 2 })
	looks := parts.count(PartYtDlp)
	time.Sleep(20 * time.Millisecond)
	wantEqual(t, "looks while everything is there", parts.count(PartYtDlp), looks)

	// Later problems do not close the gate again.
	parts.set(PartFFmpeg, true)
	report, err := gate.Refresh(t.Context())
	wantErr(t, "refresh", err, nil)
	wantEqual(t, "ready without ffmpeg", report.Ready, false)
	wantEqual(t, "still open", gate.Open(), true)
	stop()
	wantErr(t, "run", <-ended, nil)
	wantEqual(t, "a part nobody knows", gate.Report().Item("nothing").OK, false)
}

// The setup page promises to notice a repair by itself. That must also be true
// for a program that was lost after the queue had started.
func TestRepairAfterTheGateIsOpenIsNoticed(t *testing.T) {
	t.Parallel()

	parts := &partChecker{missing: map[string]bool{}, looks: map[string]int{}}
	gate := &Readiness{Every: time.Millisecond, Check: parts.check}
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan error)
	go func() { ended <- gate.Run(ctx) }()
	wantErr(t, "wait", gate.WaitReady(t.Context()), nil)
	for range 2 {
		parts.set(PartYtDlp, true)
		wantErr(t, "check now", second(gate.Refresh(t.Context())), nil)
		wantEqual(t, "lookups without yt-dlp", gate.CanLookUp(), false)
		parts.set(PartYtDlp, false)
		waitFor(t, "yt-dlp to be noticed", gate.CanLookUp)
		wantEqual(t, "ready", gate.Report().Ready, true)
	}
	stop()
	wantErr(t, "run", <-ended, nil)
}

func TestGateCanBeReleased(t *testing.T) {
	t.Parallel()

	gate := &Readiness{}
	gate.Release()
	gate.Release()
	wantEqual(t, "open", gate.Open(), true)
	wantErr(t, "wait", gate.WaitReady(t.Context()), nil)
}

func TestWaitForTheSetupEndsWithTheServer(t *testing.T) {
	t.Parallel()

	gate := &Readiness{}
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan error, 1)
	go func() { stopped <- gate.WaitReady(ctx) }()
	cancel()
	wantErr(t, "a server that stops", <-stopped, context.Canceled)
}

func TestSimultaneousChecksRunOnce(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	checks := 0
	entered, release := make(chan struct{}, 100), make(chan struct{})
	gate := &Readiness{Check: func(context.Context, map[string]ReadinessItem) []ReadinessItem {
		mu.Lock()
		checks++
		mu.Unlock()
		entered <- struct{}{}
		<-release
		return nil
	}}
	var group sync.WaitGroup
	for range 10 {
		group.Go(func() {
			if _, err := gate.Refresh(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	<-entered
	time.Sleep(50 * time.Millisecond) // the others wait now
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	wantErr(t, "a client that left", second(gate.Refresh(ctx)), context.Canceled)
	close(release)
	group.Wait()
	if checks > 2 {
		t.Errorf("%d checks for ten questions", checks)
	}
	stopping, stop := context.WithCancel(t.Context())
	gate.Check = func(context.Context, map[string]ReadinessItem) []ReadinessItem {
		stop()
		return []ReadinessItem{{ID: "x", Required: true}}
	}
	if _, err := gate.Refresh(stopping); err == nil || !gate.Report().Ready {
		t.Errorf("a check that was stopped counts: %v", err)
	}
}
