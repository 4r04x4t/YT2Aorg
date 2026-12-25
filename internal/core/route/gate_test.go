package route

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestEnterTakesTheFirstUsableRoute(t *testing.T) {
	f := newFixture(t, "home", "office")
	if pass := f.enter(t, nil, video); pass.Route() != "home" || pass.Proxy() == "" || pass.Direct() {
		t.Errorf("route %q, proxy %q", pass.Route(), pass.Proxy())
	}
	f.runs["home"].down(domain.RouteUnreachable)
	if pass := f.enter(t, nil, video); pass.Route() != "office" {
		t.Errorf("with the first one down: %q", pass.Route())
	}
	f.runs["home"].down("")
	if err := f.Switch(t.Context(), "home", false); err != nil {
		t.Fatal(err)
	}
	if pass := f.enter(t, nil, video); pass.Route() != "office" {
		t.Errorf("with the first one off: %q", pass.Route())
	}
	if err := f.Switch(t.Context(), "home", true); err != nil {
		t.Fatal(err)
	}
	if pass := f.enter(t, nil, video); pass.Route() != "home" {
		t.Errorf("switched on again: %q", pass.Route())
	}
	if err := f.Switch(t.Context(), "other", true); !errors.Is(err, ErrUnknownRoute) {
		t.Errorf("unknown route: %v", err)
	}
}

// TestNothingGoesDirectUnlessListed is the promise of the whole package: with every
// route down, off or resting there is no way out.
func TestNothingGoesDirectUnlessListed(t *testing.T) {
	f := newFixture(t, "home", "office")
	f.runs["home"].down(domain.RouteUnreachable)
	f.runs["office"].down(domain.RouteLoginRefused)
	var down *domain.RouteDownError
	pass, err := f.Enter(t.Context(), nil, video)
	if pass != nil || !errors.Is(err, domain.ErrRouteDown) || !errors.As(err, &down) {
		t.Fatalf("pass %v, error %v", pass, err)
	}
	want := []domain.RouteTrouble{{Route: "home", Problem: domain.RouteUnreachable}, {Route: "office", Problem: domain.RouteLoginRefused}}
	if !slices.Equal(down.Troubles, want) {
		t.Errorf("troubles = %v", down.Troubles)
	}
	for _, name := range []string{"home", "office"} {
		f.runs[name].down("")
		if err := f.Switch(t.Context(), name, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.Enter(t.Context(), nil, video); !errors.Is(err, domain.ErrRouteDown) {
		t.Errorf("all off: %v", err)
	}
	if _, free := f.Free(t.Context(), "youtube.com"); free {
		t.Error("Free although all are off")
	}

	f = newFixture(t, "home", "direct")
	f.runs["home"].down(domain.RouteUnreachable)
	if pass := f.enter(t, nil, video); !pass.Direct() || pass.Proxy() != "" {
		t.Errorf("listed: route %q, proxy %q", pass.Route(), pass.Proxy())
	}
}

func TestEnterFailsWhenItCannotKnow(t *testing.T) {
	f := newFixture(t, "home", "direct")
	f.store.err = errors.New("disk I/O error")
	if pass, err := f.Enter(t.Context(), nil, video); err == nil {
		t.Errorf("entered by %q although nobody knows what is switched off", pass.Route())
	}
	f.store.err = nil
	f.front.err = errors.New("no port")
	if _, err := f.Enter(t.Context(), nil, video); !errors.Is(err, domain.ErrRouteDown) {
		t.Errorf("without a loopback proxy: %v", err)
	}
}

func TestBotCheckRestsOneRouteForOneSite(t *testing.T) {
	f := newFixture(t, "home", "office")
	pass := f.enter(t, nil, video)
	if err := pass.End(fmt.Errorf("probe: %w", domain.ErrBotCheck)); !errors.Is(err, domain.ErrBotCheck) {
		t.Fatalf("End = %v", err)
	}
	if f.front.open != 0 {
		t.Error("the pass is still open")
	}
	if _, free := f.Free(t.Context(), "youtube.com"); !free {
		t.Error("the other route is not free")
	}
	if next := f.enter(t, nil, video); next.Route() != "office" {
		t.Errorf("next route = %q", next.Route())
	}
	if other := f.enter(t, nil, Use{Purpose: ForSite, Site: "vimeo.com"}); other.Route() != "home" {
		t.Errorf("another site uses %q", other.Route())
	}

	f.now = f.now.Add(10 * time.Minute)
	_ = f.enter(t, nil, video).End(domain.ErrBotCheck)
	until, free := f.Free(t.Context(), "youtube.com")
	first := f.now.Add(50 * time.Minute)
	if free || !until.Equal(first) {
		t.Errorf("Free = %v, %t, want the end of the first rest %v", until, free, first)
	}
	var rest *domain.RoutesRestError
	if _, err := f.Enter(t.Context(), nil, video); !errors.As(err, &rest) || !errors.Is(err, domain.ErrBotCheck) || !rest.Until.Equal(first) {
		t.Errorf("all rest: %v", err)
	}
	f.now = first
	if next := f.enter(t, nil, video); next.Route() != "home" {
		t.Errorf("after the rest: %q", next.Route())
	}
}

func TestRestsGrowInARow(t *testing.T) {
	f := newFixture(t, "home")
	rested := func() time.Duration {
		rests, _ := f.store.RouteRests(t.Context())
		return rests[0].Until.Sub(f.now)
	}
	first, second := f.enter(t, nil, video), f.enter(t, nil, video)
	_, _ = first.End(domain.ErrBotCheck), second.End(domain.ErrBotCheck)
	if got := rested(); got != time.Hour {
		t.Errorf("two workers that meet the same one: %v", got)
	}
	f.now = f.now.Add(time.Hour)
	_ = f.enter(t, nil, video).End(domain.ErrBotCheck)
	if got := rested(); got != 2*time.Hour {
		t.Errorf("the second in a row: %v", got)
	}
	f.now = f.now.Add(2 * time.Hour)
	_ = f.enter(t, nil, video).End(nil)
	if rests, _ := f.store.RouteRests(t.Context()); len(rests) != 0 {
		t.Errorf("after a success: %v", rests)
	}
	_ = f.enter(t, nil, video).End(domain.ErrBotCheck)
	if got := rested(); got != time.Hour {
		t.Errorf("a new series: %v", got)
	}
	f.now = f.now.Add(26 * time.Hour)
	_ = f.enter(t, nil, video).End(domain.ErrBotCheck)
	if got := rested(); got != time.Hour {
		t.Errorf("a day later: %v", got)
	}
}

func TestTicketKeepsTheRoute(t *testing.T) {
	f := newFixture(t, "home", "office")
	ticket := domain.NewRouteTicket()
	f.enter(t, ticket, video)
	_ = f.enter(t, nil, video).End(domain.ErrBotCheck) // another video
	if pass := f.enter(t, ticket, video); pass.Route() != "home" {
		t.Errorf("a rest moved a video that is under way to %q", pass.Route())
	}
	f.runs["home"].down(domain.RouteUnreachable)
	if _, err := f.Enter(t.Context(), ticket, video); !errors.Is(err, domain.ErrRouteDown) {
		t.Errorf("the route went away in the middle: %v", err)
	}
	ticket.Loosen()
	if pass := f.enter(t, ticket, video); pass.Route() != "office" {
		t.Errorf("loosened: %q", pass.Route())
	}
}

// TestRecordingGoesOnDuringARest: what is broadcast now is lost when nobody asks.
func TestRecordingGoesOnDuringARest(t *testing.T) {
	f := newFixture(t, "home")
	ticket := domain.NewRouteTicket()
	f.enter(t, ticket, video)
	_ = f.enter(t, nil, video).End(domain.ErrBotCheck)
	ticket.Loosen()
	if pass := f.enter(t, ticket, video); pass.Route() != "home" {
		t.Errorf("route = %q", pass.Route())
	}
	f.runs["home"].down(domain.RouteUnreachable)
	ticket.Loosen()
	if _, err := f.Enter(t.Context(), ticket, video); err == nil {
		t.Error("entered a route that is down")
	}
}

func TestStrangersNeverGetALogin(t *testing.T) {
	login := video
	login.Login = true
	f := newFixture(t, "public", "home")
	ticket := domain.NewRouteTicket()
	if pass := f.enter(t, ticket, video); pass.Route() != "public" {
		t.Fatalf("without a login: %q", pass.Route())
	}
	if visit := f.front.visits[0]; visit.Plain != nil || visit.OnlyPort != "443" {
		t.Error("a stranger's proxy may carry requests without encryption")
	}
	if pass := f.enter(t, ticket, login); pass.Route() != "home" {
		t.Errorf("a login went to %q", pass.Route())
	}
	f = newFixture(t, "public")
	if _, err := f.Enter(t.Context(), nil, login); !errors.Is(err, domain.ErrRouteNotAllowed) || errors.Is(err, domain.ErrRouteDown) {
		t.Errorf("only strangers: %v", err)
	}
}

func TestEndNamesTheRouteThatFailed(t *testing.T) {
	broken := errors.New("yt-dlp: tunnel connection failed: 502")
	f := newFixture(t, "home", "office")
	pass := f.enter(t, nil, video)
	f.runs["home"].down(domain.RouteUnreachable)
	_, _ = f.front.visits[0].Dial(t.Context(), "www.youtube.com:443")
	if err := pass.End(broken); !errors.Is(err, domain.ErrRouteDown) || strings.Contains(err.Error(), "502") {
		t.Errorf("the route went down: %v", err)
	}

	f.runs["home"].down("")
	pass = f.enter(t, nil, video)
	_, _ = f.front.visits[1].Dial(t.Context(), "www.youtube.com:443")
	if err := pass.End(broken); !errors.Is(err, domain.ErrSiteUnreachable) || errors.Is(err, domain.ErrRouteDown) {
		t.Errorf("no connection to the site: %v", err)
	}
	if next := f.enter(t, nil, video); next.Route() != "office" {
		t.Errorf("a route that does not reach the site comes first again: %q", next.Route())
	}
	f.runs["office"].down(domain.RouteUnreachable)
	if next := f.enter(t, nil, video); next.Route() != "home" {
		t.Errorf("nothing else is left: %q", next.Route())
	}
	if err := f.enter(t, nil, video).End(context.Canceled); !errors.Is(err, context.Canceled) {
		t.Errorf("a stop = %v", err)
	}
}

func TestPrivateTargetsAreNotDialed(t *testing.T) {
	f := newFixture(t, "home")
	f.enter(t, nil, video)
	if _, err := f.front.visits[0].Dial(t.Context(), "127.0.0.1:8091"); err == nil || len(f.runs["home"].dialed) != 0 {
		t.Errorf("error %v, dialed %v", err, f.runs["home"].dialed)
	}
	request, _ := http.NewRequest(http.MethodGet, "http://169.254.169.254/latest", http.NoBody)
	if _, err := f.front.visits[0].Plain.RoundTrip(request); err == nil { //nolint:bodyclose // it fails
		t.Error("a request to a private address was sent")
	}
}

func TestManyWorkers(t *testing.T) {
	f := newFixture(t, "home", "office", "direct")
	ticket := domain.NewRouteTicket()
	var group sync.WaitGroup
	for i := range 40 {
		group.Go(func() {
			own := ticket
			if i%2 == 0 {
				own = nil
			}
			pass, err := f.Enter(context.Background(), own, video)
			if errors.Is(err, domain.ErrBotCheck) {
				return // the others have met one on every route
			}
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = f.Free(context.Background(), "youtube.com")
			if i%7 == 0 {
				_ = pass.End(domain.ErrBotCheck)
			} else {
				_ = pass.End(nil)
			}
		})
	}
	group.Wait()
	if f.front.open != 0 {
		t.Errorf("%d passes are still open", f.front.open)
	}
}

// answers is a RoundTripper that notes what it was asked.
type answers struct {
	mu   sync.Mutex
	urls []string
	body string
	code int
}

func (a *answers) RoundTrip(request *http.Request) (*http.Response, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.urls = append(a.urls, request.URL.String())
	return &http.Response{StatusCode: max(a.code, 200), Body: io.NopCloser(strings.NewReader(a.body)), Request: request, Header: http.Header{}}, nil
}

func TestTransport(t *testing.T) {
	f := newFixture(t, "public", "home")
	plain := &answers{body: "ok"}
	f.runs["home"].plain, f.runs["public"].plain = plain, &answers{}
	ask := func(transport http.RoundTripper, url string, header ...string) error {
		request, err := http.NewRequest(http.MethodGet, url, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		if len(header) == 2 {
			request.Header.Set(header[0], header[1])
		}
		response, err := transport.RoundTrip(request)
		if err == nil {
			_ = response.Body.Close()
		}
		return err
	}
	if err := ask(f.Transport(TransportOptions{}), "http://www.example.org/a"); err != nil || len(plain.urls) != 1 {
		t.Errorf("error %v, asked %v", err, plain.urls)
	}
	for _, header := range []string{"Cookie", "Authorization"} {
		_ = ask(f.Transport(TransportOptions{}), "https://www.example.org/b", header, "x")
		if len(f.runs["public"].dialed) != 0 || len(f.runs["home"].dialed) == 0 {
			t.Errorf("%s: strangers dialed %v, own %v", header, f.runs["public"].dialed, f.runs["home"].dialed)
		}
	}
	_ = ask(f.Transport(TransportOptions{}), "https://www.example.org/c")
	if len(f.runs["public"].dialed) == 0 {
		t.Error("a request without a login did not take the first route")
	}

	plain.code = http.StatusTooManyRequests
	refused := func(response *http.Response) bool { return response.StatusCode == http.StatusTooManyRequests }
	_ = ask(f.Transport(TransportOptions{Site: "youtube.com", Refused: refused}), "http://feeds.example.org/d")
	rests, _ := f.store.RouteRests(t.Context())
	if len(rests) != 1 || rests[0].Route != "home" || rests[0].Site != "youtube.com" {
		t.Errorf("rests = %v", rests)
	}
}

func TestTransportSendsNothingWithoutARoute(t *testing.T) {
	f := newFixture(t, "home")
	f.runs["home"].down(domain.RouteUnreachable)
	direct := &answers{}
	request, _ := http.NewRequest(http.MethodGet, "https://www.example.org/", http.NoBody)
	if _, err := f.Transport(TransportOptions{Direct: direct}).RoundTrip(request); !errors.Is(err, domain.ErrRouteDown) { //nolint:bodyclose // it fails
		t.Errorf("error = %v", err)
	}
	if len(direct.urls) != 0 {
		t.Errorf("went directly to %v", direct.urls)
	}
	f = newFixture(t, "direct")
	response, err := f.Transport(TransportOptions{Direct: direct}).RoundTrip(request)
	if err != nil || len(direct.urls) != 1 {
		t.Fatalf("listed: error %v, asked %v", err, direct.urls)
	}
	_ = response.Body.Close()
}

func TestTestOfARoute(t *testing.T) {
	f := newFixture(t, "home", "office")
	through, without := &answers{body: "8.8.4.4\n"}, &answers{body: "8.8.8.8"}
	f.runs["home"].plain, f.runs["office"].plain = through, &answers{body: "<html>log in to the network</html>"}
	f.runs["home"].asked = 0
	check := Check{Address: "http://ip.example.org/", Speed: "http://speed.example.org/", Direct: without}
	result, err := f.Test(t.Context(), "home", check)
	if err != nil || !result.OK || result.Address != "8.8.4.4" || result.Direct != "8.8.8.8" || result.BytesPerSecond <= 0 || result.Site != "" {
		t.Errorf("result %+v, error %v", result, err)
	}
	if result, _ = f.Test(t.Context(), "office", check); result.OK || result.Problem != domain.RouteCarriesNothing || result.Address != "" {
		t.Errorf("an answer that is no address: %+v", result)
	}
	f.runs["office"].down(domain.RouteLoginRefused)
	if result, _ = f.Test(t.Context(), "office", check); result.OK || result.Problem != domain.RouteLoginRefused {
		t.Errorf("a refused login: %+v", result)
	}
	if _, err := f.Test(t.Context(), "other", check); !errors.Is(err, ErrUnknownRoute) {
		t.Errorf("unknown: %v", err)
	}
}

func TestTestOfARouteAsksASiteOnlyWhenTold(t *testing.T) {
	f := newFixture(t, "home")
	f.runs["home"].plain = &answers{body: "8.8.4.4"}
	var asked string
	check := Check{Address: "http://ip.example.org/", Direct: &answers{}}
	check.Site, check.Probe = "https://youtu.be/x", func(_ context.Context, link string, ticket *domain.RouteTicket) error {
		name, _ := ticket.Route()
		asked = name + " " + link
		return domain.ErrBotCheck
	}
	if result, _ := f.Test(t.Context(), "home", check); asked != "home https://youtu.be/x" || result.SiteError == "" {
		t.Errorf("asked %q, result %+v", asked, result)
	}
	asked = ""
	f.met(f.line("home"), "youtube.com")
	if result, _ := f.Test(t.Context(), "home", check); asked != "" || !result.OK || result.SiteError == "" {
		t.Errorf("a route that rests asked %q, result %+v", asked, result)
	}
}

func TestStatus(t *testing.T) {
	f := newFixture(t, "home", "office", "direct")
	_ = f.enter(t, nil, video).End(domain.ErrBotCheck)
	f.runs["office"].down(domain.RouteUnreachable)
	_ = f.Switch(t.Context(), "direct", false)
	list, err := f.Status(t.Context())
	if err != nil || len(list) != 3 {
		t.Fatalf("list %v, error %v", list, err)
	}
	if got := list[0]; got.State != domain.RouteUp || len(got.Rests) != 1 || got.Rests[0].Site != "youtube.com" {
		t.Errorf("home = %+v", got)
	}
	if got := list[1]; got.State != domain.RouteDown || got.Problem != domain.RouteUnreachable {
		t.Errorf("office = %+v", got)
	}
	if got := list[2]; got.State != domain.RouteIsOff {
		t.Errorf("direct = %+v", got)
	}
}

func TestNewRefusesHalfARoute(t *testing.T) {
	store, front := &memoryStore{}, &fakeFront{}
	rest := func(string, int) time.Duration { return time.Hour }
	for name, opts := range map[string]Options{
		"no route":        {Store: store, Front: front, Rest: rest},
		"no store":        {Lines: []Line{{Name: "direct", Kind: Direct}}, Front: front, Rest: rest},
		"proxy without a": {Lines: []Line{{Name: "home", Kind: Proxy}}, Store: store, Front: front, Rest: rest},
	} {
		if _, err := New(opts); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
