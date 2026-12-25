package app

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for range 2000 {
		if done() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out: %s", what)
}

// blockedLookup is a lookup that waits until somebody ends it.
func blockedLookup(ctx context.Context, _ string) (domain.Info, error) {
	<-ctx.Done()
	return domain.Info{}, ctx.Err()
}

// readyPreview starts a preview of two links and waits until it is ready.
func readyPreview(t *testing.T, board *PreviewBoard, actor Actor) BoardPreview {
	t.Helper()
	view, err := board.Start(actor, link(1)+"\n"+link(2)+"\nno link")
	if err != nil {
		t.Fatal(err)
	}
	wantEqual(t, "state at the start", view.State, BoardChecking)
	wantEqual(t, "links in total", view.LinksTotal, 3)
	wantEqual(t, "refused at the start", view.RefusedCount, 1)
	waitFor(t, "the preview", func() bool {
		view, err = board.Get(actor, view.ID)
		return err == nil && view.State == BoardReady
	})
	return view
}

func TestPreviewBoard(t *testing.T) {
	t.Parallel()

	intake, _, clock := testIntake(t)
	var mu sync.Mutex
	var changed []string
	board := &PreviewBoard{Intake: intake, OnChange: func(id string) { mu.Lock(); defer mu.Unlock(); changed = append(changed, id) }}
	user := testUser(t, 1, false)
	view := readyPreview(t, board, user)
	wantEqual(t, "checked links", view.LinksChecked, 2)
	wantEqual(t, "accepted links", view.LinksAccepted, 2)
	wantEqual(t, "expiry", view.ExpiresAt, clock.now().UTC().Add(15*time.Minute))
	for _, actor := range []Actor{testUser(t, 2, true), LocalAdmin(), {}} {
		if second(board.Get(actor, view.ID)) == nil || board.Discard(actor, view.ID) == nil ||
			second(board.Archive(t.Context(), actor, view.ID, ArchiveChoice{Collection: "c"})) == nil {
			t.Errorf("user %d may use a foreign preview", actor.UserID())
		}
	}
	clock.advance(15 * time.Minute)
	wantErr(t, "expired", second(board.Archive(t.Context(), user, view.ID, ArchiveChoice{Collection: "c"})), ErrPreviewExpired)
	clock.advance(15 * time.Minute)
	wantErr(t, "forgotten", second(board.Archive(t.Context(), user, view.ID, ArchiveChoice{Collection: "c"})), ErrPreviewUnknown)
	board.Close()
	if len(changed) < 3 || changed[0] != view.ID {
		t.Errorf("changes = %v", changed)
	}
}

func TestPreviewBoardKeepsTheAnswer(t *testing.T) {
	t.Parallel()

	intake, _, _ := testIntake(t)
	board := &PreviewBoard{Intake: intake}
	defer board.Close()
	view := readyPreview(t, board, LocalAdmin())
	wantErr(t, "without a collection", second(board.Archive(t.Context(), LocalAdmin(), view.ID, ArchiveChoice{})), ErrCollectionRequired)
	// The browser may go away; the list is queued completely anyway.
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	first, err := board.Archive(gone, LocalAdmin(), view.ID, ArchiveChoice{Collection: "c"})
	if err != nil || len(first.Queued) != 2 {
		t.Fatalf("archive = %+v %v", first, err)
	}
	var group sync.WaitGroup
	for range 5 {
		group.Go(func() {
			again, err := board.Archive(t.Context(), LocalAdmin(), view.ID, ArchiveChoice{Collection: "other"})
			if err != nil || len(again.Queued) != 2 || again.Queued[0].ID != first.Queued[0].ID {
				t.Errorf("again = %+v %v", again, err)
			}
		})
	}
	group.Wait()
}

func TestPreviewBoardRefusesAndForgets(t *testing.T) {
	t.Parallel()

	intake, resolver, clock := testIntake(t)
	board := &PreviewBoard{Intake: intake}
	user := testUser(t, 1, false)
	wantErr(t, "nobody", second(board.Start(Actor{}, link(1))), ErrNoActor)
	wantErr(t, "no link", second(board.Start(user, "# nothing")), ErrNoLinks)
	var ids []string
	for range maxBoardItems + 10 {
		clock.advance(time.Millisecond)
		view, err := board.Start(user, "only words")
		if err != nil || view.State != BoardEmpty {
			t.Fatalf("words = %+v %v", view, err)
		}
		ids = append(ids, view.ID)
	}
	if _, err := board.Get(user, ids[0]); !errors.Is(err, ErrPreviewUnknown) || len(board.items) > maxBoardItems {
		t.Errorf("%d ended previews are kept: %v", len(board.items), err)
	}
	if _, err := board.Get(user, ids[len(ids)-1]); err != nil {
		t.Errorf("the newest one is gone: %v", err)
	}

	// The end of the server ends the lookups, too, and waits for them.
	resolver.probe = blockedLookup
	running, err := board.Start(user, link(1))
	if err != nil {
		t.Fatal(err)
	}
	board.Close()
	if view, err := board.Get(user, running.ID); err != nil || view.State != BoardInterrupted {
		t.Errorf("after the end = %+v %v", view, err)
	}
	wantErr(t, "start after the end", second(board.Start(user, link(2))), ErrNotReady)
	for range 5 {
		if err := intake.Reserve(user); err != nil {
			t.Fatalf("an interrupted preview is still reserved: %v", err)
		}
	}
	wantErr(t, "five previews in Telegram", second((&PreviewBoard{Intake: intake}).Start(user, link(3))), ErrPreviewLimit)
	intake.CanLookUp = func() bool { return false }
	wantErr(t, "without yt-dlp", second(board.Start(user, link(1))), ErrNotReady)
}

func TestDiscardDuringALookup(t *testing.T) {
	t.Parallel()

	intake, resolver, _ := testIntake(t)
	resolver.probe = blockedLookup
	board := &PreviewBoard{Intake: intake}
	view, err := board.Start(LocalAdmin(), link(1))
	if err != nil {
		t.Fatal(err)
	}
	wantErr(t, "archive during the lookup", second(board.Archive(t.Context(), LocalAdmin(), view.ID, ArchiveChoice{})), ErrPreviewNotReady)
	if err := board.Discard(LocalAdmin(), view.ID); err != nil {
		t.Fatal(err)
	}
	board.Close() // returns only when the lookup ended
	if resolver.running != 0 {
		t.Error("the lookup goes on")
	}
	if len(intake.previews)+len(intake.reservations) != 0 {
		t.Errorf("left behind: %d previews, %v", len(intake.previews), intake.reservations)
	}
}

// Whoever loads the page again five times has five previews that no page shows.
func TestOldestPreviewMakesRoom(t *testing.T) {
	t.Parallel()

	intake, resolver, clock := testIntake(t)
	board := &PreviewBoard{Intake: intake}
	defer board.Close()
	user, other := testUser(t, 1, false), testUser(t, 2, false)
	start := func(actor Actor) string {
		t.Helper()
		clock.advance(time.Second)
		view, err := board.Start(actor, link(1))
		wantErr(t, "start", err, nil)
		return view.ID
	}
	ready := func(actor Actor) string {
		t.Helper()
		id := start(actor)
		waitFor(t, "the preview", func() bool { got, _ := board.Get(actor, id); return got.State == BoardReady })
		return id
	}
	foreign := ready(other)
	first, second1 := ready(user), ready(user)
	wantErr(t, "archive", second(board.Archive(t.Context(), user, second1, ArchiveChoice{})), nil)
	for range 4 {
		ready(user)
	}
	wantErr(t, "fifth open preview", second(board.Get(user, first)), nil)
	ready(user)
	wantErr(t, "the oldest one after the sixth", second(board.Get(user, first)), ErrPreviewUnknown)
	wantErr(t, "the answer of an archived one", second(board.Archive(t.Context(), user, second1, ArchiveChoice{})), nil)
	wantErr(t, "the one of somebody else", second(board.Get(other, foreign)), nil)

	// Lookups that are still running count, too, and end at once.
	resolver.probe = blockedLookup
	for range 12 {
		start(user)
	}
	intake.mu.Lock()
	open := intake.reservations[1]
	for _, preview := range intake.previews {
		if preview.UserID == 1 {
			open++
		}
	}
	intake.mu.Unlock()
	wantEqual(t, "open previews", open, 5)
	board.Close()
	wantEqual(t, "places left behind", len(intake.reservations), 0)
}

func TestSlowArchiveIsWaitedFor(t *testing.T) {
	t.Parallel()

	intake, _, _ := testIntake(t)
	slow := &slowStore{JobStore: intake.Store, entered: make(chan struct{}), release: make(chan struct{})}
	board := &PreviewBoard{Intake: intake}
	defer board.Close()
	view, err := board.Start(LocalAdmin(), link(1))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the preview", func() bool { got, _ := board.Get(LocalAdmin(), view.ID); return got.State == BoardReady })
	intake.Store = slow
	results := make(chan ArchiveResult, 2)
	archive := func() {
		result, err := board.Archive(t.Context(), LocalAdmin(), view.ID, ArchiveChoice{})
		if err != nil {
			t.Error(err)
		}
		results <- result
	}
	go archive()
	<-slow.entered
	go archive()
	impatient, cancel := context.WithCancel(t.Context())
	cancel()
	wantErr(t, "a client that left", second(board.Archive(impatient, LocalAdmin(), view.ID, ArchiveChoice{})), context.Canceled)
	close(slow.release)
	a, b := <-results, <-results
	if len(a.Queued) != 1 || len(b.Queued) != 1 || a.Queued[0].ID != b.Queued[0].ID {
		t.Errorf("answers = %+v and %+v", a, b)
	}
}

type slowStore struct {
	ports.JobStore
	entered, release chan struct{}
	once             sync.Once
}

func (s *slowStore) Enqueue(ctx context.Context, job domain.Job) (domain.Job, error) {
	s.once.Do(func() { close(s.entered) })
	<-s.release
	return s.JobStore.Enqueue(ctx, job)
}

// channelBoard returns a board, its resolver and the addition of a channel that
// needs no lookup.
func channelBoard(t *testing.T) (*ChannelBoard, *intakeResolver, *accessClock, ChannelAdd) {
	t.Helper()
	intake, resolver, clock := testIntake(t)
	store, ok := intake.Store.(ports.ChannelStore)
	if !ok {
		t.Fatal("the store keeps no channels")
	}
	desk := &ChannelDesk{Manager: &ChannelManager{Channels: store, Resolver: resolver}, Intake: intake}
	add := ChannelAdd{URL: "https://www.youtube.com/channel/" + deskChannel, Collection: "mine"}
	return &ChannelBoard{Desk: desk, OnChange: func(string) {}}, resolver, clock, add
}

// finished starts a request and waits for its end.
func finished(t *testing.T, board *ChannelBoard, actor Actor, add ChannelAdd) ChannelRequest {
	t.Helper()
	request, err := board.Start(actor, add)
	if err != nil {
		t.Fatal(err)
	}
	wantEqual(t, "state at the start", request.State, RequestChecking)
	waitFor(t, "the request", func() bool {
		request, err = board.Get(actor, request.ID)
		return err == nil && request.State != RequestChecking
	})
	return request
}

func TestChannelBoard(t *testing.T) {
	t.Parallel()

	board, resolver, clock, add := channelBoard(t)
	user, other := testUser(t, 1, false), testUser(t, 2, false)
	created := finished(t, board, user, add)
	wantEqual(t, "state", created.State, RequestDone)
	if !created.Created || created.Channel == nil || created.Channel.ID != deskChannel {
		t.Errorf("created = %+v", created)
	}
	if own := finished(t, board, user, add); own.Created || own.Channel == nil {
		t.Errorf("own channel again = %+v", own)
	}
	if foreign := finished(t, board, other, add); foreign.State != RequestDone || foreign.Channel != nil {
		t.Errorf("foreign channel = %+v", foreign)
	}
	resolver.probe = func(context.Context, string) (domain.Info, error) { return domain.Info{}, domain.ErrBotCheck }
	failed := finished(t, board, user, ChannelAdd{URL: "https://www.youtube.com/@x", Collection: "mine"})
	wantEqual(t, "state after a bot check", failed.State, RequestFailed)
	wantErr(t, "failed request", failed.Err, domain.ErrBotCheck)
	wantErr(t, "foreign request", second(board.Get(other, created.ID)), ErrChannelRequestUnknown)
	wantErr(t, "request by nobody", second(board.Get(Actor{}, created.ID)), ErrNoActor)
	clock.advance(channelRequestTTL)
	wantErr(t, "old request", second(board.Get(user, created.ID)), ErrChannelRequestUnknown)
}

func TestChannelBoardRefuses(t *testing.T) {
	t.Parallel()

	board, resolver, _, add := channelBoard(t)
	user := testUser(t, 1, false)
	often := domain.ChannelOptions{Interval: time.Second}
	start := func(actor Actor, add ChannelAdd) error { return second(board.Start(actor, add)) }
	wantErr(t, "nobody", start(Actor{}, add), ErrNoActor)
	wantErr(t, "video", start(user, ChannelAdd{URL: link(1), Collection: "c"}), ErrChannelLink)
	wantErr(t, "collection", start(user, ChannelAdd{URL: add.URL}), ErrInvalidChannelPolicy)
	wantErr(t, "interval", start(user, ChannelAdd{URL: add.URL, Collection: "c", Options: often}), ErrChannelInterval)
	resolver.probe = blockedLookup
	handle := ChannelAdd{URL: "https://www.youtube.com/@x", Collection: "c"}
	for range maxChannelRequests {
		wantErr(t, "start", start(user, handle), nil)
	}
	wantErr(t, "too many", start(user, handle), ErrTooManyRequests)
	board.Close()
	wantErr(t, "after the end", start(LocalAdmin(), add), ErrNotReady)
}
