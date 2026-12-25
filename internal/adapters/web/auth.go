package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	cookiePrefix = "yt2aorg_"
	// securePrefix makes a browser accept the cookie only over HTTPS and only
	// for this host.
	securePrefix = "__Host-"
	csrfHeader   = "X-CSRF-Token"
)

// cookieName contains the instance, because cookies ignore the port: two
// servers behind tunnels on one computer would overwrite each other's login.
func (s *Server) cookieName(secure bool) string {
	name := cookiePrefix + s.deps.Access.Instance()
	if secure {
		return securePrefix + name
	}
	return name
}

// encrypted reports whether the browser uses HTTPS. Behind a tunnel it does
// not, and Safari refuses a Secure cookie then. A proxy may replace the Host
// header, so the Origin of the login counts, too.
func (s *Server) encrypted(r *http.Request) bool {
	return r.TLS != nil || s.publicHost(r.Host) || s.deps.Origin != "" && r.Header.Get("Origin") == s.deps.Origin
}

// authenticate returns the user of a request and the token of the session.
func (s *Server) authenticate(r *http.Request) (app.WebUser, app.SessionToken, error) {
	for _, secure := range []bool{true, false} {
		cookie, err := r.Cookie(s.cookieName(secure))
		if err != nil {
			continue
		}
		token := app.SessionToken(cookie.Value)
		user, err := s.deps.Access.Authenticate(r.Context(), token)
		if err == nil {
			return user, token, nil
		}
		if !errors.Is(err, app.ErrLoggedOut) {
			return app.WebUser{}, "", err
		}
	}
	return app.WebUser{}, "", app.ErrLoggedOut
}

// csrfValue proves that a request comes from a page that could read an answer
// of this server. It follows from the session, so nothing has to be stored.
func csrfValue(token app.SessionToken) string {
	mac := hmac.New(sha256.New, []byte(token))
	_, _ = mac.Write([]byte("yt2aorg csrf"))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func validCSRF(r *http.Request, token app.SessionToken) bool {
	return hmac.Equal([]byte(r.Header.Get(csrfHeader)), []byte(csrfValue(token)))
}

type loginRequest struct {
	Token string `json:"token"`
}

// login turns the token of a link into a session. A session that the browser
// had before ends, but only after a success: otherwise a foreign page could log
// the user out by opening the login address.
func (s *Server) login(c *call) (answer, error) {
	var request loginRequest
	if err := c.read(&request); err != nil {
		return answer{}, err
	}
	token, err := s.deps.Access.Redeem(c.r.Context(), request.Token)
	if errors.Is(err, domain.ErrWebLoginInvalid) {
		if wait, ok := s.badLogins.allow(""); !ok {
			return answer{}, &app.TooOftenError{Wait: wait}
		}
	}
	if err != nil {
		return answer{}, err
	}
	if _, old, err := s.authenticate(c.r); err == nil {
		s.deps.Access.Logout(c.r.Context(), old)
	}
	secure := s.encrypted(c.r)
	http.SetCookie(c.w, &http.Cookie{ // #nosec G124 -- over a tunnel to 127.0.0.1 there is no HTTPS, see encrypted
		Name: s.cookieName(secure), Value: string(token), Path: "/",
		MaxAge: int(s.deps.Access.SessionLife().Seconds()), HttpOnly: true, Secure: secure,
		SameSite: http.SameSiteStrictMode,
	})
	return answer{status: http.StatusNoContent}, nil
}

func (s *Server) logout(c *call) (answer, error) {
	s.deps.Access.Logout(c.r.Context(), c.token)
	s.dropCookies(c)
	return answer{status: http.StatusNoContent}, nil
}

func (s *Server) logoutAll(c *call) (answer, error) {
	if err := s.deps.Access.LogoutAll(c.r.Context(), c.user.Actor); err != nil {
		return answer{}, err
	}
	s.dropCookies(c)
	return answer{status: http.StatusNoContent}, nil
}

func (s *Server) dropCookies(c *call) {
	for _, secure := range []bool{true, false} {
		name := s.cookieName(secure)
		if _, err := c.r.Cookie(name); err == nil {
			http.SetCookie(c.w, &http.Cookie{ // #nosec G124 -- deletes the cookie of login
				Name: name, Path: "/", MaxAge: -1, HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode,
			})
		}
	}
}
