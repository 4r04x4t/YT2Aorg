package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// jobDesk is a desk on a store with one job of user 1 and one of the server.
func jobDesk(t *testing.T) (desk *JobDesk, own, server domain.Job) {
	t.Helper()
	intake, _, _ := testIntake(t)
	own = mustDispatchEnqueue(t, intake.Store, domain.Job{URL: link(1), UserID: 1})
	server = mustDispatchEnqueue(t, intake.Store, domain.Job{URL: link(2)})
	return &JobDesk{Store: intake.Store, Intake: intake}, own, server
}

func TestJobDeskAppliesTheOwnershipRule(t *testing.T) {
	t.Parallel()

	desk, job, server := jobDesk(t)
	owner, stranger, admin := testUser(t, 1, false), testUser(t, 2, false), testUser(t, 3, true)
	for name, do := range map[string]func(context.Context, Actor, string) (domain.Job, error){
		"get": desk.Get, "retry": desk.Retry, "cancel": desk.Cancel,
	} {
		wantErr(t, name+" by nobody", second(do(t.Context(), Actor{}, job.ID)), ErrNoActor)
		wantErr(t, name+" by a stranger", second(do(t.Context(), stranger, job.ID)), domain.ErrJobNotFound)
		wantErr(t, name+" of a job of the server by a user", second(do(t.Context(), owner, server.ID)), domain.ErrJobNotFound)
	}
	wantErr(t, "list by nobody", third(desk.List(t.Context(), Actor{}, JobQuery{Limit: 5})), ErrNoActor)
	for actor, want := range map[Actor]int{owner: 1, stranger: 0, admin: 2, LocalAdmin(): 2} {
		jobs, more, err := desk.List(t.Context(), actor, JobQuery{Limit: 5})
		wantErr(t, "list", err, nil)
		wantEqual(t, "listed jobs", len(jobs), want)
		wantEqual(t, "more jobs", more, false)
	}
	jobs, more, err := desk.List(t.Context(), admin, JobQuery{Limit: 1})
	wantErr(t, "page", err, nil)
	wantEqual(t, "jobs on the page", len(jobs), 1)
	wantEqual(t, "more than one page", more, true)
}

func TestJobDeskRetriesAndCancels(t *testing.T) {
	t.Parallel()

	desk, job, server := jobDesk(t)
	var told []string
	desk.OnCancel = func(_ context.Context, job domain.Job) { told = append(told, job.ID) }
	owner, admin := testUser(t, 1, false), testUser(t, 3, true)
	step := func(what string, do func(context.Context, Actor, string) (domain.Job, error), actor Actor, id string, want error, state domain.JobState) {
		t.Helper()
		got, err := do(t.Context(), actor, id)
		wantErr(t, what, err, want)
		wantEqual(t, what+": job", got.ID, id)
		wantEqual(t, what+": state", got.State, state)
	}
	step("retry of a waiting job", desk.Retry, owner, job.ID, ErrJobNotRetryable, domain.JobQueued)
	step("cancel", desk.Cancel, admin, job.ID, nil, domain.JobCancelled)
	step("second cancel", desk.Cancel, owner, job.ID, ErrJobNotCancellable, domain.JobCancelled)
	wantEqual(t, "jobs that were reported as cancelled", len(told), 1)

	desk.Intake.Limits.QueuedJobs = 1
	mustDispatchEnqueue(t, desk.Store, domain.Job{URL: link(3), UserID: 1})
	step("the limit is the one of the owner", desk.Retry, admin, job.ID, ErrQueueLimit, domain.JobCancelled)
	// The queue limit does not apply to jobs of the server itself.
	wantErr(t, "cancel in the store", desk.Store.Cancel(t.Context(), server.ID), nil)
	step("retry of a job of the server", desk.Retry, admin, server.ID, nil, domain.JobQueued)
}

func TestJobProblems(t *testing.T) {
	t.Parallel()

	desk := &JobDesk{Repair: func(job domain.Job, problem string) string { return problem + " " + job.ID }}
	admin, user := LocalAdmin(), testUser(t, 1, false)
	for name, test := range map[string]struct {
		job  domain.Job
		want *JobProblem
	}{
		"waiting":       {domain.Job{State: domain.JobQueued}, nil},
		"running again": {domain.Job{State: domain.JobDownloading, ErrorKind: "bot_check"}, nil},
		"done":          {domain.Job{State: domain.JobDone}, nil},
		"cancelled":     {domain.Job{State: domain.JobCancelled, ErrorKind: "bot_check"}, nil},
		"paused": {domain.Job{State: domain.JobQueued, ErrorKind: "bot_check", ErrorMessage: "m"},
			&JobProblem{Key: "bot_check", Continues: true, Detail: "m"}},
		"on hold": {domain.Job{State: domain.JobQueued, ErrorKind: "archive_keys"},
			&JobProblem{Key: "archive_keys", OnHold: true, Continues: true}},
		"blocked": {domain.Job{ID: "j", State: domain.JobBlocked, ErrorKind: "needs_space", ErrorMessage: "m"},
			&JobProblem{Key: "space", Command: "space j", Detail: "m"}},
		"skipped":     {domain.Job{State: domain.JobSkipped}, &JobProblem{Key: ProblemArchived}},
		"for members": {domain.Job{ID: "j", State: domain.JobSkipped, ErrorKind: "members_only"}, &JobProblem{Key: "members_only", Command: "members_only j"}},
	} {
		got := desk.Problem(admin, test.job)
		if (got == nil) != (test.want == nil) || got != nil && *got != *test.want {
			t.Errorf("%s = %+v, want %+v", name, got, test.want)
		}
		if got := desk.Problem(user, test.job); got != nil && got.Command+got.Detail != "" {
			t.Errorf("%s: a user sees %+v", name, got)
		}
	}
}

const deskChannel = "UCaaaaaaaaaaaaaaaaaaaaaa"

// channelDesk is a desk with one channel of user 1.
func channelDesk(t *testing.T) (*ChannelDesk, ChannelAdd) {
	t.Helper()
	intake, _, _ := testIntake(t)
	store, ok := intake.Store.(ports.ChannelStore)
	if !ok {
		t.Fatal("the store keeps no channels")
	}
	desk := &ChannelDesk{Manager: &ChannelManager{Channels: store}, Intake: intake}
	add := ChannelAdd{URL: "https://www.youtube.com/channel/" + deskChannel, Collection: "mine", UserID: 99}
	channel, err := desk.Add(t.Context(), testUser(t, 1, false), add)
	if err != nil || channel.UserID != 1 {
		t.Fatalf("add: %+v %v", channel, err)
	}
	return desk, add
}

func TestChannelDeskAppliesTheOwnershipRule(t *testing.T) {
	t.Parallel()

	desk, add := channelDesk(t)
	owner, stranger := testUser(t, 1, false), testUser(t, 2, false)
	channel, err := desk.Add(t.Context(), stranger, add)
	wantErr(t, "a channel of somebody else", err, ports.ErrChannelExists)
	wantEqual(t, "what a stranger learns about it", channel.ID, "")
	page := domain.ChannelPage{Limit: 10}
	for name, do := range map[string]func(Actor) error{
		"get":    func(a Actor) error { return second(desk.Get(t.Context(), a, deskChannel)) },
		"videos": func(a Actor) error { return third(desk.Videos(t.Context(), a, deskChannel, page)) },
		"change": func(a Actor) error {
			return second(desk.Change(t.Context(), a, deskChannel, func(*domain.Channel) error { return nil }))
		},
		"pause":  func(a Actor) error { return second(desk.Pause(t.Context(), a, deskChannel)) },
		"resume": func(a Actor) error { return second(desk.Resume(t.Context(), a, deskChannel)) },
		"states": func(a Actor) error {
			return second(desk.VideoStates(t.Context(), a, domain.Channel{ID: deskChannel, UserID: 1}))
		},
	} {
		if do(Actor{}) == nil {
			t.Errorf("%s by nobody works", name)
		}
		wantErr(t, name+" by a stranger", do(stranger), domain.ErrChannelNotFound)
		wantErr(t, name+" by the owner", do(owner), nil)
		wantErr(t, name+" by an administrator", do(LocalAdmin()), nil)
	}
	wantErr(t, "list by nobody", third(desk.List(t.Context(), Actor{}, page)), ErrNoActor)
	wantErr(t, "add by nobody", second(desk.Add(t.Context(), Actor{}, add)), ErrNoActor)
	channels, _, err := desk.List(t.Context(), stranger, page)
	wantErr(t, "list by a stranger", err, nil)
	wantEqual(t, "channels a stranger sees", len(channels), 0)
	wantErr(t, "remove by a stranger", desk.Remove(t.Context(), stranger, deskChannel), domain.ErrChannelNotFound)
}

func TestChannelDeskLimitsUsers(t *testing.T) {
	t.Parallel()

	desk, _ := channelDesk(t)
	changes := 0
	desk.OnChange = func() { changes++ }
	owner := testUser(t, 1, false)
	change := func(actor Actor, change func(*domain.Channel)) error {
		return second(desk.Change(t.Context(), actor, deskChannel, func(channel *domain.Channel) error { change(channel); return nil }))
	}
	often := func(channel *domain.Channel) { channel.Options.Interval = time.Minute }
	wantErr(t, "every minute by a user", change(owner, often), ErrChannelInterval)
	wantErr(t, "every minute by an administrator", change(LocalAdmin(), often), nil)
	// A setting that an administrator chose does not keep the user from changing others.
	wantErr(t, "another setting", change(owner, func(channel *domain.Channel) { channel.Auto = false }), nil)
	err := change(owner, func(channel *domain.Channel) { channel.Options.DailyBytes = -1 })
	wantErr(t, "wrong number", err, ErrInvalidChannelPolicy)
	var field *ChannelFieldError
	if !errors.As(err, &field) || field.Field != FieldDailyBytes {
		t.Errorf("the field of a wrong number: %v", err)
	}
	wantErr(t, "remove", desk.Remove(t.Context(), owner, deskChannel), nil)
	wantEqual(t, "reported changes", changes, 3)

	handle := ChannelAdd{URL: "https://www.youtube.com/@x", Collection: "c", Options: domain.ChannelOptions{Interval: time.Second}}
	wantErr(t, "add with a short interval", second(desk.Add(t.Context(), owner, handle)), ErrChannelInterval)
	handle.Options.Interval = 0
	desk.Intake.CanLookUp = func() bool { return false }
	wantErr(t, "handle without yt-dlp", second(desk.Add(t.Context(), owner, handle)), ErrNotReady)
}
