package wire

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// This file tests `jobs run` and the copy of its queue with videos that are not for
// everybody (ADR-0018 and ADR-0020).

// jobsRun is one `yt2aorg jobs run` for the links.
func (s *membersServer) jobsRun(backup string, links ...string) []app.QueueOutcome {
	s.t.Helper()
	var outcomes []app.QueueOutcome
	run, err := s.w.newQueueRun(s.t.Context(), s.cfg, s.paths, cli.QueueRunOptions{
		Backup: backup, MaxWait: time.Minute, OnOutcome: func(o app.QueueOutcome) { outcomes = append(outcomes, o) },
	})
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = run.Close() }()
	if len(links) > 0 {
		if _, err := run.Fill(s.t.Context(), links, app.Options{}, false); err != nil {
			s.t.Fatal(err)
		}
	}
	if _, err := run.Run(s.t.Context()); err != nil {
		s.t.Fatal(err)
	}
	return outcomes
}

func (s *membersServer) plan() app.Result {
	s.t.Helper()
	run := openRun(s.t, s.w, s.paths, cli.QueueRunOptions{})
	defer func() { _ = run.Close() }()
	plan, err := run.Plan(s.t.Context(), []string{memberVideo}, app.Options{})
	if err != nil || len(plan.Results) != 1 {
		s.t.Fatalf("plan = %+v, %v", plan, err)
	}
	return plan.Results[0]
}

func (s *membersServer) wantOutcome(outcomes []app.QueueOutcome, state domain.JobState, kind string) {
	s.t.Helper()
	if len(outcomes) != 1 || outcomes[0].Job.State != state || outcomes[0].Job.ErrorKind != kind {
		s.t.Errorf("outcomes = %+v; want %s, %s", outcomes, state, kind)
	}
}

func (s *membersServer) sent() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.puts)
}

// The command follows the rules of the server, and its plan says what will happen.
func TestJobsRunKeepsTheRulesForClosedVideos(t *testing.T) {
	s := newMembersServer(t)
	service := s.access()
	if planned := s.plan(); planned.Status != app.StatusSkipped || !errors.Is(planned.Err, domain.ErrMembersOnly) {
		t.Errorf("without a choice the plan says %+v", planned)
	}
	s.wantOutcome(s.jobsRun("", memberVideo), domain.JobSkipped, "members_only")

	s.keep(service)
	if planned := s.plan(); planned.Status != app.StatusBlocked || !errors.Is(planned.Err, domain.ErrSessionNeeded) {
		t.Errorf("without a login the plan says %+v", planned)
	}
	s.wantOutcome(s.jobsRun("", memberVideo), domain.JobNeedsSession, "session_member")
	if added := s.login(service, 0); added.Woken != 1 {
		t.Errorf("the login has woken %d jobs", added.Woken)
	}
	if planned := s.plan(); planned.Status != app.StatusPlanned || planned.Title != "Members film" {
		t.Errorf("with a login the plan says %+v", planned)
	}
	s.wantOutcome(s.jobsRun(""), domain.JobSkipped, "kept_private")
	if kept, err := service.Kept.List(t.Context(), service.Actor); err != nil || len(kept) != 1 {
		t.Errorf("kept = %+v, %v", kept, err)
	}
	if s.sent() != 0 {
		t.Errorf("something was sent to archive.org: %v", s.puts)
	}
	s.wantNoSecrets()
}

// A job that waits for the next period of the data cap runs as soon as there is room,
// for example because the user has raised the cap. That is so in the server, too.
func TestJobsRunNoticesARaisedDataCap(t *testing.T) {
	s := newMembersServer(t)
	store, err := s.w.openJobs(t.Context(), s.cfg, s.paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if _, err := store.Enqueue(t.Context(), domain.Job{URL: memberVideo, ErrorKind: "data_cap", NotBefore: time.Now().Add(100 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	s.wantOutcome(s.jobsRun(""), domain.JobSkipped, "members_only")
}

// confirm permits publishing the videos of the channel.
func (s *membersServer) confirm(service *cli.Access) domain.Confirmation {
	s.t.Helper()
	target := access.Target{Site: "youtube.com", Channel: memberChannel}
	proof, err := service.Choices.Publish(s.t.Context(), service.Actor, target, "en", service.Choices.Statement("en", target))
	if err != nil {
		s.t.Fatal(err)
	}
	return proof
}

// wantNothingPrivate looks for everything that must stay on the computer s in the
// directory of the copy.
func (s *membersServer) wantNothingPrivate(dir string, proof domain.Confirmation, login domain.Session) {
	s.t.Helper()
	key, err := os.ReadFile(s.paths.SecretKeyFile())
	if err != nil || len(key) == 0 {
		s.t.Fatalf("the secret key: %d bytes, %v", len(key), err)
	}
	private := map[string][]byte{
		"a cookie": []byte(loginMarker), "a renewed cookie": []byte(renewedMarker), "the secret key": key,
		"a login": []byte(login.ID), "a confirmation": []byte(proof.ID), "its text": []byte(proof.Statement[:40]),
		"who confirmed": []byte(proof.UserName),
	}
	files := 0
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		files++
		content, err := os.ReadFile(path) // #nosec G304 G122 -- a file of this test
		for what, secret := range private {
			if bytes.Contains(content, secret) {
				s.t.Errorf("%s is in %s", what, filepath.Base(path))
			}
		}
		if bytes.Equal(content, []byte("media")) {
			s.t.Errorf("%s is a video", filepath.Base(path))
		}
		return err
	})
	if err != nil || files < 3 { // two copies with their notes, or one and the session
		s.t.Errorf("%d files in the copy, %v", files, err)
	}
}

// A queue goes on with another computer, but the permission to publish closed videos
// does not go with it, and neither does a login. Even with a login of its own that
// computer publishes nothing until somebody confirms it there.
func TestACopiedQueueCannotPublishClosedVideos(t *testing.T) {
	first := newMembersServer(t)
	service := first.access()
	login := first.login(service, 0).Session
	first.keep(service)
	first.wantOutcome(first.jobsRun("", memberVideo), domain.JobSkipped, "kept_private") // a file in the private folder
	proof := first.confirm(service)
	store, err := first.w.openJobs(t.Context(), first.cfg, first.paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if _, err := store.Enqueue(t.Context(), domain.Job{URL: memberVideo}); err != nil {
		t.Fatal(err)
	}
	backup := t.TempDir()
	run := openRun(t, first.w, first.paths, cli.QueueRunOptions{Backup: backup})
	for range 2 { // both copies
		if err := run.store.copies.save(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if err := run.Close(); err != nil {
		t.Fatal(err)
	}
	first.wantNothingPrivate(backup, proof, login)

	second := newMembersServer(t)
	other := second.access()
	own := second.login(other, 0).Session // before the restore, which must not delete it
	restored, err := restoring(t, second.w, second.paths, backup)
	requireHow(t, restored, err, cli.RestoredAll)
	if restored.Stats.ByState[domain.JobQueued] != 1 {
		t.Fatalf("restored = %+v", restored)
	}
	if left, err := other.Sessions.List(t.Context(), domain.OwnerOf(0)); err != nil || len(left) != 1 || left[0].ID != own.ID {
		t.Errorf("logins after the restore: %+v, %v", left, err)
	}
	second.wantOutcome(second.jobsRun(backup), domain.JobSkipped, "members_only")
	if second.sent() != 0 {
		t.Fatalf("the other computer has published a video for members only: %v", second.puts)
	}
	second.wantNothingPrivate(backup, second.confirm(other), own)

	// Here the confirmation counts, so the test above did not succeed by accident.
	// Its archive.org never lists a file, so the run is stopped once it has got one.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	go func() {
		for first.sent() == 0 && ctx.Err() == nil {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
	}()
	if _, err := openRun(t, first.w, first.paths, cli.QueueRunOptions{}).Run(ctx); err != nil {
		t.Error(err)
	}
	if first.sent() == 0 {
		t.Error("the confirmed video was not published on the first computer")
	}
}

// A computer takes no permission from a copy, whoever has put one there.
func TestRestoreTakesNoPermissionFromACopy(t *testing.T) {
	first := newMembersServer(t)
	service := first.access()
	first.login(service, 0)
	first.confirm(service)
	database, err := jobDatabasePath(first.cfg.Server.Database, first.paths.Data)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Close(); err != nil { // writes everything into the one file
		t.Fatal(err)
	}
	second := newMembersServer(t)
	store, err := second.w.openJobs(t.Context(), second.cfg, second.paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if adopted, err := store.Adopt(t.Context(), database); err != nil || !adopted {
		t.Fatalf("Adopt() = %t, %v", adopted, err)
	}
	rules, err := store.MembersRules(t.Context())
	logins, listErr := store.ListSessions(t.Context(), domain.OwnerOf(0))
	if err != nil || listErr != nil || len(rules.Rules)+len(rules.Confirmations)+len(logins) != 0 {
		t.Errorf("choices %+v, logins %+v, %v, %v", rules, logins, err, listErr)
	}
}

// The pause between two videos is part of what the user sees, and so is the cleaning
// up after a run that was killed.
func TestJobsRunTellsItsPauses(t *testing.T) {
	w, paths := readyWiring(t, true)
	var kinds []app.EventKind
	cfg := config.Default()
	cfg.RateLimit.SleepMin, cfg.RateLimit.SleepMax = config.Duration(time.Second), config.Duration(time.Second)
	opened, err := w.newQueueRun(t.Context(), cfg, paths, cli.QueueRunOptions{OnStep: func(step app.QueueStep) { kinds = append(kinds, step.Kind) }})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = opened.Close() }()
	pause := opened.(*queueRunner).run.Dispatcher.Pause
	if err := pause(t.Context()); err != nil || len(kinds) != 1 || kinds[0] != app.EventPausing {
		t.Errorf("steps = %v, %v; want the pause", kinds, err)
	}
}
