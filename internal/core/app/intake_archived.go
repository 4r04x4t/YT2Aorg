package app

import (
	"context"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// archiveSearchTime is added to the time for a look at archive.org for every
// hundred videos, which are one search.
const archiveSearchTime = 5 * time.Second

// ArchivedEntries are the videos of a preview that need no new job.
type ArchivedEntries struct {
	// Pages holds, by address, the archive.org page of the videos that are there.
	Pages map[string]string
	// Partly means that archive.org did not answer for all videos, so that there
	// may be more. Stopped means the same because the time was over.
	Partly, Stopped bool
	// Parts holds, by address, the ended jobs that have sent only a part of a video.
	// Those videos are not archived: such a job can add the rest, a new one could not.
	Parts map[string]domain.Job
}

// Has reports whether archive.org holds the video at url.
func (a ArchivedEntries) Has(url string) bool { return a.Pages[url] != "" }

// lookForArchived asks archive.org about the entries, and nobody else. A video
// with an unfinished job does not count: its job may just be sending the files.
func (i *Intake) lookForArchived(ctx context.Context, actor Actor, entries []ports.Entry) ArchivedEntries {
	found := ArchivedEntries{Pages: make(map[string]string), Parts: make(map[string]domain.Job)}
	timeout := i.Bounds().LookupTimeout
	searchCtx, cancel := context.WithTimeout(ctx, timeout+time.Duration(len(entries)/100)*archiveSearchTime)
	defer cancel()
	items, err := i.Archived.Among(searchCtx, entries)
	found.Stopped = err != nil && searchCtx.Err() != nil
	found.Partly = err != nil && !found.Stopped
	partCtx, cancelPart := context.WithTimeout(ctx, timeout)
	defer cancelPart()
	parts, err := i.Archived.CutOff(partCtx, i.Store, entries)
	if err != nil {
		return ArchivedEntries{Partly: true}
	}
	if len(items)+len(parts) == 0 {
		return found
	}
	// Somebody else's job that waits for a login never sends anything for others.
	active, err := i.unfinishedURLs(ctx, 0, func(job domain.Job) bool {
		return job.State != domain.JobNeedsSession || job.UserID == actor.UserID()
	})
	if err != nil {
		return ArchivedEntries{Partly: true}
	}
	for at, job := range parts {
		if url := entries[at].URL; !active[url] {
			found.Parts[url] = job
		}
		delete(items, at)
	}
	for at, item := range items {
		if url := entries[at].URL; !active[url] {
			found.Pages[url] = item.URL
		}
	}
	return found
}

// ArchivedLinks looks for the links that name their video. It comes before any
// request to their site and works while that site must be left alone.
func (i *Intake) ArchivedLinks(ctx context.Context, actor Actor, targets []links.Target) (ArchivedEntries, error) {
	if err := actor.check(); err != nil {
		return ArchivedEntries{}, err
	}
	var entries []ports.Entry
	for _, target := range targets {
		if entry, ok := KnownLink(target.Canonical); ok {
			entries = append(entries, entry)
		}
	}
	return i.lookForArchived(ctx, actor, entries), nil
}

// Open returns how many videos of the preview still need a job.
func (p *Preview) Open() int { return len(p.Entries) - len(p.Archived.Pages) }

// tooManyVideos refuses a link with more videos than one link may add.
type tooManyVideos struct {
	total, archived int
}

func (e *tooManyVideos) Error() string { return ErrTooManyEntries.Error() }

func (e *tooManyVideos) Unwrap() error { return ErrTooManyEntries }
