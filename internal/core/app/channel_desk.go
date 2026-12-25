package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// MinUserChannelInterval keeps one user from making the server ask a site
	// all the time. Administrators may choose any schedule.
	MinUserChannelInterval = 5 * time.Minute
	// channelLookupFactor stretches the lookup timeout of links: finding the
	// permanent ID behind a handle may list every video of a large channel. It
	// does not apply when there is only one lookup for channels and links.
	channelLookupFactor = 10
)

// ErrChannelInterval reports a schedule that only an administrator may use.
var ErrChannelInterval = errors.New("channels of a user are not checked that often")

// Channel settings that a ChannelFieldError can name.
const (
	FieldCollection  = "collection"
	FieldSections    = "sections"
	FieldInterval    = "interval"
	FieldCron        = "cron"
	FieldQuiet       = "quiet"
	FieldDelay       = "delay"
	FieldDailyVideos = "daily_videos"
	FieldDailyBytes  = "daily_bytes"
	FieldChat        = "chat"
	FieldComments    = "comments"
)

// ChannelFieldError names the channel setting that cannot be used. errors.Is
// finds ErrInvalidChannelPolicy.
type ChannelFieldError struct {
	Field string
	Err   error
}

// Error implements error.
func (e *ChannelFieldError) Error() string {
	return fmt.Sprintf("%v: %v", ErrInvalidChannelPolicy, e.Err)
}

// Unwrap returns the cause.
func (e *ChannelFieldError) Unwrap() []error { return []error{ErrInvalidChannelPolicy, e.Err} }

func fieldError(field string, err error) error {
	if err == nil {
		return nil
	}
	return &ChannelFieldError{Field: field, Err: err}
}

// CheckChannelPolicy reports settings that cannot be used, before the channel behind
// input is looked up.
func CheckChannelPolicy(input ChannelAdd) error {
	check := validChannelPolicy
	if _, onTwitch := twitchChannelLink(input.URL); onTwitch {
		check = validTwitchPolicy
	}
	_, err := check(input.Options, input.Collection)
	return err
}

// ChannelDesk is how people manage the watched channels. It applies the
// ownership rule and the limits that ordinary links have.
type ChannelDesk struct {
	Manager *ChannelManager
	Intake  *Intake
	// OnChange, when set, is called after every change.
	OnChange func()
}

// Add registers a channel within the limits that ordinary links have: the same
// address policy and the same number of lookups at once. Of these, channels that
// need a long lookup use one at a time, so that links are still answered
// meanwhile. A source that is already watched is returned unchanged with
// ports.ErrChannelExists; the channel is empty when it belongs to someone else.
func (d *ChannelDesk) Add(ctx context.Context, actor Actor, input ChannelAdd) (domain.Channel, error) {
	if err := actor.check(); err != nil {
		return domain.Channel{}, err
	}
	if tooFrequent(actor, input.Options) {
		return domain.Channel{}, ErrChannelInterval
	}
	target, err := links.Parse(input.URL)
	if err != nil {
		return domain.Channel{}, err
	}
	input.UserID = actor.UserID()
	channel, err := d.lookUp(ctx, actor, target, input)
	if errors.Is(err, ports.ErrChannelExists) && !actor.MayManage(channel.UserID) {
		return domain.Channel{}, err
	}
	if err == nil {
		d.changed()
	}
	return channel, err
}

func (d *ChannelDesk) lookUp(ctx context.Context, actor Actor, target links.Target, input ChannelAdd) (domain.Channel, error) {
	needsLookup := target.Kind == links.KindChannel && target.ChannelID == ""
	_, onTwitch := twitchChannelLink(input.URL)
	if (needsLookup || onTwitch) && !d.Intake.Ready() {
		return domain.Channel{}, ErrNotReady
	}
	bounds := d.Intake.Bounds()
	checkCtx, cancelCheck := context.WithTimeout(ctx, bounds.LookupTimeout)
	defer cancelCheck()
	if needsLookup {
		release, err := d.Manager.ReserveLookup(checkCtx)
		if err != nil {
			return domain.Channel{}, err
		}
		defer release()
	}
	release, err := d.Intake.ReserveLookup(checkCtx)
	if err != nil {
		return domain.Channel{}, err
	}
	defer release()
	if err := d.Intake.checkLink(checkCtx, actor, target.Canonical); err != nil {
		return domain.Channel{}, err
	}
	limit := bounds.LookupTimeout
	if bounds.Lookups > 1 {
		limit *= channelLookupFactor
	}
	addCtx, cancelAdd := context.WithTimeout(ctx, limit)
	defer cancelAdd()
	return d.Manager.Add(addCtx, input)
}

// tooFrequent reports a schedule that only an administrator may use. Settings
// that cannot be read are refused later, with their own message.
func tooFrequent(actor Actor, options domain.ChannelOptions) bool {
	shortest, err := ShortestCheckInterval(options)
	return !actor.Admin() && err == nil && shortest > 0 && shortest < MinUserChannelInterval
}

// Get returns a channel the actor may see.
func (d *ChannelDesk) Get(ctx context.Context, actor Actor, id string) (domain.Channel, error) {
	if err := actor.check(); err != nil {
		return domain.Channel{}, err
	}
	channel, err := d.Manager.Get(ctx, id)
	if err != nil {
		return domain.Channel{}, err
	}
	if !actor.MayManage(channel.UserID) {
		return domain.Channel{}, domain.ErrChannelNotFound
	}
	return channel, nil
}

// List returns one page of the channels the actor may see; more tells that
// there are others.
func (d *ChannelDesk) List(ctx context.Context, actor Actor, page domain.ChannelPage) (channels []domain.Channel, more bool, err error) {
	if err := actor.check(); err != nil {
		return nil, false, err
	}
	filter := domain.ChannelFilter{}
	if !actor.Admin() {
		filter.UserID = actor.UserID()
	}
	channels, err = d.Manager.List(ctx, filter, domain.ChannelPage{Limit: oneMore(page.Limit), Offset: page.Offset})
	if err != nil {
		return nil, false, err
	}
	if len(channels) > page.Limit {
		return channels[:page.Limit], true, nil
	}
	return channels, false, nil
}

// VideoStates counts the videos of a channel the actor may see.
func (d *ChannelDesk) VideoStates(ctx context.Context, actor Actor, channel domain.Channel) (ChannelVideoStates, error) {
	if !actor.MayManage(channel.UserID) {
		return ChannelVideoStates{}, domain.ErrChannelNotFound
	}
	return d.Manager.VideoStates(ctx, channel.ID)
}

// Videos returns what was observed at a channel, the latest change first.
func (d *ChannelDesk) Videos(ctx context.Context, actor Actor, id string, page domain.ChannelPage) (videos []domain.ChannelObservation, more bool, err error) {
	channel, err := d.Get(ctx, actor, id)
	if err != nil {
		return nil, false, err
	}
	videos, err = d.Manager.Channels.ListObservations(ctx, channel.ID,
		domain.ChannelPage{Limit: oneMore(page.Limit), Offset: page.Offset})
	if err != nil {
		return nil, false, err
	}
	if more = len(videos) > page.Limit; more {
		videos = videos[:page.Limit]
	}
	return videos, more, d.addJobs(ctx, videos)
}

// addJobs notes what became of the videos that have a job.
func (d *ChannelDesk) addJobs(ctx context.Context, videos []domain.ChannelObservation) error {
	reader, ok := d.Intake.Store.(ports.JobStateReader)
	if !ok {
		return nil
	}
	addresses := make([]string, len(videos))
	for at, video := range videos {
		addresses[at] = video.URL
		if canonical, ok := links.SingleVideo(video.URL); ok {
			addresses[at] = canonical
		}
	}
	states, err := reader.JobStates(ctx, addresses)
	for at, address := range addresses {
		videos[at].Job = states[address]
	}
	return err
}

// Change applies change to the settings of a channel. An error of change is
// returned as it is.
func (d *ChannelDesk) Change(ctx context.Context, actor Actor, id string, change func(*domain.Channel) error) (domain.Channel, error) {
	channel, err := d.Get(ctx, actor, id)
	if err != nil {
		return domain.Channel{}, err
	}
	before := channel.Options
	if err := change(&channel); err != nil {
		return domain.Channel{}, err
	}
	changed := channel.Options.Interval != before.Interval || channel.Options.Cron != before.Cron
	if changed && tooFrequent(actor, channel.Options) {
		return domain.Channel{}, ErrChannelInterval
	}
	if err := d.Manager.Update(ctx, channel); err != nil {
		return domain.Channel{}, err
	}
	return d.after(ctx, channel), nil
}

// Pause stops the automatic checks of a channel.
func (d *ChannelDesk) Pause(ctx context.Context, actor Actor, id string) (domain.Channel, error) {
	return d.apply(ctx, actor, id, d.Manager.Pause)
}

// Resume starts the automatic checks again.
func (d *ChannelDesk) Resume(ctx context.Context, actor Actor, id string) (domain.Channel, error) {
	return d.apply(ctx, actor, id, d.Manager.Resume)
}

// Remove ends the watch and forgets what was observed.
func (d *ChannelDesk) Remove(ctx context.Context, actor Actor, id string) error {
	channel, err := d.Get(ctx, actor, id)
	if err != nil {
		return err
	}
	if err := d.Manager.Remove(ctx, channel.ID); err != nil {
		return err
	}
	d.changed()
	return nil
}

func (d *ChannelDesk) apply(ctx context.Context, actor Actor, id string, action func(context.Context, string) error) (domain.Channel, error) {
	channel, err := d.Get(ctx, actor, id)
	if err != nil {
		return domain.Channel{}, err
	}
	if err := action(ctx, channel.ID); err != nil {
		return domain.Channel{}, err
	}
	return d.after(ctx, channel), nil
}

// after reads a channel again that was just changed. The change is done, so a
// failing read must not look like a failed change.
func (d *ChannelDesk) after(ctx context.Context, before domain.Channel) domain.Channel {
	d.changed()
	channel, err := d.Manager.Get(ctx, before.ID)
	if err != nil {
		return before
	}
	return channel
}

func (d *ChannelDesk) changed() {
	if d.OnChange != nil {
		d.OnChange()
	}
}
