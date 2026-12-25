package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

const (
	// fewVideos are looked up one by one: that is exact and hardly slower than a
	// search for all of them.
	fewVideos = 3
	// maxUnsureLooks bounds how many videos of a search are looked up one by one
	// because the search did not settle them.
	maxUnsureLooks = 25
	// maxArchiveFailures is how many questions in a row may stay without an answer.
	maxArchiveFailures = 2
)

// ArchivedVideos finds out which videos archive.org already holds, without a
// request to their site. The rules are those of an archive run: nothing uncertain
// counts, and neither does an item without media. The zero value knows nothing.
type ArchivedVideos struct {
	Archive ports.Archive
	Items   ItemFactory
}

// Among returns the items of the archived entries by their position. What it does
// not name may be archived all the same: its job looks again before it contacts
// the site. The error tells that some questions stayed without an answer.
func (v ArchivedVideos) Among(ctx context.Context, entries []ports.Entry) (map[int]domain.ExistingItem, error) {
	if v.Archive == nil || v.Items == nil {
		return nil, nil
	}
	infos, positions := v.known(entries)
	found := make(map[int]domain.ExistingItem)
	single := make([]int, 0, len(infos))
	hits, err := v.search(ctx, infos)
	for i := range infos {
		switch {
		case hits == nil:
			single = append(single, i)
		case hits[i].Item != nil:
			found[positions[i]] = *hits[i].Item
		case hits[i].Unsure && err == nil && len(single) < maxUnsureLooks:
			single = append(single, i)
		}
	}
	for failures := 0; len(single) > 0 && failures < maxArchiveFailures && ctx.Err() == nil; single = single[1:] {
		item, archived, lookErr := v.find(ctx, infos[single[0]])
		if archived {
			found[positions[single[0]]] = item
		}
		if failures++; lookErr == nil {
			failures = 0
		}
		err = errors.Join(err, lookErr)
	}
	return found, errors.Join(err, ctx.Err())
}

// known describes the entries whose site and ID are known, and tells their
// positions.
func (v ArchivedVideos) known(entries []ports.Entry) (infos []domain.Info, positions []int) {
	for i, entry := range entries {
		info, ok := knownVideo(entry)
		if !ok || checkName(v.Items, info) != nil {
			continue
		}
		infos = append(infos, published(v.Items, info, Options{}))
		positions = append(positions, i)
	}
	return infos, positions
}

// searches reports whether so many videos are looked for together, with a pause
// between two searches.
func (v ArchivedVideos) searches(videos int) bool {
	_, ok := v.Archive.(ports.ArchiveSearch)
	return ok && videos > fewVideos
}

// search looks for all infos at once. It returns nil when they are few or the
// archive cannot do that.
func (v ArchivedVideos) search(ctx context.Context, infos []domain.Info) ([]ports.ArchiveHit, error) {
	if !v.searches(len(infos)) {
		return nil, nil
	}
	hits, err := v.Archive.(ports.ArchiveSearch).FindMany(ctx, infos)
	if len(hits) != len(infos) {
		hits = make([]ports.ArchiveHit, len(infos))
	}
	return hits, err
}

// find looks for one video. An item that holds another video is no error: this
// one is not archived then.
func (v ArchivedVideos) find(ctx context.Context, info domain.Info) (item domain.ExistingItem, archived bool, err error) {
	item, found, err := v.Archive.Find(ctx, info)
	if errors.Is(err, domain.ErrIdentifierTaken) {
		err = nil
	}
	return item, err == nil && found && item.HasMedia && wholeVideo(item, info) == nil, err
}

// knownVideo describes a listed video as its own page will: with the site and the
// ID. ok is false when only the site can tell which video it is.
func knownVideo(entry ports.Entry) (info domain.Info, ok bool) {
	if known, ok := KnownLink(entry.URL); ok {
		entry.ID, entry.Extractor, entry.URL = known.ID, known.Extractor, known.URL
	}
	if entry.ID == "" || entry.Extractor == "" || domain.NamedByFile(entry.Extractor) {
		return domain.Info{}, false
	}
	return quickInfo(entry), true
}

// KnownLink returns the video behind a link that names its site and ID. All forms of a
// YouTube video link do, and those of a video or clip on Twitch.
func KnownLink(url string) (ports.Entry, bool) {
	if entry, ok := twitch.KnownVideo(url); ok {
		return entry, true
	}
	target, err := links.Parse(url)
	if err != nil || target.Kind != links.KindVideo {
		return ports.Entry{}, false
	}
	return ports.Entry{ID: target.VideoID, Extractor: "youtube", URL: target.Canonical}, true
}

// quickInfo is what is known about a video before its page is read.
func quickInfo(entry ports.Entry) domain.Info {
	return domain.Info{
		ID: entry.ID, Extractor: entry.Extractor, WebpageURL: entry.URL, Title: entry.Title, StreamID: entry.StreamID,
	}
}

// Settled returns the outcome of a queued job when archive.org alone decides it:
// the video is archived already, or the job's own upload is complete or still
// being processed there. It asks nobody else, so it also works while the site of
// the video must be left alone. A full disk is an outcome as well. ok is false when
// the job has to run.
func (a *Archiver) Settled(ctx context.Context, url string, opts Options) (report Report, ok bool) {
	defer func() { a.dropKept(ctx, opts, report) }()
	opts.Meta = normalizeMeta(opts.Meta)
	res := Result{URL: url}
	if identifier := opts.Proof.item(); identifier != "" {
		if _, done := a.resume(ctx, &res, identifier, opts); done && decided(res) {
			return Report{Results: []Result{res}}, true
		}
		return a.diskReport(url, opts)
	}
	if report, full := a.diskReport(url, opts); full {
		return report, true
	}
	entry, ok := KnownLink(url)
	if !ok {
		return Report{}, false
	}
	opts.link = linkOf(url, entry, 1)
	res, ok = a.archived(ctx, entry, opts)
	return Report{Results: []Result{res}}, ok
}

// diskReport is the outcome of every job while the disk is full, unless its video is
// there already. It is known before anybody is asked.
func (a *Archiver) diskReport(url string, opts Options) (report Report, full bool) {
	if a.hasDownload(opts) {
		return Report{}, false
	}
	if err := a.checkDisk(); err != nil {
		return Report{Results: []Result{ResultFor(url, err)}}, true
	}
	return Report{}, false
}

// archived looks for one video like archiveOne does before it contacts the site.
func (a *Archiver) archived(ctx context.Context, entry ports.Entry, opts Options) (Result, bool) {
	res, info := Result{URL: entry.URL, StartedAt: entry.StartedAt}, quickInfo(entry)
	if checkName(a.Items, info) != nil {
		return res, false
	}
	item, done := a.lookup(ctx, &res, info, opts)
	if !done && !item.found {
		a.absent.note(entry.URL, a.items.count())
	}
	return res, done && decided(res)
}

// absenceLifetime is how long the answer "not archived" counts. It covers the
// pause between two videos. Before a queued job uploads anything, it looks at the
// item once more anyway.
const absenceLifetime = 15 * time.Minute

// absences remembers what the archive did not have a moment ago, so that a job is
// not looked up twice, before and after the pause. The zero value is ready to use.
type absences struct {
	mu   sync.Mutex
	seen map[string]absence
}

type absence struct {
	at time.Time
	// uploads is the number of finished uploads at that time.
	uploads uint64
}

func (l *absences) note(url string, uploads uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen == nil {
		l.seen = map[string]absence{}
	}
	for url, old := range l.seen { // jobs that never ran
		if time.Since(old.at) > absenceLifetime {
			delete(l.seen, url)
		}
	}
	l.seen[url] = absence{at: time.Now(), uploads: uploads}
}

// take reports whether the video was absent a moment ago. The answer is used once.
func (l *absences) take(url string, uploads uint64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	last, known := l.seen[url]
	delete(l.seen, url)
	return known && last.uploads == uploads && time.Since(last.at) < absenceLifetime
}

// decided reports whether the archive's answer is the outcome of a video. Every
// other answer, such as an item without media, is left to the run itself.
func decided(res Result) bool {
	var pending *UploadPendingError
	return res.Status == StatusDone || errors.Is(res.Err, domain.ErrAlreadyArchived) || errors.As(res.Err, &pending)
}

// skipArchived marks the archived videos of a long run as skipped before the
// first of them is contacted, with a few searches for all of them. What the
// search cannot settle is looked up when its turn comes, and so is everything
// when the search does not answer.
func (a *Archiver) skipArchived(ctx context.Context, jobs []job, opts Options) {
	known := ArchivedVideos{Archive: a.Store, Items: a.Items}
	entries := make([]ports.Entry, len(jobs))
	videos := 0
	for i, j := range jobs {
		if j.done == nil {
			entries[i] = j.entry
			videos++
		}
	}
	infos, _ := known.known(entries)
	if known.searches(len(infos)) {
		a.announce(opts, Event{Kind: EventSearching, Total: len(infos)})
	}
	if skipped := a.markArchived(ctx, jobs); skipped > 0 {
		a.announce(opts, Event{Kind: EventArchived, Count: skipped, Total: videos})
	}
}

// markArchived gives the videos their result that a search for all of them finds. It
// returns how many these are.
func (a *Archiver) markArchived(ctx context.Context, jobs []job) (marked int) {
	known := ArchivedVideos{Archive: a.Store, Items: a.Items}
	entries := make([]ports.Entry, len(jobs))
	for i, j := range jobs {
		if j.done == nil {
			entries[i] = j.entry
		}
	}
	infos, positions := known.known(entries)
	hits, _ := known.search(ctx, infos)
	for i, hit := range hits {
		if hit.Item == nil {
			continue
		}
		j := &jobs[positions[i]]
		res := Result{URL: j.entry.URL, Title: j.entry.Title, StartedAt: j.entry.StartedAt}
		res.skip(*hit.Item)
		j.done = &res
		marked++
	}
	return marked
}
