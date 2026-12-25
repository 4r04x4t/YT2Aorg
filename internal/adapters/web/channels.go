package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// maxSeconds bounds a time span; more would not fit a time.Duration.
const maxSeconds = 10 * 366 * 24 * 60 * 60

// channelIDRE is what the ID of a channel looks like.
var channelIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type channelsView struct {
	Channels []channelView `json:"channels"`
	HasMore  bool          `json:"has_more"`
}

type videosView struct {
	Videos  []observedView `json:"videos"`
	HasMore bool           `json:"has_more"`
}

func channelID(c *call) (string, error) {
	id := c.r.PathValue("id")
	if !channelIDRE.MatchString(id) {
		return "", domain.ErrChannelNotFound
	}
	return id, nil
}

func (s *Server) channelView(ctx context.Context, actor app.Actor, channel domain.Channel) (channelView, error) {
	videos, err := s.deps.Channels.VideoStates(ctx, actor, channel)
	if err != nil {
		return channelView{}, err
	}
	return newChannelView(channel, videos), nil
}

func (s *Server) listChannels(c *call) (answer, error) {
	limit, offset, err := page(c.r.URL.Query())
	if err != nil {
		return answer{}, err
	}
	channels, more, err := s.deps.Channels.List(c.r.Context(), c.user.Actor, domain.ChannelPage{Limit: limit, Offset: offset})
	if err != nil {
		return answer{}, err
	}
	view := channelsView{Channels: make([]channelView, len(channels)), HasMore: more}
	for at, channel := range channels {
		if view.Channels[at], err = s.channelView(c.r.Context(), c.user.Actor, channel); err != nil {
			return answer{}, err
		}
	}
	return ok(view), nil
}

func (s *Server) getChannel(c *call) (answer, error) {
	return s.oneChannel(c, s.deps.Channels.Get)
}

func (s *Server) pauseChannel(c *call) (answer, error) {
	return s.oneChannel(c, s.deps.Channels.Pause)
}

func (s *Server) resumeChannel(c *call) (answer, error) {
	return s.oneChannel(c, s.deps.Channels.Resume)
}

func (s *Server) oneChannel(c *call, action func(context.Context, app.Actor, string) (domain.Channel, error)) (answer, error) {
	id, err := channelID(c)
	if err != nil {
		return answer{}, err
	}
	channel, err := action(c.r.Context(), c.user.Actor, id)
	if err != nil {
		return answer{}, err
	}
	view, err := s.channelView(c.r.Context(), c.user.Actor, channel)
	if err != nil {
		return answer{}, err
	}
	return ok(view), nil
}

func (s *Server) deleteChannel(c *call) (answer, error) {
	id, err := channelID(c)
	if err != nil {
		return answer{}, err
	}
	if err := s.deps.Channels.Remove(c.r.Context(), c.user.Actor, id); err != nil {
		return answer{}, err
	}
	return answer{status: http.StatusNoContent}, nil
}

func (s *Server) listVideos(c *call) (answer, error) {
	id, err := channelID(c)
	if err != nil {
		return answer{}, err
	}
	limit, offset, err := page(c.r.URL.Query())
	if err != nil {
		return answer{}, err
	}
	videos, more, err := s.deps.Channels.Videos(c.r.Context(), c.user.Actor, id, domain.ChannelPage{Limit: limit, Offset: offset})
	if err != nil {
		return answer{}, err
	}
	view := videosView{Videos: make([]observedView, len(videos)), HasMore: more}
	for at, video := range videos {
		view.Videos[at] = newObservedView(video)
	}
	return ok(view), nil
}

// optional tells a field that is missing from one that is null.
type optional[T any] struct {
	set, null bool
	value     T
}

// UnmarshalJSON implements json.Unmarshaler.
func (o *optional[T]) UnmarshalJSON(data []byte) error {
	o.set = true
	if bytes.Equal(data, []byte("null")) {
		o.null = true
		return nil
	}
	return json.Unmarshal(data, &o.value)
}

// given reports a field that has a value.
func (o *optional[T]) given() bool { return o.set && !o.null }

// channelSettings are the settings that a form may send. A field that is
// missing changes nothing.
type channelSettings struct {
	Collection      optional[string]   `json:"collection"`
	Auto            optional[bool]     `json:"auto"`
	Sections        optional[[]string] `json:"sections"`
	IntervalSeconds optional[int64]    `json:"interval_seconds"`
	Cron            optional[string]   `json:"cron"`
	QuietFrom       optional[string]   `json:"quiet_from"`
	QuietTo         optional[string]   `json:"quiet_to"`
	DelaySeconds    optional[int64]    `json:"delay_seconds"`
	DailyVideos     optional[int64]    `json:"daily_videos"`
	DailyBytes      optional[int64]    `json:"daily_bytes"`
	Backfill        optional[bool]     `json:"backfill"`
	Chat            optional[string]   `json:"chat"`
	Comments        optional[string]   `json:"comments"`
}

type channelForm struct {
	URL string `json:"url"`
	channelSettings
}

// apply writes the settings that were sent into channel. The use case checks
// their meaning; only what cannot be represented is refused here.
func (f *channelSettings) apply(channel *domain.Channel) error {
	if f.Collection.set {
		if channel.Collection = strings.TrimSpace(f.Collection.value); channel.Collection == "" {
			return app.ErrCollectionRequired
		}
	}
	if f.Auto.given() {
		channel.Auto = f.Auto.value
	}
	options := &channel.Options
	if f.Sections.given() {
		if options.Sections = f.Sections.value; len(options.Sections) == 0 {
			return &fieldError{code: "channel_sections", field: "sections"}
		}
	}
	if err := f.applySchedule(options); err != nil {
		return err
	}
	if f.Backfill.given() {
		options.Backfill = f.Backfill.value
	}
	if f.Chat.given() {
		options.Chat = domain.ChatMode(f.Chat.value)
	}
	if f.Comments.given() {
		options.Comments.Mode = domain.CommentMode(f.Comments.value)
	}
	return f.applyLimits(options)
}

// applySchedule sets the times. An interval replaces a cron schedule and the
// other way round; null changes neither of them.
func (f *channelSettings) applySchedule(options *domain.ChannelOptions) error {
	if f.IntervalSeconds.given() && f.Cron.given() && f.Cron.value != "" {
		return &fieldError{code: "channel_cron", field: "cron"}
	}
	if f.IntervalSeconds.given() {
		interval, err := span("interval_seconds", f.IntervalSeconds.value)
		if err != nil {
			return err
		}
		options.Interval, options.Cron = interval, ""
	}
	if f.Cron.given() && f.Cron.value != "" {
		options.Cron, options.Interval = strings.TrimSpace(f.Cron.value), 0
	}
	if f.QuietFrom.set {
		options.QuietStart = strings.TrimSpace(f.QuietFrom.value)
	}
	if f.QuietTo.set {
		options.QuietEnd = strings.TrimSpace(f.QuietTo.value)
	}
	return nil
}

func (f *channelSettings) applyLimits(options *domain.ChannelOptions) error {
	if f.DelaySeconds.given() {
		delay, err := span("delay_seconds", f.DelaySeconds.value)
		if err != nil {
			return err
		}
		options.Delay = delay
	}
	if f.DailyVideos.given() {
		if f.DailyVideos.value < 0 || f.DailyVideos.value > 1_000_000 {
			return &fieldError{code: "channel_number", field: "daily_videos"}
		}
		options.DailyVideos = int(f.DailyVideos.value)
	}
	if f.DailyBytes.given() {
		options.DailyBytes = f.DailyBytes.value
	}
	return nil
}

func span(field string, seconds int64) (time.Duration, error) {
	if seconds < 0 || seconds > maxSeconds {
		return 0, &fieldError{code: "channel_number", field: field}
	}
	return time.Duration(seconds) * time.Second, nil
}

func (s *Server) patchChannel(c *call) (answer, error) {
	id, err := channelID(c)
	if err != nil {
		return answer{}, err
	}
	var form channelSettings
	if err := c.read(&form); err != nil {
		return answer{}, err
	}
	channel, err := s.deps.Channels.Change(c.r.Context(), c.user.Actor, id, form.apply)
	if err != nil {
		return answer{}, err
	}
	view, err := s.channelView(c.r.Context(), c.user.Actor, channel)
	if err != nil {
		return answer{}, err
	}
	return ok(view), nil
}

func (s *Server) postChannelRequest(c *call) (answer, error) {
	var form channelForm
	if err := c.read(&form); err != nil {
		return answer{}, err
	}
	channel := domain.Channel{Auto: true}
	if err := form.apply(&channel); err != nil {
		return answer{}, err
	}
	if channel.Collection == "" {
		return answer{}, app.ErrCollectionRequired
	}
	request, err := s.deps.ChannelRequests.Start(c.user.Actor, app.ChannelAdd{
		URL: strings.TrimSpace(form.URL), Collection: channel.Collection, Options: channel.Options, Auto: channel.Auto,
	})
	if err != nil {
		return answer{}, err
	}
	view, err := s.channelRequestView(c.r.Context(), c.user.Actor, request)
	if err != nil {
		return answer{}, err
	}
	return answer{status: http.StatusAccepted, location: "/api/v1/channel-requests/" + request.ID, body: view}, nil
}

func (s *Server) getChannelRequest(c *call) (answer, error) {
	id := c.r.PathValue("id")
	if !validID(id) {
		return answer{}, app.ErrChannelRequestUnknown
	}
	request, err := s.deps.ChannelRequests.Get(c.user.Actor, id)
	if err != nil {
		return answer{}, err
	}
	view, err := s.channelRequestView(c.r.Context(), c.user.Actor, request)
	if err != nil {
		return answer{}, err
	}
	return ok(view), nil
}

func (s *Server) channelRequestView(ctx context.Context, actor app.Actor, request app.ChannelRequest) (channelRequestView, error) {
	view := channelRequestView{ID: request.ID, State: request.State, Created: request.Created}
	if request.Err != nil {
		problem := s.requestFailure(request.Err)
		view.Error = &problem
	}
	if request.Channel != nil {
		channel, err := s.channelView(ctx, actor, *request.Channel)
		if err != nil && !errors.Is(err, domain.ErrChannelNotFound) {
			return channelRequestView{}, err
		}
		if err == nil {
			view.Channel = &channel
		}
	}
	return view, nil
}
