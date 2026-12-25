package webstate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func hash(n int) string { return fmt.Sprintf("%064x", n) }

func open(t *testing.T, dir string) *Store {
	t.Helper()
	store, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func login(user int64, created time.Time) domain.WebLogin {
	return domain.WebLogin{UserID: user, CreatedAt: created, ExpiresAt: created.Add(10 * time.Minute)}
}

func TestLoginIsTakenOnce(t *testing.T) {
	t.Parallel()

	store, now := open(t, filepath.Join(t.TempDir(), "data")), time.Now().UTC()
	if err := store.SaveLogin(t.Context(), hash(1), login(7, now)); err != nil {
		t.Fatal(err)
	}
	var winners atomic.Int32
	var group sync.WaitGroup
	for range 50 {
		group.Go(func() {
			got, err := store.TakeLogin(t.Context(), hash(1))
			switch {
			case err == nil && got.UserID == 7 && got.ExpiresAt.Equal(now.Add(10*time.Minute)):
				winners.Add(1)
			case !errors.Is(err, domain.ErrWebLoginInvalid):
				t.Errorf("err = %v", err)
			}
		})
	}
	group.Wait()
	if winners.Load() != 1 {
		t.Fatalf("%d callers got the link", winners.Load())
	}
	for _, bad := range []string{"", "../sessions", hash(1)[1:], strings.ToUpper(hash(0xabc)), hash(1) + "/x"} {
		if _, err := store.TakeLogin(t.Context(), bad); !errors.Is(err, domain.ErrWebLoginInvalid) {
			t.Errorf("%q: %v", bad, err)
		}
		if err := store.SaveLogin(t.Context(), bad, login(1, now)); err == nil {
			t.Errorf("%q was saved", bad)
		}
	}
}

func TestOldLoginsAreForgotten(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	store, now := open(t, dir), time.Now().UTC()
	save := func(n int, user int64, at time.Time) {
		t.Helper()
		if err := store.SaveLogin(t.Context(), hash(n), login(user, at)); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(n int) bool {
		_, err := os.Lstat(filepath.Join(dir, "web", "logins", hash(n)+".json"))
		return err == nil
	}
	save(100, 2, now.Add(-time.Hour)) // expired, of another user
	save(101, 2, now)
	for n := range 6 {
		save(n, 1, now.Add(time.Duration(n)*time.Second))
	}
	if exists(100) || exists(0) || exists(1) || !exists(2) || !exists(5) || !exists(101) {
		t.Error("the wrong links were kept")
	}
	if err := os.WriteFile(filepath.Join(dir, "web", "logins", hash(9)+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.TakeLogin(t.Context(), hash(9)); !errors.Is(err, domain.ErrWebLoginInvalid) || exists(9) {
		t.Errorf("damaged link: %v", err)
	}
	if err := store.DropLogins(t.Context()); err != nil || exists(5) || exists(101) {
		t.Errorf("links are left: %v", err)
	}
}

func TestSessionsSurviveARestart(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	store := open(t, dir)
	if sessions, err := store.LoadSessions(t.Context()); err != nil || sessions.Instance != "" {
		t.Fatalf("empty = %+v %v", sessions, err)
	}
	want := domain.WebSessions{
		Instance: "5eed0001", Languages: map[int64]string{0: "hu"},
		Sessions: map[string]domain.WebSession{hash(1): {UserID: 3, ExpiresAt: time.Now().UTC()}},
	}
	if err := store.SaveSessions(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	got, err := open(t, dir).LoadSessions(t.Context())
	if err != nil || got.Instance != want.Instance || got.Languages[0] != "hu" || got.Sessions[hash(1)].UserID != 3 {
		t.Fatalf("loaded = %+v %v", got, err)
	}
	if runtime.GOOS != "windows" {
		for _, name := range []string{"web", "web/logins", "web/sessions.json"} {
			info, err := os.Stat(filepath.Join(dir, name))
			if err != nil || info.Mode().Perm()&0o077 != 0 {
				t.Errorf("%s: mode %v, %v", name, info.Mode(), err)
			}
		}
	}
	for range 2 {
		wantErr(t, "drop", store.DropSessions(t.Context()), nil)
	}
	if got, err := open(t, dir).LoadSessions(t.Context()); err != nil || len(got.Sessions) != 0 {
		t.Errorf("dropped sessions = %+v %v", got, err)
	}
}

func TestDamagedSessionsAreSetAside(t *testing.T) {
	t.Parallel()

	for name, content := range map[string]string{"half": `{"instance": "x`, "large": strings.Repeat(" ", maxFile+1)} {
		dir, logs := t.TempDir(), &bytes.Buffer{}
		open(t, dir)
		file := filepath.Join(dir, "web", "sessions.json")
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		// A crash between the temporary file and the rename leaves this behind.
		if err := os.WriteFile(file+".tmp-x", []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		store, err := Open(dir, slog.New(slog.NewTextHandler(logs, nil)))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = store.Close() }()
		sessions, err := store.LoadSessions(t.Context())
		if err != nil || len(sessions.Sessions) != 0 || !strings.Contains(logs.String(), "damaged") {
			t.Errorf("%s: %+v %v, log %s", name, sessions, err, logs)
		}
		if _, err := os.Stat(file + ".damaged"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestDirectoryMustBePrivate(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("file modes say nothing on Windows")
	}
	for name, prepare := range map[string]func(dir, outside string) error{
		"open to others": func(dir, _ string) error {
			return errors.Join(os.Mkdir(filepath.Join(dir, "web"), 0o700), os.Chmod(filepath.Join(dir, "web"), 0o755)) // #nosec G302 -- the test needs an open directory
		},
		"web is a link": func(dir, outside string) error { return os.Symlink(outside, filepath.Join(dir, "web")) },
		"logins is a link": func(dir, outside string) error {
			return errors.Join(os.Mkdir(filepath.Join(dir, "web"), 0o700), os.Symlink(outside, filepath.Join(dir, "web", "logins")))
		},
		"web is a file": func(dir, _ string) error { return os.WriteFile(filepath.Join(dir, "web"), nil, 0o600) },
	} {
		dir, outside := t.TempDir(), t.TempDir()
		if err := prepare(dir, outside); err != nil {
			t.Fatal(err)
		}
		if store, err := Open(dir, nil); !errors.Is(err, ErrNotPrivate) {
			t.Errorf("%s: %v %v", name, store, err)
		}
	}
	// A link that appears later does not lead out of the directory either.
	dir, outside := t.TempDir(), t.TempDir()
	store := open(t, dir)
	logins := filepath.Join(dir, "web", "logins")
	if err := errors.Join(os.Remove(logins), os.Symlink(outside, logins)); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveLogin(t.Context(), hash(1), login(0, time.Now())); err == nil {
		t.Error("a link was written through a symbolic link")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("files outside: %v %v", entries, err)
	}
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s: err = %v, want %v", what, err, want)
	}
}

func TestLockTellsWhetherAServerRuns(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if Exists(dir) {
		t.Error("a directory without a server exists")
	}
	first, second := open(t, dir), open(t, dir)
	_, err := first.Running(t.Context())
	wantErr(t, "nobody runs", err, ErrNotRunning)
	release, err := first.Lock(t.Context())
	wantErr(t, "lock", err, nil)
	server := Server{Listen: "127.0.0.1:8091", Base: "http://127.0.0.1:8091", LoginSeconds: 600}
	wantErr(t, "announce", first.Announce(server), nil)
	_, err = second.Lock(t.Context())
	wantErr(t, "a second server", err, ErrRunning)
	got, err := second.Running(t.Context())
	wantErr(t, "running", err, nil)
	if free, err := second.Free(); err != nil || free || got != server || !Exists(dir) {
		t.Errorf("free = %v %v, running = %+v", free, err, got)
	}
	release()
	_, err = second.Running(t.Context())
	wantErr(t, "after the end", err, ErrNotRunning)
}

func TestNextServerStartsWithoutADescription(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	first, second := open(t, dir), open(t, dir)
	release, err := first.Lock(t.Context())
	wantErr(t, "first lock", err, nil)
	wantErr(t, "announce", first.Announce(Server{Listen: "old"}), nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = second.Lock(ctx)
	wantErr(t, "a cancelled start", err, context.Canceled)
	release()
	release, err = second.Lock(t.Context())
	wantErr(t, "second lock", err, nil)
	defer release()
	short, stop := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer stop()
	_, err = first.Running(short)
	wantErr(t, "a server that has not said where it is", err, context.DeadlineExceeded)
}

// TestKilledServerLeavesNoLock starts this test binary again as the server and
// kills it.
func TestKilledServerLeavesNoLock(t *testing.T) {
	if dir := os.Getenv("WEBSTATE_TEST_SERVER"); dir != "" {
		store, err := Open(dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Lock(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := store.Announce(Server{Listen: "127.0.0.1:1"}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		return
	}
	dir := t.TempDir()
	command := exec.Command(os.Args[0], "-test.run=^TestKilledServerLeavesNoLock$") // #nosec G204 G702 -- this test itself
	command.Env = append(os.Environ(), "WEBSTATE_TEST_SERVER="+dir)
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	store := open(t, dir)
	running := false
	for range 600 {
		if server, err := store.Running(t.Context()); err == nil && server.Listen == "127.0.0.1:1" {
			running = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = command.Wait()
	if !running {
		t.Fatal("the server did not start")
	}
	if _, err := os.Stat(filepath.Join(dir, "web", "server.json")); err != nil {
		t.Errorf("the description is expected to stay: %v", err)
	}
	if _, err := store.Running(t.Context()); !errors.Is(err, ErrNotRunning) {
		t.Errorf("a killed server still counts as running: %v", err)
	}
}

func TestDirectoryThatCannotBeWritten(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(file, "data"), nil); err == nil {
		t.Error("a file is no directory")
	}
	store, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	if err := store.SaveSessions(t.Context(), domain.WebSessions{}); err == nil {
		t.Error("a closed store was written")
	}
	if _, err := store.LoadSessions(t.Context()); err == nil {
		t.Error("a closed store was read")
	}
	if _, err := store.Free(); err == nil {
		t.Error("a closed store was locked")
	}
	if err := store.DropLogins(t.Context()); err == nil {
		t.Error("a closed store was emptied")
	}
}

// TestClosedStoreAnswersWithErrors is a request that still runs while the server
// stops: it must not look like a login that worked or like a free directory.
func TestClosedStoreAnswersWithErrors(t *testing.T) {
	t.Parallel()

	store := open(t, t.TempDir())
	wantErr(t, "save a login", store.SaveLogin(t.Context(), hash(1), login(5, time.Now())), nil)
	wantErr(t, "close", store.Close(), nil)

	_, takeErr := store.TakeLogin(t.Context(), hash(1))
	_, loadErr := store.LoadSessions(t.Context())
	_, lockErr := store.Lock(t.Context())
	free, freeErr := store.Free()
	_, runningErr := store.Running(t.Context())
	for what, err := range map[string]error{
		"save a login": store.SaveLogin(t.Context(), hash(2), login(5, time.Now())), "take a login": takeErr,
		"drop the logins": store.DropLogins(t.Context()), "load": loadErr,
		"save": store.SaveSessions(t.Context(), domain.WebSessions{}), "lock": lockErr, "free": freeErr,
		"drop the sessions": store.DropSessions(t.Context()),
		"running":           runningErr, "announce": store.Announce(Server{}),
	} {
		wantErr(t, what, err, os.ErrClosed)
	}
	if free {
		t.Error("a directory that cannot be read counts as free")
	}
}
