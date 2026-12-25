package app

import (
	"context"
	"errors"
	"fmt"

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

// linkList is what the links of a run lead to.
type linkList struct {
	jobs []job
	// videos counts the jobs that are still to be done.
	videos int
	// lists counts the links that lead to several videos.
	lists  int
	unseen Unseen
	// blocked is the bot check that a site asked for meanwhile, or nil.
	blocked error
}

// resolveAll lists the videos behind every link in order, without duplicates,
// and counts them. Links that add no video become finished jobs that say why,
// so every link appears in the report. With a limit, videos that the archive
// has already become finished jobs too, and nothing is opened any more once
// there are enough others.
func (a *Archiver) resolveAll(ctx context.Context, urls []string, opts Options) (linkList, error) {
	var list linkList
	seen, empty := map[string]bool{}, emptyLinks{}
	for _, url := range urls {
		if err := ctx.Err(); err != nil {
			return linkList{}, err
		}
		if opts.Limit > 0 && list.videos >= opts.Limit {
			list.unseen.Links++
			continue // whether it is a list is counted when it is opened
		}
		// After a bot check the sites are left alone, but links that name their video are
		// still worth a look at the archive.
		if _, known := KnownLink(url); list.blocked != nil && !known {
			list.finish(notAttempted(url, list.blocked))
			continue
		}
		entries, login, err := a.list(ctx, url, opts)
		switch {
		case err != nil && ctx.Err() != nil:
			return linkList{}, ctx.Err()
		case errors.Is(err, domain.ErrSectionMissing):
			list.finish(empty.add(url, domain.ErrSectionMissing))
		case err != nil:
			list.failed(url, err)
			empty.found(url)
		case len(entries) == 0:
			list.finish(empty.add(url, ErrNoVideos))
		default:
			empty.found(url)
			a.addVideos(ctx, &list, url, entries, newVideos(url, entries, login, seen), opts)
		}
	}
	empty.settle()
	return list, nil
}

func (l *linkList) finish(res *Result) { l.jobs = append(l.jobs, job{done: res}) }

// failed notes a link that could not be opened.
func (l *linkList) failed(url string, err error) {
	res := ResultFor(url, fmt.Errorf("resolve %s: %w", url, err))
	l.finish(&res)
	if errors.Is(err, domain.ErrBotCheck) {
		l.blocked = domain.ErrBotCheck
	}
	if errors.Is(err, domain.ErrRouteDown) {
		l.blocked = domain.ErrRouteDown
	}
}

// addVideos adds the entries behind url. added are the jobs for those that no earlier
// link has named.
func (a *Archiver) addVideos(ctx context.Context, list *linkList, url string, entries []ports.Entry, added []job, opts Options) {
	if len(entries) > 1 || namesList(url) {
		list.lists++
	}
	if len(added) == 0 {
		list.finish(&Result{URL: url, Status: StatusSkipped, Err: ErrListedElsewhere})
	}
	videos, left := len(added), 0
	if opts.Limit > 0 {
		added, videos, left = a.withoutArchived(ctx, added, opts.Limit-list.videos, opts)
	}
	list.jobs = append(list.jobs, added...)
	list.videos += videos
	list.unseen.Videos += left
}

// namesList reports whether url is the address of a channel or a playlist, which
// may have more videos one day.
func namesList(url string) bool {
	if target, ok := links.Twitch(url); ok {
		return target.Kind == links.TwitchChannel || target.Kind == links.TwitchCollection
	}
	target, err := links.Parse(url)
	return err == nil && (target.Kind == links.KindChannel || target.Kind == links.KindPlaylist)
}

// newVideos returns jobs for the entries behind url that are not in seen, and
// adds them. login is what the site was asked with.
func newVideos(url string, entries []ports.Entry, login domain.FetchOptions, seen map[string]bool) []job {
	var jobs []job
	for _, e := range entries {
		if key := entryKey(e); !seen[key] {
			seen[key] = true
			jobs = append(jobs, newJob(url, e, login, len(entries)))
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
	if channel, ok := twitchChannelLink(url); ok {
		return links.TwitchSectionURL(channel.Login, links.TwitchBroadcasts)
	}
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
	case domain.NamedByFile(e.Extractor):
		return e.Extractor + "\x00" + e.ID + "\x00" + e.URL
	}
	return e.Extractor + "\x00" + e.ID
}
