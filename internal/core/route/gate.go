package route

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// streakGap is how long after the end of a rest another bot check still counts as
	// one in a row.
	streakGap = 24 * time.Hour
	// unreachedFor is how long a route that did not get through to a site stands behind
	// the others for it.
	unreachedFor = 10 * time.Minute
	// noteTimeout bounds the note about a rest, which is written also after a stop.
	noteTimeout = 5 * time.Second
)

// Line is one configured route.
type Line struct {
	Name string
	Kind Kind
	// Via is shown to the owner: the host and port of a proxy or VPN server.
	Via string
	// Ignored are the settings in the file of the route that have no effect.
	Ignored []string
	// Runtime carries the connections. It is nil for Direct and for a route with a
	// Problem.
	Runtime ports.RouteRuntime
	// Problem says why the route cannot be used at all, or is empty.
	Problem domain.RouteProblem
	// FileLine is where in the file the Problem is, or 0.
	FileLine int
}

// Options are the parts of a Gate.
type Options struct {
	// Lines are the routes that may be used, in the order of the owner.
	Lines []Line
	Store ports.RouteStore
	Front ports.RouteFront
	// Rest returns how long a route rests for a site after so many bot checks in a row.
	Rest func(site string, strikes int) time.Duration
	Now  func() time.Time
	// OnErr, when set, receives a note that could not be stored.
	OnErr func(error)
}

// Gate chooses a route for every request and is the only one that permits its use.
type Gate struct {
	opts  Options
	lines []*line

	mu sync.Mutex
	// unreached holds until when a route stands behind the others for a site.
	unreached map[[2]string]time.Time
}

type line struct {
	Line
	client http.RoundTripper
}

// New returns a gate. There must be at least one route.
func New(opts Options) (*Gate, error) {
	if len(opts.Lines) == 0 || opts.Store == nil || opts.Front == nil || opts.Rest == nil {
		return nil, errors.New("routes: a part is missing")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	g := &Gate{opts: opts, unreached: map[[2]string]time.Time{}}
	for _, given := range opts.Lines {
		if (given.Kind == Direct) != (given.Runtime == nil && given.Problem == "") {
			return nil, fmt.Errorf("routes: %s has no way to work", given.Name)
		}
		l := &line{Line: given}
		l.client = l.newClient()
		g.lines = append(g.lines, l)
	}
	return g, nil
}

// Close ends the connections of all routes.
func (g *Gate) Close() error {
	var errs []error
	for _, l := range g.lines {
		if l.Runtime != nil {
			errs = append(errs, l.Runtime.Close())
		}
	}
	return errors.Join(errs...)
}

// Enter permits one request, or one run of a program, and gives it the address of its
// route. The route is that of the ticket, or the first usable one. The caller ends the
// pass. Without a usable route the error is a *domain.RoutesRestError, a
// *domain.RouteDownError or wraps domain.ErrRouteNotAllowed: nothing goes another way.
func (g *Gate) Enter(ctx context.Context, ticket *domain.RouteTicket, use Use) (*Pass, error) {
	pass, err := g.admit(ctx, ticket, use)
	if err != nil || pass.line.Kind == Direct {
		return pass, err
	}
	visit := ports.RouteVisit{Dial: pass.dial}
	if Allowed(pass.line.Kind, Use{Purpose: use.Purpose, Plain: true}) == nil {
		visit.Plain = passPlain{pass}
	} else {
		visit.OnlyPort = "443"
	}
	address, done, err := g.opts.Front.Open(visit)
	if err != nil {
		return nil, &domain.RouteDownError{Troubles: []domain.RouteTrouble{{Route: pass.line.Name, Problem: domain.RouteFrontUnavailable}}}
	}
	pass.address, pass.done = address, done
	return pass, nil
}

func (g *Gate) admit(ctx context.Context, ticket *domain.RouteTicket, use Use) (*Pass, error) {
	if ticket == nil {
		ticket = domain.NewRouteTicket()
	}
	defer ticket.Choosing()()
	off, err := g.opts.Store.SwitchedOffRoutes(ctx)
	if err != nil {
		return nil, fmt.Errorf("read which routes are switched off: %w", err)
	}
	l, err := g.choose(ctx, ticket, use, off)
	if err != nil {
		return nil, err
	}
	ticket.Keep(l.Name)
	return &Pass{gate: g, line: l, site: use.Site}, nil
}

// choose returns the route of the ticket as long as it may carry the use. When it is
// down the use fails: the addresses that the video has already belong to that route. A
// rest does not concern a video that is under way.
func (g *Gate) choose(ctx context.Context, ticket *domain.RouteTicket, use Use, off []string) (*line, error) {
	name, loose := ticket.Route()
	kept := g.line(name)
	if kept != nil && Allowed(kept.Kind, use) != nil {
		kept = nil // a login became necessary, so the video begins anew
	}
	if kept != nil && !loose {
		if problem := kept.trouble(ctx, off); problem != "" {
			return nil, &domain.RouteDownError{Troubles: []domain.RouteTrouble{{Route: name, Problem: problem}}}
		}
		return kept, ctx.Err()
	}
	found, err := g.first(ctx, use, off)
	if errors.As(err, new(*domain.RoutesRestError)) && kept != nil && kept.trouble(ctx, off) == "" {
		return kept, nil // a recording rather goes on than to lose what is broadcast now
	}
	return found, err
}

// first returns the first route that may carry the use, is usable and does not rest.
func (g *Gate) first(ctx context.Context, use Use, off []string) (*line, error) {
	rests, err := g.restsOf(ctx, use.Site)
	if err != nil {
		return nil, err
	}
	var (
		refusal  error
		allowed  bool
		until    time.Time
		troubles []domain.RouteTrouble
	)
	for _, l := range g.ordered(use.Site) {
		if err := Allowed(l.Kind, use); err != nil {
			refusal = err
			continue
		}
		allowed = true
		if rest, ok := rests[l.Name]; ok && rest.Until.After(g.opts.Now()) {
			until = earlier(until, rest.Until)
			continue
		}
		problem := l.trouble(ctx, off)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if problem == "" {
			return l, nil
		}
		troubles = append(troubles, domain.RouteTrouble{Route: l.Name, Problem: problem})
	}
	switch {
	case !allowed:
		return nil, refusal
	case !until.IsZero():
		return nil, &domain.RoutesRestError{Site: use.Site, Until: until}
	}
	return nil, &domain.RouteDownError{Troubles: troubles}
}

// ordered returns the routes in the order of the owner, those last that did not get
// through to the site a moment ago.
func (g *Gate) ordered(site string) []*line {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.opts.Now()
	behind := func(l *line) int {
		if g.unreached[[2]string{l.Name, site}].After(now) {
			return 1
		}
		return 0
	}
	lines := slices.Clone(g.lines)
	slices.SortStableFunc(lines, func(a, b *line) int { return behind(a) - behind(b) })
	return lines
}

func earlier(a, b time.Time) time.Time {
	if a.IsZero() || b.Before(a) {
		return b
	}
	return a
}

func (g *Gate) line(name string) *line {
	for _, l := range g.lines {
		if l.Name == name {
			return l
		}
	}
	return nil
}

func (g *Gate) restsOf(ctx context.Context, site string) (map[string]domain.RouteRest, error) {
	all, err := g.opts.Store.RouteRests(ctx)
	if err != nil {
		return nil, fmt.Errorf("read which routes rest: %w", err)
	}
	rests := make(map[string]domain.RouteRest)
	for _, rest := range all {
		if rest.Site == site {
			rests[rest.Route] = rest
		}
	}
	return rests, nil
}

// Free reports whether a request to a site without a login could be made now. Otherwise
// until is when the first rest ends, or zero when no route rests. It asks nobody.
func (g *Gate) Free(ctx context.Context, site string) (until time.Time, free bool) {
	off, err := g.opts.Store.SwitchedOffRoutes(ctx)
	if err != nil {
		return time.Time{}, false
	}
	rests, err := g.restsOf(ctx, site)
	if err != nil {
		return time.Time{}, false
	}
	for _, l := range g.lines {
		if Allowed(l.Kind, Use{Purpose: ForSite, Site: site}) != nil {
			continue
		}
		if rest, ok := rests[l.Name]; ok && rest.Until.After(g.opts.Now()) {
			until = earlier(until, rest.Until)
			continue
		}
		if state, _ := l.state(off); state != domain.RouteUp && state != domain.RouteUnused {
			continue
		}
		return time.Time{}, true
	}
	return until, false
}

// AfterBotCheck is Free for a video that has just met a bot check: its route rests now,
// also when only the caller could tell what the answer of the site meant.
func (g *Gate) AfterBotCheck(ctx context.Context, ticket *domain.RouteTicket, site string) (until time.Time, free bool) {
	name, _ := ticket.Route()
	if l := g.line(name); l != nil {
		g.met(l, site)
	}
	return g.Free(ctx, site)
}

// met notes a bot check of a site on a route. Another worker that meets the same one
// does not make the rest longer.
func (g *Gate) met(l *line, site string) {
	ctx, cancel := context.WithTimeout(context.Background(), noteTimeout)
	defer cancel()
	g.mu.Lock()
	defer g.mu.Unlock()
	rests, err := g.restsOf(ctx, site)
	now := g.opts.Now()
	rest, known := rests[l.Name]
	if known && rest.Until.After(now) {
		return
	}
	if !known || now.Sub(rest.Until) > streakGap {
		rest = domain.RouteRest{Route: l.Name, Site: site}
	}
	rest.Strikes, rest.Since = rest.Strikes+1, now
	rest.Until = now.Add(g.opts.Rest(site, rest.Strikes))
	g.report(errors.Join(err, g.opts.Store.SaveRouteRest(ctx, rest)))
}

// worked ends the series of bot checks of a route.
func (g *Gate) worked(l *line, site string) {
	ctx, cancel := context.WithTimeout(context.Background(), noteTimeout)
	defer cancel()
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.unreached, [2]string{l.Name, site})
	rests, err := g.restsOf(ctx, site)
	if rest, known := rests[l.Name]; known && !rest.Until.After(g.opts.Now()) {
		err = errors.Join(err, g.opts.Store.ForgetRouteRest(ctx, l.Name, site))
	}
	g.report(err)
}

func (g *Gate) standBehind(l *line, site string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.unreached[[2]string{l.Name, site}] = g.opts.Now().Add(unreachedFor)
}

func (g *Gate) report(err error) {
	if err != nil && g.opts.OnErr != nil {
		g.opts.OnErr(err)
	}
}

// trouble returns why a route cannot be used now, or "".
func (l *line) trouble(ctx context.Context, off []string) domain.RouteProblem {
	switch {
	case slices.Contains(off, l.Name):
		return domain.RouteOff
	case l.Problem != "":
		return l.Problem
	case l.Runtime == nil:
		return ""
	}
	return problemOf(l.Runtime.Ready(ctx))
}

// state is trouble without asking anybody.
func (l *line) state(off []string) (domain.RouteState, domain.RouteProblem) {
	switch {
	case slices.Contains(off, l.Name):
		return domain.RouteIsOff, domain.RouteOff
	case l.Problem != "":
		return domain.RouteBroken, l.Problem
	case l.Runtime == nil:
		return domain.RouteUp, ""
	}
	return l.Runtime.State()
}

// problemOf returns the problem of the route that err reports, or "" for nil.
func problemOf(err error) domain.RouteProblem {
	if err == nil {
		return ""
	}
	var down *domain.RouteDownError
	if errors.As(err, &down) && len(down.Troubles) > 0 {
		return down.Troubles[0].Problem
	}
	return domain.RouteUnreachable
}

// dial connects through the route to a target on the public Internet.
func (l *line) dial(ctx context.Context, address string) (net.Conn, error) {
	if err := publicTarget(address); err != nil {
		return nil, err
	}
	return l.Runtime.Dial(ctx, address)
}
