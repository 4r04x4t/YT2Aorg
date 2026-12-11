package wire

import (
	"context"
	"fmt"
	"os"
	"sync"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/avatar"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/livechat"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

type sharedArchiver struct {
	w           *wiring
	cfg         config.Config
	paths       config.Paths
	segments    ports.LiveSegmentStore
	accessStore runtimeAccessStore
	sessions    *access.SessionPool
	proxies     *access.ProxyPool
	chatOnce    sync.Once
	chat        *livechat.Processor

	mu   sync.Mutex
	real *app.Archiver
	err  error
}

func (s *sharedArchiver) get(ctx context.Context) (*app.Archiver, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.real != nil {
		return s.real, nil
	}
	runner, err := s.w.newRunner(ctx, s.cfg, s.paths, true, nil)
	if err != nil {
		s.err = err
		return nil, s.err
	}
	archiver, ok := runner.(*app.Archiver)
	if !ok {
		s.err = fmt.Errorf("unexpected archive runner %T", runner)
		return nil, s.err
	}
	s.real = archiver
	s.err = nil
	return s.real, s.err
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
	var runner app.ArchiveJobRunner = archiver
	if job.Kind == domain.JobLive {
		recorder, ok := archiver.Resolver.(ports.LiveRecorder)
		if !ok {
			return nil, fmt.Errorf("live recorder is unavailable for %T", archiver.Resolver)
		}
		runner = &app.LiveArchiver{
			Job: job, Recorder: recorder, Resolver: archiver.Resolver,
			Archive: archiver.Store, Segments: s.segments, Items: archiver.Items,
			WorkDir: archiver.WorkDir, Chat: job.Options.Chat,
			OnEvent:       onEvent,
			ChatProcessor: s.chatProcessor(),
			OnWarning: func(err error) {
				_, _ = fmt.Fprintln(os.Stderr, "yt2aorg live chat:", err)
			},
		}
	}
	if domain.ValidAccessOwner(job.UserID) && s.accessStore != nil {
		return &accessArchiveRunner{
			inner: runner, store: s.accessStore, sessions: s.sessions,
			proxies: s.proxies, job: job,
		}, nil
	}
	return runner, nil
}

func (s *sharedArchiver) chatProcessor() *livechat.Processor {
	s.chatOnce.Do(func() {
		s.chat = &livechat.Processor{AvatarFetcher: avatar.New(0)}
	})
	return s.chat
}

func (s *sharedArchiver) Entries(
	ctx context.Context,
	url string,
	options domain.FetchOptions,
) ([]ports.Entry, error) {
	archiver, err := s.get(ctx)
	if err != nil {
		return nil, err
	}
	return archiver.Resolver.Entries(ctx, url, options)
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

var (
	_ ports.Resolver = (*sharedArchiver)(nil)
	_ ports.Archive  = (*sharedArchiver)(nil)
)
