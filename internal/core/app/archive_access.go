package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

// This file connects the archiver with the rules of the access package
// (ADR-0018). Which videos may be archived, with which login, and where they go
// is decided there and nowhere else.

// visit returns the visit of a run. A caller that says nothing about its user
// gets one without any login session.
func (a *Archiver) visit(opts Options) *access.Visit {
	if opts.Visit != nil {
		return opts.Visit
	}
	return a.Access.Visit(access.Visitor{})
}

// list lists the videos behind url, with a login session where one is needed, and
// returns what the site was asked with. A link that names its video needs no
// request: the archive is asked first, and then the video's page is read once.
func (a *Archiver) list(ctx context.Context, url string, opts Options) ([]ports.Entry, domain.FetchOptions, error) {
	if entry, ok := KnownLink(url); ok {
		return []ports.Entry{entry}, opts.Fetch, nil
	}
	a.announce(opts, Event{Kind: EventListing, URL: url})
	entries, login, err := a.listByRoutes(ctx, url, opts)
	if err != nil {
		return nil, login, err
	}
	switch {
	case len(entries) == 1:
		opts.Visit.Follow(url, entries[0].URL)
	case len(entries) > 1:
		a.announce(opts, Event{Kind: EventFound, URL: url, Total: len(entries)})
	}
	return entries, login, nil
}

// listByRoutes asks for a list, through another route when one meets a bot check. What the
// list tells about its videos belongs to the route in the options that it returns.
func (a *Archiver) listByRoutes(ctx context.Context, url string, opts Options) (entries []ports.Entry, login domain.FetchOptions, err error) {
	queued := opts.Fetch.Route != nil
	for try := 1; ; try++ {
		if !queued {
			opts.Fetch.Route = domain.NewRouteTicket()
		}
		login, err = opts.Visit.Do(ctx, url, opts.Fetch, func(ctx context.Context, fetch domain.FetchOptions) (err error) {
			entries, err = a.Resolver.Entries(ctx, url, fetch)
			return err
		})
		if queued || try == maxRouteTries || !a.anotherRoute(ctx, url, opts.Fetch.Route, err) {
			return entries, login, err
		}
	}
}

// look reads the metadata of a video and decides about it. opts.Fetch becomes
// what reached the video.
func (a *Archiver) look(ctx context.Context, res *Result, opts *Options) (domain.Info, access.Decision, error) {
	found, err := opts.Visit.Look(ctx, res.URL, opts.Fetch,
		func(ctx context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
			return a.probe(ctx, url, fetch, opts)
		})
	opts.Fetch = found.Fetch
	if opts.probed != nil {
		// The last request may have asked what others see.
		opts.probed.info, opts.probed.login = found.Info, found.Fetch
	}
	if found.Info.ID != "" {
		// A name that repeats a secret of the link must not reach the result.
		if err := checkName(a.Items, found.Info); err != nil {
			return found.Info, access.Decision{}, err
		}
		res.Identifier, res.Title = a.Items.Identifier(found.Info), found.Info.Title
	}
	return found.Info, found.Decision, err
}

// recall describes and judges a video that an earlier attempt of the job has
// downloaded. The site is not asked: opts.Fetch only names the login of that attempt,
// for what is still to be fetched.
func (a *Archiver) recall(ctx context.Context, res *Result, opts *Options) (domain.Info, access.Decision, error) {
	info := opts.kept.files.Info
	res.Identifier, res.Title = a.Items.Identifier(info), info.Title
	found, err := opts.Visit.Recall(ctx, res.URL, opts.Fetch, info)
	opts.Fetch = found.Fetch
	return info, found.Decision, err
}

// settle decides again with the metadata that was saved with the download: what
// counts is what the site said when the video was captured.
func (a *Archiver) settle(ctx context.Context, res *Result, opts Options, info domain.Info) (access.Decision, error) {
	if a.Items.Identifier(info) != res.Identifier {
		return access.Decision{}, fmt.Errorf("%w: downloaded metadata identity changed", domain.ErrAccessUnverified)
	}
	if err := checkStream(info); err != nil {
		return access.Decision{}, err
	}
	return opts.Visit.Settle(ctx, res.URL, opts.Fetch, info)
}

// checkStream refuses a stream that is not over.
func checkStream(info domain.Info) error {
	switch info.LiveStatus {
	case "is_live", "is_upcoming", "post_live":
		if info.KeptBySite || info.LiveStatus == "post_live" && twitch.IsVideo(info) {
			return fmt.Errorf("%w (%s)", ErrLiveKept, info.LiveStatus)
		}
		return fmt.Errorf("%w (%s)", ErrLiveNotFinished, info.LiveStatus)
	}
	return nil
}

// kept reports whether a video that stays on the server is there already.
func (a *Archiver) kept(ctx context.Context, res *Result) (bool, error) {
	if a.Private == nil {
		return false, errNoPrivateFolder
	}
	has, err := a.Private.Has(ctx, res.Identifier)
	if err != nil {
		return false, fmt.Errorf("look into the private folder: %w", err)
	}
	return has, nil
}

// errNoPrivateFolder keeps a video from being archived anywhere else.
var errNoPrivateFolder = errors.New("the video may only be kept on the server, but there is no private folder")

// keep stores a finished download in the private folder. Nothing is sent to
// archive.org.
func (a *Archiver) keep(
	ctx context.Context,
	res *Result,
	opts Options,
	item domain.Item,
	info domain.Info,
	decision access.Decision,
) Result {
	if a.Private == nil {
		return res.fail(errNoPrivateFolder)
	}
	err := a.Private.Keep(ctx, access.KeepItem(opts.Visit.Owner(), res.URL, info, decision.Audience, item, time.Now()))
	if err != nil && !errors.Is(err, domain.ErrRemoteFileDiffers) {
		return res.fail(fmt.Errorf("keep on the server: %w", err))
	}
	// An item with other content is an earlier copy of the same video.
	return res.fail(domain.ErrKeptPrivate)
}

// accessStatus returns the status that an outcome of the access rules has. ok is
// false for every other error.
func accessStatus(err error) (status Status, ok bool) {
	switch {
	case errors.Is(err, domain.ErrAccessUnclear):
		return StatusFailed, true // the next attempt asks again
	case errors.Is(err, domain.ErrKeptPrivate):
		return StatusSkipped, true
	case errors.Is(err, domain.ErrSessionNeeded), errors.Is(err, domain.ErrLoginExposed):
		return StatusBlocked, true
	case errors.Is(err, domain.ErrPrivateContent):
		return StatusSkipped, true
	case errors.Is(err, domain.ErrLoginRequired):
		return StatusBlocked, true
	default:
		return "", false
	}
}

// keptPrivateKind is the error kind of a job whose video is in the private folder.
const keptPrivateKind = "kept_private"

// accessErrorKind returns the kind that a job shows for an outcome of the access
// rules, or "".
func accessErrorKind(err error) string {
	var needed *domain.SessionNeededError
	switch {
	case errors.Is(err, domain.ErrAccessUnclear):
		return "access_unclear"
	case errors.Is(err, domain.ErrKeptPrivate):
		return keptPrivateKind
	case errors.As(err, &needed):
		return "session_" + needed.Kind()
	case errors.Is(err, domain.ErrSessionNeeded), errors.Is(err, domain.ErrLoginRequired):
		return "session_login"
	case errors.Is(err, domain.ErrPrivateContent):
		return "private_content"
	case errors.Is(err, domain.ErrLoginExposed):
		return "login_exposed"
	default:
		return ""
	}
}
