package app

import (
	"context"
	"sync"
)

// background runs lookups that outlive the request that started them. The zero
// value is ready to use.
type background struct {
	mu     sync.Mutex
	ctx    context.Context // the life of the board, not of one call
	cancel context.CancelFunc
	tasks  sync.WaitGroup
	closed bool
}

// start runs task until it ends or stop is called. It is false after close.
func (b *background) start(task func(context.Context)) (stop context.CancelFunc, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, false
	}
	if b.ctx == nil {
		b.ctx, b.cancel = context.WithCancel(context.Background())
	}
	ctx, stop := context.WithCancel(b.ctx)
	b.tasks.Go(func() {
		defer stop()
		task(ctx)
	})
	return stop, true
}

// close stops all tasks and waits for them.
func (b *background) close() {
	b.mu.Lock()
	b.closed = true
	if b.cancel != nil {
		b.cancel()
	}
	b.mu.Unlock()
	b.tasks.Wait()
}
