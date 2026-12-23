package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// publishChat adds the recorded chat and its offline pages to the item. A chat
// that cannot be rendered is published as it was recorded, because the
// footage is already safe.
func (r *liveRun) publishChat(ctx context.Context) error {
	if r.Chat == "" || r.Chat == domain.ChatOff || len(r.state.Files) == 0 {
		return nil
	}
	if !r.state.Rendered {
		if err := r.renderChat(ctx); err != nil {
			return err
		}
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
	present, err := r.send(ctx, "publish live chat", item, func() error {
		r.emit(EventUploading, r.result)
		return r.Archive.Append(ctx, item)
	})
	if err != nil || present {
		return err
	}
	return r.verify(ctx, "verify live chat", item)
}

func (r *liveRun) renderChat(ctx context.Context) error {
	processor := *r.ChatProcessor
	if r.info.ReleaseTimestamp > 0 {
		processor.StreamStart = time.Unix(r.info.ReleaseTimestamp, 0)
	}
	var files []domain.File
	for _, raw := range r.state.Files {
		file := domain.File{Name: raw.Name, Path: filepath.Join(r.dir, filepath.FromSlash(raw.Path))}
		files = append(files, file)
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
