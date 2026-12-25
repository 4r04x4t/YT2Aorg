package ytdlp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

const (
	// chatDir and replayDir are below the call's work directory. After a
	// crash only the live chat is kept; a replay can be fetched again.
	chatDir   = "chat"
	replayDir = "replay"
	// chatFailures is how many failures that follow each other quickly end the
	// chat capture.
	chatFailures = 5
)

func chatWanted(request ports.LiveRecordRequest) bool {
	// yt-dlp has no chat for Twitch.
	return request.Chat != "" && request.Chat != domain.ChatOff && !twitch.FromHere(request.Info.Extractor)
}

func chatName(id string) string { return id + ".live_chat.json" }

// liveChat records the live chat in a yt-dlp process of its own, because
// yt-dlp would download it before the video. Whatever goes wrong here is only
// logged.
type liveChat struct {
	rec      *liveRecorder
	live     bool
	cancel   context.CancelFunc // nil until start
	stopping chan struct{}
	done     chan struct{}
}

func newLiveChat(rec *liveRecorder) *liveChat {
	return &liveChat{rec: rec, stopping: make(chan struct{}), done: make(chan struct{})}
}

// start captures the chat in the background if it is wanted and offered.
func (c *liveChat) start(ctx context.Context, plan livePlan) {
	if !chatWanted(c.rec.request) || !plan.chat {
		return
	}
	ctx, c.cancel = context.WithCancel(ctx)
	c.live = plan.live
	go c.run(ctx)
}

func (c *liveChat) run(ctx context.Context) {
	defer close(c.done)
	for failures := 1; ; failures++ {
		started := time.Now()
		err := c.capture(ctx)
		if err == nil || ctx.Err() != nil {
			return
		}
		if time.Since(started) > c.rec.limits.chatSteady {
			failures = 1
		}
		if failures == chatFailures {
			c.rec.log.Warn("live chat capture failed too often; the rest of the chat is not recorded", "error", err)
			return
		}
		c.rec.log.Warn("live chat capture failed", "error", err)
		select {
		case <-c.stopping:
			return
		case <-ctx.Done():
			return
		case <-time.After(c.rec.limits.chatRetry):
		}
	}
}

// capture runs yt-dlp once and keeps what it wrote, however it ended.
func (c *liveChat) capture(ctx context.Context) error {
	dir := filepath.Join(c.rec.work, replayDir)
	if c.live {
		dir = filepath.Join(c.rec.work, chatDir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create live chat directory: %w", err)
	}
	_, err := os.Stat(filepath.Join(c.rec.dir, chatName(c.rec.request.ID)))
	continued := err == nil
	var notes liveNotes
	p, err := c.rec.newProcess(ctx, dir, liveChatArgs(c.live && continued), &notes)
	if err != nil {
		return err
	}
	p.cmd.Stdout = &liveLines{fn: p.watch.line}
	if err := p.start(); err != nil {
		return err
	}
	defer p.close()
	status := p.cmd.Wait()
	failure := p.watch.failure(c.rec.runner, status, nil, c.rec.request.Fetch)
	captured := filepath.Join(p.dir, chatFile)
	switch {
	case c.live || !continued:
		return errors.Join(failure, c.rec.keepChat(captured))
	case failure == nil && ctx.Err() == nil:
		return c.rec.replaceChat(captured)
	default:
		return failure // the chat from before is still the best there is
	}
}

// stop ends the capture. After a complete recording the chat gets a little
// time to end by itself.
func (c *liveChat) stop(complete bool) {
	if c.cancel == nil {
		return
	}
	close(c.stopping)
	if complete {
		grace := c.rec.limits.chatGrace
		if !c.live {
			grace = c.rec.limits.replayGrace
		}
		select {
		case <-c.done:
		case <-time.After(grace):
			c.rec.log.Warn("live chat was stopped before its end")
		}
	}
	c.cancel()
	<-c.done
}

// replaceChat uses the complete replay of an ended stream instead of what was
// captured before an interruption.
func (r *liveRecorder) replaceChat(replay string) error {
	if info, err := os.Stat(replay); err != nil || info.Size() == 0 {
		return nil // the site has no replay
	}
	if err := moveFile(replay, filepath.Join(r.dir, chatName(r.request.ID))); err != nil {
		return fmt.Errorf("save live chat replay: %w", err)
	}
	return nil
}

// keepChat adds the complete lines of a captured chat to the chat file of the
// stream. A run after an interruption continues that file.
func (r *liveRecorder) keepChat(captured string) error {
	source, err := os.Open(captured) //nolint:gosec // G304: file in the job's private directory
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open captured live chat: %w", err)
	}
	defer func() { _ = source.Close() }()
	target := filepath.Join(r.dir, chatName(r.request.ID))
	merged, err := os.CreateTemp(r.dir, ".live-chat-*")
	if err != nil {
		return fmt.Errorf("create live chat: %w", err)
	}
	err = copyChat(merged, target, source)
	err = errors.Join(err, merged.Close())
	if err == nil {
		err = moveFile(merged.Name(), target)
	}
	if err != nil {
		return errors.Join(fmt.Errorf("save live chat: %w", err), removeIfExists(merged.Name()))
	}
	return nil
}

func copyChat(merged io.Writer, earlier string, captured io.Reader) error {
	old, err := os.Open(earlier) //nolint:gosec // G304: file in the job's private directory
	if err == nil {
		_, err = io.Copy(merged, old)
		err = errors.Join(err, old.Close())
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return err
	}
	lines := bufio.NewReader(captured)
	for {
		line, err := lines.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return nil // what is left was cut off in the middle
		}
		if err != nil {
			return err
		}
		if _, err := merged.Write(line); err != nil {
			return err
		}
	}
}

func collectLiveFiles(dir, id string) ([]domain.File, error) {
	path := filepath.Join(dir, chatName(id))
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stat live chat: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("live chat %s is not a regular file", path)
	}
	if info.Size() == 0 {
		return nil, nil
	}
	return []domain.File{{Name: chatName(id), Path: path, Size: info.Size()}}, nil
}
