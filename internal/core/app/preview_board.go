package app

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	// maxBoardItems bounds the ended previews and requests that are kept per user.
	maxBoardItems = 50
	// maxLinkRunes bounds the text of a refused line, which can be the whole file.
	maxLinkRunes = 300
	// archiveTimeout bounds how long queueing goes on after the browser has gone.
	archiveTimeout = time.Minute
)

var (
	// ErrNoLinks reports a text without any link.
	ErrNoLinks = errors.New("the text contains no link")
	// ErrPreviewUnknown reports a preview that never existed, was discarded, or
	// belongs to somebody else.
	ErrPreviewUnknown = errors.New("there is no such preview")
	// ErrPreviewNotReady reports a preview that is still being looked up, or that
	// has nothing to archive.
	ErrPreviewNotReady = errors.New("the preview is not ready")
)

// States of a preview on the board.
const (
	BoardChecking = "checking"
	BoardReady    = "ready"
	// BoardEmpty means that no link was accepted.
	BoardEmpty = "empty"
	// BoardArchived means that archive.org has all of the videos already.
	BoardArchived = "archived"
	// BoardInterrupted means that the server stopped during the lookup.
	BoardInterrupted = "interrupted"
)

// BoardPreview is the state of a preview that runs in the background.
type BoardPreview struct {
	ID    string
	State string
	// LinksTotal counts the refused links, too.
	LinksTotal, LinksChecked, LinksAccepted int
	Refused                                 []RefusedLink
	RefusedCount                            int
	// Preview is set when State is BoardReady or BoardArchived.
	Preview *Preview
	// ExpiresAt is set when the preview has ended.
	ExpiresAt time.Time
}

// PreviewBoard looks up links in the background, so that a list that takes
// minutes does not depend on one connection. It has IDs of its own, because the
// preview with its token exists only at the end.
type PreviewBoard struct {
	Intake *Intake
	// OnChange, when set, is called with the ID after every change.
	OnChange func(id string)

	work  background
	mu    sync.Mutex
	items map[string]*boardItem
}

type boardItem struct {
	owner   int64
	view    BoardPreview
	created time.Time
	// reserved is true until the lookup has used its place at the intake or given
	// it back.
	reserved bool
	token    string
	stop     context.CancelFunc
	// archiving is closed when a running call of Archive ended.
	archiving chan struct{}
	archived  *ArchiveResult
}

// Start reserves a preview and looks up the links of text in the background.
func (b *PreviewBoard) Start(actor Actor, text string) (BoardPreview, error) {
	if err := actor.check(); err != nil {
		return BoardPreview{}, err
	}
	list := parseLinkLines(text)
	if list.Empty() {
		return BoardPreview{}, ErrNoLinks
	}
	if !b.Intake.Ready() {
		return BoardPreview{}, ErrNotReady
	}
	id, err := randomToken(16)
	if err != nil {
		return BoardPreview{}, err
	}
	now := b.Intake.now()
	item := &boardItem{owner: actor.UserID(), created: now, view: BoardPreview{
		ID: id, State: BoardChecking, LinksTotal: len(list.Links) + list.RefusedCount,
	}}
	item.refuse(list)
	if len(list.Links) == 0 {
		item.end(BoardEmpty, now.Add(b.Intake.Bounds().PreviewTTL))
		b.put(item)
		return item.view, nil
	}
	if err := b.reserve(actor); err != nil {
		return BoardPreview{}, err
	}
	item.reserved = true
	view := b.put(item)
	stop, ok := b.work.start(func(ctx context.Context) { b.look(ctx, actor, item, list) })
	b.mu.Lock()
	defer b.mu.Unlock()
	if !ok {
		b.release(actor, item)
		delete(b.items, id)
		return BoardPreview{}, ErrNotReady // the server stops
	}
	item.stop = stop
	return view, nil
}

// reserve claims a place at the intake. When the actor has none left, the oldest
// preview on this board makes room: a page that was loaded again shows it no
// more, so nobody could discard it.
func (b *PreviewBoard) reserve(actor Actor) error {
	for {
		err := b.Intake.Reserve(actor)
		if !errors.Is(err, ErrPreviewLimit) {
			return err
		}
		oldest := b.oldestOpen(actor)
		if oldest == "" {
			return err // the open ones are in Telegram
		}
		if err := b.Discard(actor, oldest); err != nil && !errors.Is(err, ErrPreviewUnknown) {
			return err
		}
	}
}

// oldestOpen returns the ID of the preview that is given up first, or "". One
// that is ready goes before one that is still being looked up.
func (b *PreviewBoard) oldestOpen(actor Actor) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var oldest *boardItem
	for _, item := range b.items {
		open := item.view.State == BoardReady && item.archiving == nil && item.archived == nil || item.reserved
		if !open || item.owner != actor.UserID() {
			continue
		}
		if oldest == nil || oldest.reserved && !item.reserved ||
			oldest.reserved == item.reserved && item.created.Before(oldest.created) {
			oldest = item
		}
	}
	if oldest == nil {
		return ""
	}
	return oldest.view.ID
}

// release gives the place at the intake back once; b.mu must be held.
func (b *PreviewBoard) release(actor Actor, item *boardItem) {
	if item.reserved {
		item.reserved = false
		b.Intake.Release(actor)
	}
}

func (b *PreviewBoard) look(ctx context.Context, actor Actor, item *boardItem, list *LinkList) {
	preview, err := b.Intake.LookupList(ctx, actor, list, func(done int, preview *Preview) {
		b.mu.Lock()
		item.view.LinksChecked, item.view.LinksAccepted = done, preview.LinksAccepted
		item.refuse(list)
		b.mu.Unlock()
		b.changed(item.view.ID)
	})
	until := b.Intake.now().Add(b.Intake.Bounds().PreviewTTL)
	b.mu.Lock()
	switch {
	case !item.reserved: // discarded meanwhile
	case err != nil:
		b.release(actor, item)
		item.end(BoardInterrupted, until)
	case preview.LinksAccepted == 0:
		b.release(actor, item)
		item.refuse(list)
		item.end(BoardEmpty, until)
	case preview.Open() == 0:
		b.release(actor, item)
		item.view.Preview = preview
		item.refuse(list)
		item.end(BoardArchived, until)
	default:
		item.reserved = false
		b.Intake.Keep(preview)
		item.token, item.view.Preview = preview.Token, preview.clone()
		item.refuse(list)
		item.end(BoardReady, until)
	}
	b.mu.Unlock()
	b.changed(item.view.ID)
}

func (i *boardItem) end(state string, until time.Time) {
	i.view.State, i.view.ExpiresAt = state, until
}

func (i *boardItem) refuse(list *LinkList) {
	i.view.RefusedCount = list.RefusedCount
	i.view.Refused = make([]RefusedLink, len(list.Refused))
	for at, refused := range list.Refused {
		i.view.Refused[at] = refused
		i.view.Refused[at].Text = CleanText(refused.Text, maxLinkRunes)
	}
}

// Get returns a preview of the actor.
func (b *PreviewBoard) Get(actor Actor, id string) (BoardPreview, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	item, err := b.find(actor, id)
	if err != nil || item.expired(b.Intake.now()) {
		return BoardPreview{}, ErrPreviewUnknown
	}
	return item.view, nil
}

// find returns the item of its owner. Previews are personal: an administrator
// does not see those of others either.
func (b *PreviewBoard) find(actor Actor, id string) (*boardItem, error) {
	if err := actor.check(); err != nil {
		return nil, err
	}
	b.prune()
	item := b.items[id]
	if item == nil || item.owner != actor.UserID() {
		return nil, ErrPreviewUnknown
	}
	return item, nil
}

func (i *boardItem) expired(now time.Time) bool {
	return !i.view.ExpiresAt.IsZero() && !now.Before(i.view.ExpiresAt)
}

// Discard stops the lookup of a preview and forgets it.
func (b *PreviewBoard) Discard(actor Actor, id string) error {
	b.mu.Lock()
	item, err := b.find(actor, id)
	if err != nil {
		b.mu.Unlock()
		return err
	}
	delete(b.items, id)
	b.release(actor, item)
	token, stop := item.token, item.stop
	b.mu.Unlock()
	if stop != nil {
		stop()
	}
	if token != "" {
		_ = b.Intake.Discard(actor, token) // it may have expired or been used
	}
	return nil
}

// Archive queues the videos of a preview. It keeps the answer: a second call,
// after a double click or a lost answer, gets the same one again. Otherwise the
// page would say that nothing was queued about videos that are in the queue.
func (b *PreviewBoard) Archive(ctx context.Context, actor Actor, id string, choice ArchiveChoice) (ArchiveResult, error) {
	for {
		b.mu.Lock()
		item, err := b.find(actor, id)
		switch {
		case err != nil:
			b.mu.Unlock()
			return ArchiveResult{}, err
		case item.expired(b.Intake.now()):
			b.mu.Unlock()
			return ArchiveResult{}, ErrPreviewExpired
		case item.archived != nil:
			result := *item.archived
			b.mu.Unlock()
			return result, nil
		case item.view.State != BoardReady:
			b.mu.Unlock()
			return ArchiveResult{}, ErrPreviewNotReady
		}
		running := item.archiving
		if running == nil {
			item.archiving = make(chan struct{})
		}
		b.mu.Unlock()
		if running == nil {
			return b.archive(ctx, actor, item, choice)
		}
		select {
		case <-running:
		case <-ctx.Done():
			return ArchiveResult{}, ctx.Err()
		}
	}
}

func (b *PreviewBoard) archive(ctx context.Context, actor Actor, item *boardItem, choice ArchiveChoice) (ArchiveResult, error) {
	// A list must not be queued by half because the browser has gone.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), archiveTimeout)
	defer cancel()
	result, err := b.Intake.Archive(ctx, actor, item.token, choice, 0)
	if errors.Is(err, ErrPreviewFinished) {
		err = ErrPreviewExpired
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err == nil {
		item.archived = &result
	}
	close(item.archiving)
	item.archiving = nil
	return result, err
}

// Close stops the lookups and waits for them.
func (b *PreviewBoard) Close() { b.work.close() }

func (b *PreviewBoard) put(item *boardItem) BoardPreview {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.prune()
	if b.items == nil {
		b.items = make(map[string]*boardItem)
	}
	b.items[item.view.ID] = item
	return item.view
}

// prune forgets previews a while after they expired, and the oldest ended ones
// of a user who has too many. An expired one stays for a while, so that the
// page can say what happened.
func (b *PreviewBoard) prune() {
	now, ttl := b.Intake.now(), b.Intake.Bounds().PreviewTTL
	ended := make(map[int64][]*boardItem)
	for id, item := range b.items {
		switch {
		case item.view.ExpiresAt.IsZero():
		case !now.Before(item.view.ExpiresAt.Add(ttl)):
			delete(b.items, id)
		default:
			ended[item.owner] = append(ended[item.owner], item)
		}
	}
	for _, items := range ended {
		for ; len(items) >= maxBoardItems; items = items[1:] {
			for at := range items {
				if items[at].created.Before(items[0].created) {
					items[0], items[at] = items[at], items[0]
				}
			}
			delete(b.items, items[0].view.ID)
		}
	}
}

func (b *PreviewBoard) changed(id string) {
	if b.OnChange != nil {
		b.OnChange(id)
	}
}
