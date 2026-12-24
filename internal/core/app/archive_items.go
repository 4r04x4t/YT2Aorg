package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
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
}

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
	if !ok {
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

// noteRefusal records rejected keys and explains a refusal to create an item.
func (a *Archiver) noteRefusal(err error, creating bool) error {
	switch {
	case errors.Is(err, domain.ErrArchiveKeys):
		a.keys.mu.Lock()
		defer a.keys.mu.Unlock()
		a.keys.accepted, a.keys.rejected = false, errKeysRejectedBefore
	case creating && errors.Is(err, domain.ErrArchiveAccess):
		return fmt.Errorf("%w: %w", errCreateRefused, err)
	}
	return err
}

// lookup asks the archive for the video. done is true when res already holds
// the outcome. The result tells whether there is an item to add to, and which
// files an unfinished item of ours has.
func (a *Archiver) lookup(ctx context.Context, res *Result, info domain.Info, opts Options) (item existingState, done bool) {
	info = a.published(info, opts)
	identifier, video := a.Items.Identifier(info), originOf(info, opts.link)
	last, sent := a.items.last(identifier)
	existing, found, err := a.Store.Find(ctx, info)
	if sent && last.same(video) {
		// A link may lead to another address at every request, so the item
		// may carry the one of an earlier upload.
		for _, source := range last.sources {
			if !errors.Is(err, domain.ErrIdentifierTaken) {
				break
			}
			info.WebpageURL = source
			existing, found, err = a.Store.Find(ctx, info)
		}
	}
	if err != nil {
		res.fail(fmt.Errorf("check archive: %w", err))
		return existingState{}, true
	}
	if !found {
		return existingState{}, false
	}
	if sent && !last.same(video) && existing.Identifier == identifier {
		// The other link may come from another user's job, so it is not named.
		res.fail(fmt.Errorf("check archive: %w: item %s was uploaded from another link, not %s",
			domain.ErrIdentifierTaken, identifier, video.source))
		return existingState{}, true
	}
	if err := checkExistingOwnership(existing, opts); err != nil {
		res.fail(err)
		return existingState{}, true
	}
	files, skip := existingItemDecision(existing, opts)
	if skip {
		res.skip(existing)
		return existingState{}, true
	}
	return existingState{found: true, files: files}, false
}

func checkExistingOwnership(existing domain.ExistingItem, opts Options) error {
	if opts.UnverifiedItemIdentifier != "" && existing.Identifier == opts.UnverifiedItemIdentifier {
		return domain.ErrItemOwnershipUnverified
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
}

// takeItem reserves the item for this video and looks again where the first
// look may be wrong or outdated. ok is false when res holds the outcome.
// Otherwise free must be called when the video is finished.
func (a *Archiver) takeItem(
	ctx context.Context, res *Result, info domain.Info, opts Options, first firstLook,
) (item existingState, free func(), ok bool) {
	free = func() {}
	if !opts.DryRun {
		unlock, err := a.items.lock(ctx, res.Identifier)
		if err != nil {
			res.fail(err)
			return existingState{}, free, false
		}
		free = unlock
	}
	item = first.item
	if first.conflict || res.Identifier != first.identifier || a.items.count() != first.uploads {
		var done bool
		if item, done = a.lookup(ctx, res, info, opts); done {
			free()
			return existingState{}, func() {}, false
		}
	}
	// The archive may take hours to list a new item. Until then only this
	// process knows that another video may already be there.
	video := originOf(a.published(info, opts), opts.link)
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
func (a *Archiver) published(info domain.Info, opts Options) domain.Info {
	source := a.Items.Metadata(info, "", nil).Get("originalurl")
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
	// link is the address that was requested, "" when it does not matter, and
	// source the one the item carries. They differ when the link redirects.
	link, source string
	// id is the video ID. byFile means that it is only a file name.
	id     string
	byFile bool
}

// originOf describes a video by its published info and the requested link.
func originOf(info domain.Info, link string) origin {
	return origin{link: link, source: info.WebpageURL, id: info.ID, byFile: namedByFile(info.Extractor)}
}

// sentVideo is a video that was sent to an item, perhaps several times.
type sentVideo struct {
	origin
	// sources are the addresses of all uploads. The item carries the one of
	// the upload that created it.
	sources []string
}

// same reports whether video, which has the same item identifier, is the one
// that was sent. The identifier alone does not tell: it may have lost
// characters, or be made of a file name.
func (s sentVideo) same(video origin) bool {
	if s.id != video.id {
		return false
	}
	return !s.byFile || s.link != "" && s.link == video.link || slices.Contains(s.sources, video.source)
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
		sources := slices.Clone(l.sent[identifier].sources)
		if !slices.Contains(sources, video.source) {
			sources = append(sources, video.source)
		}
		l.sent[identifier] = sentVideo{origin: video, sources: sources}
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
