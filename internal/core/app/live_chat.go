package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

const (
	liveChatSuffix = ".live_chat.json"
	// recordingSuffix is the file in which the recorder of a direct Twitch stream
	// reports when the recording begins and what it lacks.
	recordingSuffix = ".recording.json"
	// fetchedChatDir is where the chat of a recorded broadcast is fetched.
	fetchedChatDir = "chat"
)

// publishSideFiles adds what belongs to the recording to the item: the chat with
// its offline pages, and the report about the recording. A chat that cannot be
// rendered is published as it was recorded, because the footage is already safe.
func (r *liveRun) publishSideFiles(ctx context.Context) error {
	if err := r.readySideFiles(ctx); err != nil || len(r.state.Files) == 0 {
		return err
	}
	item := domain.Item{Identifier: r.result.Identifier}
	for _, file := range r.state.Files {
		path, err := r.privatePath(filepath.Join(r.dir, filepath.FromSlash(file.Path)))
		if err != nil {
			return err
		}
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("stat %s: %w", file.Name, err)
		}
		item.Files = append(item.Files, domain.File{Name: file.Name, Path: path, Size: info.Size()})
	}
	present, err := r.send(ctx, "publish the files of the recording", item, func(part domain.Item) error {
		r.emit(EventUploading, r.result)
		return r.put(r.tellWaits(ctx), part, false)
	})
	if err != nil || present {
		return err
	}
	return r.verify(ctx, "verify the files of the recording", item)
}

// readySideFiles fetches the chat, if the recorder could not, and makes its pages, once
// per job.
func (r *liveRun) readySideFiles(ctx context.Context) error {
	if r.state.Rendered {
		return nil
	}
	if err := r.fetchChat(ctx); err != nil || len(r.state.Files) == 0 {
		return err
	}
	return r.renderChat(ctx)
}

// endMissed reads in the report of a direct recording whether the stream went on
// after it.
func endMissed(files []domain.File) bool {
	for _, file := range files {
		if !strings.HasSuffix(file.Name, recordingSuffix) {
			continue
		}
		var report struct {
			End string `json:"end"`
		}
		data, err := os.ReadFile(file.Path)
		return err == nil && json.Unmarshal(data, &report) == nil && report.End == "missing"
	}
	return false
}

func (r *liveRun) chatWanted() bool { return r.Chat != "" && r.Chat != domain.ChatOff }

// fetchChat fetches the chat of a Twitch broadcast that was recorded although
// Twitch keeps it. Its chat cannot be captured while it runs, and is complete
// only after the end. Without it the recording is still worth publishing.
func (r *liveRun) fetchChat(ctx context.Context) error {
	if !r.chatWanted() || r.Extras == nil || !twitch.IsVideo(r.info) {
		return nil
	}
	dir := filepath.Join(r.absoluteDir(), fetchedChatDir)
	if err := errors.Join(os.RemoveAll(dir), os.MkdirAll(dir, 0o700)); err != nil {
		return fmt.Errorf("create chat directory: %w", err)
	}
	info := r.info
	info.LiveStatus, info.IsLive, info.WasLive, info.KeptBySite = "was_live", false, true, false
	path, err := r.Extras.ChatReplay(ctx, ports.ChatReplayRequest{
		Info: info, Dir: dir, Fetch: r.options.Fetch, Timeout: max(positiveOr(r.ExtrasTimeout, DefaultExtrasTimeout), r.recordedLength(ctx)/chatShare),
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		r.warn(fmt.Errorf("the chat replay of the broadcast is missing or not complete: %w", err))
	}
	if path == "" {
		return nil
	}
	if stat, statErr := os.Stat(path); statErr != nil || stat.Size() == 0 {
		return nil // nobody wrote anything
	}
	files := []domain.File{{Name: r.info.ID + liveChatSuffix, Path: path}}
	for _, file := range r.state.Files {
		if !strings.HasSuffix(file.Name, liveChatSuffix) {
			files = append(files, domain.File{Name: file.Name, Path: filepath.Join(r.dir, filepath.FromSlash(file.Path))})
		}
	}
	return r.keepFiles(files)
}

// recordedLength is the length of what was recorded.
func (r *liveRun) recordedLength(ctx context.Context) time.Duration {
	segments, err := r.Segments.ListLiveSegments(ctx, r.Job.ID)
	if err != nil {
		return 0
	}
	var length time.Duration
	for _, segment := range segments {
		length += segment.EndedAt.Sub(segment.StartedAt)
	}
	return length
}

func (r *liveRun) renderChat(ctx context.Context) error {
	var files []domain.File
	for _, raw := range r.state.Files {
		file := domain.File{Name: raw.Name, Path: filepath.Join(r.dir, filepath.FromSlash(raw.Path))}
		files = append(files, file)
		if !r.chatWanted() || strings.HasSuffix(file.Name, recordingSuffix) {
			continue
		}
		processor := *r.ChatProcessor
		processor.Title = r.info.Title
		if r.info.ReleaseTimestamp > 0 {
			processor.StreamStart = time.Unix(r.info.ReleaseTimestamp, 0)
		}
		rendered, err := processor.Process(ctx, file, r.info.ID, r.Chat)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			r.warn(fmt.Errorf("live chat %s is archived without a replay page: %w", raw.Name, err))
		}
		for _, warning := range rendered.Warnings {
			r.warn(warning)
		}
		files = append(files, rendered.Files...)
	}
	if err := r.keepFiles(files); err != nil {
		return err
	}
	r.state.Rendered = true
	return r.saveState()
}

// sideFiles returns the files of a recording that the site has ended. The
// recorder returns none with an error, but what it wrote is in its directory.
func (r *liveRun) sideFiles(files []domain.File) []domain.File {
	if len(files) > 0 {
		return files
	}
	suffixes := []string{recordingSuffix}
	if r.chatWanted() {
		suffixes = append(suffixes, liveChatSuffix)
	}
	for _, suffix := range suffixes {
		name := r.info.ID + suffix
		path := filepath.Join(r.dir, name)
		info, err := os.Lstat(path)
		if err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			files = append(files, domain.File{Name: name, Path: path, Size: info.Size()})
		}
	}
	return files
}
