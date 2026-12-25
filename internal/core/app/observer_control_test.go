package app

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// scanDuring lets the user act while the first of three videos is being probed.
// The command has reported success, so it must hold after the scan too.
func scanDuring(
	t *testing.T,
	act func(*observerHarness, *ChannelManager) error,
) (*observerHarness, ObserverReport) {
	t.Helper()
	h := newObserverHarness(t, nil)
	manager := &ChannelManager{Channels: h.store, Now: h.observer.Now}
	h.site.videos = []*siteVideo{
		observedUpload("video000001", h.now), observedUpload("video000002", h.now), observedUpload("video000003", h.now),
	}
	h.site.during = func(string) {
		h.site.during = nil
		if err := act(h, manager); err != nil {
			t.Error(err)
		}
	}
	report, err := h.observer.Scan(t.Context())
	if err != nil {
		t.Fatalf("a command is not a failure of the scan: %v", err)
	}
	return h, report
}

func TestObserverRespectsAPauseDuringAScan(t *testing.T) {
	t.Parallel()

	h, report := scanDuring(t, func(h *observerHarness, m *ChannelManager) error {
		return m.Pause(t.Context(), h.channel.ID)
	})
	if !h.stored().Paused || report.Queued != 0 || len(h.site.probed) != 1 {
		t.Fatalf("paused=%t report=%+v probes=%v", h.stored().Paused, report, h.site.probed)
	}
	if err := (&ChannelManager{Channels: h.store}).Resume(t.Context(), h.channel.ID); err != nil {
		t.Fatal(err)
	}
	if report := h.scan(15 * time.Minute); report.Queued != 3 {
		t.Fatalf("after resume = %+v", report)
	}
}

func TestObserverRespectsARemovalDuringAScan(t *testing.T) {
	t.Parallel()

	h, report := scanDuring(t, func(h *observerHarness, m *ChannelManager) error {
		return m.Remove(t.Context(), h.channel.ID)
	})
	_, err := h.store.GetChannel(t.Context(), h.channel.ID)
	if !errors.Is(err, domain.ErrChannelNotFound) || report.Queued != 0 || len(h.site.probed) != 1 {
		t.Fatalf("channel=%v report=%+v probes=%v", err, report, h.site.probed)
	}
}

func TestObserverDoesNotWriteToANewRegistration(t *testing.T) {
	t.Parallel()

	h, report := scanDuring(t, func(h *observerHarness, m *ChannelManager) error {
		h.now = h.now.Add(time.Second)
		removeErr := m.Remove(t.Context(), h.channel.ID)
		_, err := m.Add(t.Context(), ChannelAdd{URL: h.channel.URL, Collection: "theirs", Auto: true, UserID: 8})
		return errors.Join(removeErr, err)
	})
	stored := h.stored()
	if stored.UserID != 8 || stored.FeedETag != "" || stored.DailyVideoCount != 0 || report.Queued != 0 {
		t.Fatalf("the old scan changed the new registration: %+v %+v", stored, report)
	}
	if report := h.scan(0); report.Queued != 3 || h.jobs.jobs[0].Options.Collection != "theirs" {
		t.Fatalf("new registration = %+v", report)
	}
}

func TestObserverRespectsNewSettingsDuringAScan(t *testing.T) {
	t.Parallel()

	h, report := scanDuring(t, func(h *observerHarness, m *ChannelManager) error {
		channel := h.stored()
		channel.Collection, channel.UserID = "science", 99
		channel.Options.DailyVideos, channel.Options.Interval = 2, 6*time.Hour
		return m.Update(t.Context(), channel)
	})
	stored := h.stored()
	if stored.Collection != "science" || stored.Options.DailyVideos != 2 || stored.UserID != 0 {
		t.Fatalf("the settings were undone: %+v", stored)
	}
	if report.Queued != 2 || h.jobs.jobs[0].Options.Collection != "science" {
		t.Fatalf("the new settings came too late: %+v %+v", report, h.jobs.jobs[0].Options)
	}
	if want := h.now.Add(6 * time.Hour); !stored.NextCheck.Equal(want) || stored.DailyVideoCount != 2 {
		t.Fatalf("next check %s, count %d; want %s, 2", stored.NextCheck, stored.DailyVideoCount, want)
	}
}

// The channel is removed while its feed or its only section is being read.
func TestObserverForgetsAChannelRemovedDuringDiscovery(t *testing.T) {
	t.Parallel()

	for _, section := range []string{"videos", "playlists"} {
		t.Run(section, func(t *testing.T) {
			h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Sections = []string{section} })
			h.site.videos = []*siteVideo{observedUpload("video000001", h.now)}
			h.site.sections[h.channel.URL+"/playlists"] = []string{"video000001"}
			requests := 0
			h.site.listing = func() {
				if requests++; requests == 2 || section == "videos" {
					if err := h.store.DeleteChannel(t.Context(), h.channel.ID); err != nil {
						t.Error(err)
					}
				}
			}
			if _, err := h.observer.Scan(t.Context()); err != nil {
				t.Fatal(err)
			}
			if _, err := h.store.GetChannel(t.Context(), h.channel.ID); !errors.Is(err, domain.ErrChannelNotFound) {
				t.Fatalf("the channel came back: %v", err)
			}
			h.wantJobs("")
		})
	}
}

func TestObserverKeepsTheDailyCountThroughAShutdown(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.DailyVideos = 5 })
	for i := range 12 {
		h.site.videos = append(h.site.videos, observedUpload(fmt.Sprintf("video%06d", i), h.now))
	}
	ctx, stop := context.WithCancel(t.Context())
	h.site.during = func(string) {
		if len(h.site.probed) == 5 {
			stop()
		}
	}
	if _, err := h.observer.Scan(ctx); err != nil {
		t.Fatalf("a shutdown is not a failure: %v", err)
	}
	h.site.during = nil
	if count := h.stored().DailyVideoCount; count != len(h.jobs.jobs) {
		t.Fatalf("counted %d of %d jobs", count, len(h.jobs.jobs))
	}
	h.scan(15 * time.Minute)
	if len(h.jobs.jobs) != 5 {
		t.Fatalf("%d jobs on one day, want the limit of 5", len(h.jobs.jobs))
	}
}

func TestObserverStopsWhenQuietHoursBegin(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) {
		channel.Options.QuietStart, channel.Options.QuietEnd = "12:30", "18:00"
	})
	for i := range 6 {
		h.site.videos = append(h.site.videos, observedUpload(fmt.Sprintf("video%06d", i), h.now))
	}
	h.site.during = func(string) { h.now = h.now.Add(10 * time.Minute) }
	quietEnd := h.now.Add(6 * time.Hour)
	if report := mustObserverScan(t, h.observer); report.Queued != 3 {
		t.Fatalf("report = %+v", report)
	}
	if next := h.stored().NextCheck; !next.Equal(quietEnd) {
		t.Fatalf("next check %s, want %s", next, quietEnd)
	}
	h.site.during = nil
	h.now = quietEnd
	if report := h.scan(0); report.Queued != 3 {
		t.Fatalf("after the quiet hours = %+v", report)
	}
}

// All channels share one goroutine, so a site that never finishes an answer
// must not keep the others from being checked.
func TestObserverGivesUpOnAStalledSource(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Interval = 5 * time.Minute })
	h.observer.ProbeTimeout, h.observer.ListTimeout = 20*time.Millisecond, 20*time.Millisecond
	h.site.videos = []*siteVideo{observedUpload("video000001", h.now), observedUpload("stalled0001", h.now)}
	h.site.failing["stalled0001"] = errSiteHangs
	report, err := h.observer.Scan(t.Context())
	if !errors.Is(err, context.DeadlineExceeded) || report.Queued != 1 {
		t.Fatalf("stalled video = %+v, %v", report, err)
	}
	delete(h.site.failing, "stalled0001")
	if report := h.scan(15 * time.Minute); report.Queued != 1 {
		t.Fatalf("after the stall = %+v", report)
	}

	source := observerChannel(h.now)
	source.ID, source.URL = "site-stalled", "https://example.test/stalled"
	source.Options.Interval = 5 * time.Minute
	h.site.failing[source.URL] = errSiteHangs
	if err := h.store.CreateChannel(t.Context(), source); err != nil {
		t.Fatal(err)
	}
	if _, err := h.observer.Scan(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stalled source = %v", err)
	}
	if next := mustObserverChannel(t, h.store, source.ID).NextCheck; next.Before(h.now.Add(time.Hour)) {
		t.Fatalf("the stalled source is due again at %s", next)
	}
}

func TestObserverBacksOffLongerAfterRepeatedBotChecks(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, nil)
	h.site.videos = []*siteVideo{observedUpload("video000001", h.now)}
	h.site.failing["video000001"] = domain.ErrBotCheck
	pause := func() time.Duration {
		t.Helper()
		if _, err := h.observer.Scan(t.Context()); !errors.Is(err, domain.ErrBotCheck) {
			t.Fatalf("scan at %s = %v", h.now, err)
		}
		return h.jobs.cooldowns["youtube.com"].Sub(h.now)
	}
	for _, want := range []time.Duration{1, 2, 4, 8, 16, 24, 24} {
		if got := pause(); got != want*time.Hour {
			t.Fatalf("pause = %s, want %dh", got, want)
		}
		h.now = h.jobs.cooldowns["youtube.com"].Add(time.Minute)
	}
	h.now = h.now.Add(48 * time.Hour)
	if got := pause(); got != time.Hour {
		t.Fatalf("pause after two calm days = %s", got)
	}
}

type refusingPolicy struct{ asked []string }

func (p *refusingPolicy) Validate(_ context.Context, url string, admin bool) error {
	p.asked = append(p.asked, fmt.Sprintf("%s admin=%t", url, admin))
	if strings.Contains(url, "169.254.") {
		return domain.ErrUnsafeLink
	}
	return nil
}

// Rows from before the bot checked addresses, and names that resolve to another
// address by now, are caught before a request is sent.
func TestObserverAppliesTheAddressPolicyToBotSources(t *testing.T) {
	t.Parallel()

	const internal = "http://169.254.169.254/latest/"
	for name, tt := range map[string]struct {
		url    string
		userID int64
		probed []string
	}{
		"internal source":        {url: internal, userID: 7},
		"internal video":         {url: "https://example.test/list", userID: 7},
		"source of the operator": {url: internal, userID: 0, probed: []string{internal + "video"}},
	} {
		t.Run(name, func(t *testing.T) {
			now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
			store := openDispatchStore(t, func() time.Time { return now })
			channel := observerChannel(now)
			channel.ID, channel.URL, channel.UserID = "site-1", tt.url, tt.userID
			if err := store.CreateChannel(t.Context(), channel); err != nil {
				t.Fatal(err)
			}
			resolver := &fakeResolver{
				entries: map[string][]ports.Entry{tt.url: {{ID: "video", URL: internal + "video"}}},
				infos:   map[string]domain.Info{internal + "video": {ID: "video", WebpageURL: internal + "video"}},
			}
			policy := &refusingPolicy{}
			observer := Observer{
				Channels: store, Jobs: store, Resolver: resolver, URLPolicy: policy,
				Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}}, Archived: ArchivedVideos{Items: fakeItems{}}, Now: func() time.Time { return now },
			}
			_, err := observer.Scan(t.Context())
			if errors.Is(err, domain.ErrUnsafeLink) != (tt.userID != 0) || !reflect.DeepEqual(resolver.probed, tt.probed) {
				t.Fatalf("scan = %v, probed %v", err, resolver.probed)
			}
			if tt.userID == 0 && len(policy.asked) != 0 {
				t.Fatalf("policy asked about %v", policy.asked)
			}
		})
	}
}

// A long backfill of one channel must not make the observer skip a channel
// that was removed or paused in the meantime.
func TestObserverReadsEachChannelAgainBeforeItsTurn(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, nil)
	h.site.videos = []*siteVideo{observedUpload("video000001", h.now)}
	others := []string{"UC0000000000000000000002", "UC0000000000000000000003"}
	h.now = h.now.Add(-time.Minute) // created earlier, so checked later
	for _, id := range others {
		other := observerChannel(h.now)
		other.ID, other.URL = id, "https://www.youtube.com/channel/"+id
		if err := h.store.CreateChannel(t.Context(), other); err != nil {
			t.Fatal(err)
		}
	}
	h.now = h.now.Add(time.Minute)
	h.site.during = func(string) {
		if err := errors.Join(h.store.DeleteChannel(t.Context(), others[0]),
			h.store.SetChannelPaused(t.Context(), others[1], true)); err != nil {
			t.Error(err)
		}
		h.site.during = nil
	}
	if report := mustObserverScan(t, h.observer); report.Checked != 1 || h.site.feedRequests != 1 {
		t.Fatalf("report = %+v with %d feed requests", report, h.site.feedRequests)
	}
}

func TestObserverSurfacesLedgerFailures(t *testing.T) {
	t.Parallel()

	failure := errors.New("disk full")
	for _, method := range []string{"get", "scan", "add", "open", "checks", "set check", "observe", "jobs", "find", "enqueue"} {
		t.Run(method, func(t *testing.T) {
			h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Backfill = true })
			h.site.videos = []*siteVideo{observedUpload("video000001", h.now)}
			broken := &brokenStore{ChannelStore: h.store, JobStore: h.jobs, fails: method, err: failure}
			h.observer.Channels = broken
			h.observer.Jobs = struct {
				*brokenStore
				siteCooldownStore
			}{broken, h.jobs}
			if method == "find" {
				h.archive.findErr = failure
			}
			if _, err := h.observer.Scan(t.Context()); !errors.Is(err, failure) {
				t.Fatalf("scan = %v", err)
			}
			h.observer.Channels, h.observer.Jobs, h.archive.findErr = h.store, h.jobs, nil
			h.scan(15 * time.Minute)
			h.wantJobs("video/queued")
		})
	}
}

// brokenStore fails in one chosen method.
type brokenStore struct {
	ports.ChannelStore
	ports.JobStore
	fails string
	err   error
}

func (s *brokenStore) fail(method string) error {
	if s.fails == method {
		return s.err
	}
	return nil
}

func (s *brokenStore) GetChannel(ctx context.Context, id string) (domain.Channel, error) {
	if err := s.fail("get"); err != nil {
		return domain.Channel{}, err
	}
	return s.ChannelStore.GetChannel(ctx, id)
}

func (s *brokenStore) UpdateChannelScan(ctx context.Context, channel domain.Channel, seen time.Time) error {
	return errors.Join(s.fail("scan"), s.ChannelStore.UpdateChannelScan(ctx, channel, seen))
}

func (s *brokenStore) AddPendingChannelItems(
	ctx context.Context, channel domain.Channel, items []ports.ChannelFeedItem, reopen ...string,
) (int, error) {
	if err := s.fail("add"); err != nil {
		return 0, err
	}
	return s.ChannelStore.AddPendingChannelItems(ctx, channel, items, reopen...)
}

func (s *brokenStore) ListOpenObservations(
	ctx context.Context, id string, since time.Time,
) ([]domain.ChannelObservation, error) {
	if err := s.fail("open"); err != nil {
		return nil, err
	}
	return s.ChannelStore.ListOpenObservations(ctx, id, since)
}

func (s *brokenStore) ListChannelBackfillChecks(ctx context.Context, id string) (map[string]time.Time, error) {
	if err := s.fail("checks"); err != nil {
		return nil, err
	}
	return s.ChannelStore.ListChannelBackfillChecks(ctx, id)
}

func (s *brokenStore) SetChannelBackfillCheck(
	ctx context.Context, channel domain.Channel, section string, next time.Time,
) error {
	return errors.Join(s.fail("set check"), s.ChannelStore.SetChannelBackfillCheck(ctx, channel, section, next))
}

func (s *brokenStore) UpsertChannelObservation(
	ctx context.Context, channel domain.Channel, video domain.ChannelObservation,
) (bool, error) {
	if err := s.fail("observe"); err != nil {
		return false, err
	}
	return s.ChannelStore.UpsertChannelObservation(ctx, channel, video)
}

func (s *brokenStore) List(ctx context.Context, filter domain.JobFilter, page domain.JobPage) ([]domain.Job, error) {
	if err := s.fail("jobs"); err != nil {
		return nil, err
	}
	return s.JobStore.List(ctx, filter, page)
}

func (s *brokenStore) Enqueue(ctx context.Context, job domain.Job) (domain.Job, error) {
	if err := s.fail("enqueue"); err != nil {
		return domain.Job{}, err
	}
	return s.JobStore.Enqueue(ctx, job)
}
