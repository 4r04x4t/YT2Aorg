package wire

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

type sharedArchiver struct {
	w        *wiring
	cfg      config.Config
	paths    config.Paths
	segments ports.LiveSegmentStore
	jobs     ports.JobStore // nil keeps recordings that a video job could replace
	access   *accessParts
	logger   *slog.Logger // nil stands for the default logger

	mu   sync.Mutex
	real *app.Archiver
}

func (s *sharedArchiver) get(ctx context.Context) (*app.Archiver, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.real != nil {
		return s.real, nil
	}
	archiver, err := s.w.newArchiver(ctx, s.cfg, s.paths, true, logYtDlpWarning(s.log()))
	if err != nil {
		return nil, err
	}
	s.access.attach(archiver)
	s.real = archiver
	return s.real, nil
}

func (s *sharedArchiver) log() *slog.Logger {
	if s.logger != nil {
		return s.logger
	}
	return slog.Default()
}

func (s *sharedArchiver) runner(
	ctx context.Context,
	job domain.Job,
	onEvent func(app.Event),
) (app.ArchiveJobRunner, error) {
	archiver, err := s.get(ctx)
	if err != nil {
		return nil, err
	}
	if job.Kind != domain.JobLive {
		return archiver, nil
	}
	recorder, ok := archiver.Resolver.(ports.LiveRecorder)
	if !ok {
		return nil, fmt.Errorf("live recorder is unavailable for %T", archiver.Resolver)
	}
	details, _ := archiver.Resolver.(ports.DetailsFetcher)
	return &app.LiveArchiver{
		Details: details,
		Job:     job, Recorder: recorder, Resolver: archiver.Resolver,
		Archive: archiver.Store, Segments: s.segments, Items: archiver.Items,
		WorkDir: archiver.WorkDir, Chat: job.Options.Chat,
		Access: archiver.Access, Private: archiver.Private,
		Disk:          archiver.LiveDisk(),
		Holds:         archiver.Holds,
		OnEvent:       onEvent,
		ChatProcessor: archiver.Extras.Chat,
		Extras:        archiver.Extras.Fetcher,
		ExtrasTimeout: archiver.Extras.Timeout,
		HandOver:      handOver(s.jobs, job),
		OnWarning: func(err error) {
			s.log().Warn("live recording", "job_id", job.ID, "error", withoutAddresses(err.Error()))
		},
	}, nil
}

func (s *sharedArchiver) Probe(
	ctx context.Context,
	url string,
	options domain.FetchOptions,
) (domain.Info, error) {
	archiver, err := s.get(ctx)
	if err != nil {
		return domain.Info{}, err
	}
	return archiver.Resolver.Probe(ctx, url, options)
}

func (s *sharedArchiver) Find(
	ctx context.Context,
	info domain.Info,
) (domain.ExistingItem, bool, error) {
	archiver, err := s.get(ctx)
	if err != nil {
		return domain.ExistingItem{}, false, err
	}
	return archiver.Store.Find(ctx, info)
}

func (s *sharedArchiver) Upload(ctx context.Context, item domain.Item) error {
	archiver, err := s.get(ctx)
	if err != nil {
		return err
	}
	return archiver.Store.Upload(ctx, item)
}

func (s *sharedArchiver) Append(ctx context.Context, item domain.Item) error {
	archiver, err := s.get(ctx)
	if err != nil {
		return err
	}
	return archiver.Store.Append(ctx, item)
}

func (s *sharedArchiver) Verify(ctx context.Context, item domain.Item) error {
	archiver, err := s.get(ctx)
	if err != nil {
		return err
	}
	return archiver.Store.Verify(ctx, item)
}

func (s *sharedArchiver) Present(ctx context.Context, item domain.Item) (bool, error) {
	archiver, err := s.get(ctx)
	if err != nil {
		return false, err
	}
	return archiver.Store.Present(ctx, item)
}

var _ ports.Archive = (*sharedArchiver)(nil)
