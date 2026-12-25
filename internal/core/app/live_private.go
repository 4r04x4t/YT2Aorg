package app

import (
	"context"
	"fmt"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Where the footage goes (ADR-0018)
//
// The first answer of the site decides whether a recording is published or kept
// on the server, and that never changes. A public stream that is closed later
// ends as live_access.go describes: what follows is not published, and it is not
// mixed with public footage either. A stream that was not for everybody at the
// start stays on the server, also when it is opened later. It can be published
// afterwards like every kept item.

// refusal returns why footage captured now may not go where the recording goes,
// or nil when it may.
func (r *liveRun) refusal(info domain.Info, decision access.Decision, err error) error {
	if err != nil {
		return err
	}
	if decision.Action == access.KeepPrivate && r.state.VideoID == "" && r.last == 0 {
		if r.Private == nil {
			return errNoPrivateFolder
		}
		r.keep(info, decision.Audience)
	}
	if decision.Action != access.Publish && r.state.Kept == nil {
		return fmt.Errorf("%w (%s)", domain.ErrMembersOnly, decision.Audience)
	}
	return nil
}

func (r *liveRun) keep(info domain.Info, audience access.Audience) {
	about := access.KeepItem(r.options.Visit.Owner(), r.address(), info, audience, domain.Item{
		Identifier: r.Items.Identifier(info), Metadata: r.Items.Metadata(info, r.options.Collection, r.options.Meta),
	}, r.now())
	r.state.Kept = &about
}

// findKept is for footage of an earlier run whose state is missing. The private
// folder knows whether it was for everybody; what the site says today does not
// count for it.
func (r *liveRun) findKept(ctx context.Context) error {
	if r.Private == nil || r.state.Kept != nil {
		return nil
	}
	r.keep(r.info, access.AudienceOf(r.info.Availability))
	begun, err := r.Private.Recording(*r.state.Kept).Begun(ctx)
	if err != nil {
		return fmt.Errorf("look for a kept recording: %w", err)
	}
	if !begun {
		r.state.Kept = nil
	}
	return nil
}

// useDestination makes the private folder take the place of archive.org for a
// recording that stays on the server.
func (r *liveRun) useDestination() error {
	switch {
	case r.state.Kept == nil || r.recording != nil:
		return nil
	case r.Private == nil:
		return errNoPrivateFolder
	}
	r.recording = r.Private.Recording(*r.state.Kept)
	redirected := *r.LiveArchiver
	redirected.Archive = r.recording
	r.LiveArchiver = &redirected
	return nil
}

// finishKept completes the item in the private folder. The job ends as skipped
// for archive.org, because nothing was sent there.
func (r *liveRun) finishKept(ctx context.Context) Result {
	if err := r.recording.Finish(ctx); err != nil {
		return r.fail(fmt.Errorf("complete the kept recording: %w", err))
	}
	r.recorded = true
	r.result.ItemURL = ""
	return r.fail(domain.ErrKeptPrivate)
}

var _ ports.Archive = ports.PrivateRecording(nil)
