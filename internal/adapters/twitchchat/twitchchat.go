// Package twitchchat fetches the chat of Twitch's past broadcasts, which yt-dlp
// cannot. It sends the request that Twitch's own page sends; Twitch does not
// document it, so it can change at any time.
package twitchchat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

const (
	defaultEndpoint = "https://gql.twitch.tv/gql"
	// chatFile holds one message per line, as Twitch sent it.
	chatFile = "chat.live_chat.json"
	// pagePause lies between two requests, of which there is never more than one at
	// a time. A chat of 300,000 messages takes about 5,100 of them.
	pagePause = 150 * time.Millisecond
	// requestTimeout ends a request that gets no answer.
	requestTimeout = 30 * time.Second
)

// Reasons why Twitch has no chat, or not all of it.
var (
	ErrGone    = errors.New("the site no longer has this video")
	ErrRefused = errors.New("the site does not hand out this chat")
	// ErrBusy means that Twitch wanted no more requests for the chat.
	ErrBusy = errors.New("the site wants no more requests for this chat for now")
	// ErrGap means that the chat was read to its end, but one second or more had so
	// many messages that Twitch did not hand out all of them.
	ErrGap = errors.New("a second has more messages than the site hands out")
)

// Options configures a Fetcher.
type Options struct {
	// Transport sends the requests, for example through a proxy; nil means Go's
	// default.
	Transport http.RoundTripper
	// Endpoint is the address of Twitch's interface; "" means the real one.
	Endpoint string
	// Wait pauses between requests; nil means a real pause.
	Wait func(ctx context.Context, pause time.Duration) error
}

// Fetcher fetches chats, one request after another.
type Fetcher struct {
	http     *http.Client
	endpoint string
	wait     func(ctx context.Context, pause time.Duration) error
	sessions ports.SessionFiles
}

// UseSessions sets where stored logins come from. It must be called before the first
// request.
func (f *Fetcher) UseSessions(files ports.SessionFiles) { f.sessions = files }

// New returns a Fetcher.
func New(options Options) *Fetcher {
	f := &Fetcher{endpoint: options.Endpoint, wait: options.Wait, http: &http.Client{
		Transport: options.Transport, Timeout: requestTimeout,
		// Twitch's interface does not redirect. Whoever does it must not get the login.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	if f.endpoint == "" {
		f.endpoint = defaultEndpoint
	}
	if f.wait == nil {
		f.wait = pause
	}
	return f
}

// pause waits, or returns early with the error of ctx.
func pause(ctx context.Context, length time.Duration) error {
	timer := time.NewTimer(length)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Handles reports whether the video has a chat that a Fetcher can get: that of a
// past broadcast, a highlight or an upload that is not still being written.
func Handles(info domain.Info) bool {
	return twitch.IsVideo(info) && !info.IsLive && info.LiveStatus != "is_live" && info.LiveStatus != "is_upcoming"
}

var videoNumber = regexp.MustCompile(`^[0-9]{1,20}$`)

// ChatReplay writes the chat to a file in the directory of the request, one
// message per line. Path and error mean the same as for ports.ExtrasFetcher. A
// file that an earlier request for the same video left there is continued.
func (f *Fetcher) ChatReplay(ctx context.Context, request ports.ChatReplayRequest) (path string, err error) {
	number := strings.TrimPrefix(request.Info.ID, "v")
	if !videoNumber.MatchString(number) {
		return "", errors.New("the video has no number to ask for its chat")
	}
	token, err := f.login(ctx, request)
	if err != nil {
		return "", err
	}
	path = filepath.Join(request.Dir, chatFile)
	chat, err := openReplay(path)
	if err != nil {
		return "", err
	}
	limited, stop := ctx, context.CancelFunc(func() {})
	if request.Timeout > 0 {
		limited, stop = context.WithTimeout(ctx, request.Timeout)
	}
	defer stop()
	patience := request.Timeout
	if patience <= 0 {
		patience = defaultPatience
	}
	err = chat.fetch(limited, &site{Fetcher: f, video: number, token: token, patience: patience})
	switch {
	case err == nil:
	case ctx.Err() != nil:
		err = context.Cause(ctx)
	case errors.Is(err, ErrBusy), errors.Is(err, domain.ErrIncompleteDownload):
		// It says why the time was not enough.
	case limited.Err() != nil:
		err = fmt.Errorf("%w: stopped after %s", context.DeadlineExceeded, request.Timeout)
	}
	if closeErr := chat.file.Close(); closeErr != nil {
		err = errors.Join(err, fmt.Errorf("close chat: %w", closeErr))
	}
	if err != nil && chat.size == 0 {
		return "", errors.Join(err, os.Remove(path))
	}
	return path, err
}
