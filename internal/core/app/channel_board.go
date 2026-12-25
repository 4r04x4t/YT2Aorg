package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	channelRequestTTL = 15 * time.Minute
	// maxChannelRequests bounds the additions of one user that are under way.
	maxChannelRequests = 5
)

var (
	// ErrChannelRequestUnknown reports a request that never existed, is
	// forgotten, or belongs to somebody else.
	ErrChannelRequestUnknown = errors.New("there is no such channel request")
	// ErrTooManyRequests reports a user who adds too many channels at once.
	ErrTooManyRequests = errors.New("too many channels are being added")
	// ErrChannelLink reports an address that cannot be a channel.
	ErrChannelLink = errors.New("this is not the address of a channel")
)

// States of a channel request.
const (
	RequestChecking = "checking"
	RequestDone     = "done"
	RequestFailed   = "failed"
)

// ChannelRequest is the addition of a channel that runs in the background.
type ChannelRequest struct {
	ID    string
	State string
	// Channel is nil until the request is done, and when somebody else already
	// watches the channel.
	Channel *domain.Channel
	// Created is false when the channel was already watched; nothing changed then.
	Created bool
	// Err tells why the request failed.
	Err error
}

// ChannelBoard adds channels in the background: finding the permanent ID behind
// a handle can take minutes.
type ChannelBoard struct {
	Desk *ChannelDesk
	// OnChange, when set, is called with the ID after every change.
	OnChange func(id string)

	work  background
	mu    sync.Mutex
	items map[string]*channelItem
}

type channelItem struct {
	owner int64
	view  ChannelRequest
	ended time.Time
}

// Start checks the settings and adds the channel in the background.
func (b *ChannelBoard) Start(actor Actor, input ChannelAdd) (ChannelRequest, error) {
	if err := actor.check(); err != nil {
		return ChannelRequest{}, err
	}
	target, err := links.Parse(input.URL)
	if err != nil || target.Kind != links.KindChannel && target.Kind != links.KindPlaylist && target.Kind != links.KindOther {
		return ChannelRequest{}, ErrChannelLink
	}
	if err := CheckChannelPolicy(input); err != nil {
		return ChannelRequest{}, err
	}
	if tooFrequent(actor, input.Options) {
		return ChannelRequest{}, ErrChannelInterval
	}
	id, err := randomToken(16)
	if err != nil {
		return ChannelRequest{}, err
	}
	item := &channelItem{owner: actor.UserID(), view: ChannelRequest{ID: id, State: RequestChecking}}
	view := item.view
	if err := b.put(item); err != nil {
		return ChannelRequest{}, err
	}
	if _, ok := b.work.start(func(ctx context.Context) { b.add(ctx, actor, item, input) }); !ok {
		return ChannelRequest{}, ErrNotReady // the server stops
	}
	return view, nil
}

func (b *ChannelBoard) add(ctx context.Context, actor Actor, item *channelItem, input ChannelAdd) {
	channel, err := b.Desk.Add(ctx, actor, input)
	b.mu.Lock()
	item.ended = b.now()
	switch {
	case err == nil:
		item.view.State, item.view.Channel, item.view.Created = RequestDone, &channel, true
	case errors.Is(err, ports.ErrChannelExists):
		item.view.State = RequestDone
		if channel.ID != "" {
			item.view.Channel = &channel
		}
	default:
		item.view.State, item.view.Err = RequestFailed, err
	}
	b.mu.Unlock()
	if b.OnChange != nil {
		b.OnChange(item.view.ID)
	}
}

// Get returns a request of the actor.
func (b *ChannelBoard) Get(actor Actor, id string) (ChannelRequest, error) {
	if err := actor.check(); err != nil {
		return ChannelRequest{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.prune()
	item := b.items[id]
	if item == nil || item.owner != actor.UserID() {
		return ChannelRequest{}, ErrChannelRequestUnknown
	}
	return item.view, nil
}

// Close stops the additions and waits for them.
func (b *ChannelBoard) Close() { b.work.close() }

func (b *ChannelBoard) put(item *channelItem) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.prune()
	running, all := 0, 0
	for _, other := range b.items {
		if other.owner == item.owner {
			all++
			if other.ended.IsZero() {
				running++
			}
		}
	}
	if running >= maxChannelRequests || all >= maxBoardItems {
		return ErrTooManyRequests
	}
	if b.items == nil {
		b.items = make(map[string]*channelItem)
	}
	b.items[item.view.ID] = item
	return nil
}

func (b *ChannelBoard) prune() {
	for id, item := range b.items {
		if !item.ended.IsZero() && !b.now().Before(item.ended.Add(channelRequestTTL)) {
			delete(b.items, id)
		}
	}
}

func (b *ChannelBoard) now() time.Time { return b.Desk.Intake.now() }
