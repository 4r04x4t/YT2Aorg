package twitchchat

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	// clientID is the public one of Twitch's page, which yt-dlp uses, too.
	clientID = "ue6666qo983tsx6so1t0vnawi233wa"
	// operation and operationHash name the query of Twitch's page.
	operation     = "VideoCommentsByOffsetOrCursor"
	operationHash = "b70a3591ff0f4e0313d126c6a1502d79a1c02baebb288227c582044aa76adf6a"
	// operationText is the same query in full, for the day when Twitch no longer
	// knows the hash. It asks for the fields that the short form returns.
	operationText = `query VideoCommentsByOffsetOrCursor($videoID: ID!, $contentOffsetSeconds: Int, $cursor: Cursor) {
  video(id: $videoID) {
    id
    comments(contentOffsetSeconds: $contentOffsetSeconds, after: $cursor) {
      edges {
        cursor
        node {
          id
          commenter { id login displayName __typename }
          contentOffsetSeconds
          createdAt
          message {
            fragments { emote { id emoteID from __typename } text __typename }
            userBadges { id setID version __typename }
            userColor
            __typename
          }
          __typename
        }
        __typename
      }
      pageInfo { hasNextPage hasPreviousPage __typename }
      __typename
    }
    __typename
  }
}`

	// maxAnswer is far more than a page of about 60 messages needs.
	maxAnswer = 8 << 20
	// maxRepeats is how often a request with an unusable answer is repeated, after
	// 1, 2, 4 ... seconds. While Twitch is out of order or cannot be reached, the
	// pauses grow up to longestPause, and only the time for the chat ends that:
	// nobody can fetch the rest later.
	maxRepeats   = 5
	longestPause = time.Minute
	// defaultPatience is how long that may take without a limit for the chat.
	defaultPatience = 30 * time.Minute
	// Twitch says how long it wants to be left alone, or it is asked again after
	// defaultRetryAfter, then after twice that.
	defaultRetryAfter = 30 * time.Second
	maxRetryAfter     = 10 * time.Minute
	// maxQuote is how much of an error text of the site is repeated.
	maxQuote = 200
)

// position is a place in the chat: after the message with the cursor, or, without
// one, at a second of the video.
type position struct {
	cursor string
	second int
}

// page is one answer.
type page struct {
	edges []json.RawMessage
	more  bool
}

// site asks for the chat of one video.
type site struct {
	*Fetcher
	video string
	// token is the login, "" without one.
	token string
	// inFull means that the short form of the query is not known any more.
	inFull bool
	// patience is how long failures may last until the chat ends.
	patience time.Duration
}

// errUnknownQuery means that Twitch does not know the short form of the query.
var errUnknownQuery = fmt.Errorf("%w: it does not know the question any more", ErrRefused)

// temporary is a failure that may be over when the request is repeated. outage says
// that nothing is wrong with the question.
type temporary struct {
	error
	outage bool
}

func (t temporary) Unwrap() error { return t.error }

// broken is an answer that nobody can use.
func broken(format string, args ...any) temporary {
	return temporary{error: fmt.Errorf("%w: "+format, append([]any{domain.ErrIncompleteDownload}, args...)...)}
}

// outage means that Twitch is out of order or cannot be reached.
func outage(format string, args ...any) temporary {
	failure := broken(format, args...)
	failure.outage = true
	return failure
}

// rateLimited means that Twitch wants no request for a while. wait is 0 when it does
// not say for how long. This is about the chat only: the lists of the channel and
// its streams go on.
type rateLimited struct{ wait time.Duration }

func (rateLimited) Error() string { return ErrBusy.Error() }
func (rateLimited) Unwrap() error { return ErrBusy }

// page asks for one page and repeats the request when that may help.
func (s *site) page(ctx context.Context, at position) (page, error) {
	var waited time.Duration
	var before error // the last failure
	for failures, limits := 0, 0; ; {
		found, err := s.ask(ctx, at)
		var limit rateLimited
		var failure temporary
		var wait time.Duration
		switch {
		case err == nil:
			return found, nil
		case ctx.Err() != nil:
			return page{}, whyNot(ctx.Err(), before)
		case errors.Is(err, errUnknownQuery) && !s.inFull:
			s.inFull, wait = true, pagePause
		case errors.As(err, &limit) && waited < s.patience:
			wait = cmp.Or(limit.wait, min(defaultRetryAfter<<min(limits, 10), maxRetryAfter))
			limits++
		case errors.As(err, &failure) && (failures < maxRepeats || failure.outage && waited < s.patience):
			wait = min(time.Second<<min(failures, 10), longestPause)
			failures++
		case failure.error != nil && len(found.edges) > 0:
			// The messages are there. Only a field of one of them cannot be filled.
			return found, nil
		default:
			return page{}, err
		}
		waited, before = waited+wait, err
		if err := s.wait(ctx, wait); err != nil {
			return page{}, whyNot(err, before)
		}
	}
}

// whyNot returns the reason why the time for the chat was not enough: the failure
// before, if there was one. stopped is the error of the context.
func whyNot(stopped, failure error) error {
	if failure != nil && errors.Is(stopped, context.DeadlineExceeded) {
		return failure
	}
	return stopped
}

// ask sends one request. With an error of the site, the page holds what came
// with it.
func (s *site) ask(ctx context.Context, at position) (page, error) {
	body, err := json.Marshal([]any{s.question(at)})
	if err != nil {
		return page{}, fmt.Errorf("write question: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if err != nil {
		return page{}, fmt.Errorf("create chat request: %w", err)
	}
	request.Header.Set("Client-ID", clientID)
	request.Header.Set("Content-Type", "text/plain;charset=UTF-8")
	request.Header.Set("User-Agent", "YT2Aorg/Chat")
	if s.token != "" {
		request.Header.Set("Authorization", "OAuth "+s.token)
	}
	response, err := s.http.Do(request)
	if err != nil {
		return page{}, outage("%s", s.quote(withoutAddress(err).Error()))
	}
	defer func() { _ = response.Body.Close() }()
	switch status := response.StatusCode; {
	case status == http.StatusOK:
	case status == http.StatusTooManyRequests:
		return page{}, rateLimited{retryAfter(response.Header.Get("Retry-After"), time.Now())}
	case status >= 500, status == http.StatusRequestTimeout:
		return page{}, outage("HTTP status %d", status)
	default:
		return page{}, fmt.Errorf("%w: HTTP status %d", ErrRefused, status)
	}
	answer, err := io.ReadAll(io.LimitReader(response.Body, maxAnswer+1))
	if err != nil {
		return page{}, outage("%s", s.quote(err.Error()))
	}
	if len(answer) > maxAnswer {
		return page{}, fmt.Errorf("%w: the site sent more than %d MB at once", domain.ErrIncompleteDownload, maxAnswer>>20)
	}
	return s.read(answer)
}

// question returns the query for a place in the chat.
func (s *site) question(at position) map[string]any {
	variables := map[string]any{"videoID": s.video}
	if at.cursor != "" {
		variables["cursor"] = at.cursor
	} else {
		variables["contentOffsetSeconds"] = at.second
	}
	question := map[string]any{"operationName": operation, "variables": variables}
	if s.inFull {
		question["query"] = operationText
	} else {
		question["extensions"] = map[string]any{
			"persistedQuery": map[string]any{"version": 1, "sha256Hash": operationHash}}
	}
	return question
}

// read takes the page out of an answer.
func (s *site) read(answer []byte) (page, error) {
	var batch []struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
		Data struct {
			Video json.RawMessage `json:"video"`
		} `json:"data"`
	}
	if err := json.Unmarshal(answer, &batch); err != nil {
		return page{}, broken("unreadable answer: %v", err)
	}
	if len(batch) == 0 {
		return page{}, broken("empty answer")
	}
	var video struct {
		Comments *struct {
			Edges []json.RawMessage `json:"edges"`
			Info  struct {
				More bool `json:"hasNextPage"`
			} `json:"pageInfo"`
		} `json:"comments"`
	}
	data := batch[0].Data.Video
	if len(data) > 0 {
		if err := json.Unmarshal(data, &video); err != nil {
			return page{}, broken("unreadable answer: %v", err)
		}
	}
	var found page
	if video.Comments != nil {
		found = page{edges: video.Comments.Edges, more: video.Comments.Info.More}
	}
	switch {
	case len(batch[0].Errors) > 0:
		return found, s.problem(batch[0].Errors[0].Message, len(found.edges) > 0)
	case len(data) == 0:
		return page{}, broken("answer without a video")
	case string(data) == "null":
		// Twitch also says so when it only has a short problem.
		return page{}, temporary{error: ErrGone}
	case video.Comments == nil:
		return page{}, temporary{error: ErrRefused}
	}
	return found, nil
}

// problem says what an error text of the site means. usable reports whether
// messages came with it.
func (s *site) problem(message string, usable bool) error {
	text := strings.ToLower(message)
	switch {
	case strings.Contains(text, "persistedquery"):
		return errUnknownQuery
	case usable:
		return broken("%s", s.quote(message))
	case strings.Contains(text, "service"), strings.Contains(text, "server error"), strings.Contains(text, "timeout"):
		return outage("%s", s.quote(message))
	}
	// "failed integrity check" is the one that is known.
	return fmt.Errorf("%w: %s", ErrRefused, s.quote(message))
}

// quote shortens a foreign text for an error message and removes the login.
func (s *site) quote(text string) string {
	if s.token != "" {
		text = strings.ReplaceAll(text, s.token, "****")
	}
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	if runes := []rune(text); len(runes) > maxQuote {
		text = string(runes[:maxQuote]) + "…"
	}
	return text
}

// withoutAddress removes the address that Go puts in front of every failure.
func withoutAddress(err error) error {
	var failed *url.Error
	if errors.As(err, &failed) {
		return failed.Err
	}
	return err
}

// retryAfter reads how long the site wants to be left alone; 0 when it does not say.
func retryAfter(value string, now time.Time) time.Duration {
	if seconds, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil && seconds > 0 {
		return time.Duration(min(seconds, int64(maxRetryAfter/time.Second))) * time.Second
	}
	if until, err := http.ParseTime(value); err == nil && until.After(now) {
		return min(until.Sub(now), maxRetryAfter)
	}
	return 0
}
