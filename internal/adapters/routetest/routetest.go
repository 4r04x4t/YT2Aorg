// Package routetest builds the real routes over the proxies of a test.
package routetest

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/routefront"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routeproxy"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routeproxy/proxytest"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/route"
)

// Routes are the parts that a test looks at.
type Routes struct {
	*route.Gate
	Store *sqlstore.Store
}

// Line is one route of a test: a proxy, or none for a direct one.
type Line struct {
	Name  string
	Proxy *proxytest.Proxy
	// Kind replaces the kind that a proxy has.
	Kind route.Kind
}

// New returns a gate with the lines in their order. A bot check lets a route rest for an
// hour.
func New(t testing.TB, lines ...Line) *Routes {
	t.Helper()
	store, err := sqlstore.Open(t.Context(), filepath.Join(t.TempDir(), "jobs.sqlite"), sqlstore.WithoutFlush())
	if err != nil {
		t.Fatal(err)
	}
	front := &routefront.Front{}
	opts := route.Options{
		Store: store, Front: front,
		Rest:  func(string, int) time.Duration { return time.Hour },
		OnErr: func(err error) { t.Errorf("a note about a route: %v", err) },
	}
	for _, line := range lines {
		given := route.Line{Name: line.Name, Kind: route.Direct}
		if line.Proxy != nil {
			runtime, err := routeproxy.New(routeproxy.Options{
				Name: line.Name, Address: line.Proxy.URL(), User: line.Proxy.User, Password: line.Proxy.Password,
			})
			if err != nil {
				t.Fatal(err)
			}
			given.Kind, given.Runtime, given.Via = route.Proxy, runtime, runtime.Via()
		}
		if line.Kind != "" {
			given.Kind = line.Kind
		}
		opts.Lines = append(opts.Lines, given)
	}
	gate, err := route.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _, _ = gate.Close(), front.Close(), store.Close() })
	return &Routes{Gate: gate, Store: store}
}

// Rests returns the names of the routes that rest, with their sites.
func (r *Routes) Rests(t testing.TB) []domain.RouteRest {
	t.Helper()
	rests, err := r.Store.RouteRests(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return rests
}
