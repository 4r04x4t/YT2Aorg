package access

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Kept manages the items of the private folder.
type Kept struct {
	Folder ports.PrivateStore
	Rules  ports.MembersRuleStore
	// Archive is archive.org.
	Archive ports.Archive
	// Charge, when set, reserves an upload in the data cap.
	Charge func(ctx context.Context, bytes int64) error
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
}

// KeptItem is an item of the private folder as a list shows it.
type KeptItem struct {
	domain.KeptItem
	// Confirmed says that the item may be published now.
	Confirmed bool
}

// TargetOf returns what has to be confirmed to publish one kept item.
func TargetOf(item domain.KeptItem) Target {
	return Target{Site: item.Site, Video: item.VideoID, Title: item.Title}
}

// List returns the kept items, newest first.
func (k *Kept) List(ctx context.Context, actor Actor) ([]KeptItem, error) {
	if err := actor.checkAdmin(); err != nil {
		return nil, err
	}
	rules, err := k.Rules.MembersRules(ctx)
	if err != nil {
		return nil, err
	}
	items, err := k.Folder.KeptItems(ctx)
	if err != nil {
		return nil, err
	}
	listed := make([]KeptItem, len(items))
	for i, item := range items {
		listed[i] = KeptItem{KeptItem: item, Confirmed: mayLeave(rules, item)}
	}
	return listed, nil
}

// Item returns one kept item.
func (k *Kept) Item(ctx context.Context, actor Actor, identifier string) (domain.KeptItem, error) {
	if err := actor.checkAdmin(); err != nil {
		return domain.KeptItem{}, err
	}
	return k.Folder.Kept(ctx, identifier)
}

// Remove deletes an item and its files from the server.
func (k *Kept) Remove(ctx context.Context, actor Actor, identifier string) error {
	if err := actor.checkAdmin(); err != nil {
		return err
	}
	return k.Folder.Forget(ctx, identifier)
}

// Publish uploads a kept item to archive.org, checks that it arrived, and then
// deletes it here. Its channel or the video itself must be confirmed, or it
// fails with ErrConfirmationNeeded. An upload that was interrupted can be
// repeated.
func (k *Kept) Publish(ctx context.Context, actor Actor, identifier string) (url string, err error) {
	item, err := k.Item(ctx, actor, identifier)
	if err != nil {
		return "", err
	}
	rules, err := k.Rules.MembersRules(ctx)
	if err != nil {
		return "", err
	}
	if !mayLeave(rules, item) {
		return "", ErrConfirmationNeeded
	}
	arrived, err := k.arrived(ctx, item)
	if err != nil {
		return "", err
	}
	if !arrived {
		if err := k.upload(ctx, item); err != nil {
			return "", err
		}
	}
	url = "https://archive.org/details/" + item.Identifier
	if err := k.Folder.Forget(ctx, identifier); err != nil {
		return url, fmt.Errorf("published as %s, but the copy on the server is still there: %w", url, err)
	}
	return url, nil
}

// mayLeave asks the policy whether an item may be published. Whatever its
// manifest says, an item of this folder is not for everybody.
func mayLeave(rules domain.MembersRules, item domain.KeptItem) bool {
	content := Content{
		Site: item.Site, Video: item.VideoID, Channel: item.ChannelID,
		Audience: AudienceOf(item.Availability), AgeLimit: item.AgeLimit,
	}
	if !content.Audience.Restricted() {
		content.Audience = Private
	}
	return Decide(content, Everything(), RulingFor(rules, content)).Action == Publish
}

// arrived reports whether an earlier upload is complete. An item that was there
// before this server began to upload belongs to somebody else.
func (k *Kept) arrived(ctx context.Context, item domain.KeptItem) (bool, error) {
	_, found, err := k.Archive.Find(ctx, domain.Info{
		ID: item.VideoID, Extractor: item.Extractor, WebpageURL: publicAddress(item), Title: item.Title,
	})
	switch {
	case err != nil:
		return false, fmt.Errorf("check archive: %w", err)
	case !found:
		return false, nil
	case item.PublishingSince.IsZero():
		return false, fmt.Errorf("%w: %s", domain.ErrAlreadyArchived, item.Identifier)
	}
	present, err := k.Archive.Present(ctx, item.Item)
	if err != nil {
		return false, fmt.Errorf("check archive: %w", err)
	}
	return present, nil
}

// publicAddress is the address of the video as its item names it. The full one can hold
// a token, which must not get to archive.org, not even in a question.
func publicAddress(item domain.KeptItem) string {
	if address := item.Metadata.Get("originalurl"); address != "" {
		return address
	}
	u, err := url.Parse(item.URL)
	if err != nil {
		return ""
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	return u.String()
}

// upload sends an item to archive.org. The copy here is deleted afterwards, so a
// file that has changed since it was stored must not take its place there.
func (k *Kept) upload(ctx context.Context, item domain.KeptItem) error {
	if err := k.Folder.Verify(ctx, item.Identifier); err != nil {
		return fmt.Errorf("check the files: %w", err)
	}
	now := time.Now().UTC()
	if k.Now != nil {
		now = k.Now().UTC()
	}
	if err := k.Folder.NotePublishing(ctx, item.Identifier, now); err != nil {
		return fmt.Errorf("prepare upload: %w", err)
	}
	if k.Charge != nil {
		if err := k.Charge(ctx, item.Size()); err != nil {
			return err
		}
	}
	if err := k.Archive.Upload(ctx, item.Item); err != nil {
		return fmt.Errorf("upload: %w", err)
	}
	if err := k.Archive.Verify(ctx, item.Item); err != nil {
		return fmt.Errorf("verify upload: %w", err)
	}
	return nil
}

// KeepItem describes a video that the policy keeps on the server. The files of
// item are complete and free of private data, as for an upload.
func KeepItem(owner domain.Owner, link string, info domain.Info, audience Audience, item domain.Item, now time.Time) domain.KeptItem {
	content := ContentOf(link, info)
	ownerID, _ := owner.ID()
	return domain.KeptItem{
		Item: item, Title: info.Title, URL: first(info.WebpageURL, link), Site: content.Site,
		VideoID: info.ID, Extractor: info.Extractor, ChannelID: content.Channel, Channel: first(info.Channel, info.Uploader),
		Availability: audience.String(), AgeLimit: info.AgeLimit, OwnerID: ownerID, CapturedAt: now.UTC(),
	}
}
