package web

import "net/http"

// contentPolicy allows only what comes from this server. Svelte needs the one
// named Trusted Types policy for its own templates.
const contentPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; " +
	"connect-src 'self'; manifest-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; " +
	"require-trusted-types-for 'script'; trusted-types svelte-trusted-html"

// securityHeaders are part of every answer, refusals included. HSTS is missing
// on purpose: it applies to all ports of a host name and could lock the owner
// out of other services, so it is up to the reverse proxy.
func securityHeaders() map[string]string {
	return map[string]string{
		"Content-Security-Policy":      contentPolicy,
		"X-Content-Type-Options":       "nosniff",
		"X-Frame-Options":              "DENY",
		"Referrer-Policy":              "no-referrer",
		"Cross-Origin-Opener-Policy":   "same-origin",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Permissions-Policy":           "camera=(), microphone=(), geolocation=(), payment=(), usb=()",
	}
}

// cacheHeader is the default for the API and for the page; the files with a
// hash in their name replace it.
func cacheHeader(api bool) string {
	if api {
		return "no-store"
	}
	return "no-cache"
}

func setHeaders(header http.Header, api bool) {
	for name, value := range securityHeaders() {
		header.Set(name, value)
	}
	header.Set("Cache-Control", cacheHeader(api))
}
