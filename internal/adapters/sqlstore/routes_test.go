package sqlstore

import (
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestRouteRests(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	home := domain.RouteRest{Route: "home", Site: "youtube.com", Until: now.Add(time.Hour), Strikes: 1, Since: now}
	office := domain.RouteRest{Route: "office", Site: "youtube.com", Until: now.Add(2 * time.Hour), Strikes: 1, Since: now.Add(time.Minute)}
	other := domain.RouteRest{Route: "home", Site: "vimeo.com", Until: now.Add(time.Hour), Strikes: 3, Since: now}
	check := func(what string, want ...domain.RouteRest) {
		t.Helper()
		got, err := store.RouteRests(t.Context())
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %v, %v\nwant %v", what, got, err, want)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, rest := range []domain.RouteRest{home, office, other} {
		must(store.SaveRouteRest(t.Context(), rest))
	}
	home.Until, home.Strikes = now.Add(4*time.Hour), 2
	must(store.SaveRouteRest(t.Context(), home))
	check("saved", other, home, office)
	must(store.ForgetRouteRest(t.Context(), "home", "vimeo.com"))
	check("forgotten", home, office)
	must(store.EndRouteRests(t.Context(), now.Add(time.Second)))
	check("older ones ended", office)
	must(store.SaveRouteRest(t.Context(), other))
	must(store.ResumeSite(t.Context(), "youtube.com"))
	check("site resumed", other)
}

func TestRouteSwitches(t *testing.T) {
	t.Parallel()
	store := openTestStore(t, time.Now)
	for _, step := range []struct {
		route string
		on    bool
		want  []string
	}{{"home", false, []string{"home"}}, {"home", false, []string{"home"}}, {"a", false, []string{"a", "home"}}, {"home", true, []string{"a"}}, {"b", true, []string{"a"}}} {
		if err := store.SwitchRoute(t.Context(), step.route, step.on); err != nil {
			t.Fatal(err)
		}
		if got, err := store.SwitchedOffRoutes(t.Context()); err != nil || !slices.Equal(got, step.want) {
			t.Errorf("after %s %t: %v, %v", step.route, step.on, got, err)
		}
	}
}
