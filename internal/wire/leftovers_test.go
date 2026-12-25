package wire

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/workdir"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
)

// leftoverSystem returns a wiring whose work directory and RAM disk hold what a
// killed run left, a video of an older version, and the footage of a live job.
func leftoverSystem(t *testing.T) (w *wiring, cfg config.Config, paths config.Paths, gone, stay []string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake yt-dlp")
	}
	sys, home := testSystem(t)
	w = &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	fakeYtDlp(t, w, paths)
	if _, err := w.SaveCredentials(t.Context(), "ACCESS", "SECRET"); err != nil {
		t.Fatal(err)
	}
	cfg = config.Default()
	cfg.WorkDir, cfg.RAMDisk = filepath.Join(home, "work"), filepath.Join(home, "ram")
	gone = []string{filepath.Join(cfg.WorkDir, "yt2aorg-11"), filepath.Join(cfg.RAMDisk, "yt2aorg-12")}
	stay = []string{filepath.Join(cfg.WorkDir, "yt2aorg-13"), filepath.Join(cfg.WorkDir, "0a1b2c3d")}
	for _, dir := range append(gone, stay...) {
		if err := errors.Join(os.MkdirAll(dir, 0o700),
			os.WriteFile(filepath.Join(dir, "video.mkv"), make([]byte, 2000), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range append(gone, stay[1]) {
		if err := os.WriteFile(filepath.Join(dir, ".yt2aorg.lock"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return w, cfg, paths, gone, stay
}

func checkDirs(t *testing.T, gone, stay []string) {
	t.Helper()
	for _, dir := range gone {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there: %v", dir, err)
		}
	}
	for _, dir := range stay {
		if _, err := os.Stat(filepath.Join(dir, "video.mkv")); err != nil {
			t.Errorf("deleted: %v", err)
		}
	}
}

func TestArchiveRemovesWhatAKilledRunLeft(t *testing.T) {
	w, cfg, paths, gone, stay := leftoverSystem(t)
	var events []app.Event
	onEvent := func(event app.Event) { events = append(events, event) }
	if _, err := w.newRunner(t.Context(), cfg, paths, false, onEvent); err != nil {
		t.Fatal(err)
	}
	checkDirs(t, nil, append(gone, stay...)) // a dry run changes nothing
	runner, err := w.newRunner(t.Context(), cfg, paths, true, onEvent)
	if err != nil {
		t.Fatal(err)
	}
	checkDirs(t, gone, stay)
	want := []app.Event{
		{Kind: app.EventRemoved, Detail: gone[0] + " (2.0 kB)"},
		{Kind: app.EventLeftover, Detail: stay[0]},
		{Kind: app.EventRemoved, Detail: gone[1] + " (2.0 kB)"},
	}
	if len(events) != len(want) {
		t.Fatalf("events = %+v", events)
	}
	for i := range want {
		if events[i] != want[i] {
			t.Errorf("event %d = %+v, want %+v", i, events[i], want[i])
		}
	}
	// What this run makes can be recognized later.
	if archiver, ok := runner.(*app.Archiver); !ok || archiver.Dirs != (workdir.Dirs{}) {
		t.Errorf("runner = %+v", runner)
	}
	if _, err := w.newRunner(t.Context(), cfg, paths, true, nil); err != nil {
		t.Fatal(err)
	}
}

func TestServeRemovesWhatAKilledRunLeft(t *testing.T) {
	w, cfg, paths, gone, stay := leftoverSystem(t)
	cfg.Streams = "separate" // there is no ffmpeg
	logs := &bytes.Buffer{}
	w.sys.LogOutput = logs
	w.sys.BuildServer = func(context.Context, config.Config, config.Paths, *slog.Logger) ([]ServerComponent, io.Closer, error) {
		checkDirs(t, gone, stay) // before the first job
		return nil, nil, nil
	}
	if err := w.serve(t.Context(), cfg, paths); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"path=" + gone[0] + " bytes=2000", "path=" + gone[1] + " bytes=2000", "level=WARN", "path=" + stay[0]} {
		if !strings.Contains(logs.String(), line) {
			t.Errorf("the log lacks %q:\n%s", line, logs)
		}
	}
	if strings.Contains(logs.String(), stay[1]) {
		t.Errorf("the log speaks of a live recording:\n%s", logs)
	}
}

// Files that cannot be deleted are reported and do not keep the program from
// working.
func TestLeftoversThatCannotBeRemoved(t *testing.T) {
	w, cfg, paths, gone, _ := leftoverSystem(t)
	if os.Geteuid() == 0 {
		t.Skip("root may delete everything")
	}
	inside := filepath.Join(gone[0], "extras")
	if err := errors.Join(os.Mkdir(inside, 0o700), os.WriteFile(filepath.Join(inside, "chat.json"), nil, 0o600), os.Chmod(inside, 0o500)); err != nil { // #nosec G302 -- test directory
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(inside, 0o700) }) // #nosec G302 -- test directory
	var warnings []string
	if _, err := w.newRunner(t.Context(), cfg, paths, true, func(event app.Event) {
		if event.Kind == app.EventWarning {
			warnings = append(warnings, event.Detail)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], gone[0]) {
		t.Errorf("warnings = %q", warnings)
	}
	checkDirs(t, gone[1:], nil)
}
