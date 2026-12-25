package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/routeproxy/proxytest"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routetest"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/route"
)

// testRoutes are routes through proxies that answer, by name. "public" is a stranger's.
func testRoutes(t *testing.T, names ...string) (*routetest.Routes, map[string]*proxytest.Proxy) {
	t.Helper()
	proxies := map[string]*proxytest.Proxy{}
	var lines []routetest.Line
	for _, name := range names {
		proxies[name] = (&proxytest.Proxy{Scheme: "http"}).Start(t)
		line := routetest.Line{Name: name, Proxy: proxies[name]}
		if name == "public" {
			line.Kind = route.Public
		}
		lines = append(lines, line)
	}
	return routetest.New(t, lines...), proxies
}

// routedSite answers like a video site behind the routes: yt-dlp asks the gate, and the
// site asks for a bot check on the routes in suspects.
type routedSite struct {
	routes   *routetest.Routes
	suspects []string
	login    bool
	asked    []string // the routes, in the order of the requests
}

func (s *routedSite) ask(ctx context.Context, url string, fetch domain.FetchOptions) error {
	pass, err := s.routes.Enter(ctx, fetch.Route, route.Use{Purpose: route.ForSite, Site: siteKey(url), Login: s.login})
	if err != nil {
		return err
	}
	s.asked = append(s.asked, pass.Route())
	if slices.Contains(s.suspects, pass.Route()) {
		err = domain.ErrBotCheck
	}
	return pass.End(err)
}

// routedQueue is a dispatcher whose videos come from a routedSite.
func routedQueue(t *testing.T, site *routedSite) (*Dispatcher, *sqlstore.Store, *int) {
	t.Helper()
	store := openDispatchStore(t, time.Now)
	pauses := 0
	return &Dispatcher{
		Store: store, Owner: "worker", Routes: site.routes.Gate, MaxAttempts: 2, Cooldown: &SiteCooldown{}, Pacer: &SitePacer{},
		Jitter: func(time.Duration) time.Duration { return 0 },
		Pause:  func(context.Context) error { pauses++; return nil },
		RunnerFactory: func(_ context.Context, job domain.Job, onEvent func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(ctx context.Context, urls []string, opts Options) (Report, error) {
				res := Result{URL: urls[0]}
				if err := site.ask(ctx, urls[0], opts.Fetch); err != nil {
					return Report{Results: []Result{res.fail(err)}}, nil
				}
				transferred(job.URL, onEvent)
				res.Status = StatusDone
				return Report{Results: []Result{res}}, nil
			}), nil
		},
	}, store, &pauses
}

func dispatchOne(t *testing.T, d *Dispatcher) bool {
	t.Helper()
	handled, err := d.DispatchNext(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return handled
}

// TestBotCheckLeavesTheOtherRoute: the site is paused only when every route rests, and a
// change of the route sends no request sooner than the next video would.
func TestBotCheckLeavesTheOtherRoute(t *testing.T) {
	routes, _ := testRoutes(t, "home", "office", "abroad")
	site := &routedSite{routes: routes, suspects: []string{"home", "office"}}
	d, store, pauses := routedQueue(t, site)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: observedURL("aaaaaaaaaaa")})
	for run := range 3 {
		if !dispatchOne(t, d) {
			t.Fatalf("run %d: the job does not go on", run+1)
		}
		if *pauses != run {
			t.Errorf("after run %d: %d pauses between the requests", run+1, *pauses)
		}
	}
	stored, err := store.Get(t.Context(), job.ID)
	if err != nil || stored.State != domain.JobDone {
		t.Errorf("job %+v, %v", stored, err)
	}
	if want := []string{"home", "office", "abroad"}; !slices.Equal(site.asked, want) {
		t.Errorf("asked through %v", site.asked)
	}
	if paused, _ := store.SitePauses(t.Context()); len(paused) != 0 {
		t.Errorf("the site is paused: %+v", paused)
	}
}

func TestSitePausesWhenEveryRouteRests(t *testing.T) {
	routes, _ := testRoutes(t, "home", "office")
	site := &routedSite{routes: routes, suspects: []string{"home", "office"}}
	d, store, _ := routedQueue(t, site)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: observedURL("aaaaaaaaaaa")})
	other := mustDispatchEnqueue(t, store, domain.Job{URL: observedURL("bbbbbbbbbbb")})
	for dispatchOne(t, d) {
		if len(site.asked) > 2 {
			t.Fatalf("asked through %v", site.asked)
		}
	}
	first := routes.Rests(t)[0].Until // both began at about the same time
	paused, err := store.SitePauses(t.Context())
	if err != nil || len(paused) != 1 || paused[0].Until.Sub(first).Abs() > time.Minute {
		t.Errorf("pauses %+v, %v; the first rest ends at %v", paused, err, first)
	}
	for _, id := range []string{job.ID, other.ID} {
		if stored, _ := store.Get(t.Context(), id); stored.State != domain.JobQueued || stored.ErrorKind != "bot_check" || time.Until(stored.NotBefore) < 50*time.Minute {
			t.Errorf("job %s: %s %s until %v", id, stored.State, stored.ErrorKind, stored.NotBefore)
		}
	}
}

// TestLoginVideoWaitsForARouteThatMayCarryIt: a stranger's proxy is free, and must
// neither get the login nor let the job run in circles.
func TestLoginVideoWaitsForARouteThatMayCarryIt(t *testing.T) {
	routes, _ := testRoutes(t, "home", "public")
	site := &routedSite{routes: routes, suspects: []string{"home"}, login: true}
	d, store, _ := routedQueue(t, site)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: observedURL("aaaaaaaaaaa")})
	for runs := 0; dispatchOne(t, d); runs++ {
		if runs > 3 {
			t.Fatal("the job runs in circles")
		}
	}
	stored, _ := store.Get(t.Context(), job.ID)
	if !slices.Equal(site.asked, []string{"home"}) || stored.State != domain.JobQueued || time.Until(stored.NotBefore) < 50*time.Minute {
		t.Errorf("asked through %v, job %s until %v", site.asked, stored.State, stored.NotBefore)
	}
	if paused, _ := store.SitePauses(t.Context()); len(paused) != 0 {
		t.Error("the site is paused for videos that need no login")
	}

	routes, _ = testRoutes(t, "public")
	site = &routedSite{routes: routes, login: true}
	d, store, _ = routedQueue(t, site)
	job = mustDispatchEnqueue(t, store, domain.Job{URL: observedURL("aaaaaaaaaaa")})
	dispatchOne(t, d)
	if stored, _ := store.Get(t.Context(), job.ID); stored.State != domain.JobBlocked || stored.ErrorKind != routeNotAllowedKind || len(site.asked) != 0 {
		t.Errorf("only strangers: %s %s, asked through %v", stored.State, stored.ErrorKind, site.asked)
	}
}

func TestQueueWaitsForARoute(t *testing.T) {
	routes, proxies := testRoutes(t, "home")
	site := &routedSite{routes: routes}
	d, store, _ := routedQueue(t, site)
	now := time.Now()
	d.Now = func() time.Time { return now }
	d.Downloaded = func() []string { return nil }
	job := mustDispatchEnqueue(t, store, domain.Job{URL: observedURL("aaaaaaaaaaa")})
	mustDispatchEnqueue(t, store, domain.Job{URL: "https://vimeo.com/76979871"})
	if err := routes.Switch(t.Context(), "home", false); err != nil {
		t.Fatal(err)
	}
	dispatchOne(t, d)
	stored, _ := store.Get(t.Context(), job.ID)
	if stored.State != domain.JobQueued || stored.ErrorKind != routeDownKind || stored.Attempts != 0 || !OnHold(stored) {
		t.Errorf("job = %s %s after %d attempts", stored.State, stored.ErrorKind, stored.Attempts)
	}
	if d.queueHold().State() != ProblemRouteDown || dispatchOne(t, d) || len(site.asked) != 0 {
		t.Errorf("hold %q, asked through %v", d.queueHold().State(), site.asked)
	}
	d.Downloaded = func() []string { return []string{job.ID} }
	if filters, _ := d.admit(); len(filters) == 0 || !slices.Contains(filters[0].Only, job.ID) {
		t.Error("a video that is on the disk already waits for a route")
	}
	d.Downloaded = nil

	if err := routes.Switch(t.Context(), "home", true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(routeDownPause)
	dispatchOne(t, d)
	dispatchOne(t, d)
	if stored, _ := store.Get(t.Context(), job.ID); stored.State != domain.JobDone || d.queueHold().State() != "" {
		t.Errorf("with the route back: %s, hold %q", stored.State, d.queueHold().State())
	}
	if len(proxies["home"].Asked()) != 0 {
		t.Error("the look at the proxy asked for a site")
	}
}

// routedResolver lets the fake resolver of the archiver ask through the routes.
type routedResolver struct {
	*fakeResolver
	site *routedSite
}

func (r routedResolver) Entries(ctx context.Context, url string, fetch domain.FetchOptions) ([]ports.Entry, error) {
	if err := r.site.ask(ctx, url, fetch); err != nil {
		return nil, err
	}
	return r.fakeResolver.Entries(ctx, url, fetch)
}

func (r routedResolver) Probe(ctx context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
	if err := r.site.ask(ctx, url, fetch); err != nil {
		return domain.Info{}, err
	}
	return r.fakeResolver.Probe(ctx, url, fetch)
}

func routedArchiver(t *testing.T, site *routedSite, videos int) (*Archiver, *int) {
	t.Helper()
	e := bulkEnv(videos)
	a := e.archiver(t)
	pauses := 0
	a.Resolver, a.Routes = routedResolver{e.resolver, site}, site.routes.Gate
	a.Pause = func(context.Context) error { pauses++; return nil }
	return a, &pauses
}

func TestArchiveCommandChangesTheRoute(t *testing.T) {
	routes, _ := testRoutes(t, "home", "office")
	site := &routedSite{routes: routes, suspects: []string{"home"}}
	a, pauses := routedArchiver(t, site, 3)
	report, err := a.ArchiveMany(t.Context(), []string{bulkURL}, Options{Collection: "c"})
	if err != nil || report.Count(StatusDone) != 3 {
		t.Fatalf("report %+v, %v", report, err)
	}
	if want := []string{"home", "office", "office", "office", "office"}; !slices.Equal(site.asked, want) {
		t.Errorf("asked through %v", site.asked)
	}
	if *pauses != 3 { // before the second try of the list, and between the videos
		t.Errorf("%d pauses", *pauses)
	}
}

func TestArchiveCommandStopsWhenEveryRouteRests(t *testing.T) {
	routes, _ := testRoutes(t, "home", "office")
	site := &routedSite{routes: routes}
	a, _ := routedArchiver(t, site, 3)
	urls := []string{"https://www.youtube.com/watch?v=vid00000000", "https://www.youtube.com/watch?v=vid00000001", "https://www.youtube.com/watch?v=vid00000002"}
	site.suspects = []string{"home", "office"}
	report, err := a.ArchiveMany(t.Context(), urls, Options{Collection: "c"})
	if err != nil || report.Count(StatusBlocked) != 3 {
		t.Fatalf("report %+v, %v", report, err)
	}
	if len(site.asked) != 2 {
		t.Errorf("asked through %v, want each route once", site.asked)
	}
}

func TestArchiveCommandEndsWithoutARoute(t *testing.T) {
	routes, proxies := testRoutes(t, "home")
	proxies["home"].Stop()
	site := &routedSite{routes: routes}
	a, _ := routedArchiver(t, site, 3)
	report, err := a.ArchiveMany(t.Context(), []string{bulkURL, "https://www.youtube.com/watch?v=vid00000001"}, Options{Collection: "c"})
	if err != nil || len(report.Results) != 2 || len(site.asked) != 0 {
		t.Fatalf("report %+v, %v; asked through %v", report, err, site.asked)
	}
	for _, result := range report.Results {
		if !errors.Is(result.Err, domain.ErrRouteDown) {
			t.Errorf("%s: %v", result.URL, result.Err)
		}
	}
}

func TestLookupsPauseTheSiteOnlyWithoutARoute(t *testing.T) {
	routes, _ := testRoutes(t, "home", "office")
	site := &routedSite{routes: routes, suspects: []string{"home", "office"}}
	store := openDispatchStore(t, time.Now)
	resolver := keepPauses(routedResolver{newEnv().resolver, site}, store, routes.Gate, nil)
	url := observedURL("aaaaaaaaaaa")
	if _, err := resolver.Probe(t.Context(), url, domain.FetchOptions{}); !errors.Is(err, domain.ErrBotCheck) || errors.As(err, new(*SitePausedError)) {
		t.Errorf("the first: %v", err)
	}
	if _, err := resolver.Probe(t.Context(), url, domain.FetchOptions{}); !errors.As(err, new(*SitePausedError)) {
		t.Errorf("the second: %v", err)
	}
	if _, err := resolver.Probe(t.Context(), url, domain.FetchOptions{}); !errors.As(err, new(*SitePausedError)) || len(site.asked) != 2 {
		t.Errorf("the third: %v, asked through %v", err, site.asked)
	}
}

func TestObserverPausesTheSiteOnlyWithoutARoute(t *testing.T) {
	routes, _ := testRoutes(t, "home", "office")
	jobs := newObserverJobs(time.Now)
	o := &Observer{Jobs: jobs, Routes: routes.Gate, Cooldown: &SiteCooldown{}}
	site := &routedSite{routes: routes, suspects: []string{"home", "office"}}
	url := observedURL("aaaaaaaaaaa")
	for _, want := range []bool{false, true} {
		_ = site.ask(t.Context(), url, domain.FetchOptions{})
		if err := o.pauseSite(t.Context(), url); err != nil {
			t.Fatal(err)
		}
		if paused, err := o.sitePaused(t.Context(), url); err != nil || paused != want {
			t.Errorf("after %v: paused %t, %v", site.asked, paused, err)
		}
	}
}

func TestRouteRestIsThePauseOfTheSite(t *testing.T) {
	for _, tt := range []struct {
		site     string
		strikes  int
		min, max time.Duration
	}{{"youtube.com", 1, time.Hour, 2 * time.Hour}, {"youtube.com", 3, 4 * time.Hour, 8 * time.Hour}, {"twitch.tv", 1, 5 * time.Minute, 10 * time.Minute}, {"youtube.com", 40, 24 * time.Hour, 24 * time.Hour}} {
		if got := RouteRest(tt.site, tt.strikes); got < tt.min-time.Second || got > tt.max {
			t.Errorf("RouteRest(%s, %d) = %v, want %v to %v", tt.site, tt.strikes, got, tt.min, tt.max)
		}
	}
}

// TestObserverWaitsForARoute: a check without a route asks once, blames no channel and
// loses no video.
func TestObserverWaitsForARoute(t *testing.T) {
	h := newObserverHarness(t, nil)
	h.scan(time.Hour)
	for _, id := range []string{"aaaaaaaaaaa", "bbbbbbbbbbb"} {
		h.site.videos = append(h.site.videos, observedUpload(id, h.now))
		h.site.failing[id] = &domain.RouteDownError{}
	}
	h.now, h.site.probed = h.now.Add(24*time.Hour), nil
	if _, err := h.observer.Scan(t.Context()); !errors.Is(err, domain.ErrRouteDown) || len(h.site.probed) != 1 {
		t.Errorf("error %v after the videos %v", err, h.site.probed)
	}
	if next := h.stored().NextCheck.Sub(h.now); next > defaultChannelInterval {
		t.Errorf("the next check comes after %s", next)
	}
	clear(h.site.failing)
	h.scan(defaultChannelInterval)
	if h.jobsFor("aaaaaaaaaaa") != 1 || h.jobsFor("bbbbbbbbbbb") != 1 {
		t.Errorf("jobs: %s", h.summary())
	}
}
