package access

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// maxSessions is how many sessions are tried for one video at most.
	maxSessions = 3
	// wallTime is how long requests start with a session after the site has asked
	// one without a login for a proof.
	wallTime = time.Hour
	// restTime is how long a session rests after its first bot check or refusal in
	// a row. It doubles with every further one.
	restTime    = time.Hour
	maxRestTime = 24 * time.Hour
)

// Guard applies the policy to requests. One Guard serves all users and jobs of a
// process. A nil Guard has no sessions and no choices, so it archives what is
// open and skips the rest.
type Guard struct {
	Sessions ports.SessionStore
	Rules    ports.MembersRuleStore
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
	// OnErr, when set, receives problems with the notes about a session. They do
	// not concern the video.
	OnErr func(error)

	mu     sync.Mutex
	walled map[wall]time.Time
}

// wall is a site that wants a proof from requests without a login.
type wall struct {
	owner domain.Owner
	site  string
}

// Visitor says on whose behalf videos are requested, and what earlier attempts
// of the same job have done.
type Visitor struct {
	Owner domain.Owner
	// Source is the ID of the watched channel that led to the video.
	Source string
	// Session is the ID of the session that the last attempt used.
	Session string
	// BotChecked says that a bot check was already answered with a session. That
	// happens once per job.
	BotChecked bool
	// Seen is what earlier attempts have learned about the video.
	Seen Seen
}

// Seen is the strictest that a site has said about who may see a video. The site
// may say it only once, when it refuses a request without a login, so it must
// not be forgotten.
type Seen struct {
	// Audience is in yt-dlp's words; "" when nothing was said against publishing.
	Audience string
	AgeLimit int
}

// Trace is what the next attempt of a job must know. It holds no secret.
type Trace struct {
	Session    string
	BotChecked bool
	Seen       Seen
}

// Visit returns a visit, which covers the requests of one run.
func (g *Guard) Visit(visitor Visitor) *Visit {
	if g == nil {
		g = &Guard{}
	}
	return &Visit{
		guard: g, visitor: visitor, links: map[string]*linkState{}, noted: map[string]bool{}, seen: visitor.Seen,
	}
}

// Owner returns the user on whose behalf the requests are made.
func (v *Visit) Owner() domain.Owner { return v.visitor.Owner }

// Visit makes the requests of one run. Several goroutines may use it. Requests
// for the same link wait for each other, as a list can name one video twice. So
// the functions that are passed to Look and Do must not use the visit.
type Visit struct {
	guard   *Guard
	visitor Visitor

	mu    sync.Mutex
	links map[string]*linkState
	noted map[string]bool
	// last is the session that was used last.
	last domain.Session
	// botChecked says that a bot check was answered with a session.
	botChecked bool
	// seen is about the video that was asked for last. asked says that there was a
	// request at all.
	seen  Seen
	asked bool
}

// linkState is what is known about the video behind a link.
type linkState struct {
	busy    *sync.Mutex // guards the rest
	content Content
	session domain.Session // the one in use; no ID while there is none
	tried   []string
	resumed bool
	// nameless is the bot check that a request without a login has met.
	nameless error
	// turnedAway says that a request without a login was refused just now, so that
	// content tells who may see the video.
	turnedAway bool
	// unreadable counts the tried sessions that could not be opened.
	unreadable int
	// captured says that an earlier attempt has the video, so that no login is
	// missing for it.
	captured bool
}

// Outcome is a video that may be archived, and the options that reached it.
type Outcome struct {
	Info     domain.Info
	Fetch    domain.FetchOptions
	Decision Decision
}

// Look asks for the metadata of the video behind link and decides about it. When
// the site refuses the request, or the policy wants another account, it asks
// again with a session of the visitor that fits. When it shows the video and does
// not say who may see it, it is asked once more: without the login, or with a
// login for members when the first request had none. An error says why the video is not archived now; without one the decision
// is Publish or KeepPrivate. When the answers of the site were enough to decide,
// Info is set together with the error.
func (v *Visit) Look(
	ctx context.Context,
	link string,
	fetch domain.FetchOptions,
	probe prober,
) (Outcome, error) {
	var out Outcome
	state, release := v.state(link)
	defer release()
	defer func() { state.turnedAway = false }() // a live stream may be closed later
	var unclear error
	if state.content.Audience == Unclear {
		state.content.Audience = Unstated // the site may give a clear answer now
	}
	fetch, err := v.do(ctx, state, fetch, func(ctx context.Context, fetch *domain.FetchOptions) error {
		out, unclear = Outcome{}, nil // an earlier answer says nothing about this request
		info, err := probe(ctx, link, *fetch)
		if err != nil {
			return err
		}
		if AudienceOf(info.Availability) == Unstated && !state.turnedAway && !state.content.closed() {
			ask := v.askMember
			if withLogin(*fetch) {
				ask = v.compare
			}
			if unclear, err = ask(ctx, state, link, fetch, &info, probe); err != nil {
				return err
			}
		}
		if !withLogin(*fetch) && !state.content.closed() {
			// Everybody can see this. A login wall or an age check that an earlier
			// request has met is gone.
			state.content.Audience, state.content.AgeLimit = Open, 0
		}
		out.Info = info
		if out.Decision, err = v.judge(ctx, state, link, *fetch, info); err != nil {
			return err
		}
		if out.Decision.Action == Wait {
			return out.Decision.Err(state.content.Site)
		}
		return nil
	})
	out.Fetch = fetch
	if err != nil {
		return out, err
	}
	if out.Decision.Action == Skip {
		v.forget(state)
		if unclear != nil {
			out.Info = domain.Info{}
			return out, unclear
		}
	}
	return out, out.Decision.Err(state.content.Site)
}

func withLogin(fetch domain.FetchOptions) bool {
	return !fetch.Session.IsZero() || fetch.CookiesFile != ""
}

// compare finds out who may see a video that the site has shown to a login
// without saying for whom it is. The answer to a request without a login tells:
// everybody, when it is the same video, or only some, when it is a refusal.
//
// A video that everybody can see is archived without the session; fetch and info
// then describe the request without it. unclear is set when there was no answer
// that tells anything; the video then counts as closed.
func (v *Visit) compare(
	ctx context.Context,
	state *linkState,
	link string,
	fetch *domain.FetchOptions,
	info *domain.Info,
	probe prober,
) (unclear, err error) {
	plain := *fetch
	plain.Session, plain.CookiesFile = domain.SessionRef{}, ""
	var shown domain.Info
	answer := state.nameless // a site that has just asked for a proof is not asked again
	if answer == nil {
		shown, answer = probe(ctx, link, plain)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	refusal, refused := ContentOfError(answer)
	state.content.Audience = Unstated
	alike := unknown
	if answer == nil {
		alike = likenessOf(*info, shown)
	}
	switch {
	case alike == same:
		state.content.Audience = Open
		if state.session.ID != "" {
			v.worked(ctx, state)
			v.forget(state)
			*fetch, *info = plain, shown
		}
	case alike == different: // others get less, such as a preview
		state.content = state.content.Then(Content{Audience: Members})
	case answer == nil:
		state.content.Audience = Unclear
		return unclearBecause(errNotTheSame), nil
	case refused:
		state.content, state.turnedAway = state.content.Then(refusal), true
	case errors.Is(answer, domain.ErrUnavailable):
		state.content = state.content.Then(Content{Audience: Private})
	default:
		state.content.Audience = Unclear
		if errors.Is(answer, domain.ErrBotCheck) && fetch.CookiesFile == "" {
			return answer, nil // the queue pauses the site, as after every bot check
		}
		// The text is enough. A bot check that only requests without the configured
		// cookies meet is no reason to pause those with them.
		return unclearBecause(answer), nil
	}
	return nil, nil
}

func unclearBecause(answer error) error {
	return fmt.Errorf("%w; without it: %v", domain.ErrAccessUnclear, answer)
}

// Settle decides about the metadata that came with the download. It asks the
// site nothing. The strictest thing to know is what the site said last.
func (v *Visit) Settle(ctx context.Context, link string, fetch domain.FetchOptions, info domain.Info) (Decision, error) {
	state, release := v.state(link)
	defer release()
	defer v.remember(state)
	decision, err := v.judge(ctx, state, link, fetch, info)
	if err != nil {
		return Decision{}, err
	}
	return decision, decision.Err(state.content.Site)
}

// Recall decides about a video that an earlier attempt has captured. It asks the site
// nothing, which may have deleted the video since: info is what it said then. The
// video was reached, so no login is missing. For whom it was still counts, and so do
// the choices as they are now. The options in the outcome name the login of that
// attempt when the video was not for everybody and something is still to be fetched.
func (v *Visit) Recall(ctx context.Context, link string, fetch domain.FetchOptions, info domain.Info) (Outcome, error) {
	state, release := v.state(link)
	defer release()
	defer v.remember(state)
	state.captured = true
	out := Outcome{Info: info, Fetch: fetch}
	var err error
	if out.Decision, err = v.judge(ctx, state, link, fetch, info); err != nil {
		return out, err
	}
	if state.content.Audience.Restricted() {
		out.Fetch = v.begin(ctx, state, fetch)
	}
	return out, out.Decision.Err(state.content.Site)
}

// Do runs a request that yields no metadata, such as a listing, and repeats it
// with a session when that can help. It returns the options that worked.
func (v *Visit) Do(
	ctx context.Context,
	link string,
	fetch domain.FetchOptions,
	call func(context.Context, domain.FetchOptions) error,
) (domain.FetchOptions, error) {
	state, release := v.state(link)
	defer release()
	return v.do(ctx, state, fetch, func(ctx context.Context, fetch *domain.FetchOptions) error {
		return call(ctx, *fetch)
	})
}

// do repeats call until it succeeds or nothing more can help. call may change the
// options to those that really worked.
func (v *Visit) do(
	ctx context.Context,
	state *linkState,
	given domain.FetchOptions,
	call func(context.Context, *domain.FetchOptions) error,
) (domain.FetchOptions, error) {
	defer v.remember(state)
	fetch := v.begin(ctx, state, given)
	for {
		err := call(ctx, &fetch)
		if err == nil {
			v.worked(ctx, state)
			return fetch, nil
		}
		if ctx.Err() != nil {
			return fetch, err
		}
		if err = v.next(ctx, state, fetch, err); err != nil {
			return fetch, err
		}
		fetch = withSession(given, state.session)
	}
}

// Follow says that one link leads to the same video as another, so that its
// requests begin with the session that reached the first.
func (v *Visit) Follow(from, to string) {
	if from == to {
		return
	}
	state, release := v.state(from)
	followed := *state
	followed.busy, followed.tried = &sync.Mutex{}, slices.Clone(state.tried)
	release()
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, known := v.links[to]; !known {
		v.links[to] = &followed
	}
}

// Trace returns what the next attempt of a job must know. It is meant for a
// visit to one video, after its last request. A visit without a request has
// learned nothing, so what the visitor knew before still holds.
func (v *Visit) Trace() Trace {
	if v == nil {
		return Trace{}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	trace := Trace{BotChecked: v.visitor.BotChecked || v.botChecked, Seen: v.seen}
	switch {
	case !v.asked:
		trace.Session = v.visitor.Session
	case v.last.Health.Usable(v.guard.now()):
		trace.Session = v.last.ID
	}
	return trace
}

// Failed says that a request which was made outside of the visit, such as the
// download, ended with err. A session that met a bot check there rests, too.
func (v *Visit) Failed(ctx context.Context, link string, err error) {
	state, release := v.state(link)
	defer release()
	if state.session.ID != "" && errors.Is(err, domain.ErrBotCheck) {
		v.rest(ctx, state, domain.SessionRests)
	}
}

// state waits until nobody else uses what is known about a link. release must be
// called after the last use of state.
func (v *Visit) state(link string) (state *linkState, release func()) {
	v.mu.Lock()
	state, known := v.links[link]
	if !known {
		state = &linkState{busy: &sync.Mutex{}, content: Content{
			Site: siteOf(link), Source: v.visitor.Source, AgeLimit: v.visitor.Seen.AgeLimit,
			Audience: AudienceOf(v.visitor.Seen.Audience),
		}}
		v.links[link] = state
	}
	v.mu.Unlock()
	state.busy.Lock()
	return state, state.busy.Unlock
}

// begin chooses how the first request is made: as the last successful one for
// this video, and otherwise without a stored session, unless the site has just
// asked such requests for a proof.
func (v *Visit) begin(ctx context.Context, state *linkState, fetch domain.FetchOptions) domain.FetchOptions {
	if state.session.ID != "" {
		return withSession(fetch, state.session)
	}
	resume := v.visitor.Session != "" && !state.resumed
	state.resumed = true
	if !resume && (fetch.CookiesFile != "" || !v.guard.isWalled(v.visitor.Owner, state.content.Site)) {
		return fetch
	}
	session, found, err := v.choose(ctx, state, domain.SessionNeed{Channel: state.content.channelOrSource()})
	if err != nil {
		v.guard.report(err)
	}
	if !found || resume && session.ID != v.visitor.Session {
		return fetch
	}
	v.take(state, session)
	return withSession(fetch, session)
}

// next prepares another request after err, or returns why there is none.
func (v *Visit) next(ctx context.Context, state *linkState, fetch domain.FetchOptions, err error) error {
	if errors.Is(err, domain.ErrBotCheck) {
		return v.afterBotCheck(ctx, state, fetch, err)
	}
	if errors.Is(err, ErrSecretKey) && state.session.ID != "" {
		return v.unreadable(ctx, state)
	}
	if errors.Is(err, domain.ErrLoginUnused) {
		v.forget(state) // no session changes this answer, and it is not to blame
		return err
	}
	var wanted *domain.SessionNeededError
	if errors.As(err, &wanted) {
		return v.another(ctx, state, wanted.Need, wanted.Cause)
	}
	refusal, refused := ContentOfError(err)
	if !refused {
		return err
	}
	state.content = state.content.Then(refusal)
	state.turnedAway = state.turnedAway || !withLogin(fetch)
	need := state.content.need()
	if state.session.ID != "" {
		v.refused(ctx, state, refusal)
	}
	if need.Member {
		rules, rulesErr := v.guard.rules(ctx)
		if rulesErr != nil {
			return rulesErr
		}
		if !MayMatter(rules, state.content) {
			return err
		}
	}
	return v.another(ctx, state, need, err)
}

// afterBotCheck answers a bot check with a session: once per job, and only when
// the request that met it had no login. A second one ends the run, so that the
// queue pauses the site.
func (v *Visit) afterBotCheck(ctx context.Context, state *linkState, fetch domain.FetchOptions, err error) error {
	if state.session.ID != "" {
		v.rest(ctx, state, domain.SessionRests)
		return err
	}
	if fetch.CookiesFile != "" || state.nameless != nil || v.visitor.BotChecked {
		return err
	}
	session, found, storeErr := v.choose(ctx, state, domain.SessionNeed{Channel: state.content.channelOrSource()})
	if storeErr != nil || !found {
		return errors.Join(err, storeErr)
	}
	state.nameless = err
	v.mu.Lock()
	v.botChecked = true
	v.mu.Unlock()
	v.guard.setWalled(v.visitor.Owner, state.content.Site)
	v.take(state, session)
	return nil
}

// unreadable puts a session aside that cannot be opened with the secret key of
// the server. No request was made with it, so it changes nothing else. The key
// may come back, so nothing is noted about the session.
func (v *Visit) unreadable(ctx context.Context, state *linkState) error {
	v.forget(state)
	state.unreadable++
	need := state.content.need()
	switch {
	case need.Member, need.AgeVerified, state.content.Audience == LoginOnly:
		return v.another(ctx, state, need, needCause(need))
	case state.nameless == nil:
		return nil // nothing is known that a request without a login could not get
	}
	session, found, err := v.choose(ctx, state, domain.SessionNeed{Channel: state.content.channelOrSource()})
	if err != nil || !found {
		v.mu.Lock()
		v.botChecked = false // the bot check was never answered
		v.mu.Unlock()
		return errors.Join(state.nameless, err)
	}
	v.take(state, session)
	return nil
}

// another takes the next session that offers what is needed.
func (v *Visit) another(ctx context.Context, state *linkState, need domain.SessionNeed, cause error) error {
	// A session for certain channels fits best when the video was found in one of
	// them; then one for which nobody knows.
	needs := []domain.SessionNeed{need, need}
	needs[0].Channel = first(need.Channel, state.content.Source)
	for _, need := range needs {
		if len(state.tried)-state.unreadable >= maxSessions {
			break
		}
		session, found, err := v.choose(ctx, state, need)
		if err != nil {
			return err
		}
		if found {
			v.take(state, session)
			return nil
		}
	}
	missing := &domain.SessionNeededError{Site: state.content.Site, Need: need, Cause: cause, Unreadable: state.unreadable > 0}
	for _, need := range needs {
		session, found, err := v.pick(ctx, state, need, Resting)
		if err != nil {
			return err
		}
		if found {
			missing.Login, missing.RestsUntil = session.Name, session.Health.RestUntil
			break
		}
	}
	return missing
}

func (v *Visit) choose(ctx context.Context, state *linkState, need domain.SessionNeed) (domain.Session, bool, error) {
	return v.pick(ctx, state, need, Choose)
}

func (v *Visit) pick(
	ctx context.Context,
	state *linkState,
	need domain.SessionNeed,
	choice func([]domain.Session, Wish, time.Time) (domain.Session, bool),
) (domain.Session, bool, error) {
	if _, known := v.visitor.Owner.ID(); v.guard.Sessions == nil || !known || state.content.Site == "" {
		return domain.Session{}, false, nil
	}
	sessions, err := v.guard.Sessions.ListSessions(ctx, v.visitor.Owner)
	if err != nil {
		return domain.Session{}, false, fmt.Errorf("choose a login session: %w", err)
	}
	session, found := choice(sessions, Wish{
		Owner: v.visitor.Owner, Site: state.content.Site, Need: need,
		Prefer: v.visitor.Session, Avoid: state.tried,
	}, v.guard.now())
	return session, found, nil
}

func (v *Visit) take(state *linkState, session domain.Session) {
	state.session = session
	state.tried = append(state.tried, session.ID)
	v.mu.Lock()
	defer v.mu.Unlock()
	v.last = session
}

// forget ends the use of the session for a video, so that the next attempt does
// not begin with it either.
func (v *Visit) forget(state *linkState) {
	state.session = domain.Session{}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.last = domain.Session{}
}

// remember keeps what is known about the video for the next attempt. That nothing
// is clear is not worth keeping: the next attempt asks again.
func (v *Visit) remember(state *linkState) {
	seen := Seen{AgeLimit: state.content.AgeLimit}
	if state.content.closed() {
		seen.Audience = state.content.Audience.String()
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.seen, v.asked = seen, true
}

// judge applies the policy to metadata.
func (v *Visit) judge(
	ctx context.Context,
	state *linkState,
	link string,
	fetch domain.FetchOptions,
	info domain.Info,
) (Decision, error) {
	state.content = state.content.Then(ContentOf(link, info))
	var use Use
	switch {
	case state.captured:
		use = Everything()
	case state.session.ID != "" && fetch.Session == state.session.Ref():
		use = useOf(state.session, state.content.Channel)
	case fetch.Session.IsZero() && fetch.CookiesFile != "":
		use = Everything()
	}
	var ruling Ruling
	if state.content.Audience.Restricted() {
		rules, err := v.guard.rules(ctx)
		if err != nil {
			return Decision{}, err
		}
		ruling = RulingFor(rules, state.content)
	}
	return Decide(state.content, use, ruling), nil
}

// worked notes that the site accepted the session.
func (v *Visit) worked(ctx context.Context, state *linkState) {
	id := state.session.ID
	v.mu.Lock()
	known := id == "" || v.noted[id]
	v.noted[id] = true
	v.mu.Unlock()
	if !known {
		v.note(ctx, state, domain.SessionHealth{}, v.guard.now())
	}
}

// rest spares a session that met a bot check or was refused.
func (v *Visit) rest(ctx context.Context, state *linkState, problem string) {
	failures := state.session.Health.Failures + 1
	pause := restTime
	for range min(failures-1, 8) {
		pause = min(2*pause, maxRestTime)
	}
	v.note(ctx, state, domain.SessionHealth{
		Problem: problem, Failures: failures, RestUntil: v.guard.now().Add(pause),
	}, time.Time{})
}

// refused notes that a session was not accepted for something its flags promise.
// That an account without the flag is refused says nothing about it, nor does it
// when a membership was never tied to this channel.
func (v *Visit) refused(ctx context.Context, state *linkState, refusal Content) {
	session, channel := state.session, state.content.channelOrSource()
	var promised bool
	switch {
	case refusal.Audience.Restricted():
		promised = session.Member && channel != "" && slices.Contains(session.Channels, channel)
	case refusal.AgeLimit >= adultAge:
		promised = session.AgeVerified
	default:
		promised = true
	}
	if promised {
		v.rest(ctx, state, domain.SessionRefused)
	}
}

func (v *Visit) note(ctx context.Context, state *linkState, health domain.SessionHealth, usedAt time.Time) {
	state.session.Health = health
	v.mu.Lock()
	if v.last.ID == state.session.ID {
		v.last.Health = health
	}
	v.mu.Unlock()
	err := v.guard.Sessions.SetSessionHealth(context.WithoutCancel(ctx), state.session.Ref(), health, usedAt)
	if err != nil && !errors.Is(err, domain.ErrSessionNotFound) {
		v.guard.report(fmt.Errorf("note the use of a login session: %w", err))
	}
}

func (c Content) channelOrSource() string { return first(c.Channel, c.Source) }

// withSession puts a session in the place of a cookies file. Without one the
// options stay as they are.
func withSession(fetch domain.FetchOptions, session domain.Session) domain.FetchOptions {
	if session.ID != "" {
		fetch.Session, fetch.CookiesFile = session.Ref(), ""
	}
	return fetch
}

func (g *Guard) rules(ctx context.Context) (domain.MembersRules, error) {
	if g.Rules == nil {
		return domain.MembersRules{}, nil
	}
	rules, err := g.Rules.MembersRules(ctx)
	if err != nil {
		return domain.MembersRules{}, fmt.Errorf("read the choices for members-only videos: %w", err)
	}
	return rules, nil
}

func (g *Guard) now() time.Time {
	if g.Now != nil {
		return g.Now().UTC()
	}
	return time.Now().UTC()
}

func (g *Guard) report(err error) {
	if g.OnErr != nil {
		g.OnErr(err)
	}
}

func (g *Guard) isWalled(owner domain.Owner, site string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.walled[wall{owner, site}].After(g.now())
}

func (g *Guard) setWalled(owner domain.Owner, site string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.walled == nil {
		g.walled = map[wall]time.Time{}
	}
	g.walled[wall{owner, site}] = g.now().Add(wallTime)
}

// ChangedAt returns when the user has last added or renewed a session for the
// site of link, when one has finished its rest, or when an administrator has last
// made a choice about videos that are
// not for everybody. Videos that were out of reach before may be reachable now.
func (g *Guard) ChangedAt(ctx context.Context, owner domain.Owner, link string) (time.Time, error) {
	if g == nil {
		return time.Time{}, nil
	}
	var latest time.Time
	rules, err := g.rules(ctx)
	if err != nil {
		return time.Time{}, err
	}
	for _, rule := range rules.Rules {
		if rule.Mode != domain.MembersSkip && rule.ChangedAt.After(latest) {
			latest = rule.ChangedAt
		}
	}
	if g.Sessions == nil {
		return latest, nil
	}
	sessions, err := g.Sessions.ListSessions(ctx, owner)
	if err != nil {
		return time.Time{}, fmt.Errorf("list login sessions: %w", err)
	}
	site, now := siteOf(link), g.now()
	for _, session := range sessions {
		if !domain.SiteCovers(session.Site, site) || session.Expired(now) {
			continue
		}
		for _, at := range []time.Time{session.UpdatedAt, session.Health.RestUntil} {
			if at.After(latest) && !at.After(now) {
				latest = at
			}
		}
	}
	return latest, nil
}
