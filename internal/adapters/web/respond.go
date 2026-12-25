package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	siteroute "github.com/4r04x4t/YT2Aorg/internal/core/route"
)

var (
	errCSRF       = errors.New("the request does not come from the page")
	errMediaType  = errors.New("the body must be JSON")
	errTooLarge   = errors.New("the body is too large")
	errBadRequest = errors.New("the request makes no sense")
)

// fieldError is a request with a field that cannot be used.
type fieldError struct {
	code, field string
	params      map[string]any
}

// Error implements error.
func (e *fieldError) Error() string { return e.code + ": " + e.field }

func badField(field string) error { return &fieldError{code: "bad_request", field: field} }

// answer is the result of a handler.
type answer struct {
	status   int
	location string
	body     any
}

func ok(body any) answer { return answer{status: http.StatusOK, body: body} }

type errorBody struct {
	Error errorView `json:"error"`
}

type errorView struct {
	Code   string         `json:"code"`
	Field  *string        `json:"field"`
	Params map[string]any `json:"params"`
}

func newErrorView(code, field string, params map[string]any) errorView {
	if params == nil {
		params = map[string]any{}
	}
	return errorView{Code: code, Field: optionalText(field), Params: params}
}

// refuse sends an error that has only a code.
func (s *Server) refuse(w http.ResponseWriter, status int, code string) {
	s.send(w, status, errorBody{newErrorView(code, "", nil)})
}

func (s *Server) write(w http.ResponseWriter, _ *http.Request, result answer) {
	if result.location != "" {
		w.Header().Set("Location", result.location)
	}
	if result.body == nil {
		w.WriteHeader(result.status)
		return
	}
	s.send(w, result.status, result.body)
}

func (s *Server) send(w http.ResponseWriter, status int, body any) {
	data, err := json.Marshal(body)
	if err != nil {
		s.logger.Error("web answer cannot be encoded", "error_type", fmt.Sprintf("%T", err))
		status, data = http.StatusInternalServerError, []byte(`{"error":{"code":"internal","field":null,"params":{}}}`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(append(data, '\n'))
}

// failure is how an error is shown to the page.
type failure struct {
	status int
	view   errorView
}

// fail translates an error of a use case. One that nobody expected is logged
// and shown without its text.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil && errors.Is(err, r.Context().Err()) {
		s.refuse(w, http.StatusServiceUnavailable, "internal") // nobody reads it
		return
	}
	known := s.describe(err)
	if known.view.Code == "internal" {
		s.logError(r, err)
	}
	if wait, ok := known.view.Params["seconds"].(int); ok && known.status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", strconv.Itoa(wait))
	}
	s.send(w, known.status, errorBody{known.view})
}

// describe returns the status and the code of an error.
func (s *Server) describe(err error) failure {
	var (
		field   *fieldError
		tooSoon *app.TooOftenError
		key     *app.KeyFieldError
		unsaved *app.KeysNotSavedError
		channel *app.ChannelFieldError
	)
	switch {
	case errors.As(err, &field):
		status := http.StatusUnprocessableEntity
		if field.code == "bad_request" {
			status = http.StatusBadRequest
		}
		return failure{status, newErrorView(field.code, field.field, field.params)}
	case errors.As(err, &tooSoon):
		return failure{http.StatusTooManyRequests,
			newErrorView("rate_limited", "", map[string]any{"seconds": seconds(tooSoon.Wait)})}
	case errors.As(err, &key):
		return failure{http.StatusUnprocessableEntity, newErrorView(keyCode(key.Err), key.Field+"_key", nil)}
	case errors.As(err, &unsaved):
		return failure{http.StatusInternalServerError, newErrorView("keys_not_saved", "",
			map[string]any{"path": unsaved.Path, "command": s.deps.KeysCommand})}
	case errors.As(err, &channel):
		code, name := channelField(channel)
		return s.describe(&fieldError{code: code, field: name})
	case errors.Is(err, app.ErrQueueLimit):
		return failure{http.StatusConflict,
			newErrorView("queue_limit", "", map[string]any{"limit": s.bounds().QueuedJobs})}
	case errors.Is(err, app.ErrPreviewLimit):
		return failure{http.StatusConflict,
			newErrorView("preview_limit", "", map[string]any{"minutes": int(math.Ceil(s.bounds().PreviewTTL.Minutes()))})}
	case errors.Is(err, app.ErrChannelInterval):
		return failure{http.StatusUnprocessableEntity, newErrorView("channel_interval", "interval_seconds",
			map[string]any{"minutes": int(app.MinUserChannelInterval / time.Minute)})}
	}
	for _, known := range knownErrors() {
		if errors.Is(err, known.err) {
			return failure{known.status, newErrorView(known.code, known.field, nil)}
		}
	}
	return failure{http.StatusInternalServerError, newErrorView("internal", "", nil)}
}

func (s *Server) bounds() app.IntakeLimits { return s.deps.Previews.Intake.Bounds() }

func keyCode(err error) string {
	if errors.Is(err, app.ErrKeysRequired) {
		return "keys_required"
	}
	return "keys_format"
}

// channelField names the input of the form that a setting belongs to.
func channelField(err *app.ChannelFieldError) (code, field string) {
	switch err.Field {
	case app.FieldCollection:
		return "collection_invalid", "collection"
	case app.FieldSections:
		return "channel_sections", "sections"
	case app.FieldCron:
		return "channel_cron", "cron"
	case app.FieldQuiet:
		return "channel_quiet", "quiet_from"
	case app.FieldInterval:
		return "channel_number", "interval_seconds"
	case app.FieldDelay:
		return "channel_number", "delay_seconds"
	case app.FieldDailyVideos, app.FieldDailyBytes:
		return "channel_number", err.Field
	default:
		return "bad_request", err.Field
	}
}

type knownError struct {
	err         error
	status      int
	code, field string
}

// knownErrors lists what a use case may answer. The first match counts.
func knownErrors() []knownError {
	return []knownError{
		{app.ErrNoActor, http.StatusUnauthorized, "login_required", ""},
		{app.ErrLoggedOut, http.StatusUnauthorized, "login_required", ""},
		{domain.ErrWebLoginInvalid, http.StatusUnauthorized, "login_link_invalid", ""},
		{app.ErrAdminOnly, http.StatusForbidden, "admin_only", ""},
		{errCSRF, http.StatusForbidden, "csrf", ""},
		{errMediaType, http.StatusUnsupportedMediaType, "bad_request", ""},
		{errTooLarge, http.StatusRequestEntityTooLarge, "too_large", ""},
		{errBadRequest, http.StatusBadRequest, "bad_request", ""},
		{domain.ErrJobNotFound, http.StatusNotFound, "not_found", ""},
		{domain.ErrChannelNotFound, http.StatusNotFound, "not_found", ""},
		{siteroute.ErrUnknownRoute, http.StatusNotFound, "not_found", ""},
		{app.ErrPreviewUnknown, http.StatusNotFound, "not_found", ""},
		{app.ErrChannelRequestUnknown, http.StatusNotFound, "not_found", ""},
		{app.ErrJobNotRetryable, http.StatusConflict, "job_not_retryable", ""},
		{app.ErrJobNotCancellable, http.StatusConflict, "job_not_cancellable", ""},
		{domain.ErrJobAlreadyQueued, http.StatusConflict, "job_replaced", ""},
		{app.ErrTooManyRequests, http.StatusConflict, "channel_requests", ""},
		{app.ErrPreviewNotReady, http.StatusConflict, "preview_not_ready", ""},
		{app.ErrPreviewBusy, http.StatusConflict, "preview_not_ready", ""},
		{app.ErrPreviewExpired, http.StatusGone, "preview_expired", ""},
		{app.ErrPreviewFinished, http.StatusGone, "preview_expired", ""},
		{app.ErrNoLinks, http.StatusUnprocessableEntity, "links_empty", "text"},
		{app.ErrCollectionRequired, http.StatusUnprocessableEntity, "collection_required", "collection"},
		{app.ErrCollectionInvalid, http.StatusUnprocessableEntity, "collection_invalid", "collection"},
		{app.ErrKeysEnvironment, http.StatusConflict, "keys_environment", ""},
		{domain.ErrArchiveKeys, http.StatusUnprocessableEntity, "keys_rejected", ""},
		{app.ErrNotReady, http.StatusServiceUnavailable, "not_ready", ""},
		{app.ErrChannelLink, http.StatusUnprocessableEntity, "channel_link", "url"},
		{domain.ErrUnsupportedURL, http.StatusUnprocessableEntity, "channel_link", "url"},
	}
}

// requestFailure explains a channel that could not be added in the background.
func (s *Server) requestFailure(err error) errorView {
	for _, known := range []struct {
		err         error
		code, field string
	}{
		{domain.ErrBotCheck, "channel_bot_check", ""},
		{context.DeadlineExceeded, "channel_timeout", ""},
		{context.Canceled, "channel_timeout", ""},
		{domain.ErrLinkNotAllowed, "channel_not_allowed", "url"},
		{domain.ErrUnsafeLink, "channel_unsafe", "url"},
		{domain.ErrInvalidInfo, "channel_unknown", "url"},
		{app.ErrTwitchUnknown, "channel_name_unknown", "url"},
		{domain.ErrCookiesFile, "channel_cookies_file", ""},
		{domain.ErrRouteDown, "channel_route_down", ""},
		{domain.ErrUnavailable, "channel_unknown", "url"},
		{domain.ErrSectionMissing, "channel_unknown", "url"},
		{domain.ErrUnsupportedURL, "channel_link", "url"},
	} {
		if errors.Is(err, known.err) {
			return newErrorView(known.code, known.field, nil)
		}
	}
	return s.describe(err).view
}

// checkBody refuses a body that is no JSON or too large, and bounds the rest.
// A route without a body does not read one.
func checkBody(w http.ResponseWriter, r *http.Request, limit int64) error {
	if limit == 0 {
		return nil
	}
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" {
		return errMediaType
	}
	if r.ContentLength > limit {
		return errTooLarge
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	return nil
}

// read decodes the body. Unknown fields and trailing data are refused.
func (c *call) read(value any) error {
	decoder := json.NewDecoder(c.r.Body)
	decoder.DisallowUnknownFields()
	err := decoder.Decode(value)
	if err == nil {
		if _, more := decoder.Token(); !errors.Is(more, io.EOF) {
			err = errBadRequest
		}
	}
	if err == nil {
		return nil
	}
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		return errTooLarge
	}
	var wrong *json.UnmarshalTypeError
	if errors.As(err, &wrong) && wrong.Field != "" {
		return badField(wrong.Field)
	}
	return errBadRequest // the text of err can contain what was sent
}

// addressRE finds web addresses with everything that may follow the host.
var addressRE = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)(?:[^\s/?#"'<>]*@)?([^\s/?#"'<>]*)[^\s"'<>]*`)

// logError writes down an unexpected error. Addresses are cut after the host,
// because the rest can carry a password or a signature.
func (s *Server) logError(r *http.Request, err error) {
	text := app.CleanText(addressRE.ReplaceAllString(err.Error(), "$1$2/…"), 500)
	s.logger.Error("web request failed", "route", r.Pattern, "error", text)
}

func optionalText(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}

// optionalTime returns nil for the zero time. Fractions of a second would only
// be noise.
func optionalTime(at time.Time) *time.Time {
	if at.IsZero() {
		return nil
	}
	at = at.UTC().Truncate(time.Second)
	return &at
}

// positive returns nil for a number that is not known.
func positive[T int | int64 | float64](value T) *int64 {
	number := int64(value)
	if number <= 0 {
		return nil
	}
	return &number
}

// validID keeps tricks with paths out: only what an ID of the server looks like
// reaches a use case.
func validID(id string) bool { return len(id) == 32 && strings.Trim(id, "0123456789abcdef") == "" }
