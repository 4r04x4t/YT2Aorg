package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

const (
	twitchChannelURL = "https://www.twitch.tv/examplestreamer"
	twitchArchives   = twitchChannelURL + "/videos?filter=archives&sort=time"
	twitchVideo      = "https://www.twitch.tv/videos/2960555530"
	twitchStream     = twitchChannelURL + "?stream=316341660369"
)

func TestSectionsHaveTheNamesOfTheirSite(t *testing.T) {
	t.Parallel()

	const youtube = "https://www.youtube.com/@invented"
	for _, tt := range []struct {
		name     string
		inputs   []string
		sections string
		want     []string
		wantErr  string
	}{
		{name: "default", inputs: []string{"twitch.tv/ExampleStreamer"}, want: []string{twitchChannelURL}},
		{name: "chosen", inputs: []string{twitchChannelURL}, sections: "clips, vods", want: []string{
			twitchChannelURL + "/clips?filter=clips&range=all", twitchChannelURL}},
		{name: "only what runs now", inputs: []string{twitchChannelURL}, sections: "live", want: []string{twitchChannelURL + "/live"}},
		{name: "all", inputs: []string{twitchChannelURL}, sections: "all", want: []string{
			twitchChannelURL, twitchChannelURL + "/videos?filter=highlights&sort=time",
			twitchChannelURL + "/videos?filter=uploads&sort=time", twitchChannelURL + "/clips?filter=clips&range=all"}},
		{name: "a link that names a part", inputs: []string{twitchArchives}, sections: "videos", want: []string{twitchArchives}},
		{name: "names of YouTube", inputs: []string{twitchChannelURL}, sections: "videos,shorts",
			wantErr: "broadcasts, highlights, uploads, clips"},
		{name: "names of Twitch for YouTube", inputs: []string{youtube}, sections: "broadcasts", wantErr: "shorts"},
		{name: "both sites", inputs: []string{youtube, twitchChannelURL}, want: []string{
			youtube + "/videos", youtube + "/shorts", youtube + "/streams", twitchChannelURL}},
		{name: "both sites with a name that both have", inputs: []string{twitchChannelURL, youtube}, sections: "streams",
			want: []string{twitchChannelURL, youtube + "/streams"}},
		{name: "both sites with names of one", inputs: []string{twitchChannelURL, youtube}, sections: "highlights", wantErr: "shorts"},
		{name: "with a single video", inputs: []string{vURL, twitchChannelURL}, sections: "broadcasts", want: []string{vURL, twitchChannelURL}},
		{name: "a bad link", inputs: []string{twitchChannelURL, "javascript:alert(1)"}, wantErr: "link"},
	} {
		got, err := chosenLinks(tt.inputs, tt.sections)
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("%s: %v, %v; want an error with %q", tt.name, got, err, tt.wantErr)
			}
			continue
		}
		if err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, %v; want %v", tt.name, got, err, tt.want)
		}
	}
}

func plannedBroadcast(number int, age time.Duration) app.Result {
	return app.Result{
		URL: fmt.Sprintf("https://www.twitch.tv/videos/%d", number), Identifier: fmt.Sprintf("twitch-vod-v%d", number),
		Status: app.StatusPlanned, Metadata: domain.Metadata{"date": {daysAgo(age)}},
	}
}

func daysAgo(age time.Duration) string { return time.Now().UTC().Add(-age).Format(time.DateOnly) }

const day = 24 * time.Hour

// A dry run says when Twitch deletes the video. Only the channel's own list of
// broadcasts tells how long it keeps them.
func TestDryRunTellsWhenTwitchDeletes(t *testing.T) {
	t.Parallel()

	results := []app.Result{plannedBroadcast(1, 30*day), plannedBroadcast(2, 2*day),
		{URL: "https://clips.twitch.tv/Invented-1", Status: app.StatusPlanned, Metadata: domain.Metadata{"date": {daysAgo(day)}}},
		{URL: "https://www.twitch.tv/videos/3", Status: app.StatusSkipped, Err: domain.ErrAlreadyArchived}}
	latest := "on about " + daysAgo(-58*day) + ", unless it is a highlight or an upload"
	for _, tt := range []struct {
		name  string
		lang  string
		args  []string
		want  []string
		lines int
	}{
		{name: "the channel's broadcasts", args: []string{twitchArchives}, want: []string{latest}, lines: 2},
		{name: "the channel", args: []string{twitchChannelURL}, want: []string{latest}, lines: 2},
		{name: "in Hungarian", lang: "hu", args: []string{twitchArchives}, want: []string{"ekkor törli: " + daysAgo(-58*day)}, lines: 2},
		{name: "a highlight may be among them", args: []string{twitchChannelURL + "/videos"},
			want: []string{"between about " + daysAgo(-5*day) + " and " + daysAgo(-58*day)}, lines: 2},
		{name: "more than one link", args: []string{twitchArchives, "twitch.tv/another"},
			want: []string{"between about " + daysAgo(-5*day)}, lines: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			if tt.lang != "" {
				h.lang = tt.lang
			}
			address, err := chosenLinks(tt.args[:1], "")
			if err != nil {
				t.Fatal(err)
			}
			h.runner.reports[address[0]] = app.Report{Results: results}
			if code := h.run(append([]string{"archive", "--dry-run", "--collection", "opensource_movies"}, tt.args...)...); code != 0 {
				t.Fatalf("code = %d, stderr = %s", code, h.stderr.String())
			}
			out := h.stdout.String()
			requireParts(t, out, tt.want...)
			if got := strings.Count(out, "Twitch"); got != tt.lines {
				t.Errorf("%d lines about Twitch, want %d:\n%s", got, tt.lines, out)
			}
			if h.stderr.Len() != 0 {
				t.Errorf("stderr = %s", h.stderr.String())
			}
		})
	}
}

func TestTestCollectionIsNoPlaceForBroadcasts(t *testing.T) {
	t.Parallel()

	for lang, want := range map[string]string{"en": "Warning: archive.org deletes", "hu": "Figyelem: az archive.org"} {
		for link, warns := range map[string]bool{twitchVideo: true, twitchArchives: true, twitchChannelURL: true, twitchStream: true,
			"https://clips.twitch.tv/Invented-1": false, vURL: false} {
			h := newHarness(t)
			h.lang = lang
			if code := h.run("archive", "--collection", app.TestCollection, link); code != 0 {
				t.Fatalf("a warning must not stop the command: %d, %s", code, h.stderr.String())
			}
			if got := strings.Contains(h.stderr.String(), want); got != warns {
				t.Errorf("archive %s: warning %t, want %t", link, got, warns)
			}
			code, _, errOut := runWith(t, jobsDeps(lang, &fakeJobService{}), "jobs", "add", "--collection", app.TestCollection, link)
			if code != ExitOK || strings.Contains(errOut, want) != warns {
				t.Errorf("jobs add %s: code %d, stderr %q", link, code, errOut)
			}
		}
	}
}

func TestTwitchHints(t *testing.T) {
	t.Parallel()

	running := fmt.Errorf("%w (is_live)", app.ErrLiveNotFinished)
	for _, tt := range []struct {
		url    string
		err    error
		status app.Status
		en, hu string
	}{
		{twitchVideo, app.ErrLiveKept, app.StatusSkipped, "archives all of it after the end", "az egészet archiválja"},
		{twitchStream, running, app.StatusSkipped, "records it from now on", "mostantól felveszi"},
		{twitchVideo, fmt.Errorf("%w (post_live)", app.ErrLiveNotFinished), app.StatusSkipped, "ended only minutes ago", "percekkel ezelőtt"},
		{twitchChannelURL + "/live", domain.ErrNotLive, app.StatusSkipped, "use the link of the channel", "a csatorna hivatkozását"},
		{twitchVideo, domain.ErrMembersOnly, app.StatusSkipped, "only for subscribers of the Twitch channel: skipped", "előfizetőinek: kimaradt"},
		{vURL, domain.ErrMembersOnly, app.StatusSkipped, "only for certain accounts", "csak bizonyos fiókoknak"},
		{vURL, running, app.StatusSkipped, "", ""},
	} {
		for lang, want := range map[string]string{"en": tt.en, "hu": tt.hu} {
			h := newHarness(t)
			h.lang = lang
			h.runner.reports[tt.url] = app.Report{Results: []app.Result{{URL: tt.url, Status: tt.status, Err: tt.err}}}
			if code := h.run("archive", tt.url); code != 0 {
				t.Errorf("%s: code = %d", tt.url, code)
			}
			if want == "" {
				if out := h.stdout.String(); strings.Contains(out, "Twitch") || strings.Contains(out, "cli.") {
					t.Errorf("%s: unexpected hint:\n%s", tt.url, out)
				}
				continue
			}
			requireParts(t, h.stdout.String(), want)
		}
	}
}

func TestJobsAddExplainsTwitchStreams(t *testing.T) {
	t.Parallel()

	service := &fakeJobService{added: []domain.Job{
		{ID: "kept", URL: twitchVideo, State: domain.JobQueued, Kind: domain.JobVideo, NotBefore: time.Now().Add(-time.Hour), AwaitsEnd: true},
		{ID: "direct", URL: twitchStream, State: domain.JobQueued, Kind: domain.JobLive},
		{ID: "old", URL: "https://www.twitch.tv/videos/1", State: domain.JobQueued, Kind: domain.JobVideo, NotBefore: time.Now().Add(-90 * time.Hour)},
	}}
	for lang, want := range map[string][]string{
		"en": {"Queued 3 job(s).", "job kept waits for the end and then archives all of " + twitchVideo,
			"(`yt2aorg serve`) records " + twitchStream + " with job direct from now on", "start it now"},
		"hu": {"kept feladat megvárja az adás végét", "direct feladattal mostantól felveszi", "indítsa el most"},
	} {
		code, out, errOut := runWith(t, jobsDeps(lang, service), "jobs", "add", twitchChannelURL, "--collection", "c")
		if code != ExitOK || errOut != "" {
			t.Fatalf("%s: code=%d stderr=%q", lang, code, errOut)
		}
		requireParts(t, out, want...)
		if strings.Contains(out, "job old") || strings.Count(out, "\n") != 3 {
			t.Errorf("%s: an ordinary job needs no line of its own:\n%s", lang, out)
		}
	}
}

// offlineJobs refuses every link because nothing runs behind it.
type offlineJobs struct{ *fakeJobService }

func (offlineJobs) Add(context.Context, []string, app.Options) ([]domain.Job, error) {
	return nil, fmt.Errorf("resolve: %w", domain.ErrNotLive)
}

func TestJobsAddExplainsAnOfflineChannel(t *testing.T) {
	t.Parallel()

	for lang, want := range map[string]string{"en": "use the link of the channel", "hu": "a csatorna hivatkozását"} {
		deps := Deps{Lang: lang, NewJobs: func(context.Context, config.Config, config.Paths) (JobService, error) {
			return offlineJobs{&fakeJobService{}}, nil
		}}
		code, _, errOut := runWith(t, deps, "jobs", "add", twitchChannelURL+"/live")
		if code != ExitError || !strings.Contains(errOut, want) {
			t.Errorf("%s: code=%d stderr=%q", lang, code, errOut)
		}
	}
	other := errors.New("other")
	if (&ui{}).addError(other, nil) != other {
		t.Error("another error was changed")
	}
}

func TestJobsShowExplainsTwitchJobs(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		job    domain.Job
		en, hu string
	}{
		{domain.Job{URL: twitchStream, State: domain.JobSkipped, ErrorKind: "not_live"}, "nothing is left to archive", "nincs mit archiválni"},
		{domain.Job{URL: twitchStream, State: domain.JobSkipped, ErrorKind: "live_handed_over"}, "another job archives all of it", "egy másik feladat"},
		{domain.Job{URL: twitchVideo, State: domain.JobSkipped, ErrorKind: "members_only"}, "only for subscribers", "előfizetőinek"},
		{domain.Job{URL: vURL, State: domain.JobSkipped, ErrorKind: "members_only"}, "raw text", "raw text"},
	} {
		tt.job.ID, tt.job.ErrorMessage = "job-1", "raw text"
		for lang, want := range map[string]string{"en": tt.en, "hu": tt.hu} {
			code, out, errOut := runWith(t, jobsDeps(lang, &fakeJobService{jobs: []domain.Job{tt.job}}), "jobs", "show", "job-1")
			if code != ExitOK {
				t.Fatalf("code=%d stderr=%q", code, errOut)
			}
			requireParts(t, out, want)
		}
	}
}

func TestChannelsOfTwitch(t *testing.T) {
	t.Parallel()

	watched := domain.Channel{ID: "twitch-examplestreamer", URL: twitchChannelURL, Collection: "opensource_movies",
		Options: domain.ChannelOptions{Sections: []string{"broadcasts"}}, Auto: true}
	t.Run("sections are passed on", func(t *testing.T) {
		t.Parallel()
		service, deps := channelServiceHarness()
		code, _, errOut := runWith(t, deps, "channels", "add", twitchArchives, "--collection", "x", "--sections", "broadcasts,clips")
		if code != ExitOK || !slices.Equal(service.added.Options.Sections, []string{"broadcasts", "clips"}) {
			t.Errorf("code=%d stderr=%q sections=%v", code, errOut, service.added.Options.Sections)
		}
		service.channels = []domain.Channel{watched}
		code, _, errOut = runWith(t, deps, "channels", "set", watched.ID, "--sections", "highlights")
		if code != ExitOK || !slices.Equal(service.updated.Options.Sections, []string{"highlights"}) {
			t.Errorf("code=%d stderr=%q sections=%v", code, errOut, service.updated.Options.Sections)
		}
	})
	t.Run("warnings", func(t *testing.T) {
		t.Parallel()
		for lang, want := range map[string][]string{
			"en": {"Warning: archive.org deletes", "never while --max-bytes is set"},
			"hu": {"Figyelem: az archive.org", "a --max-bytes be van állítva"},
		} {
			service, deps := channelServiceHarness()
			service.channels, deps.Lang = []domain.Channel{watched}, lang
			_, _, errOut := runWith(t, deps, "channels", "set", watched.ID, "--interval", "1h")
			if errOut != "" {
				t.Errorf("stderr = %q", errOut)
			}
			code, _, errOut := runWith(t, deps, "channels", "set", watched.ID, "--collection", app.TestCollection, "--max-bytes", "20GB")
			if code != ExitOK {
				t.Errorf("code = %d", code)
			}
			requireParts(t, errOut, want...)
		}
	})
	t.Run("list", func(t *testing.T) {
		t.Parallel()
		service, deps := channelServiceHarness()
		limited := watched
		limited.Options.DailyVideos = 3
		service.channels = []domain.Channel{limited}
		day := time.Date(2026, time.December, 30, 3, 0, 0, 0, time.UTC)
		service.states = app.ChannelVideoStates{NextDeletionFrom: day, NextDeletion: day}
		_, out, _ := runWith(t, deps, "channels", "list")
		requireParts(t, out, "\tnext deletion by Twitch: on about 2026-12-30\n", "  A stream of which Twitch keeps no public video")
		if strings.Contains(out, "waiting") {
			t.Errorf("empty counts are shown:\n%s", out)
		}
		service.states.Waiting, service.states.OverLimit = 4, 2
		service.states.NextDeletionFrom = day.AddDate(0, 0, -46)
		service.states.Health = app.ChannelHealth{Trouble: app.TroubleUnknown, Failures: 7, Since: day}
		_, out, _ = runWith(t, deps, "channels", "list")
		requireParts(t, out, "waiting 4", "; larger than the whole daily limit, so never archived: 2 of", "; next deletion by Twitch: between about 2026-11-14 and 2026-12-30",
			"PROBLEM: Twitch knows no channel with this name. Failed checks in a row: 7, since 2026-12-30 03:00 UTC")
	})
}

// Each answer of `jobs add` has to say what happened, in the user's language.
func TestJobsAddExplainsWhatCannotBeQueued(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		url, en, hu string
		err         error
	}{
		"nothing listed":      {twitchArchives, "Twitch lists no video at this link", "a Twitch ezen a hivatkozáson nem sorol fel videót", nil},
		"nothing, other site": {vURL, "no video found at this link, so nothing was queued", "semmi sem került a várólistára", nil},
		"for subscribers":     {twitchVideo, "only for subscribers of the Twitch channel", "csak a Twitch-csatorna előfizetőinek", fmt.Errorf("resolve: %w", domain.ErrMembersOnly)},
	} {
		for lang, want := range map[string]string{"en": tt.en, "hu": tt.hu} {
			deps := Deps{Lang: lang, NewJobs: func(context.Context, config.Config, config.Paths) (JobService, error) {
				return refusedJobs{fakeJobService: &fakeJobService{}, err: tt.err}, nil
			}}
			if code, out, errOut := runWith(t, deps, "jobs", "add", tt.url); code != ExitError || !strings.Contains(errOut, want) || out != "" {
				t.Errorf("%s, %s: code=%d stdout=%q stderr=%q", name, lang, code, out, errOut)
			}
		}
	}
}

// refusedJobs queues nothing.
type refusedJobs struct {
	*fakeJobService
	err error
}

func (r refusedJobs) Add(context.Context, []string, app.Options) ([]domain.Job, error) {
	return nil, r.err
}

// The start of a stream decides about the place in the queue. It is no time at which
// the job will run.
func TestJobsShowWhenAPastBroadcastRuns(t *testing.T) {
	t.Parallel()

	waiting := domain.Job{ID: "job-1", URL: twitchVideo, State: domain.JobQueued, NotBefore: time.Now().Add(-20 * 24 * time.Hour), Existing: true}
	later := waiting
	later.NotBefore = time.Now().Add(time.Hour).Truncate(time.Second)
	for _, tt := range []struct {
		job      domain.Job
		lang     string
		want     string
		commands [][]string
	}{
		{waiting, "en", "as soon as it is its turn", [][]string{{"list"}, {"show", "job-1"}, {"add", twitchVideo}}},
		{waiting, "hu", "amint sorra kerül", [][]string{{"list"}, {"show", "job-1"}, {"add", twitchVideo}}},
		{later, "en", formatJobTime(later.NotBefore), [][]string{{"list"}, {"show", "job-1"}, {"add", twitchVideo}}},
	} {
		service := &fakeJobService{jobs: []domain.Job{tt.job}, added: []domain.Job{tt.job}}
		for _, command := range tt.commands {
			code, out, errOut := runWith(t, jobsDeps(tt.lang, service), append([]string{"jobs"}, command...)...)
			if code != ExitOK || !strings.Contains(out, tt.want) || strings.Contains(out, waiting.NotBefore.UTC().Format(time.DateOnly)) {
				t.Errorf("%v, %s: code=%d\n%s%s", command, tt.lang, code, out, errOut)
			}
		}
	}
}

func TestJobsShowTellsWhatATwitchItemLacks(t *testing.T) {
	t.Parallel()

	extras := domain.JobOptions{Chat: domain.ChatMessages, Comments: domain.CommentOptions{Mode: domain.CommentsTop}}
	refused := "chat replay not complete: the site does not hand out this chat: failed integrity check"
	for _, tt := range []struct {
		job    domain.Job
		en, hu []string
		never  string
	}{
		{domain.Job{URL: twitchStream, Kind: domain.JobLive, State: domain.JobQueued, Options: extras},
			[]string{"no chat, because Twitch keeps it only together"}, []string{"csevegés nélkül, mert"}, "the live chat"},
		{domain.Job{URL: twitchVideo, Kind: domain.JobVideo, State: domain.JobQueued, Options: extras},
			[]string{"chat replay", "no comments, because Twitch has none"}, []string{"hozzászólások nélkül"}, "live chat"},
		{domain.Job{URL: twitchStream, Kind: domain.JobLive, State: domain.JobDone, ErrorKind: app.RecordingIncompleteKind, ErrorMessage: "raw text"},
			[]string{"the end of the stream is missing"}, []string{"az adás vége hiányzik"}, "raw text"},
		{domain.Job{URL: twitchVideo, State: domain.JobDone, ErrorKind: app.ExtrasIncompleteKind, ErrorMessage: refused},
			[]string{"The chat replay is not complete: Twitch does not hand out this chat"}, []string{"a Twitch most nem adja ki ezt a csevegést"}, "failed integrity check"},
		{domain.Job{URL: twitchVideo, State: domain.JobBlocked, ErrorKind: "members_only", ErrorMessage: "raw text"},
			[]string{"--members-only keep-private; then add the link again"}, []string{"--members-only keep-private; utána adja hozzá újra"}, "raw text"},
	} {
		tt.job.ID = "job-1"
		for lang, want := range map[string][]string{"en": tt.en, "hu": tt.hu} {
			_, out, _ := runWith(t, jobsDeps(lang, &fakeJobService{jobs: []domain.Job{tt.job}}), "jobs", "show", "job-1")
			requireParts(t, out, want...)
			if strings.Contains(out, tt.never) {
				t.Errorf("%s: says %q:\n%s", lang, tt.never, out)
			}
		}
	}
}

// A video that nobody has chosen to keep needs a choice first. Only then is a login
// missing.
func TestHintForSubscribersFollowsTheChoice(t *testing.T) {
	t.Parallel()

	missing := &domain.SessionNeededError{Site: "twitch.tv", Need: domain.SessionNeed{Member: true}, Cause: domain.ErrMembersOnly}
	for want, r := range map[string]app.Result{
		"cli.hint.subscribers_only": {URL: twitchVideo, Err: domain.ErrMembersOnly},
		"cli.hint.session_member":   {URL: twitchVideo, Err: missing},
		"cli.hint.kept_private":     {URL: twitchVideo, Err: domain.ErrKeptPrivate},
		"cli.hint.members_choice":   {URL: vURL, Err: domain.ErrMembersOnly},
	} {
		if got := resultHint(r); got != want {
			t.Errorf("%v: %s, want %s", r.Err, got, want)
		}
	}
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	for lang, want := range map[string]string{"en": "to keep such videos on this server: ", "hu": "az ilyen videók megőrzése ezen a kiszolgálón: "} {
		var out strings.Builder
		(&ui{bundle: bundle, lang: lang}).printResult(&out, app.Result{URL: twitchVideo, Status: app.StatusSkipped, Err: domain.ErrMembersOnly})
		if !strings.Contains(out.String(), want+"yt2aorg channels set twitch.tv/<") || !strings.Contains(out.String(), "--members-only keep-private") {
			t.Errorf("%s: %s", lang, out.String())
		}
	}
}

// One broadcast of more than 15 days says that the channel keeps them for 60, also
// when it is archived already.
func TestDeletionDayAfterTheOldestIsArchived(t *testing.T) {
	t.Parallel()

	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	planned := app.Result{URL: twitchVideo, Status: app.StatusPlanned, Metadata: domain.Metadata{"date": {now.AddDate(0, 0, -1).Format(time.DateOnly)}}}
	// Of a long list only the first video is looked at.
	listed := app.Result{URL: twitchVideo, Status: app.StatusPlanned, StartedAt: now.AddDate(0, 0, -1)}
	archived := app.Result{URL: "https://www.twitch.tv/videos/1", Status: app.StatusSkipped, StartedAt: now.AddDate(0, 0, -53)}
	for want, results := range map[string][]app.Result{"on about": {archived, planned, listed}, "between about": {planned, listed}} {
		var out strings.Builder
		report := app.Report{Results: results}
		for _, result := range []app.Result{planned, listed} {
			(&ui{bundle: bundle, lang: "en"}).printDeletion(&out, result, newTwitchPlan([]string{twitchArchives}, report))
		}
		if strings.Count(out.String(), want) != 2 {
			t.Errorf("%q, want %q for both", out.String(), want)
		}
	}
}

func TestChannelsAddAsksWhetherTheChannelExists(t *testing.T) {
	t.Parallel()

	for lang, want := range map[string]struct{ unknown, unchecked string }{
		"en": {"Twitch knows no channel with the name in " + twitchChannelURL, "it is not known yet whether this channel exists"},
		"hu": {"A Twitch nem ismer ilyen nevű csatornát: " + twitchChannelURL, "még nem tudni, létezik-e"},
	} {
		service, deps := channelServiceHarness()
		service.addErr, deps.Lang = fmt.Errorf("%w (x)", app.ErrTwitchUnknown), lang
		if code, out, errOut := runWith(t, deps, "channels", "add", twitchChannelURL, "--collection", "x"); code != ExitError || out != "" || !strings.Contains(errOut, want.unknown) {
			t.Errorf("%s: code=%d %q %q", lang, code, out, errOut)
		}
		service.addErr, service.states = nil, app.ChannelVideoStates{Health: app.ChannelHealth{Trouble: app.TroubleNoAnswer, Failures: 1}}
		if code, _, errOut := runWith(t, deps, "channels", "add", twitchChannelURL, "--collection", "x"); code != ExitOK || !strings.Contains(errOut, want.unchecked) {
			t.Errorf("%s: code=%d %q", lang, code, errOut)
		}
	}
}
