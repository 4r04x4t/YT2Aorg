package route

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// memoryStore implements ports.RouteStore.
type memoryStore struct {
	mu    sync.Mutex
	rests map[[2]string]domain.RouteRest
	off   []string
	err   error
}

func (s *memoryStore) RouteRests(context.Context) ([]domain.RouteRest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var all []domain.RouteRest
	for _, rest := range s.rests {
		all = append(all, rest)
	}
	return all, s.err
}

func (s *memoryStore) SaveRouteRest(_ context.Context, rest domain.RouteRest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rests == nil {
		s.rests = map[[2]string]domain.RouteRest{}
	}
	s.rests[[2]string{rest.Route, rest.Site}] = rest
	return s.err
}

func (s *memoryStore) ForgetRouteRest(_ context.Context, route, site string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rests, [2]string{route, site})
	return s.err
}

func (s *memoryStore) EndRouteRests(context.Context, time.Time) error {
	return errors.New("not used here")
}

func (s *memoryStore) SwitchedOffRoutes(context.Context) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.off), s.err
}

func (s *memoryStore) SwitchRoute(_ context.Context, route string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.off = slices.DeleteFunc(s.off, func(name string) bool { return name == route })
	if !on {
		s.off = append(s.off, route)
	}
	return s.err
}

// fakeRuntime is a route whose state a test sets.
type fakeRuntime struct {
	mu      sync.Mutex
	problem domain.RouteProblem
	asked   int
	dialed  []string
	dial    func(ctx context.Context, address string) (net.Conn, error)
	plain   http.RoundTripper
}

func (r *fakeRuntime) down(problem domain.RouteProblem) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.problem = problem
}

func (r *fakeRuntime) error() error {
	if r.problem == "" {
		return nil
	}
	return &domain.RouteDownError{Troubles: []domain.RouteTrouble{{Problem: r.problem}}}
}

func (r *fakeRuntime) Ready(context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked++
	return r.error()
}

func (r *fakeRuntime) Dial(ctx context.Context, address string) (net.Conn, error) {
	r.mu.Lock()
	r.dialed = append(r.dialed, address)
	err, dial := r.error(), r.dial
	r.mu.Unlock()
	switch {
	case err != nil:
		return nil, err
	case dial == nil:
		return nil, errors.New("the target does not answer")
	}
	return dial(ctx, address)
}

func (r *fakeRuntime) Plain() http.RoundTripper { return r.plain }

func (r *fakeRuntime) State() (domain.RouteState, domain.RouteProblem) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.problem != "" {
		return domain.RouteDown, r.problem
	}
	return domain.RouteUp, ""
}

func (r *fakeRuntime) Close() error { return nil }

// fakeFront notes the visits that are open.
type fakeFront struct {
	mu     sync.Mutex
	visits []ports.RouteVisit
	open   int
	err    error
}

func (f *fakeFront) Open(visit ports.RouteVisit) (string, func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", nil, f.err
	}
	f.visits = append(f.visits, visit)
	f.open++
	return "http://visit:secret@127.0.0.1:1", func() { f.mu.Lock(); f.open--; f.mu.Unlock() }, nil
}

// fixture is a gate over fakes, with a clock.
type fixture struct {
	*Gate
	store *memoryStore
	front *fakeFront
	now   time.Time
	runs  map[string]*fakeRuntime
}

// newFixture makes a route for every name; "direct" and "public" are of that kind, and
// all others are proxies.
func newFixture(t *testing.T, names ...string) *fixture {
	t.Helper()
	f := &fixture{store: &memoryStore{}, front: &fakeFront{}, runs: map[string]*fakeRuntime{},
		now: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)}
	var lines []Line
	for _, name := range names {
		if name == "direct" {
			lines = append(lines, Line{Name: name, Kind: Direct})
			continue
		}
		kind := Proxy
		if name == "public" {
			kind = Public
		}
		f.runs[name] = &fakeRuntime{}
		lines = append(lines, Line{Name: name, Kind: kind, Runtime: f.runs[name]})
	}
	gate, err := New(Options{
		Lines: lines, Store: f.store, Front: f.front, Now: func() time.Time { return f.now },
		Rest:  func(_ string, strikes int) time.Duration { return time.Hour << (strikes - 1) },
		OnErr: func(err error) { t.Errorf("a note was not stored: %v", err) },
	})
	if err != nil {
		t.Fatal(err)
	}
	f.Gate = gate
	return f
}

var video = Use{Purpose: ForSite, Site: "youtube.com"}

// enter returns the pass of a use that must be permitted.
func (f *fixture) enter(t *testing.T, ticket *domain.RouteTicket, use Use) *Pass {
	t.Helper()
	pass, err := f.Enter(t.Context(), ticket, use)
	if err != nil {
		t.Fatal(err)
	}
	return pass
}
