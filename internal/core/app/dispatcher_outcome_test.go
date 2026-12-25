package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// logLines decodes what a JSON log handler wrote.
func logLines(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if raw == "" {
			continue // nothing was logged
		}
		line := map[string]any{}
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("log line %q: %v", raw, err)
		}
		lines = append(lines, line)
	}
	return lines
}

// aboveInfo returns the lines that an operator who filters for warnings sees.
func aboveInfo(lines []map[string]any) []map[string]any {
	var loud []map[string]any
	for _, line := range lines {
		if line["level"] != "INFO" {
			loud = append(loud, line)
		}
	}
	return loud
}

// hasFields reports whether line holds every value of want.
func hasFields(line, want map[string]any) bool {
	for key, value := range want {
		if line[key] != value {
			return false
		}
	}
	return true
}

func TestDispatcherLogsJobsThatNeedAttention(t *testing.T) {
	t.Parallel()

	// Error texts can hold signed addresses, so none may reach the log.
	const signed = "https://ia800100.us.archive.org/upload/video.webm?X-Amz-Signature=5ecre7t0ken"
	for _, tt := range []struct {
		name      string
		result    Result
		wantState domain.JobState
		wantLevel string // "" when the outcome needs no attention
		wantKind  string
	}{
		{name: "failed", wantState: domain.JobFailed, wantLevel: "ERROR", wantKind: "unknown",
			result: Result{Status: StatusFailed, Err: errors.New("put " + signed + ": connection reset")}},
		{name: "blocked", wantState: domain.JobBlocked, wantLevel: "WARN", wantKind: "age_restricted",
			result: Result{Status: StatusBlocked, Err: fmt.Errorf("probe %s: %w", signed, domain.ErrAgeRestricted)}},
		{name: "done", wantState: domain.JobDone, result: Result{Status: StatusDone}},
		{name: "skipped", wantState: domain.JobSkipped, result: Result{Status: StatusSkipped, Err: domain.ErrAlreadyArchived}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			store := openDispatchStore(t, newTestClock().now)
			job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://Video.Example.test/watch?v=1"})
			var logs bytes.Buffer
			d := Dispatcher{Store: store, Owner: "worker", MaxAttempts: 1,
				Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
				RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) {
					tt.result.URL, tt.result.Identifier = url, "youtube-x"
					return Report{Results: []Result{tt.result}}, nil
				})}
			mustDispatch(t, &d)
			if strings.Contains(logs.String(), "5ecre7t0ken") || strings.Contains(logs.String(), "connection reset") {
				t.Fatalf("log holds the error text:\n%s", logs.String())
			}
			lines := logLines(t, &logs)
			state := map[string]any{"level": "INFO", "msg": "job state changed", "job_id": job.ID, "state": string(tt.wantState)}
			if !slices.ContainsFunc(lines, func(line map[string]any) bool { return hasFields(line, state) }) {
				t.Errorf("no state line for %s in:\n%s", tt.wantState, logs.String())
			}
			var want []map[string]any
			if tt.wantLevel != "" {
				want = append(want, map[string]any{"level": tt.wantLevel, "job_id": job.ID, "site": "video.example.test",
					"identifier": "youtube-x", "error_kind": tt.wantKind, "attempts": float64(1)})
			}
			loud := aboveInfo(lines)
			if len(loud) != len(want) || len(want) == 1 && !hasFields(loud[0], want[0]) {
				t.Fatalf("lines above INFO = %v, want %v", loud, want)
			}
		})
	}
}

// A job whose lease attempts ran out without a run fails too, and is logged.
func TestDispatcherLogsJobThatExhaustedItsLeases(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/crashes"})
	failJob(t, store, 1, clock.now())
	var logs bytes.Buffer
	d := Dispatcher{Store: store, Owner: "worker", MaxAttempts: 1, Now: clock.now,
		Logger: slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})),
		RunnerFactory: runnerFactory(func(context.Context, string) (Report, error) {
			t.Error("job ran although its attempts were used up")
			return Report{}, nil
		})}
	mustDispatch(t, &d)
	lines := logLines(t, &logs)
	if len(lines) != 1 || lines[0]["level"] != "ERROR" || lines[0]["job_id"] != job.ID ||
		lines[0]["error_kind"] != "attempts_exhausted" || lines[0]["attempts"] != float64(2) {
		t.Fatalf("log = %v, want one error line for the failed job", lines)
	}
}

// A job that waits for the archive downloads its video again on every round
// and may wait for weeks, so an operator who filters for warnings must see it.
func TestDispatcherLogsJobThatWaitsForTheArchive(t *testing.T) {
	t.Parallel()

	const signed = "https://ia800100.us.archive.org/upload/video.webm?X-Amz-Signature=5ecre7t0ken"
	upload := []EventKind{EventChecking, EventDownloading, EventUploading}
	for _, tt := range []struct {
		name     string
		err      error
		wantKind string
	}{
		{name: "nothing was stored", wantKind: ArchiveBusyKind,
			err: fmt.Errorf("put %s: %w: %w", signed, domain.ErrArchiveBusy, domain.ErrNothingUploaded)},
		{name: "a part of the item was stored", wantKind: ArchiveBusyPartialKind,
			err: fmt.Errorf("put %s: %w", signed, domain.ErrArchiveBusy)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clock := newTestClock()
			store := openDispatchStore(t, clock.now)
			job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://Video.Example.test/watch?v=1"})
			var logs bytes.Buffer
			d := Dispatcher{Store: store, Owner: "worker", MaxAttempts: 1, Now: clock.now,
				Logger:        slog.New(slog.NewJSONHandler(&logs, nil)),
				RunnerFactory: reachedRunner(upload, tt.err)}
			const rounds = 3
			var want []map[string]any
			for range rounds {
				mustDispatch(t, &d)
				stored := mustGetJob(t, store, job.ID)
				want = append(want, map[string]any{"level": "WARN", "msg": "job waits for the archive",
					"job_id": job.ID, "site": "video.example.test", "identifier": "youtube-x", "error_kind": tt.wantKind,
					"attempts": float64(0), "next_run": stored.NotBefore.Format(time.RFC3339Nano)})
				clock.advance(25 * time.Hour)
			}
			if strings.Contains(logs.String(), "5ecre7t0ken") || strings.Contains(logs.String(), "too busy") {
				t.Fatalf("log holds the error text:\n%s", logs.String())
			}
			lines := logLines(t, &logs)
			loud := aboveInfo(lines)
			if len(loud) != rounds {
				t.Fatalf("%d lines above INFO, want one for each of the %d rounds:\n%s", len(loud), rounds, logs.String())
			}
			for i, line := range loud {
				if !hasFields(line, want[i]) {
					t.Errorf("round %d: line = %v, want %v", i+1, line, want[i])
				}
			}
			queued := map[string]any{"level": "INFO", "msg": "job state changed", "job_id": job.ID, "state": "queued"}
			if !slices.ContainsFunc(lines, func(line map[string]any) bool { return hasFields(line, queued) }) {
				t.Errorf("the state line of the queued job is gone:\n%s", logs.String())
			}
		})
	}
}
