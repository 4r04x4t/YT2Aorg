package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

var (
	// ErrNoVideos reports a link that leads to no video at all.
	ErrNoVideos = errors.New("no video found at this link")
	// ErrListedElsewhere reports a link whose videos all belong to earlier
	// links of the same run.
	ErrListedElsewhere = errors.New("every video of this link is already listed by an earlier link")
)

// resolveAll lists the videos behind every link in order, without duplicates,
// and counts them. Links that add no video become finished jobs that say why,
// so every link appears in the report.
func (a *Archiver) resolveAll(ctx context.Context, urls []string, opts Options) ([]job, int, error) {
	var (
		jobs    []job
		videos  int
		blocked bool
		seen    = map[string]bool{}
		empty   = emptyLinks{}
	)
	for _, url := range urls {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		if blocked {
			jobs = append(jobs, job{done: notAttempted(url, domain.ErrBotCheck)})
			continue
		}
		entries, err := a.Resolver.Entries(ctx, url, opts.Fetch)
		switch {
		case err != nil && ctx.Err() != nil:
			return nil, 0, ctx.Err()
		case errors.Is(err, domain.ErrSectionMissing):
			jobs = append(jobs, job{done: empty.add(url, domain.ErrSectionMissing)})
			continue
		case err != nil:
			res := ResultFor(url, fmt.Errorf("resolve %s: %w", url, err))
			jobs = append(jobs, job{done: &res})
			blocked = errors.Is(err, domain.ErrBotCheck)
			empty.found(url)
			continue
		case len(entries) == 0:
			jobs = append(jobs, job{done: empty.add(url, ErrNoVideos)})
			continue
		}
		empty.found(url)
		added := newVideos(url, entries, seen)
		if len(added) == 0 {
			jobs = append(jobs, job{done: &Result{URL: url, Status: StatusSkipped, Err: ErrListedElsewhere}})
		}
		jobs = append(jobs, added...)
		videos += len(added)
	}
	empty.settle()
	return jobs, videos, nil
}

// newVideos returns jobs for the entries behind url that are not in seen, and
// adds them.
func newVideos(url string, entries []ports.Entry, seen map[string]bool) []job {
	var jobs []job
	for _, e := range entries {
		if key := entryKey(e); !seen[key] {
			seen[key] = true
			jobs = append(jobs, job{entry: e, link: linkOf(url, e, len(entries))})
		}
	}
	return jobs
}

// linkOf returns the address that stands for an entry when the same link is
// tried again. That is the requested url when it leads to this video only: it
// may redirect to another address, with a new signature, every time.
func linkOf(url string, e ports.Entry, listed int) string {
	if listed == 1 {
		return url
	}
	return e.URL
}

// emptyLinks collects the links without videos, grouped by channel. A channel
// need not have every section, so an empty section is only an error when no
// other requested section of that channel has anything.
type emptyLinks map[string]*emptyGroup

type emptyGroup struct {
	results []*Result
	found   bool
}

func (l emptyLinks) group(url string) *emptyGroup {
	key := channelKey(url)
	if l[key] == nil {
		l[key] = &emptyGroup{}
	}
	return l[key]
}

// add records a link without videos and returns its result, which settle
// completes.
func (l emptyLinks) add(url string, reason error) *Result {
	res := &Result{URL: url, Status: StatusSkipped, Err: reason}
	g := l.group(url)
	g.results = append(g.results, res)
	return res
}

// found records that url leads to something.
func (l emptyLinks) found(url string) { l.group(url).found = true }

// settle turns the results of links into failures when nothing was found for
// the whole channel, or for a link that is not a channel section.
func (l emptyLinks) settle() {
	for _, g := range l {
		for _, res := range g.results {
			if !g.found {
				res.Status = StatusFailed
			}
		}
	}
}

// channelKey returns the same value for all section links of one channel, and
// the link itself for everything else.
func channelKey(url string) string {
	t, err := links.Parse(url)
	if err != nil || t.Kind != links.KindChannel {
		return url
	}
	return links.SectionURLs(t, []links.Section{links.SectionVideos})[0]
}

// entryKey identifies a video across links.
func entryKey(e ports.Entry) string {
	switch {
	case e.ID == "":
		return e.URL
	case namedByFile(e.Extractor):
		return e.Extractor + "\x00" + e.ID + "\x00" + e.URL
	}
	return e.Extractor + "\x00" + e.ID
}

// namedByFile reports whether yt-dlp's extractor takes the video ID from the
// file or page name in the link, as it does for direct links and unknown
// sites. Many different videos are then called "video" or "index", so only
// the URL tells them apart.
func namedByFile(extractor string) bool {
	extractor = strings.ToLower(extractor)
	return extractor == "generic" || extractor == "html5" || extractor == "html5mediaembed" ||
		strings.HasPrefix(extractor, "generic:")
}
