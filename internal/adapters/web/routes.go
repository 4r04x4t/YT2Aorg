package web

import (
	"net/http"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
)

// role says who may use a route. The use cases decide; the table only names
// what they do, and a test compares the two.
type role string

const (
	roleNobody role = "nobody"
	roleUser   role = "user"
	roleAdmin  role = "admin"
)

const (
	bodyLimit = 16 << 10
	// listBytes bounds the text of a preview; in JSON a line break takes two
	// bytes, so the body may be twice as long.
	listBytes        = 1 << 20
	previewBodyLimit = 2 * listBytes
)

type route struct {
	role role
	// body is the largest request body; 0 means that the route has none.
	body int64
	// slow routes get more time than the connection has.
	slow bool
	// stream answers by itself.
	stream func(*call)
	handle func(*call) (answer, error)
}

func (s *Server) routeTable() map[string]route {
	return map[string]route{
		"POST /api/v1/login":            {role: roleNobody, body: bodyLimit, handle: s.login},
		"GET /api/v1/session":           {role: roleUser, handle: s.getSession},
		"PUT /api/v1/session/language":  {role: roleUser, body: bodyLimit, handle: s.putLanguage},
		"DELETE /api/v1/session":        {role: roleUser, handle: s.logout},
		"DELETE /api/v1/sessions":       {role: roleUser, handle: s.logoutAll},
		"GET /api/v1/overview":          {role: roleUser, handle: s.getOverview},
		"GET /api/v1/events":            {role: roleUser, stream: s.serveEvents},
		"GET /api/v1/setup":             {role: roleAdmin, handle: s.getSetup},
		"POST /api/v1/setup/check":      {role: roleAdmin, slow: true, handle: s.checkSetup},
		"GET /api/v1/settings":          {role: roleAdmin, handle: s.getSettings},
		"POST /api/v1/sites/resume":     {role: roleAdmin, body: bodyLimit, handle: s.resumeSite},
		"GET " + keysPath:               {role: roleAdmin, handle: s.getKeys},
		"PUT " + keysPath:               {role: roleAdmin, body: bodyLimit, slow: true, handle: s.putKeys},
		"POST /api/v1/previews":         {role: roleUser, body: previewBodyLimit, slow: true, handle: s.postPreview},
		"GET /api/v1/previews/{id}":     {role: roleUser, handle: s.getPreview},
		"DELETE /api/v1/previews/{id}":  {role: roleUser, handle: s.deletePreview},
		"GET /api/v1/jobs":              {role: roleUser, handle: s.listJobs},
		"GET /api/v1/jobs/{id}":         {role: roleUser, handle: s.getJob},
		"POST /api/v1/jobs/{id}/retry":  {role: roleUser, handle: s.retryJob},
		"POST /api/v1/jobs/{id}/cancel": {role: roleUser, handle: s.cancelJob},
		"GET /api/v1/channels":          {role: roleUser, handle: s.listChannels},
		"GET /api/v1/channels/{id}":     {role: roleUser, handle: s.getChannel},
		"PATCH /api/v1/channels/{id}":   {role: roleUser, body: bodyLimit, handle: s.patchChannel},
		"DELETE /api/v1/channels/{id}":  {role: roleUser, handle: s.deleteChannel},

		"GET " + siteRoutesPath:                   {role: roleAdmin, handle: s.getSiteRoutes},
		"POST " + siteRoutesPath + "/{name}/test": {role: roleAdmin, slow: true, handle: s.testSiteRoute},
		"POST " + siteRoutesPath + "/{name}/on":   {role: roleAdmin, handle: s.switchSiteRoute(true)},
		"POST " + siteRoutesPath + "/{name}/off":  {role: roleAdmin, handle: s.switchSiteRoute(false)},

		"POST /api/v1/previews/{id}/archive": {role: roleUser, body: bodyLimit, slow: true, handle: s.archivePreview},
		"GET /api/v1/channels/{id}/videos":   {role: roleUser, handle: s.listVideos},
		"POST /api/v1/channels/{id}/pause":   {role: roleUser, handle: s.pauseChannel},
		"POST /api/v1/channels/{id}/resume":  {role: roleUser, handle: s.resumeChannel},
		"POST /api/v1/channel-requests":      {role: roleUser, body: bodyLimit, handle: s.postChannelRequest},
		"GET /api/v1/channel-requests/{id}":  {role: roleUser, handle: s.getChannelRequest},
	}
}

func (s *Server) buildRoutes() {
	s.api, s.routes = http.NewServeMux(), s.routeTable()
	for pattern, target := range s.routes {
		s.api.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { s.serveRoute(w, r, target) })
	}
}

// call is one request that passed all checks.
type call struct {
	w     http.ResponseWriter
	r     *http.Request
	user  app.WebUser
	token app.SessionToken
}

// serveRoute checks what the route needs, in this order: where the request
// comes from, who sends it, how often, and whether a write was meant.
func (s *Server) serveRoute(w http.ResponseWriter, r *http.Request, target route) {
	if s.crossOrigin.Check(r) != nil || foreignRead(r) {
		s.refuse(w, http.StatusForbidden, "cross_origin")
		return
	}
	c := &call{w: w, r: r}
	if target.role != roleNobody {
		if err := s.admit(c); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if err := checkBody(w, r, target.body); err != nil {
		s.fail(w, r, err)
		return
	}
	if target.stream != nil {
		target.stream(c)
		return
	}
	if target.slow {
		control, until := http.NewResponseController(w), time.Now().Add(s.timing.slow)
		// For reading, too: a long list may come over a slow line.
		_ = control.SetReadDeadline(until)
		_ = control.SetWriteDeadline(until)
	}
	result, err := target.handle(c)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.write(w, r, result)
}

// foreignRead refuses reads for another site, too. Such a page cannot see the
// answer, but a page on another port of 127.0.0.1 sends the cookie along and
// could use up all event streams.
func foreignRead(r *http.Request) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	return site == "same-site" || site == "cross-site"
}

// admit finds out who sends the request and whether they may send one now.
func (s *Server) admit(c *call) error {
	var err error
	if c.user, c.token, err = s.authenticate(c.r); err != nil {
		return err
	}
	keepConn(c.r.Context())
	limit := s.reads
	if c.r.Method != http.MethodGet {
		limit = s.writes
	}
	if wait, ok := limit.allow(c.user.Session); !ok {
		return &app.TooOftenError{Wait: wait}
	}
	if c.r.Method != http.MethodGet && !validCSRF(c.r, c.token) {
		return errCSRF
	}
	return nil
}
