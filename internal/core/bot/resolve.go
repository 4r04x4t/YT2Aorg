package bot

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// resolvedLink is what the site told about one link.
type resolvedLink struct {
	entries []ports.Entry
	// lookedUp is the URL of the entry that info and video describe; video is nil
	// when its lookup failed and only the listing is known.
	lookedUp string
	info     domain.Info
	video    *videoState
}

func (b *Bot) preview(
	ctx context.Context,
	user User,
	chatID int64,
	sourceURL string,
	lang string,
) (*telegramPreview, error) {
	target, err := links.Parse(sourceURL)
	if err != nil {
		return nil, err
	}
	found, err := b.resolveLink(ctx, user, target)
	if err != nil {
		return nil, err
	}
	preview, err := b.newPreview(user, chatID, lang)
	if err != nil {
		return nil, err
	}
	if err := preview.add(found); err != nil {
		return nil, err
	}
	preview.SourceURL = sourceURL
	preview.Title = firstNonempty(found.info.Title, found.entries[0].Title, sourceURL)
	preview.Site = telegramSite(firstNonempty(found.info.WebpageURL, sourceURL), found.info.Extractor)
	return preview, nil
}

// accessWarning tells in advance that the job for a video will stop: queued jobs
// publish only what the site reports as public.
func accessWarning(info domain.Info) string {
	switch info.Availability {
	case "public":
		return ""
	case "subscriber_only", "premium_only":
		return "bot.reason_members_only"
	default:
		return "bot.preview_not_public"
	}
}

func (b *Bot) newPreview(user User, chatID int64, lang string) (*telegramPreview, error) {
	token, err := telegramToken()
	if err != nil {
		return nil, err
	}
	return &telegramPreview{
		Token:     token,
		UserID:    user.ID,
		ChatID:    chatID,
		Options:   cloneJobOptions(b.defaultOptions).Durable(),
		Videos:    make(map[string]videoState),
		Language:  lang,
		CreatedAt: b.now(),
	}, nil
}

// add takes over the videos of one link that the preview does not have yet. Size
// and duration are totals; they stay 0, which is shown as unknown, once a video
// was not looked up.
func (p *telegramPreview) add(found resolvedLink) error {
	size, err := found.info.EstimatedSize()
	if err != nil {
		return err
	}
	known := make(map[string]bool, len(p.Entries))
	for _, entry := range p.Entries {
		known[entry.URL] = true
	}
	first := len(p.Entries) == 0
	for _, entry := range found.entries {
		if !known[entry.URL] {
			known[entry.URL] = true
			p.Entries = append(p.Entries, entry)
		}
	}
	added := len(p.Entries) - p.VideoCount
	p.VideoCount = len(p.Entries)
	if found.video != nil {
		p.Videos[found.lookedUp] = *found.video
	}
	if added == 0 {
		return nil
	}
	p.Duration = 0
	if first && added == 1 {
		p.Duration = time.Duration(found.info.Duration * float64(time.Second))
	}
	if added > 1 || size <= 0 || size > math.MaxInt64-p.Size || (!first && p.Size == 0) {
		p.Size = 0
	} else {
		p.Size += size
	}
	return nil
}

// resolveLink lists the videos behind target and reads the metadata of the
// first one, within the shared lookup limits.
func (b *Bot) resolveLink(ctx context.Context, user User, target links.Target) (resolvedLink, error) {
	ctx, cancel := context.WithTimeout(ctx, b.resolveTimeout)
	defer cancel()
	select {
	case b.resolveSlots <- struct{}{}:
		defer func() { <-b.resolveSlots }()
	case <-ctx.Done():
		return resolvedLink{}, ctx.Err()
	}
	if b.urlPolicy != nil {
		if err := b.urlPolicy.Validate(ctx, target.Canonical, user.Role == RoleAdmin); err != nil {
			return resolvedLink{}, err
		}
	}
	found, err := b.listLink(ctx, target)
	if err != nil || found.video != nil {
		return found, err
	}
	found.lookedUp = firstURL(found.entries, target.Canonical)
	info, err := b.resolver.Probe(ctx, found.lookedUp, b.defaultOptions.Fetch)
	if found.video = b.notStarted(err); found.video != nil {
		return found, nil
	}
	if err != nil {
		if len(found.entries) > 1 && singleVideoError(err) {
			return found, nil // the other videos of the list may be fine
		}
		return resolvedLink{}, err
	}
	found.info, found.video = info, &videoState{
		Kind: domain.JobVideo, JustEnded: info.LiveStatus == "post_live", Warning: accessWarning(info),
		Extras: app.PlanExtras(info, b.defaultOptions.Comments, b.defaultOptions.Chat),
	}
	switch info.LiveStatus {
	case "is_live":
		found.video.Kind = domain.JobLive
	case "is_upcoming":
		found.video.Kind, found.video.Upcoming = domain.JobLive, true
		if info.ReleaseTimestamp > 0 {
			found.video.StartsAt = time.Unix(info.ReleaseTimestamp, 0)
		}
	}
	return found, nil
}

// listLink lists the videos behind target. The link of a single video needs no
// listing; that would only be a second request for the same page.
func (b *Bot) listLink(ctx context.Context, target links.Target) (resolvedLink, error) {
	single := resolvedLink{
		entries: []ports.Entry{{ID: target.VideoID, URL: target.Canonical}}, lookedUp: target.Canonical,
	}
	if target.Kind == links.KindVideo {
		return single, nil
	}
	entries, err := b.resolver.Entries(ctx, target.Canonical, b.defaultOptions.Fetch)
	if single.video = b.notStarted(err); single.video != nil {
		return single, nil
	}
	switch {
	case err != nil:
		return resolvedLink{}, err
	case len(entries) == 0:
		return resolvedLink{}, errors.New("no videos found")
	case len(entries) > b.maxEntries:
		return resolvedLink{}, errTelegramEntriesLimit
	}
	entries = append([]ports.Entry(nil), entries...)
	for i, entry := range entries {
		// Every form of a YouTube link, such as /shorts/, must find the same job.
		if video, err := links.Parse(entry.URL); err == nil && video.Kind == links.KindVideo {
			entries[i].URL = video.Canonical
		}
	}
	return resolvedLink{entries: entries}, nil
}

// singleVideoError reports a problem of one video that says nothing about the
// other videos of its playlist or channel.
func singleVideoError(err error) bool {
	return errors.Is(err, domain.ErrUnavailable) || errors.Is(err, domain.ErrMembersOnly) ||
		errors.Is(err, domain.ErrAgeRestricted)
}

// notStarted reads the scheduled stream out of a lookup error, or returns nil.
func (b *Bot) notStarted(err error) *videoState {
	var scheduled *domain.StreamNotStartedError
	if !errors.As(err, &scheduled) {
		return nil
	}
	return &videoState{Kind: domain.JobLive, Upcoming: true, StartsAt: scheduled.StartsAt,
		Extras: app.PlanRecording(b.defaultOptions.Chat)}
}
