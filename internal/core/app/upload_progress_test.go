package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// stoppedArchive ends the run with stop before it takes the file number at,
// counted from 1, or while it waits for the listing when at is 0.
type stoppedArchive struct {
	*fakeArchive
	stop    context.CancelFunc
	at      int
	refused bool
}

func (a *stoppedArchive) FindOwn(ctx context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	return a.Find(ctx, info)
}

func (a *stoppedArchive) Item(context.Context, string) (domain.ExistingItem, bool, error) {
	return domain.ExistingItem{}, false, nil
}

func (a *stoppedArchive) AppendAnnounced(context.Context, domain.Item, ports.UploadSteps) error {
	return errors.New("only a recording appends")
}

func (a *stoppedArchive) UploadAnnounced(ctx context.Context, item domain.Item, create bool, steps ports.UploadSteps) error {
	if !create {
		return errors.New("a new item needs its metadata")
	}
	for i, file := range item.Files {
		if err := steps.Announce(ctx, domain.SentFile{Name: file.Name, Size: file.Size}); err != nil {
			return err
		}
		if i+1 != a.at {
			if err := steps.Accept(ctx); err != nil {
				return err
			}
			continue
		}
		if a.refused {
			return fmt.Errorf("%w: %w", domain.ErrNothingUploaded, domain.ErrArchiveAccess)
		}
		a.stop()
		return fmt.Errorf("upload %s: %w", file.Name, ctx.Err())
	}
	return a.Upload(ctx, item)
}

func (a *stoppedArchive) Verify(ctx context.Context, _ domain.Item) error {
	if a.at == 0 {
		a.stop()
	}
	return ctx.Err()
}

// twoStreams is a download with separate video and audio.
type twoStreams struct{ *fakeDownloader }

func (d twoStreams) Download(ctx context.Context, url, dir string, options domain.FetchOptions) (ports.Download, error) {
	download, err := d.fakeDownloader.Download(ctx, url, dir, options)
	if err != nil {
		return download, err
	}
	path := filepath.Join(dir, "sound.m4a")
	download.Files = append(download.Files, domain.File{Name: "sound.m4a", Path: path, Size: 5})
	return download, os.WriteFile(path, []byte("sound"), 0o600)
}

// Whoever presses Ctrl+C during an upload has to learn what archive.org holds
// now: nothing, an item without the video, a part of it, or everything.
func TestStoppedUploadTellsWhatTheItemHolds(t *testing.T) {
	t.Parallel()

	const info, video, sound = "aaaaaaaaaaa.info.json", "aaaaaaaaaaa.webm", "sound.m4a"
	for name, tt := range map[string]struct {
		at       int
		refused  bool
		state    UploadState
		uploaded []string
		missing  []string
	}{
		"first file":    {at: 1, state: UploadNoMedia, missing: []string{info, video, sound}},
		"video":         {at: 2, state: UploadNoMedia, uploaded: []string{info}, missing: []string{video, sound}},
		"sound":         {at: 3, state: UploadIncomplete, uploaded: []string{info, video}, missing: []string{sound}},
		"verification":  {at: 0, state: UploadComplete, uploaded: []string{info, video, sound}},
		"refused first": {at: 1, refused: true, state: UploadNone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			e := newEnv()
			archiver := e.archiver(t)
			archiver.Store = &stoppedArchive{fakeArchive: e.archive, stop: stop, at: tt.at, refused: tt.refused}
			archiver.Downloader = twoStreams{e.downloader}
			report, err := archiver.ArchiveMany(ctx, []string{videoURL}, Options{})
			if len(report.Results) != 1 || !tt.refused && !errors.Is(err, context.Canceled) {
				t.Fatalf("report = %+v, err = %v", report, err)
			}
			got := report.Results[0].Upload
			if got.State() != tt.state || !slices.Equal(got.Uploaded(), tt.uploaded) || !slices.Equal(got.Missing(), tt.missing) {
				t.Errorf("upload = %v, has %v, lacks %v; want %v, %v, %v",
					got.State(), got.Uploaded(), got.Missing(), tt.state, tt.uploaded, tt.missing)
			}
		})
	}
}

// The next video of the list must not begin any more: it would only be one more
// line about a video that was stopped. Which of two things a worker does first is
// chance, so one run proves little.
func TestStoppedBeforeTheUpload(t *testing.T) {
	t.Parallel()

	for range 50 {
		ctx, stop := context.WithCancel(t.Context())
		e := newEnv()
		e.downloader.err = map[string]error{videoURL: context.Canceled}
		archiver := e.archiver(t)
		archiver.OnEvent = func(event Event) {
			if event.Kind == EventDownloading {
				stop()
			}
		}
		report, err := archiver.ArchiveMany(ctx, []string{videoURL, video2URL}, Options{Collection: "c"})
		if !errors.Is(err, context.Canceled) || len(report.Results) != 1 || report.Results[0].Upload.State() != UploadNone {
			t.Fatalf("report = %+v, err = %v", report, err)
		}
	}
}
