package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type fakeJobService struct {
	jobs      []domain.Job
	filter    domain.JobFilter
	page      domain.JobPage
	shown     string
	retried   string
	retryAt   time.Time
	cancelled string
	closed    bool
	errList   error
	errGet    error
	errRetry  error
	errCancel error
	errClose  error
}

func (f *fakeJobService) List(_ context.Context, filter domain.JobFilter, page domain.JobPage) ([]domain.Job, error) {
	f.filter = filter
	f.page = page
	return append([]domain.Job(nil), f.jobs...), f.errList
}

func (f *fakeJobService) Get(_ context.Context, id string) (domain.Job, error) {
	f.shown = id
	for _, job := range f.jobs {
		if job.ID == id {
			return job, f.errGet
		}
	}
	return domain.Job{}, f.errGet
}

func (f *fakeJobService) Retry(_ context.Context, id string, retryAt time.Time) error {
	f.retried = id
	f.retryAt = retryAt
	return f.errRetry
}

func (f *fakeJobService) Cancel(_ context.Context, id string) error {
	f.cancelled = id
	return f.errCancel
}

func (f *fakeJobService) Close() error {
	f.closed = true
	return f.errClose
}

func TestJobsListFiltersAndSanitizesOutput(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	service := &fakeJobService{jobs: []domain.Job{{
		ID: "job-1", URL: "https://example.test/a\u001b[31m", State: domain.JobQueued,
		Attempts: 2, NotBefore: now, CreatedAt: now,
	}}}
	deps := Deps{
		Lang: "en",
		NewJobs: func(context.Context, config.Config, config.Paths) (JobService, error) {
			return service, nil
		},
	}
	code, out, errOut := runWith(t, deps,
		"jobs", "list", "--state", "queued,blocked", "--user", "7", "--limit", "12", "--offset", "3", "--query", "example")
	if code != ExitOK || errOut != "" {
		t.Fatalf("code=%d stderr=%s", code, errOut)
	}
	for _, want := range []string{"job-1", "queued", "https://example.test/a", "Attempts", "No jobs"}[:4] {
		if !strings.Contains(out, want) {
			t.Errorf("output %q does not contain %q", out, want)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Fatalf("output contains terminal controls: %q", out)
	}
	if len(service.filter.States) != 2 || service.filter.States[0] != domain.JobQueued ||
		service.filter.States[1] != domain.JobBlocked || service.filter.UserID != 7 ||
		service.filter.Query != "example" || service.page.Limit != 12 || service.page.Offset != 3 {
		t.Fatalf("filter=%+v page=%+v", service.filter, service.page)
	}
	if !service.closed {
		t.Fatal("job service was not closed")
	}
}

func TestJobsShow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	service := blockedJobService(now)
	deps := Deps{
		Lang: "en",
		NewJobs: func(context.Context, config.Config, config.Paths) (JobService, error) {
			return service, nil
		},
	}
	code, out, errOut := runWith(t, deps, "jobs", "show", "job-1")
	if code != ExitOK || errOut != "" {
		t.Fatalf("show: code=%d stderr=%s", code, errOut)
	}
	for _, want := range []string{"job-1", "blocked", "bot_check", "needs attention", "example-video"} {
		if !strings.Contains(out, want) {
			t.Errorf("show output %q lacks %q", out, want)
		}
	}
	if service.shown != "job-1" {
		t.Fatalf("shown ID = %q", service.shown)
	}
}

func TestJobsRetryAndCancel(t *testing.T) {
	t.Parallel()

	service := blockedJobService(time.Now())
	var gotCfg config.Config
	deps := Deps{
		Lang: "en",
		NewJobs: func(_ context.Context, cfg config.Config, _ config.Paths) (JobService, error) {
			gotCfg = cfg
			return service, nil
		},
	}
	code, out, errOut := runWith(t, deps, "jobs", "retry", "job-1")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "queued") {
		t.Fatalf("retry: code=%d out=%q stderr=%q", code, out, errOut)
	}
	if service.retried != "job-1" || service.retryAt.IsZero() {
		t.Fatalf("retry = %q at %s", service.retried, service.retryAt)
	}

	code, out, errOut = runWith(t, deps, "jobs", "cancel", "job-1")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "cancelled") {
		t.Fatalf("cancel: code=%d out=%q stderr=%q", code, out, errOut)
	}
	if service.cancelled != "job-1" || gotCfg.Server.MaxAttempts == 0 {
		t.Fatalf("cancel=%q cfg=%+v", service.cancelled, gotCfg.Server)
	}
}

func blockedJobService(now time.Time) *fakeJobService {
	return &fakeJobService{jobs: []domain.Job{{
		ID: "job-1", URL: "https://example.test/video", State: domain.JobBlocked,
		Attempts: 3, Identifier: "example-video",
		ErrorKind: "bot_check", ErrorMessage: "needs attention",
		CreatedAt: now, UpdatedAt: now, FinishedAt: now,
	}}}
}

func TestJobsEmptyListHungarianAndExplicitConfig(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "custom.yaml")
	write := "server:\n  database: custom.sqlite\n"
	if err := os.WriteFile(path, []byte(write), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	service := &fakeJobService{}
	var database string
	deps := Deps{
		Lang: "hu",
		NewJobs: func(_ context.Context, cfg config.Config, _ config.Paths) (JobService, error) {
			database = cfg.Server.Database
			return service, nil
		},
	}
	code, out, errOut := runWith(t, deps, "jobs", "--config", path, "list")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "Nincs feladat") {
		t.Fatalf("code=%d out=%q stderr=%q", code, out, errOut)
	}
	if database != "custom.sqlite" {
		t.Fatalf("database = %q", database)
	}
}

func TestJobsSurfaceErrors(t *testing.T) {
	t.Parallel()

	factoryErr := errors.New("database unavailable")
	code, _, errOut := runWith(t, Deps{
		Lang: "en",
		NewJobs: func(context.Context, config.Config, config.Paths) (JobService, error) {
			return nil, factoryErr
		},
	}, "jobs", "list")
	if code != ExitError || !strings.Contains(errOut, factoryErr.Error()) {
		t.Fatalf("factory: code=%d stderr=%q", code, errOut)
	}

	service := &fakeJobService{errList: errors.New("list failed")}
	code, _, errOut = runWith(t, Deps{
		Lang: "en",
		NewJobs: func(context.Context, config.Config, config.Paths) (JobService, error) {
			return service, nil
		},
	}, "jobs", "list")
	if code != ExitError || !strings.Contains(errOut, "list failed") {
		t.Fatalf("list: code=%d stderr=%q", code, errOut)
	}

	code, _, errOut = runWith(t, Deps{Lang: "en"}, "jobs", "list")
	if code != ExitError || !strings.Contains(errOut, errNotWired.Error()) {
		t.Fatalf("unwired: code=%d stderr=%q", code, errOut)
	}
}
