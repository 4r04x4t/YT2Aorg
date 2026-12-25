package access

import (
	"context"
	"errors"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Notes about what a job would run into. The messages are access.note.<note>;
// NoteNone has none.
const (
	NoteNone = ""
	// NoteSkip means that the video is not for everybody and is skipped.
	NoteSkip = "skip"
	// NoteKeep means that it is kept on the server and not published.
	NoteKeep = "keep"
	// NoteSession is followed by the kind of session that is missing; see
	// domain.SessionNeededError.Kind.
	NoteSession = "session_"
)

// Notes lists every note but NoteNone.
func Notes() []string {
	return []string{
		NoteSkip, NoteKeep, NoteSession + "age", NoteSession + "login", NoteSession + "member",
		NoteSession + "rests", NoteSession + "unreadable",
	}
}

// Foresee says for a preview what a job for a video will do, without asking the
// site. info is its metadata and refusal the error of the lookup; one of them is
// empty. A refusal that has nothing to do with access gives NoteNone.
func (g *Guard) Foresee(
	ctx context.Context,
	visitor Visitor,
	link string,
	fetch domain.FetchOptions,
	info domain.Info,
	refusal error,
) (string, error) {
	visit := g.Visit(visitor)
	state, release := visit.state(link)
	defer release()
	refused, isRefusal := ContentOfError(refusal)
	if refusal != nil && !isRefusal {
		return NoteNone, nil
	}
	state.content = state.content.Then(ContentOf(link, info)).Then(refused)
	rules, err := visit.guard.rules(ctx)
	if err != nil {
		return NoteNone, err
	}
	ruling := RulingFor(rules, state.content)
	restricted := state.content.Audience.Restricted()
	if restricted && ruling.Mode == domain.MembersSkip && !MayMatter(rules, state.content) {
		return NoteSkip, nil
	}
	if fetch.CookiesFile == "" || refusal != nil {
		if note, err := visit.foreseeLogin(ctx, state); err != nil || note != NoteNone {
			return note, err
		}
	}
	if restricted && !ruling.Confirmed {
		return NoteKeep, nil
	}
	return NoteNone, nil
}

// foreseeLogin tells which login is missing for a video, or NoteNone.
func (v *Visit) foreseeLogin(ctx context.Context, state *linkState) (string, error) {
	need := state.content.need()
	if !need.Member && !need.AgeVerified && state.content.Audience != LoginOnly {
		return NoteNone, nil
	}
	var missing *domain.SessionNeededError
	err := v.another(ctx, state, need, nil)
	if errors.As(err, &missing) {
		return NoteSession + missing.Kind(), nil
	}
	return NoteNone, err
}
