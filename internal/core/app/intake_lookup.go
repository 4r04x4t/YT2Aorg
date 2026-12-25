package app

import (
	"context"
	"errors"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// listTimeoutLinks bounds the time one list may take to check: as long as this
// many links that each use their whole lookup timeout.
const listTimeoutLinks = 20

// VideoState is what a lookup told about one video.
type VideoState struct {
	Kind domain.JobKind
	// Upcoming marks a stream that has not begun. StartsAt is its scheduled
	// start, or zero when the site does not tell.
	Upcoming bool
	StartsAt time.Time
	// JustEnded marks a stream whose final video the site is still preparing.
	JustEnded bool
	// Extras is what will be archived next to the video.
	Extras ExtrasPlan
	// Access tells what a job will do with a video that not everybody may see: one of
	// the notes of access.Guard.Foresee, or empty for a video that is open to all.
	Access string
	Title  string
	// Duration and Size are 0 when the site does not tell them.
	Duration time.Duration
	Size     int64
	Broadcast
}

// Preview is what the server found behind links and what it would do with it.
type Preview struct {
	Token  string
	UserID int64
	// SourceURL, Title and Site describe the preview of one link.
	SourceURL string
	Title     string
	Site      string
	Entries   []ports.Entry
	// Videos holds what the site said about the entries that were looked up, by
	// URL. Of a playlist or channel that is only the first one, and a stream that
	// still runs.
	Videos map[string]VideoState
	// Archived are the entries that get no job.
	Archived ArchivedEntries
	// Links and LinksAccepted describe a preview of a whole list; both are zero
	// for the preview of one link.
	Links         int
	LinksAccepted int
	// Pauses are the sites that are left alone after a bot check. Nothing is known about
	// their videos, whose jobs wait for them.
	Pauses  []domain.SitePause
	Options domain.JobOptions
	// Duration and Size are totals of the videos that get a job; 0 means unknown.
	Duration   time.Duration
	Size       int64
	VideoCount int
	CreatedAt  time.Time

	// archiving marks a preview that is being archived.
	archiving bool
}

// resolvedLink is what the site told about one link.
type resolvedLink struct {
	entries []ports.Entry
	// lookedUp is the URL of the entry that info and video describe; video is nil
	// when its lookup failed and only the listing is known.
	lookedUp string
	info     domain.Info
	video    *VideoState
	// running describes the listed streams that still run, by URL.
	running  map[string]VideoState
	archived ArchivedEntries
	// paused is set when the site is left alone, so that nobody looked at a video.
	paused *SitePausedError
}

// open returns the entries that archive.org does not have.
func (l resolvedLink) open() []ports.Entry {
	var open []ports.Entry
	for _, entry := range l.entries {
		if !l.archived.Has(entry.URL) {
			open = append(open, entry)
		}
	}
	return open
}

// Lookup looks up one link. The preview is not kept until Keep is called.
func (i *Intake) Lookup(ctx context.Context, actor Actor, target links.Target) (*Preview, error) {
	if err := actor.check(); err != nil {
		return nil, err
	}
	found, err := i.resolve(ctx, actor, target)
	if err != nil {
		return nil, err
	}
	preview, err := i.newPreview(actor)
	if err != nil {
		return nil, err
	}
	if err := preview.add(found); err != nil {
		return nil, err
	}
	preview.SourceURL = target.Canonical
	preview.Title = CleanTitle(first(found.info.Title, found.entries[0].Title))
	if preview.Title == "" && len(found.entries) == 1 {
		preview.Title = target.Canonical
	}
	preview.Site = linkSite(first(found.info.WebpageURL, target.Canonical), found.info.Extractor)
	return preview, nil
}

// LookupList looks up the links one after another, so that a long list does not
// flood a site, and moves the ones that cannot be archived to the refusals of
// list. Links whose video archive.org has already ask no site at all. checked, when
// set, is called after every link.
func (i *Intake) LookupList(
	ctx context.Context,
	actor Actor,
	list *LinkList,
	checked func(done int, preview *Preview),
) (*Preview, error) {
	archived, err := i.ArchivedLinks(ctx, actor, list.Links)
	if err != nil {
		return nil, err
	}
	preview, err := i.newPreview(actor)
	if err != nil {
		return nil, err
	}
	preview.Links = len(list.Links) + list.RefusedCount
	preview.Archived.Partly = archived.Partly
	listCtx, cancel := context.WithTimeout(ctx, listTimeoutLinks*i.Bounds().LookupTimeout)
	defer cancel()
	for done, target := range list.Links {
		i.lookupListed(listCtx, actor, preview, list, target, archived)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if checked != nil {
			checked(done+1, preview)
		}
	}
	preview.CreatedAt = i.now()
	return preview, nil
}

// lookupListed adds one link of a list to preview, or refuses it.
func (i *Intake) lookupListed(
	ctx context.Context, actor Actor, preview *Preview, list *LinkList, target links.Target, archived ArchivedEntries,
) {
	known, _ := KnownLink(target.Canonical)
	found, err := resolvedLink{entries: []ports.Entry{known}, archived: archived}, error(nil)
	if !archived.Has(target.Canonical) {
		found, err = i.resolve(ctx, actor, target)
	}
	if err == nil {
		err = preview.add(found)
	}
	if err != nil {
		if ctx.Err() == nil || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			list.RefuseLookup(target, err)
		}
		return
	}
	preview.LinksAccepted++
}

func (i *Intake) newPreview(actor Actor) (*Preview, error) {
	token, err := randomToken(12)
	if err != nil {
		return nil, err
	}
	return &Preview{
		Token:     token,
		UserID:    actor.UserID(),
		Options:   cloneJobOptions(i.Defaults).Durable(),
		Videos:    make(map[string]VideoState),
		Archived:  ArchivedEntries{Pages: make(map[string]string), Parts: make(map[string]domain.Job)},
		CreatedAt: i.now(),
	}, nil
}

// add takes over the videos of one link that the preview does not have yet. Size
// and duration are totals of the videos that get a job; they stay 0, which is
// shown as unknown, once a video was not looked up.
func (p *Preview) add(found resolvedLink) error {
	size, err := found.info.EstimatedSize()
	if err != nil {
		return err
	}
	first := p.Open() == 0
	added := p.addEntries(found)
	if pause := found.paused; pause != nil && !slices.ContainsFunc(p.Pauses, func(known domain.SitePause) bool { return known.Site == pause.Site }) {
		p.Pauses = append(p.Pauses, domain.SitePause{Site: pause.Site, Until: pause.Until})
	}
	maps.Copy(p.Videos, found.running)
	duration := time.Duration(found.info.Duration * float64(time.Second))
	if found.video != nil {
		video := *found.video
		video.Title, video.Size, video.Duration = CleanTitle(found.info.Title), size, duration
		p.Videos[found.lookedUp] = video
	}
	if added == 0 {
		return nil
	}
	p.Duration = 0
	if first && added == 1 {
		p.Duration = duration
	}
	if added > 1 || size <= 0 || size > math.MaxInt64-p.Size || (!first && p.Size == 0) {
		p.Size = 0
	} else {
		p.Size += size
	}
	return nil
}

// addEntries adds the entries that the preview does not have yet, and returns how
// many of them need a job.
func (p *Preview) addEntries(found resolvedLink) (added int) {
	known := make(map[string]bool, len(p.Entries))
	for _, entry := range p.Entries {
		known[entry.URL] = true
	}
	before := p.Open()
	p.Archived.Partly = p.Archived.Partly || found.archived.Partly
	p.Archived.Stopped = p.Archived.Stopped || found.archived.Stopped
	for _, entry := range found.entries {
		if known[entry.URL] {
			continue
		}
		known[entry.URL] = true
		entry.Info = nil // it may be large, and the preview waits for its button
		p.Entries = append(p.Entries, entry)
		if found.archived.Has(entry.URL) {
			p.Archived.Pages[entry.URL] = found.archived.Pages[entry.URL]
		}
		if job, cut := found.archived.Parts[entry.URL]; cut {
			p.Archived.Parts[entry.URL] = job
		}
	}
	p.VideoCount = len(p.Entries)
	return p.Open() - before
}

// Extras says what will be archived next to the videos. For one video that was looked
// up it is what its page really has, otherwise what the settings ask for.
func (p *Preview) Extras() ExtrasPlan {
	if len(p.Entries) == 1 {
		if video, known := p.Videos[p.Entries[0].URL]; known {
			return video.Extras
		}
	}
	for _, entry := range p.Entries {
		if p.Videos[entry.URL].Kind != domain.JobLive {
			return ExtrasPlan{Comments: p.Options.Comments, Chat: p.Options.Chat}
		}
	}
	return PlanRecording(p.Options.Chat)
}

// TitleOf is the best known title of one entry.
func (p *Preview) TitleOf(entry ports.Entry) string {
	return first(p.Videos[entry.URL].Title, CleanTitle(entry.Title))
}

// resolve lists the videos behind target and reads the metadata of the first
// one that archive.org does not have, within the shared lookup limits. The caller
// has already looked for a link that names its video.
func (i *Intake) resolve(ctx context.Context, actor Actor, target links.Target) (resolvedLink, error) {
	if !i.Ready() {
		return resolvedLink{}, ErrNotReady
	}
	releaseListing, err := i.reserveListing(ctx, target)
	if err != nil {
		return resolvedLink{}, err
	}
	defer releaseListing()
	waitCtx, cancel := context.WithTimeout(ctx, i.Bounds().LookupTimeout)
	defer cancel()
	release, err := i.ReserveLookup(waitCtx)
	if err != nil {
		return resolvedLink{}, err
	}
	defer release()
	if entry, ok := KnownLink(target.Canonical); ok {
		if err := i.checkLink(waitCtx, actor, target.Canonical); err != nil {
			return resolvedLink{}, err
		}
		return i.describe(ctx, actor, target, resolvedLink{entries: []ports.Entry{entry}})
	}
	found, err := i.list(ctx, actor, target)
	if err != nil || found.video != nil {
		return found, err
	}
	found.archived = i.lookForArchived(ctx, actor, found.entries)
	if open := len(found.open()); open > i.Bounds().EntriesPerLink {
		return resolvedLink{}, &tooManyVideos{total: len(found.entries), archived: len(found.entries) - open}
	}
	return i.describe(ctx, actor, target, found)
}

// describe adds the metadata of the first video that archive.org does not have.
func (i *Intake) describe(ctx context.Context, actor Actor, target links.Target, found resolvedLink) (resolvedLink, error) {
	open := found.open()
	if len(open) == 0 {
		return found, nil
	}
	ctx, cancel := context.WithTimeout(ctx, i.Bounds().LookupTimeout)
	defer cancel()
	if len(found.entries) > 1 {
		found.running = i.runningStreams(ctx, actor, open)
	}
	found.lookedUp = firstURL(open, target.Canonical)
	info, err := i.probe(ctx, actor, found.lookedUp, open)
	if found.video = i.notStarted(err); found.video != nil {
		return found, nil
	}
	if errors.As(err, &found.paused) {
		return found, nil // the jobs wait for the site, and look at the videos then
	}
	if err != nil && len(found.entries) > 1 && singleVideoError(err) {
		return found, nil // the other videos of the list may be fine
	}
	note, err := i.accessNote(ctx, actor, found.lookedUp, info, err)
	if err != nil {
		return resolvedLink{}, err
	}
	state := i.stateOf(info, note)
	found.info, found.video = info, &state
	return found, nil
}

// probe returns the metadata of the video at url. The listing of a link to a
// single video has read it already.
func (i *Intake) probe(ctx context.Context, actor Actor, url string, listed []ports.Entry) (domain.Info, error) {
	if len(listed) == 1 && listed[0].Info != nil {
		return *listed[0].Info, nil
	}
	return i.resolverFor(actor).Probe(ctx, url, i.Defaults.Fetch)
}

// resolverFor looks links up with the login sessions of the actor where the site
// asks for one. A site that is left alone after a bot check gets no request.
func (i *Intake) resolverFor(actor Actor) ports.Resolver {
	return keepPauses(i.Access.Resolver(i.Resolver, actor.visitor()), i.Store, i.Routes, i.now)
}

// accessNote tells in advance what the job for a video will do when the video is
// not simply open to everybody; it is empty for the others. refusal is why the site
// did not show it; any other reason than a missing login is returned.
func (i *Intake) accessNote(ctx context.Context, actor Actor, link string, info domain.Info, refusal error) (string, error) {
	if refusal != nil && !errors.Is(refusal, domain.ErrSessionNeeded) {
		return "", refusal
	}
	return i.Access.Foresee(ctx, actor.visitor(), link, i.Defaults.Fetch, info, refusal)
}

// stateOf reads what the metadata of a video means for its job. note tells what the
// rules for closed videos will do with it.
func (i *Intake) stateOf(info domain.Info, note string) VideoState {
	state := VideoState{
		Kind: domain.JobVideo, JustEnded: info.LiveStatus == "post_live", Access: note,
		Extras:    PlanExtras(info, i.Defaults.Comments, i.Defaults.Chat),
		Broadcast: broadcastOf(info),
	}
	switch {
	case state.AwaitsEnd:
	case info.LiveStatus == "is_live":
		state.Kind = domain.JobLive
	case info.LiveStatus == "is_upcoming":
		state.Kind, state.Upcoming = domain.JobLive, true
		if info.ReleaseTimestamp > 0 {
			state.StartsAt = time.Unix(info.ReleaseTimestamp, 0)
		}
	}
	return state
}

// singleVideoError reports a problem of one video that says nothing about the
// other videos of its playlist or channel.
func singleVideoError(err error) bool {
	return errors.Is(err, domain.ErrUnavailable) || errors.Is(err, domain.ErrMembersOnly) ||
		errors.Is(err, domain.ErrAgeRestricted)
}

// notStarted reads the scheduled stream out of a lookup error, or returns nil.
func (i *Intake) notStarted(err error) *VideoState {
	var scheduled *domain.StreamNotStartedError
	if !errors.As(err, &scheduled) {
		return nil
	}
	return &VideoState{
		Kind: domain.JobLive, Upcoming: true, StartsAt: scheduled.StartsAt, Extras: PlanRecording(i.Defaults.Chat),
	}
}

func firstURL(entries []ports.Entry, fallback string) string {
	for _, entry := range entries {
		if entry.URL != "" {
			return entry.URL
		}
	}
	return fallback
}
