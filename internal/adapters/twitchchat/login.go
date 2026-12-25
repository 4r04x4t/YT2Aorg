package twitchchat

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	loginCookie = "auth-token"
	// maxCookieLine is the longest line of a cookies file that is read.
	maxCookieLine = 256 << 10
)

// loginToken is what a login looks like. Anything else is not sent.
var loginToken = regexp.MustCompile(`^[A-Za-z0-9]{1,200}$`)

// login returns the login for the chat of a video that is itself not for everybody,
// and "" for every other video: with a login, Twitch could hand out a chat that is
// not public next to a public video. For those no login is opened.
func (f *Fetcher) login(ctx context.Context, request ports.ChatReplayRequest) (string, error) {
	path := request.Fetch.CookiesFile
	switch {
	case !request.Closed:
		return "", nil
	case !request.Fetch.Session.IsZero():
		if f.sessions == nil {
			return "", errors.New("stored logins cannot be opened here")
		}
		opened, done, err := f.sessions.Open(ctx, request.Fetch.Session)
		if err != nil {
			return "", fmt.Errorf("open the stored login: %w", err)
		}
		defer done()
		path = opened
	case path == "":
		return "", nil
	}
	file, err := os.Open(path) // #nosec G304 -- the user's cookies file, or our private copy
	if err != nil {
		return "", errors.New("the cookies file cannot be opened") // err would show where it is
	}
	defer func() { _ = file.Close() }()
	return loginOf(file, time.Now())
}

// loginOf finds Twitch's login in a Netscape cookies file, or returns "".
func loginOf(file io.Reader, now time.Time) (string, error) {
	lines := bufio.NewScanner(file)
	lines.Buffer(make([]byte, 4<<10), maxCookieLine)
	for lines.Scan() {
		// domain, subdomains, path, secure, expiry, name, value
		fields := strings.Split(strings.TrimPrefix(strings.TrimSuffix(lines.Text(), "\r"), "#HttpOnly_"), "\t")
		if len(fields) != 7 || fields[5] != loginCookie || !loginToken.MatchString(fields[6]) {
			continue
		}
		if host := strings.TrimPrefix(fields[0], "."); host != "twitch.tv" && host != "gql.twitch.tv" {
			continue
		}
		if expires, err := strconv.ParseInt(fields[4], 10, 64); err == nil && expires > 0 && expires <= now.Unix() {
			continue
		}
		return fields[6], nil
	}
	if lines.Err() != nil {
		return "", errors.New("the cookies file cannot be read")
	}
	return "", nil
}
