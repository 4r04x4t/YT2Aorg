package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// intakeResolver counts the lookups that run at the same time.
type intakeResolver struct {
	mu            sync.Mutex
	running, peak int
	probe         func(ctx context.Context, url string) (domain.Info, error)
}

func (r *intakeResolver) Entries(_ context.Context, url string, _ domain.FetchOptions) ([]ports.Entry, error) {
	if url == "https://videos.example/none" {
		return nil, nil
	}
	if url == "https://videos.example/gone" {
		return nil, domain.ErrUnavailable
	}
	return []ports.Entry{{URL: url, Title: "listed"}}, nil
}

func (r *intakeResolver) Probe(ctx context.Context, url string, _ domain.FetchOptions) (domain.Info, error) {
	r.mu.Lock()
	r.running++
	r.peak = max(r.peak, r.running)
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.running--
		r.mu.Unlock()
	}()
	if r.probe != nil {
		return r.probe(ctx, url)
	}
	time.Sleep(time.Millisecond)
	return domain.Info{ID: "x", Extractor: "e", WebpageURL: url, Title: "probed", Availability: "public", Duration: 2, Filesize: 3}, nil
}

func testIntake(t *testing.T) (*Intake, *intakeResolver, *accessClock) {
	t.Helper()
	resolver, clock := &intakeResolver{}, &accessClock{}
	clock.at.Store(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC).UnixNano())
	return &Intake{Store: openDispatchStore(t, clock.now), Resolver: resolver, Now: clock.now}, resolver, clock
}

func testUser(t *testing.T, id int64, admin bool) Actor {
	t.Helper()
	actor, err := NewActor(id, admin)
	if err != nil {
		t.Fatal(err)
	}
	return actor
}

func link(n int) string { return fmt.Sprintf("https://www.youtube.com/watch?v=%011d", n) }

func target(t *testing.T, url string) links.Target {
	t.Helper()
	parsed, err := links.Parse(url)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

// kept looks up a link and keeps its preview.
func kept(t *testing.T, i *Intake, actor Actor, text string) *Preview {
	t.Helper()
	if err := i.Reserve(actor); err != nil {
		t.Fatal(err)
	}
	preview, err := i.LookupList(t.Context(), actor, ParseLinkFile([]byte(text)), nil)
	if err != nil {
		t.Fatal(err)
	}
	i.Keep(preview)
	return preview
}

func TestParseLinkFileEdges(t *testing.T) {
	t.Parallel()

	var many strings.Builder
	for n := range 51 {
		many.WriteString(link(n) + "\r\n")
	}
	list := ParseLinkFile([]byte("\ufeff# comment\r\n" + many.String()))
	if len(list.Links) != 50 || list.RefusedCount != 1 || list.Refused[0] != (RefusedLink{Text: link(50), Code: RefusedLinksLimit}) {
		t.Errorf("51 links: %d accepted, refused %+v", len(list.Links), list.Refused)
	}
	list = ParseLinkFile([]byte("Description\n" + strings.Repeat("z", 1<<20) + "\n" + link(1) + " " + link(1) + "\nftp://x\n"))
	if len(list.Links) != 1 || list.RefusedCount != 3 {
		t.Errorf("%d links, %d refused", len(list.Links), list.RefusedCount)
	}
	if !ParseLinkFile([]byte("\ufeff\r\n#x\n")).Empty() || !ParseLinkText("no link here").Empty() {
		t.Error("a text without links is not empty")
	}
	long := "https://example.com/" + strings.Repeat("é", 1<<19)
	list = ParseLinkFile([]byte(long + "\nexample.com/" + strings.Repeat("z", maxLinkBytes)))
	if len(list.Links) != 0 || list.RefusedCount != 2 || len(list.Refused[0].Text) > maxRefusedBytes || !utf8.ValidString(list.Refused[0].Text) {
		t.Errorf("endless links: %d accepted, %d refused", len(list.Links), list.RefusedCount)
	}
}

// A megabyte of nonsense must not take hundreds of megabytes: a few such lists
// at once would end a small server.
func TestLargeListNeedsLittleMemory(t *testing.T) {
	const size = 1 << 20
	for name, text := range map[string]string{
		"lines": strings.Repeat("x\n", size/2), "words": strings.Repeat("x ", size/2),
		"dots": strings.Repeat(".\n", size/2), "one word": strings.Repeat("x", size),
	} {
		var list *LinkList
		result := testing.Benchmark(func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				list = parseLinkLines(text)
			}
		})
		if used := result.AllocedBytesPerOp(); used > size/4 {
			t.Errorf("%s: %d kB for a list of %d kB", name, used>>10, size>>10)
		}
		kept := 0
		for _, refused := range list.Refused {
			kept += len(refused.Text)
		}
		if len(list.Links) != 0 || list.RefusedCount == 0 || kept > MaxListedLinks*maxRefusedBytes {
			t.Errorf("%s: %d links, %d refused, %d bytes kept", name, len(list.Links), list.RefusedCount, kept)
		}
	}
}

func TestNobodyMayUseTheIntake(t *testing.T) {
	t.Parallel()

	intake, _, _ := testIntake(t)
	wantErr(t, "reserve", intake.Reserve(Actor{}), ErrNoActor)
	wantErr(t, "lookup", second(intake.Lookup(t.Context(), Actor{}, target(t, link(1)))), ErrNoActor)
	wantErr(t, "list", second(intake.LookupList(t.Context(), Actor{}, ParseLinkText(link(1)), nil)), ErrNoActor)
	// Nobody has user ID 0, too, and must not get what belongs to the local
	// administrator.
	preview := kept(t, intake, LocalAdmin(), link(1))
	wantErr(t, "archive", second(intake.Archive(t.Context(), Actor{}, preview.Token, ArchiveChoice{}, 0)), ErrPreviewExpired)
}

func TestQueueLimitCountsOnlyTheOwnJobs(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		own, limit, queued, noRoom int
		err                        error
	}{
		{own: 0, limit: 3, queued: 2},
		{own: 2, limit: 3, queued: 1, noRoom: 1},
		{own: 3, limit: 3, err: ErrQueueLimit},
		{own: jobPageSize + 1, limit: jobPageSize + 2, queued: 1, noRoom: 1}, // more than one page
	} {
		// Jobs of others must not count. For user 0 a filter means everybody, so
		// more than a page of them comes before the own ones.
		for actor, others := range map[Actor]int{LocalAdmin(): jobPageSize + 20, testUser(t, 7, false): 5} {
			intake, _, _ := testIntake(t)
			intake.Limits.QueuedJobs = tt.limit
			for n := range tt.own {
				mustDispatchEnqueue(t, intake.Store, domain.Job{URL: link(1000 + n), UserID: actor.UserID()})
			}
			for n := range others {
				mustDispatchEnqueue(t, intake.Store, domain.Job{URL: link(5000 + n), UserID: 9})
			}
			preview := kept(t, intake, actor, link(1)+"\n"+link(2))
			result, err := intake.Archive(t.Context(), actor, preview.Token, ArchiveChoice{Collection: "c"}, 0)
			if !errors.Is(err, tt.err) || len(result.Queued) != tt.queued || result.NoRoom != tt.noRoom {
				t.Errorf("%d of %d jobs, user %d: %d queued, %d without room, %v",
					tt.own, tt.limit, actor.UserID(), len(result.Queued), result.NoRoom, err)
			}
		}
	}
}

func TestLookupsShareTheirPlaces(t *testing.T) {
	t.Parallel()

	intake, resolver, _ := testIntake(t)
	var group sync.WaitGroup
	for n := range 12 {
		group.Go(func() {
			actor := Actor{userID: int64(n % 3), admin: true, valid: true}
			if _, err := intake.Lookup(t.Context(), actor, target(t, link(n))); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if resolver.peak > 2 {
		t.Errorf("%d lookups at the same time", resolver.peak)
	}
}

func TestPreviewLifecycle(t *testing.T) {
	t.Parallel()

	intake, _, clock := testIntake(t)
	user, other := testUser(t, 1, false), testUser(t, 2, true)
	preview := kept(t, intake, user, link(1))
	wantErr(t, "foreign preview", second(intake.Preview(other, preview.Token)), ErrPreviewExpired)
	changed, err := intake.ChangePreview(user, preview.Token, func(options *domain.JobOptions) { options.Collection = "mine" })
	if err != nil || changed.Options.Collection != "mine" {
		t.Fatalf("change: %+v %v", changed, err)
	}
	changed.Entries[0].URL, changed.Videos["x"] = "changed", VideoState{}
	if again, err := intake.Preview(user, preview.Token); err != nil || again.Entries[0].URL != link(1) || len(again.Videos) != 1 {
		t.Errorf("a copy shares its content: %+v %v", again, err)
	}
	wantErr(t, "bad collection", second(intake.Archive(t.Context(), user, preview.Token, ArchiveChoice{Collection: "a b"}, 0)), ErrCollectionInvalid)
	result, err := intake.Archive(t.Context(), user, preview.Token, ArchiveChoice{Collection: "mine", Streams: domain.StreamsSeparate}, 5)
	if err != nil || len(result.Queued) != 1 {
		t.Fatalf("archive: %+v %v", result, err)
	}
	if job := result.Queued[0]; job.Options.Title != "probed" || job.Options.Fetch.Mode() != domain.StreamsSeparate || job.ChatID != 5 {
		t.Errorf("job = %+v", job)
	}
	wantErr(t, "second archive", second(intake.Archive(t.Context(), user, preview.Token, ArchiveChoice{}, 0)), ErrPreviewFinished)
	discarded := kept(t, intake, user, link(2))
	if err := intake.Discard(user, discarded.Token); err != nil || intake.Open(discarded.Token) {
		t.Errorf("discard: %v", err)
	}
	third := kept(t, intake, user, link(3))
	clock.advance(15 * time.Minute)
	wantErr(t, "expired", second(intake.ChangePreview(user, third.Token, nil)), ErrPreviewExpired)
	wantErr(t, "a finished preview is remembered for ever", intake.Discard(user, discarded.Token), ErrPreviewExpired)
	intake.Release(user)
	for range 5 {
		if err := intake.Reserve(user); err != nil {
			t.Fatal(err)
		}
	}
	wantErr(t, "sixth preview", intake.Reserve(user), ErrPreviewLimit)
}

func TestLookupErrorsBecomeReasons(t *testing.T) {
	t.Parallel()

	intake, resolver, _ := testIntake(t)
	intake.Limits.LookupTimeout = 50 * time.Millisecond
	resolver.probe = func(ctx context.Context, url string) (domain.Info, error) {
		switch url {
		case link(1):
			return domain.Info{}, domain.ErrMembersOnly
		case link(2):
			<-ctx.Done()
			return domain.Info{}, ctx.Err()
		case "https://videos.example/bot":
			return domain.Info{}, domain.ErrBotCheck
		}
		return domain.Info{}, errors.New("unknown")
	}
	list := ParseLinkFile([]byte(strings.Join([]string{
		link(1), link(2), link(3), "https://videos.example/none", "https://videos.example/gone",
		"https://videos.example/bot", "https://videos.example/next",
	}, "\n")))
	var steps []int
	preview, err := intake.LookupList(t.Context(), LocalAdmin(), list, func(done int, _ *Preview) { steps = append(steps, done) })
	if err != nil || preview.LinksAccepted != 1 || preview.Links != 7 || !slices.Equal(steps, []int{1, 2, 3, 4, 5, 6, 7}) {
		t.Fatalf("preview = %+v %v, steps %v", preview, err, steps)
	}
	var codes []RefusalCode
	for _, refused := range list.Refused {
		codes = append(codes, refused.Code)
	}
	want := []RefusalCode{RefusedMembersOnly, RefusedTimeout, RefusedFailed, RefusedFailed, RefusedUnavailable, RefusedSitePaused}
	if !slices.Equal(codes, want) {
		t.Errorf("codes = %v, want %v", codes, want)
	}
	intake.CanLookUp = func() bool { return false }
	wantErr(t, "without yt-dlp", second(intake.Lookup(t.Context(), LocalAdmin(), target(t, link(1)))), ErrNotReady)
}

// While a site is left alone after a bot check, a link in the chat or on the page asks it
// nothing either. The job of a video waits for the site; a channel cannot be read.
func TestLookupLeavesAPausedSiteAlone(t *testing.T) {
	t.Parallel()

	intake, resolver, clock := testIntake(t)
	asked := 0
	resolver.probe = func(context.Context, string) (domain.Info, error) {
		asked++
		return domain.Info{}, domain.ErrBotCheck
	}
	until := clock.now().Add(48 * time.Minute)
	if err := intake.Store.(siteCooldownStore).PauseSite(t.Context(), "youtube.com", until); err != nil {
		t.Fatal(err)
	}
	preview, err := intake.Lookup(t.Context(), LocalAdmin(), target(t, link(1)))
	if err != nil || len(preview.Entries) != 1 || preview.Entries[0].URL != link(1) || len(preview.Videos) != 0 {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	if len(preview.Pauses) != 1 || preview.Pauses[0].Site != "youtube.com" || !preview.Pauses[0].Until.Equal(until) {
		t.Errorf("pauses = %+v", preview.Pauses)
	}
	if asked != 0 {
		t.Errorf("the site was asked %d times", asked)
	}
}

func TestChannelsOfAPausedSiteAreRefused(t *testing.T) {
	t.Parallel()

	intake, resolver, clock := testIntake(t)
	asked := 0
	resolver.probe = func(context.Context, string) (domain.Info, error) {
		asked++
		return domain.Info{}, domain.ErrBotCheck
	}
	until := clock.now().Add(48 * time.Minute)
	if err := intake.Store.(siteCooldownStore).PauseSite(t.Context(), "youtube.com", until); err != nil {
		t.Fatal(err)
	}
	const channel = "https://www.youtube.com/@example/videos"
	list := ParseLinkFile([]byte(link(1) + "\n" + channel + "\n" + link(2)))
	preview, err := intake.LookupList(t.Context(), LocalAdmin(), list, nil)
	if err != nil || preview.LinksAccepted != 2 || len(preview.Pauses) != 1 {
		t.Errorf("list = %+v, %v", preview, err)
	}
	if len(list.Refused) != 1 || list.Refused[0].Code != RefusedSitePaused || !list.Refused[0].Until.Equal(until) || list.Refused[0].Site != "youtube.com" {
		t.Errorf("refused %+v", list.Refused)
	}
	manager := &ChannelManager{Channels: intake.Store.(ports.ChannelStore), Resolver: resolver, Now: clock.now}
	var paused *SitePausedError
	if _, err := manager.Add(t.Context(), ChannelAdd{URL: "https://www.youtube.com/@example", Collection: "c"}); !errors.As(err, &paused) {
		t.Errorf("a new channel: %v", err)
	}
	if asked != 0 {
		t.Errorf("the site was asked %d times", asked)
	}
}

// A lookup that meets a bot check begins a pause itself, for the lookups after it as well.
func TestLookupBeginsAPause(t *testing.T) {
	t.Parallel()

	intake, resolver, clock := testIntake(t)
	asked := 0
	resolver.probe = func(context.Context, string) (domain.Info, error) {
		asked++
		return domain.Info{}, domain.ErrBotCheck
	}
	for n := range 2 {
		preview, err := intake.Lookup(t.Context(), LocalAdmin(), target(t, link(n)))
		if err != nil || asked != 1 || len(preview.Pauses) != 1 || !preview.Pauses[0].Until.After(clock.now()) {
			t.Errorf("link %d: %+v, %v after %d requests", n, preview, err, asked)
		}
	}
	clock.advance(24 * time.Hour)
	if _, err := intake.Lookup(t.Context(), LocalAdmin(), target(t, link(3))); err != nil || asked != 2 {
		t.Errorf("after the pause: %v after %d requests", err, asked)
	}
}

func TestVideoStates(t *testing.T) {
	t.Parallel()

	intake, _, _ := testIntake(t)
	for status, want := range map[string]VideoState{
		"":            {Kind: domain.JobVideo},
		"is_live":     {Kind: domain.JobLive},
		"post_live":   {Kind: domain.JobVideo, JustEnded: true},
		"is_upcoming": {Kind: domain.JobLive, Upcoming: true, StartsAt: time.Unix(5, 0)},
	} {
		info := domain.Info{LiveStatus: status, ReleaseTimestamp: 5}
		want.Access, want.Extras = "keep", PlanExtras(info, intake.Defaults.Comments, intake.Defaults.Chat)
		if got := intake.stateOf(info, "keep"); got != want {
			t.Errorf("%s = %+v", status, got)
		}
	}
}
