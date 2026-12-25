package ytdlp

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/route"
)

// way is how one run reaches its site.
type way struct {
	// opts are those of the run, with the address of its route as the proxy.
	opts domain.FetchOptions
	pass *route.Pass // nil without routes
}

// enter asks for a way to the site of address. Whether a login goes along is read from
// the same options that write the cookies file, so no caller can forget to say it.
func (r *Runner) enter(ctx context.Context, address string, opts domain.FetchOptions) (*way, error) {
	if opts.Proxy != "" && r.opts.RefuseProxies != nil {
		return nil, r.opts.RefuseProxies
	}
	if opts.Proxy != "" || r.opts.Routes == nil {
		return &way{opts: opts}, nil
	}
	use := route.Use{Purpose: route.ForSite, Site: links.Site(address), Login: hasLogin(opts)}
	if parsed, err := url.Parse(address); err == nil {
		use.Login, use.Plain = use.Login || parsed.User != nil, parsed.Scheme == "http"
	}
	pass, err := r.opts.Routes.Enter(ctx, opts.Route, use)
	if err != nil {
		return nil, err
	}
	opts.Proxy = pass.Proxy()
	return &way{opts: opts, pass: pass}, nil
}

// routed reports whether the run must not leave a route.
func (w *way) routed() bool { return w.pass != nil && !w.pass.Direct() }

// carried are the protocols for which yt-dlp and ffmpeg use an http proxy. For the
// others, such as rtmp, rtsp, mms and websockets, they would connect directly and ask
// the DNS server of this computer (ADR-0023). A protocol that is not known here counts
// as one of those.
const carried = `^(https?|m3u8(_native)?|http_dash_segments(_generator)?|ism|f4m|mhtml|bunnycdn|soopvod)$`

// args limits the formats of a run that goes through a route to those that stay on it.
// A filter behind a group concerns every format in it.
func (w *way) args(args []string) []string {
	if !w.routed() {
		return args
	}
	args = slices.Clone(args)
	for at := 1; at < len(args); at++ {
		if args[at-1] == "-f" {
			args[at] = `(` + args[at] + `)[protocol~="` + carried + `"]`
		}
	}
	return args
}

// release closes the address of the route.
func (w *way) release() {
	if w.pass != nil {
		w.pass.Release()
	}
}

// end says what the outcome of the run means.
func (w *way) end(err error) error {
	if w.pass == nil {
		return err
	}
	if w.routed() && err != nil && strings.Contains(strings.ToLower(err.Error()), "requested format is not available") {
		err = fmt.Errorf("%w: the site offers the video only by a protocol that would leave the route: %w", domain.ErrRouteNotAllowed, err)
	}
	return w.pass.End(err)
}

// route lets a reader of a playlist use the way that yt-dlp has for the video on page. A
// nil runner has no routes.
func (r *Runner) route(feed *liveFeed, page string, opts domain.FetchOptions) error {
	switch {
	case r == nil:
	case opts.Proxy != "":
		return r.opts.RefuseProxies
	case r.opts.Routes != nil:
		feed.client.Transport = r.opts.Routes.Transport(route.TransportOptions{Ticket: opts.Route, Site: links.Site(page)})
	}
	return nil
}
