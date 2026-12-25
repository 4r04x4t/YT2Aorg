package ytdlp

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// minCookieSecret is the length from which a cookie value is removed from
// messages. Shorter ones, such as "en", are no secret and part of ordinary
// words.
const minCookieSecret = 8

// UseSessions sets Options.Sessions of a Runner that was built before the
// sessions could be opened. It must be called before the first call.
func (r *Runner) UseSessions(files ports.SessionFiles) { r.opts.Sessions = files }

// openSession returns the private cookies file of a stored login session. It is
// made for one call, so yt-dlp works on the file itself: what it changes there
// goes back into the session when done is called.
func (r *Runner) openSession(ctx context.Context, ref domain.SessionRef) (path string, done func(), err error) {
	if r.opts.Sessions == nil {
		return "", nil, fmt.Errorf("open login session: %w", domain.ErrSessionNotFound)
	}
	path, done, err = r.opts.Sessions.Open(ctx, ref)
	if err != nil {
		return "", nil, fmt.Errorf("open login session: %w", err)
	}
	return path, done, nil
}

// exposesCookies reports whether yt-dlp would pass a cookie of the login to its
// own ffmpeg as an argument, where every local user can read it.
func (r *Runner) exposesCookies(ctx context.Context, fetch domain.FetchOptions, formats []liveFormat) (bool, error) {
	file := fetch.CookiesFile
	if !fetch.Session.IsZero() {
		path, done, err := r.openSession(ctx, fetch.Session)
		if err != nil {
			return false, err
		}
		defer done()
		file = path
	}
	return cookiesReach(file, formats)
}

// withCookies also removes the values of the cookies file in args from text.
func (r redactor) withCookies(args []string) redactor {
	for i, arg := range args {
		if arg != "--cookies" || i+1 == len(args) {
			continue
		}
		data, err := os.ReadFile(args[i+1])
		if err != nil {
			continue // yt-dlp cannot read it either
		}
		for line := range strings.Lines(string(data)) {
			fields := strings.Split(strings.TrimRight(line, "\r\n"), "\t")
			if len(fields) == 7 && len(fields[6]) >= minCookieSecret {
				r.secrets = append(r.secrets, fields[6])
			}
		}
	}
	return r
}
