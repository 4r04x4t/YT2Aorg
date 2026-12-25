package web

import (
	"io"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// leakCheck looks for marker secrets in everything that leaves the server.
type leakCheck struct {
	*fixture
	t       *testing.T
	admin   *browser
	token   string
	secrets []string
	jobID   string
}

func newLeakCheck(t *testing.T) *leakCheck {
	t.Helper()
	f := newFixture(t, func(_ *fixture, deps *Deps) {
		deps.Settings.Read = func() app.Settings {
			return app.Settings{File: "/etc/config.yaml", Groups: []app.SettingsGroup{{ID: "archive", Items: []app.Setting{
				// Even a value that is there by mistake is not shown when it is hidden.
				{Key: "proxy", Value: "http://user:" + markerProxy + "@proxy.example", Hidden: true},
			}}}}
		}
	})
	f.vault.access = markerAccess
	f.addChannel(adminID)
	job := f.addJob(adminID, watch("a"), domain.JobFailed)
	c := &leakCheck{fixture: f, t: t, admin: f.login(adminID), token: f.link(adminID), jobID: job.ID}
	c.secrets = []string{markerAccess, markerSecret, markerProxy, markerCookies, c.token, c.admin.cookie.Value}
	return c
}

func (c *leakCheck) look(what, text string) {
	c.t.Helper()
	for _, secret := range c.secrets {
		if strings.Contains(text, secret) {
			c.t.Errorf("%s contains a secret: %s", what, text)
		}
	}
}

// call uses a route with every kind of ID and looks at the answers.
func (c *leakCheck) call(pattern string) {
	c.t.Helper()
	for _, id := range []string{c.jobID, exampleChannel} {
		c.advance(2 * time.Second) // or the rate limit would answer instead
		method, path := split(pattern, id)
		sender, body := c.admin, exampleBody(pattern)
		if pattern == "POST /api/v1/login" { // a success would end the session of the others
			sender, body = c.nobody(), map[string]string{"token": c.token}
		}
		response := sender.do(method, path, body)
		wantEqual(c.t, pattern+" was limited", response.StatusCode == http.StatusTooManyRequests, false)
		data, err := io.ReadAll(response.Body)
		if err != nil {
			c.t.Fatal(err)
		}
		c.look(pattern, string(data))
		response.Header.Del("Set-Cookie")
		for name, values := range response.Header {
			c.look(pattern+" "+name, strings.Join(values, " "))
		}
	}
}

func (c *leakCheck) callAll() {
	c.t.Helper()
	for pattern := range c.server.routes {
		if !strings.HasPrefix(pattern, "DELETE /api/v1/session") && pattern != "GET /api/v1/events" {
			c.call(pattern)
		}
	}
}

// end stops everything and looks at what is left: events, log and files.
func (c *leakCheck) end(events <-chan event, stop func()) {
	c.t.Helper()
	c.deps.Previews.Close()
	c.deps.ChannelRequests.Close()
	c.call("DELETE /api/v1/sessions")
	for got := range events {
		c.look("event "+got.name, got.data)
	}
	stop()
	c.look("log", c.logs.String())
	wantEqual(c.t, "the log has level debug", strings.Contains(c.logs.String(), "level=DEBUG"), true)
	files := os.DirFS(c.dir)
	if err := fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(files, name)
		c.look("file "+name, name+string(data))
		return err
	}); err != nil {
		c.t.Fatal(err)
	}
}

// TestNoSecretLeavesTheServer sends marker secrets through every route.
func TestNoSecretLeavesTheServer(t *testing.T) {
	t.Parallel()

	c := newLeakCheck(t)
	address, stop := c.serving()
	events, hangUp := c.admin.follow(address)
	defer hangUp()
	c.admin.host = "127.0.0.1"
	c.callAll()
	c.end(events, stop)
}

// TestNoSecretInAnError does the same while everything fails.
func TestNoSecretInAnError(t *testing.T) {
	t.Parallel()

	c := newLeakCheck(t)
	c.vault.checkErr, c.vault.saveErr = errMarker, errMarker
	c.resolver.info = func(string) (domain.Info, error) { return domain.Info{}, errMarker }
	address, stop := c.serving()
	events, hangUp := c.admin.follow(address)
	defer hangUp()
	c.admin.host = "127.0.0.1"
	c.callAll()
	_ = c.store.Close() // now every query fails, too
	for _, pattern := range []string{"GET /api/v1/overview", "GET /api/v1/jobs/{id}", "POST /api/v1/jobs/{id}/retry", "GET /api/v1/channels"} {
		c.call(pattern)
	}
	c.admin.refused("GET", "/api/v1/overview", nil, http.StatusInternalServerError, "internal")
	c.end(events, stop)
}

func TestErrorsAreLoggedWithoutAddresses(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	request := f.nobody().request("GET", "/api/v1/overview", nil)
	f.server.logError(request, errMarker)
	if logs := f.logs.String(); strings.Contains(logs, "MARKER") || !strings.Contains(logs, "http://proxy.example:8080/…") {
		t.Errorf("log = %s", logs)
	}
}
