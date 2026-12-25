package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// The item of a recording gets the info.json, the description and the thumbnail
// that every other item has (PLAN.md D7, D21). They are fetched when the stream is
// over, because only then the title, the length and the description are final.
//
// The creator may delete or close the video right after the stream. Then nothing
// can be fetched any more, so the run keeps what the site said about the public
// stream whenever it was asked, and the thumbnail from the first segment on. Only
// what was public is published.
//
// The files are chosen once and noted before the first upload: a second look at
// the page would give other content, and nothing on archive.org is ever replaced.

const (
	// liveDetailsDir holds the files, inside the job's work directory. What was
	// fetched after the stream is in liveFinal, what was fetched while it ran in
	// liveEarly, and livePage is the last info.json of the public stream.
	liveDetailsDir = "details"
	liveFinal      = "final"
	liveEarly      = "early"
	livePage       = "page.json"

	descriptionSuffix = ".description"

	// maxLivePage is the largest answer of the site that is kept. Right after a
	// long stream it lists every fragment, which can be a gigabyte.
	maxLivePage = 4 << 20

	// liveDetailsTimeout ends one request. liveDetailsPatience ends the
	// repetitions: other streams wait for this worker.
	liveDetailsTimeout  = 2 * time.Minute
	liveDetailsPatience = 10 * time.Minute
)

// publishDetails adds the descriptive files to the item, once per job.
func (r *liveRun) publishDetails(ctx context.Context) error {
	if r.Details == nil || !r.owned {
		return nil
	}
	if err := r.readyDetails(ctx); err != nil {
		return err
	}
	files := r.detailFiles()
	present, err := r.sendDetails(ctx, files)
	if errors.Is(err, domain.ErrRemoteFileDiffers) {
		// An item that the user asked to complete may have such files already.
		if files, err = r.withoutTaken(ctx, files); err == nil {
			present, err = r.sendDetails(ctx, files)
		}
	}
	if err != nil || present {
		return err
	}
	return r.verify(ctx, "verify the description of the stream", r.detailsItem(files))
}

// readyDetails chooses the files, once per job.
func (r *liveRun) readyDetails(ctx context.Context) error {
	if r.Details == nil || r.state.Described {
		return nil
	}
	return r.chooseDetails(ctx)
}

func (r *liveRun) detailsItem(files []domain.File) domain.Item {
	return domain.Item{Identifier: r.result.Identifier, Files: files}
}

// sendDetails uploads files, if there are any. present is true when there is
// nothing to wait for.
func (r *liveRun) sendDetails(ctx context.Context, files []domain.File) (present bool, err error) {
	if len(files) == 0 {
		return true, nil
	}
	item := r.detailsItem(files)
	return r.send(ctx, "publish the description of the stream", item, func(part domain.Item) error {
		r.emit(EventUploading, r.result)
		return r.put(r.tellWaits(ctx), part, false)
	})
}

// withoutTaken leaves out the files whose name has other content in the item.
func (r *liveRun) withoutTaken(ctx context.Context, files []domain.File) ([]domain.File, error) {
	var free []domain.File
	for _, file := range files {
		err := r.retry(ctx, "look for "+file.Name, func() error {
			_, err := r.Archive.Present(ctx, r.detailsItem([]domain.File{file}))
			if errors.Is(err, domain.ErrRemoteFileDiffers) {
				return &liveStop{err}
			}
			return err
		})
		switch {
		case err == nil:
			free = append(free, file)
		case errors.Is(err, domain.ErrRemoteFileDiffers):
			r.warn(fmt.Errorf("%s has another %s already, which is kept", r.result.Identifier, file.Name))
		default:
			return nil, err
		}
	}
	return free, nil
}

// detailFiles returns the chosen files. One that has disappeared is left out:
// the footage is archived.
func (r *liveRun) detailFiles() []domain.File {
	var files []domain.File
	for _, chosen := range r.state.Details {
		path, err := r.privatePath(filepath.Join(r.dir, filepath.FromSlash(chosen.Path)))
		if err == nil {
			var info os.FileInfo
			if info, err = os.Stat(path); err == nil {
				files = append(files, domain.File{Name: chosen.Name, Path: path, Size: info.Size()})
				continue
			}
		}
		r.warn(fmt.Errorf("%s is archived without %s: %w", r.result.Identifier, chosen.Name, err))
	}
	return files
}

// chooseDetails decides which files the item gets. Whatever is missing is no
// reason to fail: the footage is archived.
func (r *liveRun) chooseDetails(ctx context.Context) error {
	files, err := r.finalDetails(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		err = fmt.Errorf("the item gets the last known description of the stream, because the final one cannot be fetched: %w", err)
		r.warn(err)
		if errors.Is(err, domain.ErrBotCheck) {
			r.result.Warnings = append(r.result.Warnings, err) // the queue pauses the site
		}
		if files, err = r.knownDetails(); err != nil {
			r.warn(fmt.Errorf("the item gets no info.json: %w", err))
		}
	}
	if thumbnailOf(files) == nil {
		if early, err := listDetails(r.detailsDir(liveEarly)); err == nil {
			files = append(files, thumbnailOf(early)...)
		}
	}
	if r.state.Details, err = r.relativeFiles(files); err != nil {
		return err
	}
	r.state.Described = true
	return r.saveState()
}

func (r *liveRun) detailsDir(name string) string { return filepath.Join(r.dir, liveDetailsDir, name) }

// finalDetails fetches the files after the stream. They count only when they
// belong to this stream and it is still open by the rule of ADR-0017.
func (r *liveRun) finalDetails(ctx context.Context) ([]domain.File, error) {
	r.until = r.now().Add(liveDetailsPatience)
	defer func() { r.until = time.Time{} }()
	var found ports.Download
	err := r.retry(ctx, "fetch the final description of the stream", func() (err error) {
		found, err = r.fetchDetails(ctx, liveFinal)
		if refusesStream(err) || errors.Is(err, domain.ErrBotCheck) {
			return &liveStop{err}
		}
		return err
	})
	switch {
	case err != nil:
		return nil, err
	case found.Info.ID != r.info.ID || found.Info.Extractor != r.info.Extractor:
		return nil, fmt.Errorf("the page shows another video by now: %s", found.Info.ID)
	}
	// The final description may say more than what was seen while it was captured.
	decision, err := r.options.Visit.Settle(ctx, r.address(), r.options.Fetch, found.Info)
	if err := r.refusal(found.Info, decision, err); err != nil {
		return nil, err
	}
	for i, file := range found.Files {
		if !strings.HasSuffix(file.Name, infoJSONSuffix) {
			continue
		}
		clean, err := r.Items.Scrub(found.Info.Raw)
		if err != nil {
			return nil, fmt.Errorf("scrub %s: %w", file.Name, err)
		}
		if err := os.WriteFile(file.Path, clean, 0o600); err != nil {
			return nil, fmt.Errorf("write %s: %w", file.Name, err)
		}
		found.Files[i].Size = int64(len(clean))
	}
	return found.Files, nil
}

// fetchDetails fetches the files into a new directory of that name.
func (r *liveRun) fetchDetails(ctx context.Context, name string) (ports.Download, error) {
	dir := r.detailsDir(name)
	if err := errors.Join(os.RemoveAll(dir), os.MkdirAll(dir, 0o700)); err != nil {
		return ports.Download{}, fmt.Errorf("create directory for the description of the stream: %w", err)
	}
	return r.Details.Details(ctx, ports.DetailsRequest{
		URL: r.address(), Dir: dir, Fetch: r.options.Fetch, Timeout: liveDetailsTimeout,
	})
}

// keepThumbnail fetches the thumbnail while the stream is public, once per job.
// At the end of the stream the final files are fetched anyway.
func (r *liveRun) keepThumbnail(ctx context.Context) {
	dir := r.detailsDir(liveEarly)
	if r.Details == nil || r.over || r.gone != nil || r.late(liveDetailsTimeout) || fileExists(dir) {
		return
	}
	found, err := r.fetchDetails(ctx, liveEarly)
	if err == nil && (found.Info.ID != r.info.ID || found.Info.Extractor != r.info.Extractor) {
		// The address of a channel leads to whatever runs there. The empty directory
		// says that it was tried.
		err = errors.Join(fmt.Errorf("the page shows another video: %s", found.Info.ID), os.RemoveAll(dir), os.Mkdir(dir, 0o700))
	}
	if err != nil && ctx.Err() == nil {
		r.warn(fmt.Errorf("the thumbnail is fetched after the stream, if it is still there: %w", err))
	}
}

// keepPage saves what the site last said about the public stream, without the
// private data in it.
func (r *liveRun) keepPage() {
	if r.Details == nil || len(r.page) == 0 {
		return
	}
	clean, err := r.Items.Scrub(r.page)
	if err == nil {
		err = os.MkdirAll(r.detailsDir(""), 0o700)
	}
	if err == nil {
		err = replaceFile(r.detailsDir(livePage), clean)
	}
	if err != nil {
		r.warn(fmt.Errorf("keep the description of the stream: %w", err))
		return
	}
	r.page = nil
}

// knownDetails writes the files from what keepPage saved.
func (r *liveRun) knownDetails() ([]domain.File, error) {
	raw, err := os.ReadFile(r.detailsDir(livePage))
	if err != nil {
		return nil, err
	}
	info, err := domain.ParseInfo(raw)
	if err != nil {
		return nil, err
	}
	contents := map[string][]byte{infoJSONSuffix: raw}
	if info.Description != nil && *info.Description != "" {
		contents[descriptionSuffix] = []byte(*info.Description)
	}
	dir := r.detailsDir(liveFinal)
	if err := errors.Join(os.RemoveAll(dir), os.MkdirAll(dir, 0o700)); err != nil {
		return nil, err
	}
	for suffix, content := range contents {
		if err := os.WriteFile(filepath.Join(dir, r.info.ID+suffix), content, 0o600); err != nil {
			return nil, err
		}
	}
	return listDetails(dir)
}

// listDetails returns the files of one directory.
func listDetails(dir string) ([]domain.File, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []domain.File
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		if info.Mode().IsRegular() {
			files = append(files, domain.File{Name: entry.Name(), Path: filepath.Join(dir, entry.Name()), Size: info.Size()})
		}
	}
	return files, nil
}

// thumbnailOf returns the files that are pictures.
func thumbnailOf(files []domain.File) []domain.File {
	var pictures []domain.File
	for _, file := range files {
		if !strings.HasSuffix(file.Name, infoJSONSuffix) && !strings.HasSuffix(file.Name, descriptionSuffix) {
			pictures = append(pictures, file)
		}
	}
	return pictures
}
