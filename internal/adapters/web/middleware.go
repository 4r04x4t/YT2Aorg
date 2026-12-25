package web

import (
	"fmt"
	"net/http"
	"path"
	"strings"
	"time"
)

const apiPrefix = "/api/"

// middleware wraps the page and the API with everything that is checked before
// a request reaches a route.
func (s *Server) middleware() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		answer := &recorder{ResponseWriter: w}
		api := strings.HasPrefix(r.URL.Path, apiPrefix)
		// The route pattern only: an address or a query can hold what a user typed.
		pattern := "page"
		if api {
			pattern = "unknown"
		}
		defer func() {
			if problem := recover(); problem != nil {
				if problem == http.ErrAbortHandler {
					panic(problem)
				}
				// The value can contain anything, its type cannot.
				s.logger.Error("web request failed", "route", pattern, "panic_type", fmt.Sprintf("%T", problem))
				if !answer.started() {
					s.refuse(answer, http.StatusInternalServerError, "internal")
				}
			}
			s.logger.Debug("web request", "method", methodName(r.Method), "route", pattern,
				"status", answer.status, "duration", time.Since(started).String())
		}()
		setHeaders(w.Header(), api)
		switch {
		case !s.allowedHost(r.Host):
			http.Error(answer, "this server does not answer for this host name", http.StatusMisdirectedRequest)
		case !s.overHTTPS(r):
			if api {
				s.refuse(answer, http.StatusForbidden, "https_required")
			} else {
				http.Error(answer, "this address needs HTTPS", http.StatusForbidden)
			}
		case !api:
			s.servePage(answer, r)
		default:
			s.serveAPI(answer, r, &pattern)
		}
	})
}

// serveAPI finds the route. An address that no route has gives 404, and one
// that a route has with another method 405.
func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request, pattern *string) {
	if r.Method == http.MethodHead || path.Clean(r.URL.Path) != r.URL.Path {
		s.refuse(w, http.StatusNotFound, "not_found")
		return
	}
	if _, *pattern = s.api.Handler(r); *pattern != "" {
		s.api.ServeHTTP(w, r)
		return
	}
	*pattern = "unknown"
	var allowed []string
	for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
		other := r.Clone(r.Context())
		other.Method = method
		if _, found := s.api.Handler(other); found != "" {
			allowed = append(allowed, method)
		}
	}
	if len(allowed) == 0 {
		s.refuse(w, http.StatusNotFound, "not_found")
		return
	}
	w.Header().Set("Allow", strings.Join(allowed, ", "))
	s.refuse(w, http.StatusMethodNotAllowed, "bad_request")
}

// methodName keeps an invented method out of the log.
func methodName(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodOptions:
		return method
	}
	return "other"
}

// recorder remembers the status for the log.
type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) started() bool { return r.status != 0 }

// WriteHeader implements http.ResponseWriter.
func (r *recorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
	r.ResponseWriter.WriteHeader(status)
}

// Write implements http.ResponseWriter.
func (r *recorder) Write(data []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(data)
}

// Unwrap lets http.ResponseController reach the connection.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
