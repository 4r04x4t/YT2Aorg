package app

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/itemclaim"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// twoPrograms are the server, which works on job-7, and `yt2aorg archive` beside it. Each
// has an archive.org of its own, which shows nothing of what the other one sends: that is
// how it looks until a new item is listed.
type twoPrograms struct {
	t              *testing.T
	server, hand   *env
	atServer       *Archiver
	atHand         *Archiver
	begun, release chan struct{}
}

func newTwoPrograms(t *testing.T) *twoPrograms {
	t.Helper()
	p := &twoPrograms{t: t, server: newEnv(), hand: newEnv(), begun: make(chan struct{}), release: make(chan struct{})}
	p.atServer, p.atHand = p.server.archiver(t), p.hand.archiver(t)
	dir := itemclaim.Dir{Path: filepath.Join(t.TempDir(), "items")}
	p.atServer.Claims, p.atHand.Claims = dir, dir
	return p
}

func (p *twoPrograms) byServer() Result {
	report, err := p.atServer.ArchiveMany(context.WithoutCancel(p.t.Context()), []string{videoURL}, Options{KeepAs: "job-7"})
	if err != nil || len(report.Results) != 1 {
		p.t.Error(report, err)
		return Result{}
	}
	return report.Results[0]
}

func (p *twoPrograms) byHand(url string) Result {
	p.t.Helper()
	report, err := p.atHand.ArchiveMany(p.t.Context(), []string{url}, Options{})
	if err != nil || len(report.Results) != 1 {
		p.t.Fatal(report, err)
	}
	return report.Results[0]
}

// wantLeft fails unless the command leaves the video to job-7.
func (p *twoPrograms) wantLeft(when string, sent bool) {
	p.t.Helper()
	var taken *ItemBusyError
	res := p.byHand(videoURL)
	if res.Status != StatusSkipped || !errors.As(res.Err, &taken) || taken.Job != "job-7" || taken.SentAt.IsZero() == sent {
		p.t.Errorf("%s: %s, %v", when, res.Status, res.Err)
	}
}

// The server and `yt2aorg archive` may be asked for one video at the same time.
func TestACommandLeavesAVideoToTheServer(t *testing.T) {
	p := newTwoPrograms(t)
	p.atServer.Downloader = heldDownloader{p.server.downloader, p.begun, p.release}
	done := make(chan Result, 1)
	go func() { done <- p.byServer() }()
	<-p.begun
	p.wantLeft("while the server works on it", false)
	if len(p.hand.resolver.probed) != 0 {
		t.Errorf("the site was asked about %v", p.hand.resolver.probed)
	}
	if res := p.byHand(video2URL); res.Status != StatusDone {
		t.Errorf("another video: %s, %v", res.Status, res.Err)
	}
	close(p.release)
	if res := <-done; res.Status != StatusDone {
		t.Errorf("the server: %s, %v", res.Status, res.Err)
	}
	if res := p.byHand(videoURL); res.Status != StatusDone {
		t.Errorf("with a free item: %s, %v", res.Status, res.Err)
	}
}

// The server has sent the video, and archive.org does not list it within the time of the
// check.
func TestACommandDoesNotSendWhatIsOnItsWay(t *testing.T) {
	p := newTwoPrograms(t)
	p.server.archive.verifyErr = errors.New("not listed")
	p.byServer()
	p.wantLeft("after the upload", true)
	if len(p.server.archive.uploaded) != 1 || len(p.hand.archive.uploaded) != 0 {
		t.Errorf("%d and %d uploads", len(p.server.archive.uploaded), len(p.hand.archive.uploaded))
	}
	p.server.archive.verifyErr = nil
	if res := p.byServer(); res.Status != StatusDone {
		t.Errorf("the job itself does not go on: %s, %v", res.Status, res.Err)
	}
	if res := p.byHand(videoURL); res.Status != StatusDone {
		t.Errorf("with a free item: %s, %v", res.Status, res.Err)
	}
}

// heldDownloader stops in the middle of a download.
type heldDownloader struct {
	ports.Downloader
	begun   chan struct{}
	release chan struct{}
}

func (d heldDownloader) Download(ctx context.Context, url, dir string, fetch domain.FetchOptions) (ports.Download, error) {
	select {
	case <-d.release:
	default:
		close(d.begun)
		<-d.release
	}
	return d.Downloader.Download(ctx, url, dir, fetch)
}

// A job whose video a command is archiving waits. That is no failed attempt.
func TestJobWaitsForACommandWithItsVideo(t *testing.T) {
	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
	d := &Dispatcher{Store: store, Owner: "worker", Now: clock.now,
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return runnerOf(func(context.Context, Options) (Report, error) {
				return Report{Results: []Result{ResultFor(videoURL, &ItemBusyError{})}}, nil
			}), nil
		}}
	mustDispatch(t, d)
	if got := mustGetJob(t, store, job.ID); got.State != domain.JobQueued || got.ErrorKind != "item_busy" || got.Attempts != 0 ||
		!got.NotBefore.Equal(clock.now().Add(itemBusyRecheck)) {
		t.Errorf("job = %+v", got)
	}
}
