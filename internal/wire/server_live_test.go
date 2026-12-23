package wire

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// TestDefaultServerGivesStreamsTheirOwnWorkers runs one worker of the real
// server assembly at a time. No yt-dlp is installed, so a job that a worker
// takes fails at once.
func TestDefaultServerGivesStreamsTheirOwnWorkers(t *testing.T) {
	for _, downloads := range []int{1, 3} {
		t.Run(fmt.Sprintf("%d video workers", downloads), func(t *testing.T) {
			sys, _ := testSystem(t)
			w := &wiring{sys: sys}
			paths, err := w.paths()
			if err != nil {
				t.Fatal(err)
			}
			cfg := config.Default()
			cfg.Threads.Downloads = downloads
			cfg.Server.MaxAttempts = 1
			cfg.Server.Poll = config.Duration(5 * time.Millisecond)
			cfg.RateLimit.SleepMin, cfg.RateLimit.SleepMax = 0, 0
			components, closer, err := w.buildDefaultServer(t.Context(), cfg, paths, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = closer.Close() })
			store, ok := closer.(*sqlstore.Store)
			if !ok {
				t.Fatalf("closer = %T, want the job store", closer)
			}
			jobs := map[domain.JobKind]domain.Job{}
			for _, kind := range []domain.JobKind{domain.JobVideo, domain.JobLive} {
				job, err := store.Enqueue(t.Context(), domain.Job{URL: "https://example.test/" + string(kind), Kind: kind})
				if err != nil {
					t.Fatal(err)
				}
				jobs[kind] = job
			}
			runUntilFailed(t, components[downloads], store, jobs[domain.JobLive].ID)
			if video, err := store.Get(t.Context(), jobs[domain.JobVideo].ID); err != nil || video.State != domain.JobQueued {
				t.Fatalf("live worker touched the video: %+v, %v", video, err)
			}
			runUntilFailed(t, components[downloads-1], store, jobs[domain.JobVideo].ID)
		})
	}
}

func runUntilFailed(t *testing.T, component ServerComponent, store *sqlstore.Store, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- component(ctx) }()
	waitUntil(ctx, t, done, func() bool {
		job, err := store.Get(ctx, id)
		return err == nil && job.State == domain.JobFailed
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestServerComponentsReportTheFatalErrorOnly(t *testing.T) {
	fatal := errors.New("webhook address is in use")
	err := runServerComponents(t.Context(), []ServerComponent{
		func(context.Context) error { return fatal },
		func(ctx context.Context) error {
			<-ctx.Done()
			return fmt.Errorf("stop polling: %w", ctx.Err())
		},
	})
	if !errors.Is(err, fatal) || errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want only the fatal error", err)
	}
}

func TestJobResolverWorksInAFreshHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake yt-dlp")
	}
	sys, _ := testSystem(t)
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	fakeYtDlp(t, w, paths)
	service, err := w.newJobService(t.Context(), config.Default(), paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	queue, ok := service.(*queueService)
	if !ok {
		t.Fatalf("service = %T", service)
	}
	if _, err := queue.newResolver(t.Context()); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(paths.Work); err != nil || !info.IsDir() {
		t.Fatalf("work directory for yt-dlp's proxy file: %v", err)
	}
}
