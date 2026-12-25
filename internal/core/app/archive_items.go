package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
)

// errCreateRefused marks a permanent refusal while creating a new item. The
// next new item of the run goes to the same account and collection.
var errCreateRefused = errors.New("this account may not create new items, or not in this collection")

// errKeysRejectedBefore is what later videos are told after an upload was
// refused for its keys. It says nothing about the video that met the refusal.
var errKeysRejectedBefore = fmt.Errorf("%w during an earlier upload, so this video was not downloaded", domain.ErrArchiveKeys)

// ErrItemPending reports an item that another video was just sent to. The
// archive does not list it yet, so a later attempt can tell more.
var ErrItemPending = errors.New("archive.org does not list the item yet and it may hold another video, try again later")

// keyChecker is implemented by an archive that can check the access keys
// without uploading. An error that is not domain.ErrArchiveKeys means the
// question was not answered.
type keyChecker interface {
	CheckKeys(ctx context.Context) error
}

// keyState remembers what the archive said about the access keys, so that no
// video is downloaded for keys that cannot upload it.
type keyState struct {
	mu       sync.Mutex
	accepted bool
	rejected error
	// changes counts how often there were new keys.
	changes int
	// refusals counts the uploads in a row that were refused for keys the check
	// had accepted.
	refusals int
}

// maxKeyRefusals is how many such uploads prove the check wrong. One refusal may
// be a mistake of the archive; more would download videos for nothing.
const maxKeyRefusals = 2

// checkKeys fails when the archive rejects the access keys. While the archive
// does not say, uploads go on, unless one of them was already rejected.
func (a *Archiver) checkKeys(ctx context.Context) error {
	k := &a.keys
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.accepted {
		return nil
	}
	checker, ok := a.Store.(keyChecker)
	if !ok || k.refusals >= maxKeyRefusals {
		return k.rejected
	}
	err := checker.CheckKeys(ctx)
	switch {
	case err == nil:
		k.accepted, k.rejected = true, nil
	case errors.Is(err, domain.ErrArchiveKeys):
		k.rejected = err
	case ctx.Err() != nil:
		return ctx.Err()
	}
	return k.rejected
}

// noteRefusal records whether an upload was refused for its keys, and explains a
// refusal to create an item. err is nil when the upload succeeded.
func (a *Archiver) noteRefusal(err error, creating bool) error {
	k := &a.keys
	k.mu.Lock()
	defer k.mu.Unlock()
	switch {
	case err == nil:
		k.refusals = 0
	case errors.Is(err, domain.ErrArchiveKeys):
		if k.accepted {
			k.refusals++
		}
		k.accepted, k.rejected = false, errKeysRejectedBefore
	case creating && errors.Is(err, domain.ErrArchiveAccess):
		return fmt.Errorf("%w: %w", errCreateRefused, err)
	}
	return err
}

// lookup asks the archive for the video, and then the memory of this computer for what
// the archive may still have to list. done is true when res already holds
// the outcome. The result tells whether there is an item to add to, and which
// files an unfinished item of ours has.
func (a *Archiver) lookup(ctx context.Context, res *Result, info domain.Info, opts Options) (item existingState, done bool) {
	if item, done = a.lookItUp(ctx, res, info, opts); done {
		return item, true
	}
	identifier := a.Items.Identifier(published(a.Items, info, opts))
	if err := a.sentEarlier(ctx, identifier, item, opts); err != nil {
		res.Identifier = identifier
		res.fail(err)
		return existingState{}, true
	}
	return item, false
}

func (a *Archiver) lookItUp(ctx context.Context, res *Result, info domain.Info, opts Options) (item existingState, done bool) {
	video := originOf(a.Items, info, opts)
	info = published(a.Items, info, opts)
	identifier := a.Items.Identifier(info)
	last, sent := a.items.last(identifier)
	known := sent && last.same(video)
	existing, found, err := a.find(ctx, info, opts)
	if known {
		// A link may lead to another address at every request, so the item
		// may carry the one of an earlier upload.
		for _, address := range last.addresses {
			if !errors.Is(err, domain.ErrIdentifierTaken) {
				break
			}
			info.WebpageURL = address.source
			existing, found, err = a.find(ctx, info, opts)
		}
	}
	if err != nil {
		res.fail(fmt.Errorf("check archive: %w", err))
		return existingState{}, true
	}
	if opts.Proof != nil && !opts.Proof.sentTo(existing.Identifier) && !known && unproven(video, existing, opts) {
		// The job sent nothing there, so the question is which video the item
		// holds. Whose item it is does not answer that.
		res.fail(uncertain(existing))
		return existingState{}, true
	}
	if item, done, decided := a.lookupOwn(ctx, res, identifier, existing, found, opts); decided {
		return item, done
	}
	if err := a.checkMatch(video, existing, identifier, opts); err != nil {
		res.stopAt(existing, err)
		return existingState{}, true
	}
	files, skip := existingItemDecision(existing, opts)
	if skip {
		res.skip(existing)
		if err := wholeVideo(existing, info); err != nil && existing.HasMedia {
			res.Status, res.Err = StatusBlocked, err
		}
		return existingState{}, true
	}
	return existingState{found: true, identifier: existing.Identifier, originals: existing.Originals, files: files}, false
}

// stopAt fails for an existing item. When the owner has to say whether it is theirs, the
// result names it, because their answer is about this item (jobs retry --item-is-mine).
func (r *Result) stopAt(existing domain.ExistingItem, err error) {
	if errors.Is(err, domain.ErrItemOwnershipUnverified) || errors.Is(err, domain.ErrSideFilesMissing) {
		r.Identifier = existing.Identifier
	}
	r.fail(err)
}

// checkMatch returns why the existing item does not count as the one of video.
// identifier is the name that the item of video would get.
func (a *Archiver) checkMatch(video origin, existing domain.ExistingItem, identifier string, opts Options) error {
	last, sent := a.items.last(identifier)
	known := sent && last.same(video)
	if sent && !known && existing.Identifier == identifier {
		if last.hasSource(video.source) {
			return uncertain(existing)
		}
		// The other link may come from another user's job, so it is not named.
		return fmt.Errorf("check archive: %w: item %s was uploaded from another link, not %s",
			domain.ErrIdentifierTaken, identifier, video.source)
	}
	if err := checkExistingOwnership(existing, opts); err != nil {
		return err
	}
	if !known && unproven(video, existing, opts) {
		return uncertain(existing)
	}
	return nil
}

func uncertain(existing domain.ExistingItem) error {
	return fmt.Errorf("check archive: %w: %s", domain.ErrItemUncertain, itemURL(existing.Identifier))
}

// unproven reports whether existing was found only by an address that several
// videos can share, because the part that tells them apart is not published. A
// source set by the user settles it when the item carries that source. An item
// without a video cannot be mistaken for the archived one.
func unproven(video origin, existing domain.ExistingItem, opts Options) bool {
	if video.private == "" || !existing.HasMedia || existing.Identifier == opts.ResumeIdentifier {
		return false
	}
	custom := domain.Metadata(opts.Meta).Get("originalurl")
	return custom == "" || !slices.Contains(existing.Sources, custom)
}

// checkName refuses a video whose ID, which names the public item and its
// files, repeats a secret of its link. It comes before the archive is asked for
// that name and before anything is downloaded.
func checkName(items ItemFactory, info domain.Info) error {
	names, err := json.Marshal(map[string]string{
		"id": info.ID, "display_id": info.DisplayID, "webpage_url": info.WebpageURL,
	})
	if err != nil {
		return fmt.Errorf("check item name: %w", err)
	}
	if _, err := items.Scrub(names); errors.Is(err, domain.ErrPrivateLink) {
		return err
	}
	return nil // any other problem shows when the real document is cleaned
}

func checkExistingOwnership(existing domain.ExistingItem, opts Options) error {
	if !opts.Proof.claims(existing.Identifier) {
		if err := opts.Proof.missingSideFiles(existing); err != nil {
			return err
		}
	}
	unverified := opts.UnverifiedItemIdentifier != "" && existing.Identifier == opts.UnverifiedItemIdentifier
	if (unverified || opts.Proof.leftUnfinished(existing)) && !opts.Proof.claims(existing.Identifier) {
		return fmt.Errorf("%w: %s", domain.ErrItemOwnershipUnverified, itemURL(existing.Identifier))
	}
	return nil
}

func existingItemDecision(existing domain.ExistingItem, opts Options) ([]string, bool) {
	if opts.ResumeIdentifier != "" && existing.Identifier == opts.ResumeIdentifier {
		return append([]string(nil), existing.Files...), false
	}
	return nil, existing.HasMedia || !opts.FillIncomplete
}

// existingState describes the item a video is added to.
type existingState struct {
	found bool
	files []string
	// identifier and originals say which item it is and what somebody has uploaded.
	identifier string
	originals  []domain.ArchivedFile
	// own is set when the item is known to be this job's.
	own *ownItem
}

// firstLook is what the archive said about a video before its full metadata
// was known.
type firstLook struct {
	item       existingState
	identifier string
	// uploads is the number of finished uploads before the look.
	uploads uint64
	// conflict means that the item seemed to belong to another video.
	conflict bool
	// stream is the stream that the video was known to be a copy of. The archive may
	// have a recording of it.
	stream string
}

// takeItem reserves the item for this video and looks again where the first
// look may be wrong or outdated. ok is false when res holds the outcome.
// Otherwise free must be called when the video is finished.
func (a *Archiver) takeItem(
	ctx context.Context, res *Result, info domain.Info, opts *Options, first firstLook,
) (item existingState, free func(), ok bool) {
	free = func() {}
	if !opts.DryRun {
		unlock, err := a.items.lock(ctx, res.Identifier)
		if err != nil {
			res.fail(err)
			return existingState{}, free, false
		}
		free = unlock
		if opts.claimed, err = a.claimItem(res.Identifier, *opts); err != nil {
			free()
			res.fail(err)
			return existingState{}, func() {}, false
		}
		if claim := opts.claimed; claim != nil {
			free = func() { claim.Release(); unlock() }
		}
	}
	item = first.item
	if first.conflict || res.Identifier != first.identifier || info.StreamID != first.stream || a.items.count() != first.uploads {
		var done bool
		if item, done = a.lookup(ctx, res, info, *opts); done {
			free()
			return existingState{}, func() {}, false
		}
	}
	if err := sentByOthers(opts.claimed, *opts, time.Now()); err != nil && !item.found {
		free()
		res.fail(err)
		return existingState{}, func() {}, false
	}
	// The archive may take hours to list a new item. Until then only this
	// process knows that another video may already be there.
	video := originOf(a.Items, info, *opts)
	if last, sent := a.items.last(res.Identifier); sent && !last.same(video) {
		free()
		res.fail(fmt.Errorf("%w: item %s was started for another link, not %s", ErrItemPending, res.Identifier, video.source))
		return existingState{}, func() {}, false
	}
	return item, free, true
}

// published returns info with the address its item would carry as the source.
// The item factory leaves private parts, such as tokens, out of it, so this is
// what the archive lists, and the only form to send there or to quote. The
// other address an item of this video may carry is in OriginalURL: the one
// set with custom metadata, or else the full one.
func published(items ItemFactory, info domain.Info, opts Options) domain.Info {
	source := items.Metadata(info, "", nil).Get("originalurl")
	if source != "" && source != info.WebpageURL {
		info.OriginalURL, info.WebpageURL = info.WebpageURL, source
	}
	if custom := domain.Metadata(opts.Meta).Get("originalurl"); custom != "" {
		info.OriginalURL = custom
	}
	return info
}

// origin says which video was sent to an item.
type origin struct {
	// link is the address that was requested, "" when it does not matter. It
	// differs from the video's own address when it redirects.
	link string
	address
	// id is the video ID. byFile means that it is only a file name.
	id     string
	byFile bool
}

// address is where a video came from.
type address struct {
	// source is the address the item carries.
	source string
	// private is the address with the parts that source lacks when one of them
	// may name the video, as in player.php?token=film1. It is never sent or
	// quoted.
	private string
}

// originOf describes the video of info, as the site tells it, by the address
// its item will carry and the requested link.
func originOf(items ItemFactory, info domain.Info, opts Options) origin {
	video := origin{link: opts.link, id: info.ID, byFile: domain.NamedByFile(info.Extractor)}
	video.source = published(items, info, opts).WebpageURL
	if full := links.WithoutPersonalParts(info.WebpageURL); video.byFile && full != video.source && !namesMediaFile(full) {
		video.private = full
	}
	return video
}

// namesMediaFile reports whether the path of link is a video or audio file. The
// path then names the video, and what follows it only opens the file. A page or
// a manifest such as index.m3u8 can serve many videos.
func namesMediaFile(link string) bool {
	u, err := url.Parse(link)
	if err != nil {
		return false
	}
	switch strings.ToLower(path.Ext(u.Path)) {
	case ".mp4", ".m4v", ".webm", ".mkv", ".mov", ".avi", ".wmv", ".flv", ".3gp", ".ts", ".mpg", ".mpeg", ".ogv",
		".mp3", ".m4a", ".aac", ".ogg", ".opus", ".wav", ".flac":
		return true
	}
	return false
}

// sentVideo is a video that was sent to an item, perhaps several times.
type sentVideo struct {
	origin
	// addresses are those of all uploads. The item carries the one of the
	// upload that created it.
	addresses []address
}

// same reports whether video, which has the same item identifier, is the one
// that was sent. The identifier alone does not tell: it may have lost
// characters, or be made of a file name.
func (s sentVideo) same(video origin) bool {
	if s.id != video.id {
		return false
	}
	return !s.byFile || s.link != "" && s.link == video.link || slices.Contains(s.addresses, video.address)
}

// hasSource reports whether one of the uploads came from the address source.
func (s sentVideo) hasSource(source string) bool {
	return slices.ContainsFunc(s.addresses, func(sent address) bool { return sent.source == source })
}

// itemLocks lets only one video at a time write to an archive item. The zero
// value is ready to use.
type itemLocks struct {
	mu   sync.Mutex
	busy map[string]chan struct{}
	// uploads counts finished uploads, so that a caller can tell whether an
	// earlier look at the archive may be outdated.
	uploads uint64
	// sent maps items to the video this process sent there, while the archive
	// alone cannot tell whose item it is.
	sent map[string]sentVideo
}

// lock waits until no other video uses the item and returns the function that
// frees it.
func (l *itemLocks) lock(ctx context.Context, identifier string) (func(), error) {
	for {
		l.mu.Lock()
		wait, busy := l.busy[identifier]
		if !busy {
			defer l.mu.Unlock()
			return l.occupy(identifier), nil
		}
		l.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// inUse reports that a video of this process has the item.
func (l *itemLocks) inUse(identifier string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, busy := l.busy[identifier]
	return busy
}

// occupy marks the item as in use; l.mu must be held.
func (l *itemLocks) occupy(identifier string) (free func()) {
	if l.busy == nil {
		l.busy = map[string]chan struct{}{}
	}
	done := make(chan struct{})
	l.busy[identifier] = done
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(l.busy, identifier)
		close(done)
	}
}

// count returns the number of finished uploads.
func (l *itemLocks) count() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.uploads
}

// last returns the video that was sent to the item, when that is known.
func (l *itemLocks) last(identifier string) (sentVideo, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	video, ok := l.sent[identifier]
	return video, ok
}

// finished records the end of an upload that may have created the item. err
// is why it was not verified, or nil. The caller holds the item's lock.
func (l *itemLocks) finished(identifier string, video origin, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.uploads++
	switch {
	case errors.Is(err, domain.ErrNothingUploaded):
		// What an earlier upload did still holds.
	case err == nil && !video.byFile:
		// The archive lists the item from now on, and its address contains
		// the ID.
		delete(l.sent, identifier)
	default:
		if err == nil {
			// A link such as ".../latest" may lead to a new video from now on.
			video.link = ""
		}
		if l.sent == nil {
			l.sent = map[string]sentVideo{}
		}
		addresses := slices.Clone(l.sent[identifier].addresses)
		if !slices.Contains(addresses, video.address) {
			addresses = append(addresses, video.address)
		}
		l.sent[identifier] = sentVideo{origin: video, addresses: addresses}
	}
}

// normalizeMeta returns custom metadata with the field names archive.org
// uses: lower case, and "_" for "--". Names that become equal are merged in
// alphabetical order of what was typed, so the result never depends on map
// order.
func normalizeMeta(custom map[string][]string) map[string][]string {
	if custom == nil {
		return nil
	}
	out := make(map[string][]string, len(custom))
	for _, key := range slices.Sorted(maps.Keys(custom)) {
		name := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(key)), "--", "_")
		out[name] = append(out[name], custom[key]...)
	}
	return out
}
