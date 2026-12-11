package budget

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func clockAt(s string) func() time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return func() time.Time { return t }
}

func TestUnlimited(t *testing.T) {
	b := New(filepath.Join(t.TempDir(), "usage.json"), 0, Month)
	rem, limited, err := b.Remaining(context.Background())
	if err != nil || limited || rem != 0 {
		t.Fatalf("Remaining = %d %v %v", rem, limited, err)
	}
	if err := b.Record(context.Background(), 10); err != nil {
		t.Fatal(err)
	}
}

func TestRecordAndRemaining(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "usage.json")
	b := New(path, 1000, Month, WithClock(clockAt("2026-12-10T10:00:00Z")))
	ctx := context.Background()
	if err := b.Record(ctx, 300); err != nil {
		t.Fatal(err)
	}
	if err := b.Record(ctx, 200); err != nil {
		t.Fatal(err)
	}
	rem, limited, err := b.Remaining(ctx)
	if err != nil || !limited || rem != 500 {
		t.Fatalf("Remaining = %d %v %v", rem, limited, err)
	}
	// A new instance reads the persisted usage.
	b2 := New(path, 1000, Month, WithClock(clockAt("2026-12-31T23:59:59Z")))
	if rem, _, _ := b2.Remaining(ctx); rem != 500 {
		t.Errorf("persisted remaining = %d", rem)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm()&0o077 != 0 && !isWindows() {
		t.Errorf("usage file permissions: %v %v", st, err)
	}
}

func TestConcurrentInstancesPreserveUsage(t *testing.T) {
	const workers, records = 8, 20
	path := filepath.Join(t.TempDir(), "usage.json")
	now := WithClock(clockAt("2026-12-10T10:00:00Z"))
	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b := New(path, 1000, Day, now)
			<-start
			for range records {
				if err := b.Record(t.Context(), 1); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	remaining, limited, err := New(path, 1000, Day, now).Remaining(t.Context())
	if err != nil || !limited || remaining != 1000-workers*records {
		t.Fatalf("remaining=%d limited=%t err=%v, want %d", remaining, limited, err, 1000-workers*records)
	}
}

func TestConcurrentProcessesPreserveUsage(t *testing.T) {
	const workers, records = 4, 20
	const helperArg = "yt2aorg-budget-lock-helper"
	if os.Args[len(os.Args)-1] == helperArg {
		b := New("usage.json", 1000, Day, WithClock(clockAt("2026-12-10T10:00:00Z")))
		for range records {
			if err := b.Record(t.Context(), 1); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "usage.json")
	runBudgetHelpers(t, dir, "TestConcurrentProcessesPreserveUsage", helperArg, workers)
	remaining, limited, err := New(path, 1000, Day, WithClock(clockAt("2026-12-10T10:00:00Z"))).Remaining(t.Context())
	if err != nil || !limited || remaining != 1000-workers*records {
		t.Fatalf("remaining=%d limited=%t err=%v, want %d", remaining, limited, err, 1000-workers*records)
	}
}

func TestConcurrentProcessesCannotReserveBeyondCap(t *testing.T) {
	const workers = 4
	const helperArg = "yt2aorg-budget-reserve-helper"
	if os.Args[len(os.Args)-1] == helperArg {
		b := New("usage.json", 100, Day, WithClock(clockAt("2026-12-10T10:00:00Z")))
		accepted, err := b.RecordIfAvailable(t.Context(), 60)
		if err != nil {
			t.Fatal(err)
		}
		if accepted {
			fmt.Println("reservation-accepted")
		}
		return
	}
	dir := t.TempDir()
	accepted := 0
	for _, output := range runBudgetHelpers(t, dir, "TestConcurrentProcessesCannotReserveBeyondCap", helperArg, workers) {
		if strings.Contains(output, "reservation-accepted") {
			accepted++
		}
	}
	b := New(filepath.Join(dir, "usage.json"), 100, Day, WithClock(clockAt("2026-12-10T10:00:00Z")))
	remaining, limited, err := b.Remaining(t.Context())
	if accepted != 1 || err != nil || !limited || remaining != 40 {
		t.Fatalf("accepted=%d remaining=%d limited=%t err=%v", accepted, remaining, limited, err)
	}
}

func runBudgetHelpers(t *testing.T, dir, testName, helperArg string, workers int) []string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmds := make([]*exec.Cmd, workers)
	outputs := make([]bytes.Buffer, workers)
	var started []*exec.Cmd
	defer func() {
		for _, cmd := range started {
			if cmd.ProcessState == nil {
				_ = cmd.Wait()
			}
		}
	}()
	for i := range cmds {
		cmds[i] = exec.CommandContext(t.Context(), executable, "-test.run=^"+testName+"$", "--", helperArg) // #nosec G204 -- current test binary
		cmds[i].Dir = dir
		cmds[i].Stdout = &outputs[i]
		cmds[i].Stderr = &outputs[i]
		if err := cmds[i].Start(); err != nil {
			t.Fatal(err)
		}
		started = append(started, cmds[i])
	}
	results := make([]string, workers)
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("helper failed: %v: %s", err, outputs[i].String())
		}
		results[i] = outputs[i].String()
	}
	return results
}

func TestRecordWaitingForLockHonorsCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	unlock, err := lockUsage(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := unlock(); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	err = New(path, 1000, Day).Record(ctx, 1)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("record while locked: %v", err)
	}
}

func TestRecordReleasesLockAfterUsageError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	now := WithClock(clockAt("2026-12-10T10:00:00Z"))
	if err := New(path, 1000, Day, now).Record(t.Context(), 1); err == nil {
		t.Fatal("invalid usage was accepted")
	}
	if err := os.WriteFile(path, []byte(`{"period":"2026-12-10","bytes":0}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := New(path, 1000, Day, now).Record(ctx, 1); err != nil {
		t.Fatalf("record after error: %v", err)
	}
}

func TestPeriodRollover(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	ctx := context.Background()
	if err := New(path, 1000, Month, WithClock(clockAt("2026-12-31T23:00:00Z"))).Record(ctx, 900); err != nil {
		t.Fatal(err)
	}
	rem, _, _ := New(path, 1000, Month, WithClock(clockAt("2027-01-01T00:00:01Z"))).Remaining(ctx)
	if rem != 1000 {
		t.Errorf("after month rollover remaining = %d, want 1000", rem)
	}
	dayPath := filepath.Join(t.TempDir(), "usage.json")
	if err := New(dayPath, 1000, Day, WithClock(clockAt("2026-12-10T23:00:00Z"))).Record(ctx, 400); err != nil {
		t.Fatal(err)
	}
	if rem, _, _ := New(dayPath, 1000, Day, WithClock(clockAt("2026-12-11T00:00:00Z"))).Remaining(ctx); rem != 1000 {
		t.Errorf("after day rollover remaining = %d", rem)
	}
}

func TestOverspendClampsToZero(t *testing.T) {
	b := New(filepath.Join(t.TempDir(), "usage.json"), 100, Day, WithClock(clockAt("2026-12-10T10:00:00Z")))
	if err := b.Record(context.Background(), 250); err != nil {
		t.Fatal(err)
	}
	if rem, _, _ := b.Remaining(context.Background()); rem != 0 {
		t.Errorf("remaining = %d, want 0", rem)
	}
}

func TestConditionalRecordPreservesExhaustedBudget(t *testing.T) {
	b := New(filepath.Join(t.TempDir(), "usage.json"), 100, Day, WithClock(clockAt("2026-12-10T10:00:00Z")))
	if accepted, err := b.RecordIfAvailable(t.Context(), 100); err != nil || !accepted {
		t.Fatalf("reserve full budget: accepted=%t err=%v", accepted, err)
	}
	if accepted, err := b.RecordIfAvailable(t.Context(), 1); err != nil || accepted {
		t.Fatalf("reserve beyond budget: accepted=%t err=%v", accepted, err)
	}
	if err := b.Record(t.Context(), 50); err != nil {
		t.Fatalf("record already-transferred bytes: %v", err)
	}
	if remaining, limited, err := b.Remaining(t.Context()); err != nil || !limited || remaining != 0 {
		t.Fatalf("remaining=%d limited=%t err=%v", remaining, limited, err)
	}
}

func TestUsageOverflowCannotRestoreBudget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	now := WithClock(clockAt("2026-12-10T10:00:00Z"))
	b := New(path, 100, Day, now)
	for range 2 {
		if err := b.Record(context.Background(), math.MaxInt64); err != nil {
			t.Fatal(err)
		}
	}
	reopened := New(path, 100, Day, now)
	if rem, limited, err := reopened.Remaining(context.Background()); err != nil || !limited || rem != 0 {
		t.Fatalf("remaining = %d, limited = %t, err = %v; want exhausted budget", rem, limited, err)
	}
}

func TestNegativeStoredUsageIsRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	if err := os.WriteFile(path, []byte(`{"period":"2026-12-10","bytes":-1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	b := New(path, 100, Day, WithClock(clockAt("2026-12-10T10:00:00Z")))
	if _, _, err := b.Remaining(context.Background()); err == nil {
		t.Error("negative stored usage was accepted")
	}
	if err := b.Record(context.Background(), 1); err == nil {
		t.Error("record succeeded with negative stored usage")
	}
}

func TestCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := New(path, 100, Day).Remaining(context.Background()); err == nil {
		t.Fatal("want error for corrupt usage file")
	}
}

func TestInvalidUsageStateDoesNotRestoreBudget(t *testing.T) {
	tests := map[string]string{
		"null":          `null`,
		"empty":         `{}`,
		"missing bytes": `{"period":"2026-12-10"}`,
		"null bytes":    `{"period":"2026-12-10","bytes":null}`,
		"missing date":  `{"bytes":12}`,
		"invalid date":  `{"period":"2026-02-30","bytes":12}`,
		"invalid key":   `{"period":"anything","bytes":12}`,
		"old negative":  `{"period":"2026-12-09","bytes":-1}`,
		"future date":   `{"period":"2026-12-11","bytes":12}`,
		"future month":  `{"period":"2027-01","bytes":12}`,
	}
	for name, contents := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "usage.json")
			if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
				t.Fatal(err)
			}
			b := New(path, 100, Day, WithClock(clockAt("2026-12-10T10:00:00Z")))
			if _, limited, err := b.Remaining(t.Context()); !limited || err == nil {
				t.Fatalf("invalid usage accepted: limited=%t err=%v", limited, err)
			}
			if err := b.Record(t.Context(), 1); err == nil {
				t.Fatal("invalid usage was overwritten")
			}
			data, err := os.ReadFile(path) // #nosec G304 -- path is under this test's TempDir
			if err != nil || string(data) != contents {
				t.Fatalf("usage file changed: %q, err=%v", data, err)
			}
		})
	}
}

func TestChangingPeriodDoesNotRestoreBudgetMidMonth(t *testing.T) {
	tests := []struct {
		name       string
		configured Period
		stored     string
		wantErr    bool
	}{
		{"month to day", Day, "2026-12", true},
		{"day to month", Month, "2026-12-09", true},
		{"old month to day", Day, "2026-11", false},
		{"old day to month", Month, "2026-11-30", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "usage.json")
			data := []byte(`{"period":"` + tt.stored + `","bytes":90}`)
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			b := New(path, 100, tt.configured, WithClock(clockAt("2026-12-10T10:00:00Z")))
			remaining, limited, err := b.Remaining(t.Context())
			if (err != nil) != tt.wantErr || !limited {
				t.Fatalf("remaining=%d limited=%t err=%v", remaining, limited, err)
			}
			if !tt.wantErr && remaining != 100 {
				t.Fatalf("new period remaining = %d, want 100", remaining)
			}
			if tt.wantErr {
				if err := b.Record(t.Context(), 1); err == nil {
					t.Fatal("period change overwrote overlapping usage")
				}
			}
		})
	}
}

func TestNegativeRecordIgnored(t *testing.T) {
	b := New(filepath.Join(t.TempDir(), "usage.json"), 100, Day)
	if err := b.Record(context.Background(), -5); err != nil {
		t.Fatal(err)
	}
	if rem, _, _ := b.Remaining(context.Background()); rem != 100 {
		t.Errorf("remaining = %d", rem)
	}
}

func TestCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b := New(filepath.Join(t.TempDir(), "usage.json"), 100, Day)
	if _, _, err := b.Remaining(ctx); err == nil {
		t.Error("Remaining should fail on cancelled context")
	}
	if err := b.Record(ctx, 1); err == nil {
		t.Error("Record should fail on cancelled context")
	}
}

func TestReadAndWriteErrors(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	// The usage path is a directory: reading fails.
	if _, _, err := New(dir, 100, Day).Remaining(ctx); err == nil {
		t.Error("Remaining on a directory should fail")
	}
	if err := New(dir, 100, Day).Record(ctx, 1); err == nil {
		t.Error("Record on a directory should fail")
	}
	// The parent is a regular file: creating the directory fails.
	parent := filepath.Join(dir, "file")
	if err := os.WriteFile(parent, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := New(filepath.Join(parent, "usage.json"), 100, Day).Record(ctx, 1); err == nil {
		t.Error("Record under a file should fail")
	}
}

func TestSaveIntoReadOnlyDirectory(t *testing.T) {
	if isWindows() || os.Geteuid() == 0 {
		t.Skip("needs Unix permissions and a non-root user")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // directories need the execute bit
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // restore so TempDir cleanup works
	if err := New(filepath.Join(dir, "usage.json"), 100, Day).Record(context.Background(), 1); err == nil {
		t.Error("Record into a read-only directory should fail")
	}
}

func TestResetAtUsesNextUTCPeriod(t *testing.T) {
	now := time.Date(2026, time.December, 10, 16, 30, 0, 0, time.UTC)
	day := New("", 1, Day, WithClock(func() time.Time { return now })).ResetAt()
	if want := time.Date(2026, time.December, 11, 0, 0, 0, 0, time.UTC); !day.Equal(want) {
		t.Fatalf("day reset = %s, want %s", day, want)
	}
	month := New("", 1, Month, WithClock(func() time.Time { return now })).ResetAt()
	if want := time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC); !month.Equal(want) {
		t.Fatalf("month reset = %s, want %s", month, want)
	}
}
