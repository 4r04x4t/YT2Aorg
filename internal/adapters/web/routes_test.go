package web

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// exampleBody is a body that a route understands.
func exampleBody(pattern string) any {
	switch pattern {
	case "POST /api/v1/login":
		return map[string]string{"token": "x"}
	case "PUT /api/v1/session/language":
		return map[string]string{"language": "hu"}
	case "PUT " + keysPath:
		return map[string]string{"access_key": markerAccess, "secret_key": markerSecret}
	case "POST /api/v1/previews":
		return map[string]string{"text": "https://www.youtube.com/watch?v=aaaaaaaaaaa"}
	case "POST /api/v1/previews/{id}/archive":
		return map[string]any{"collection": nil, "streams": "mux"}
	case "POST /api/v1/sites/resume":
		return map[string]string{"site": "www.youtube.com"}
	case "PATCH /api/v1/channels/{id}":
		return map[string]any{"daily_videos": 3}
	case "POST /api/v1/channel-requests":
		return map[string]any{"url": "https://www.youtube.com/channel/" + exampleChannel, "collection": "test_collection"}
	}
	return nil
}

func split(pattern, id string) (method, path string) {
	method, path, _ = strings.Cut(pattern, " ")
	return method, strings.NewReplacer("{id}", id, "{name}", "home").Replace(path)
}

// routeCheck is one route with a request that it understands.
type routeCheck struct {
	*fixture
	method, path string
	body         any
	target       route
}

// TestEveryRouteIsProtected goes through the table of the server itself, so a
// new route cannot be forgotten.
func TestEveryRouteIsProtected(t *testing.T) {
	t.Parallel()

	for pattern, target := range newFixture(t).server.routes {
		t.Run(pattern, func(t *testing.T) {
			c := routeCheck{fixture: newFixture(t), body: exampleBody(pattern), target: target}
			c.method, c.path = split(pattern, missingJobID)
			wantEqual(t, "the example has a body", c.body != nil, target.body > 0)
			c.checkRole(t)
			c.checkOrigin(t)
			if c.body != nil {
				c.checkBody(t)
			}
			b := c.login(adminID)
			b.host = "attacker.example:8091"
			wantEqual(t, "foreign host name", b.do(c.method, c.path, c.body).StatusCode, http.StatusMisdirectedRequest)
			response := c.login(adminID).do("TRACE", c.path, nil)
			wantEqual(t, "unknown method", response.StatusCode, http.StatusMethodNotAllowed)
			wantEqual(t, "allowed methods are named", response.Header.Get("Allow") != "", true)
		})
	}
}

func (c routeCheck) checkRole(t *testing.T) {
	t.Helper()
	if c.target.role == roleNobody {
		return
	}
	c.nobody().refused(c.method, c.path, c.body, http.StatusUnauthorized, "login_required")
	if c.target.role == roleAdmin {
		c.login(userID).refused(c.method, c.path, c.body, http.StatusForbidden, "admin_only")
		wantEqual(t, "for an administrator", c.login(adminID).do(c.method, c.path, c.body).StatusCode, http.StatusOK)
	}
	if c.method == "GET" {
		return
	}
	b := c.login(adminID)
	for _, wrong := range []string{"", csrfValue("somebody else's session token")} {
		b.csrf = wrong
		b.refused(c.method, c.path, c.body, http.StatusForbidden, "csrf")
	}
}

func (c routeCheck) checkOrigin(t *testing.T) {
	t.Helper()
	foreign := []http.Header{{"Sec-Fetch-Site": {"same-site"}}, {"Sec-Fetch-Site": {"cross-site"}}}
	if c.method != "GET" { // a browser without Fetch Metadata still sends the origin
		foreign = append(foreign, http.Header{"Origin": {"http://127.0.0.1:9999"}}, http.Header{"Origin": {"null"}})
	}
	for _, header := range foreign {
		b := c.login(adminID)
		b.header = header
		b.refused(c.method, c.path, c.body, http.StatusForbidden, "cross_origin")
	}
}

func (c routeCheck) checkBody(t *testing.T) {
	t.Helper()
	b := c.login(adminID)
	for _, wrong := range []string{`{"unknown_field": 1}`, `{} {}`, `{`, `[]`, ``} {
		b.refused(c.method, c.path, wrong, http.StatusBadRequest, "bad_request")
	}
	large := `{"text": "` + strings.Repeat("x", int(c.target.body)) + `"}`
	b.refused(c.method, c.path, large, http.StatusRequestEntityTooLarge, "too_large")
	// The length is not always announced; white space is no field that could be
	// refused before the end.
	request := b.request(c.method, c.path, nil)
	request.Header.Set("Content-Type", "application/json")
	request.Body = io.NopCloser(strings.NewReader("{" + strings.Repeat(" ", int(c.target.body)) + "}"))
	request.ContentLength = -1
	wantEqual(t, "large body without a length", c.send(request), http.StatusRequestEntityTooLarge)
	b.header.Set("Content-Type", "text/plain")
	b.refused(c.method, c.path, c.body, http.StatusUnsupportedMediaType, "bad_request")
}

// send hands a request to the server and returns the status.
func (f *fixture) send(request *http.Request) int {
	return f.do(request).StatusCode
}

func TestHeadersArePartOfEveryAnswer(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	foreign := f.nobody()
	foreign.host = "attacker.example"
	admin := f.login(adminID)
	for name, response := range map[string]*http.Response{
		"page":         f.nobody().do("GET", "/", nil),
		"api":          admin.do("GET", "/api/v1/overview", nil),
		"no login":     f.nobody().do("GET", "/api/v1/overview", nil),
		"no route":     admin.do("GET", "/api/v1/nothing", nil),
		"wrong method": admin.do("POST", "/api/v1/overview", nil),
		"foreign host": foreign.do("GET", "/api/v1/overview", nil),
		"no file":      f.nobody().do("GET", "/assets/none.js", nil),
		"wrong page":   f.nobody().do("POST", "/", nil),
	} {
		for header, want := range securityHeaders() {
			if got := response.Header.Get(header); got != want {
				t.Errorf("%s: %s = %q", name, header, got)
			}
		}
		if response.Header.Get("Cache-Control") == "" {
			t.Errorf("%s: no Cache-Control", name)
		}
		if response.Header.Get("Strict-Transport-Security") != "" {
			t.Errorf("%s: HSTS is up to the reverse proxy", name)
		}
	}
	admin.refused("GET", "/api/v1/nothing", nil, http.StatusNotFound, "not_found")
	admin.refused("GET", "/api/v1//jobs", nil, http.StatusNotFound, "not_found")
	admin.refused("GET", "/api/v1/jobs/../overview", nil, http.StatusNotFound, "not_found")
	if response := admin.do("HEAD", "/api/v1/events", nil); response.StatusCode != http.StatusNotFound {
		t.Errorf("HEAD = %d", response.StatusCode)
	}
}

func TestForeignObjectsDoNotExist(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	job := f.addJob(otherID, "https://www.youtube.com/watch?v=aaaaaaaaaaa", domain.JobBlocked)
	f.addChannel(otherID)
	stranger, admin := f.login(userID), f.login(adminID)

	for _, call := range []struct{ method, path, missing string }{
		{"GET", "/api/v1/jobs/" + job.ID, "/api/v1/jobs/" + missingJobID},
		{"POST", "/api/v1/jobs/" + job.ID + "/retry", "/api/v1/jobs/" + missingJobID + "/retry"},
		{"POST", "/api/v1/jobs/" + job.ID + "/cancel", "/api/v1/jobs/" + missingJobID + "/cancel"},
		{"GET", "/api/v1/channels/" + exampleChannel, "/api/v1/channels/none"},
		{"GET", "/api/v1/channels/" + exampleChannel + "/videos", "/api/v1/channels/none/videos"},
		{"POST", "/api/v1/channels/" + exampleChannel + "/pause", "/api/v1/channels/none/pause"},
		{"POST", "/api/v1/channels/" + exampleChannel + "/resume", "/api/v1/channels/none/resume"},
		{"DELETE", "/api/v1/channels/" + exampleChannel, "/api/v1/channels/none"},
	} {
		foreign := stranger.call(call.method, call.path, nil, http.StatusNotFound, nil)
		unknown := stranger.call(call.method, call.missing, nil, http.StatusNotFound, nil)
		if foreign != unknown {
			t.Errorf("%s %s tells that the object exists: %s", call.method, call.path, foreign)
		}
	}
	stranger.refused("PATCH", "/api/v1/channels/"+exampleChannel, map[string]any{"auto": false}, http.StatusNotFound, "not_found")

	var jobs jobsView
	var channels channelsView
	stranger.get("/api/v1/jobs?view=attention", &jobs)
	stranger.get("/api/v1/channels", &channels)
	if len(jobs.Jobs)+len(channels.Channels) != 0 {
		t.Errorf("foreign objects are listed: %+v %+v", jobs, channels)
	}
	admin.get("/api/v1/jobs?view=attention", &jobs)
	admin.get("/api/v1/channels", &channels)
	if len(jobs.Jobs) != 1 || len(channels.Channels) != 1 {
		t.Errorf("an administrator sees %d jobs and %d channels", len(jobs.Jobs), len(channels.Channels))
	}
	var owned channelView
	owner := f.login(otherID)
	owner.call("POST", "/api/v1/channels/"+exampleChannel+"/pause", nil, http.StatusOK, &owned)
	if !owned.Paused || owned.State != "paused" {
		t.Errorf("paused channel = %+v", owned)
	}
	owner.call("POST", "/api/v1/channels/"+exampleChannel+"/resume", nil, http.StatusOK, &owned)
	owner.call("DELETE", "/api/v1/channels/"+exampleChannel, nil, http.StatusNoContent, nil)
}

func TestIDsWithTricksAreNotFound(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	admin := f.login(adminID)
	for _, id := range []string{"..%2f..%2fetc", "%00", "x", strings.Repeat("0", 33), strings.Repeat("G", 32)} {
		admin.refused("GET", "/api/v1/jobs/"+id, nil, http.StatusNotFound, "not_found")
		admin.refused("GET", "/api/v1/previews/"+id, nil, http.StatusNotFound, "not_found")
		admin.refused("GET", "/api/v1/channel-requests/"+id, nil, http.StatusNotFound, "not_found")
	}
	admin.call("DELETE", "/api/v1/previews/x", nil, http.StatusNoContent, nil) // it is gone, as asked
	for _, id := range []string{"..%2f..%2fetc", "%00", "a.b", strings.Repeat("a", 65)} {
		admin.refused("GET", "/api/v1/channels/"+id, nil, http.StatusNotFound, "not_found")
	}
}

func TestRateLimits(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	reader, other := f.login(userID), f.login(otherID)
	f.freeze()
	f.advance(time.Minute) // whatever the logins took is there again
	limited := 0
	for range readBurst + 20 {
		if response := reader.do("GET", "/api/v1/session", nil); response.StatusCode == http.StatusTooManyRequests {
			limited++
			if response.Header.Get("Retry-After") == "" {
				t.Fatal("no Retry-After")
			}
		}
	}
	if limited != 20 {
		t.Fatalf("%d of %d reads were limited", limited, readBurst+20)
	}
	other.get("/api/v1/session", nil)
	failure := reader.refused("GET", "/api/v1/session", nil, http.StatusTooManyRequests, "rate_limited")
	if wait, ok := failure.Params["seconds"].(float64); !ok || wait < 1 {
		t.Errorf("params = %v", failure.Params)
	}
	f.advance(time.Minute)
	reader.get("/api/v1/session", nil)

	limited = 0
	for range writeBurst + 5 {
		if response := other.do("PUT", "/api/v1/session/language", map[string]string{"language": "hu"}); response.StatusCode == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited != 5 {
		t.Errorf("%d of %d writes were limited", limited, writeBurst+5)
	}
}

func TestLimiterForgetsWhoeverIsIdle(t *testing.T) {
	t.Parallel()

	now := time.Unix(1000, 0)
	l := newLimiter(60, 2, func() time.Time { return now })
	for range maxBuckets {
		l.allow(now.String())
		now = now.Add(time.Minute)
	}
	l.allow("last")
	if len(l.buckets) > 2 {
		t.Errorf("%d buckets are kept", len(l.buckets))
	}
	l.allow("last")
	if wait, ok := l.allow("last"); ok || seconds(wait) != 1 {
		t.Errorf("third request: %v %v", wait, ok)
	}
}
