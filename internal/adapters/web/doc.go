// Package web serves the web interface: one page for the browser, a JSON API
// and a stream of events.
//
// The handlers translate between HTTP and the use cases of internal/core/app
// and decide nothing about roles or ownership. The order in which a request is
// checked, and why, is described in docs/adr/0015-web-interface.md.
package web
