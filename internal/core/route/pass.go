package route

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Pass is the permission for one use of one route. Only a Gate makes one.
type Pass struct {
	gate    *Gate
	line    *line
	site    string
	address string
	done    func()
	leave   sync.Once
	end     sync.Once
	// reached and failed count the connections.
	reached, failed atomic.Int64
	problem         atomic.Pointer[domain.RouteProblem]
}

// Proxy returns the address of the loopback proxy for this use, or "" when the use goes
// without a route. It holds a login that ends with the pass.
func (p *Pass) Proxy() string { return p.address }

// Direct reports that the owner lets this use go without a route.
func (p *Pass) Direct() bool { return p.line.Kind == Direct }

// Route returns the name of the route.
func (p *Pass) Route() string { return p.line.Name }

func (p *Pass) dial(ctx context.Context, address string) (net.Conn, error) {
	conn, err := p.line.dial(ctx, address)
	p.note(ctx, err)
	return conn, err
}

func (p *Pass) note(ctx context.Context, err error) {
	switch {
	case err == nil:
		p.reached.Add(1)
	case ctx.Err() != nil, errors.Is(err, errPrivateTarget):
	default:
		p.failed.Add(1)
		if errors.Is(err, domain.ErrRouteDown) {
			problem := problemOf(err)
			p.problem.Store(&problem)
		}
	}
}

// Release closes the address of the pass. End is still to be called.
func (p *Pass) Release() {
	p.leave.Do(func() {
		if p.done != nil {
			p.done()
		}
	})
}

// End gives the pass back and says what the outcome of its use means. After a bot check
// the route rests for the site. When the use failed because the route does not work, the
// error says so instead of blaming the site. Only the first call counts.
func (p *Pass) End(outcome error) error {
	p.Release()
	p.end.Do(func() { outcome = p.settle(outcome) })
	return outcome
}

func (p *Pass) settle(outcome error) error {
	switch {
	case errors.Is(outcome, domain.ErrBotCheck):
		p.gate.met(p.line, p.site)
		return outcome
	case outcome == nil:
		p.gate.worked(p.line, p.site)
		return nil
	case errors.Is(outcome, context.Canceled), errors.Is(outcome, context.DeadlineExceeded):
		return outcome
	}
	if problem := p.problem.Load(); problem != nil {
		return &domain.RouteDownError{Troubles: []domain.RouteTrouble{{Route: p.line.Name, Problem: *problem}}}
	}
	if p.reached.Load() == 0 && p.failed.Load() > 0 {
		p.gate.standBehind(p.line, p.site)
		return fmt.Errorf("%w through the route %s: %w", domain.ErrSiteUnreachable, p.line.Name, outcome)
	}
	return outcome
}
