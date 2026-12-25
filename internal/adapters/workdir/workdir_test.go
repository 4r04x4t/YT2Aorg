package workdir

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// holderEnv makes the test program create a directory in its working directory,
// tell its name, and keep it until it is killed.
const holderEnv = "YT2AORG_WORKDIR_HOLDER"

func TestMain(m *testing.M) {
	if os.Getenv(holderEnv) != "" {
		dir, _, err := Dirs{}.Create(".")
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, "video.mp4"), make([]byte, 1000), 0o600)
		}
		if err != nil {
			panic(err)
		}
		_, _ = os.Stdout.WriteString(dir + "\n")
		time.Sleep(time.Hour)
	}
	os.Exit(m.Run())
}

func create(t *testing.T, base string) (dir string, remove func() error) {
	t.Helper()
	dir, remove, err := Dirs{}.Create(base)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "video.mp4"), "video")
	return dir, remove
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, entry := range entries {
		found = append(found, entry.Name())
	}
	return found
}

func leftovers(t *testing.T, base string) []Leftover {
	t.Helper()
	found, err := Dirs{}.RemoveLeftovers(base)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestRemoveDeletesTheDirectory(t *testing.T) {
	base := filepath.Join(t.TempDir(), "work", "deeper")
	dir, remove := create(t, base)
	other, removeOther := create(t, base)
	if dir == other || filepath.Dir(dir) != base {
		t.Fatalf("directories are %s and %s", dir, other)
	}
	write(t, filepath.Join(dir, "extras", "chat", "chat.json"), "chat")
	if err := remove(); err != nil {
		t.Fatal(err)
	}
	if left := names(t, base); !slices.Equal(left, []string{filepath.Base(other)}) {
		t.Fatalf("left are %v", left)
	}
	if err := removeOther(); err != nil {
		t.Fatal(err)
	}
}

// The program that made a directory is killed, as by a power failure. It cannot
// say goodbye, and before that nobody may touch its files.
func TestDirectoryOfAKilledProgramIsRemoved(t *testing.T) {
	base := t.TempDir()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	holder := exec.Command(program) // #nosec G204 -- this test program
	holder.Dir, holder.Env = base, append(os.Environ(), holderEnv+"=1")
	out, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Process.Kill() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, strings.TrimSpace(line))

	if found := leftovers(t, base); len(found) != 0 {
		t.Fatalf("while the program runs: %v", found)
	}
	if _, err := os.Stat(filepath.Join(dir, "video.mp4")); err != nil {
		t.Fatal(err)
	}

	if err := holder.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = holder.Wait()
	if found := leftovers(t, base); !slices.Equal(found, []Leftover{{Path: dir, Size: 1000}}) {
		t.Fatalf("after its death: %v", found)
	}
	if left := names(t, base); len(left) != 0 {
		t.Fatalf("left are %v", left)
	}
}

// abandon makes a directory look like one of a killed run.
func abandon(t *testing.T, base, name string, files ...string) string {
	t.Helper()
	dir := filepath.Join(base, name)
	for _, file := range append(files, lockName) {
		write(t, filepath.Join(dir, file), "x")
	}
	return dir
}

func TestOnlyOwnUnusedDirectoriesAreRemoved(t *testing.T) {
	outside := t.TempDir()
	base := filepath.Join(outside, "work")
	inUse, remove := create(t, base)
	defer func() { _ = remove() }()
	gone := abandon(t, base, "yt2aorg-1", "video.mp4", "extras/chat/chat.json")
	// Live recordings are in directories named after their job.
	abandon(t, base, "0a1b2c3d4e5f", "live-000001.mkv", "held/live-000002.mkv")
	abandon(t, base, "yt2aorg-login-77-123", "cookies.txt")
	abandon(t, base, "yt2aorg-1x", "video.mp4")
	abandon(t, base, "my-yt2aorg-1", "video.mp4")
	write(t, filepath.Join(base, "yt2aorg-2"), "a file")
	write(t, filepath.Join(outside, "yt2aorg-3", lockName), "")
	if err := os.Symlink(filepath.Join(outside, "yt2aorg-3"), filepath.Join(base, "yt2aorg-4")); err != nil {
		t.Logf("no links on this system: %v", err)
	}
	before := names(t, base)

	if found := leftovers(t, base); !slices.Equal(found, []Leftover{{Path: gone, Size: 3}}) {
		t.Fatalf("found %v, want only %s", found, gone)
	}
	want := slices.DeleteFunc(before, func(name string) bool { return name == "yt2aorg-1" })
	if left := names(t, base); !slices.Equal(left, want) {
		t.Fatalf("left are %v, want %v", left, want)
	}
	for _, path := range []string{
		filepath.Join(inUse, "video.mp4"), filepath.Join(outside, "yt2aorg-3", lockName),
		filepath.Join(base, "0a1b2c3d4e5f", "held", "live-000002.mkv"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Error(err)
		}
	}
}

// What a leftover links to is not part of it.
func TestLinksInALeftoverAreNotFollowed(t *testing.T) {
	outside := t.TempDir()
	base := filepath.Join(outside, "work")
	write(t, filepath.Join(outside, "photos", "holiday.jpg"), "photo")
	dir := abandon(t, base, "yt2aorg-1", "video.mp4")
	if err := os.Symlink(filepath.Join(outside, "photos"), filepath.Join(dir, "photos")); err != nil {
		t.Skipf("no links on this system: %v", err)
	}
	// Nor may the lock be somewhere else.
	other := filepath.Join(base, "yt2aorg-2")
	write(t, filepath.Join(other, "video.mp4"), "video")
	if err := os.Symlink(filepath.Join(outside, "photos", "holiday.jpg"), filepath.Join(other, lockName)); err != nil {
		t.Fatal(err)
	}
	found := leftovers(t, base)
	if len(found) != 2 || found[0].Path != dir || found[0].Err != nil || found[1].Path != other || found[1].Err == nil {
		t.Fatalf("found %v", found)
	}
	if left := names(t, filepath.Join(outside, "photos")); len(left) != 1 {
		t.Fatalf("the directory behind the link holds %v", left)
	}
}

func TestDirectoryWithoutALockStays(t *testing.T) {
	base := t.TempDir()
	old := filepath.Join(base, "yt2aorg-1")
	write(t, filepath.Join(old, "video.mp4"), "video")
	fresh, forgotten := filepath.Join(base, "yt2aorg-2"), filepath.Join(base, "yt2aorg-3")
	for _, dir := range []string{fresh, forgotten} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	long := time.Now().Add(-2 * emptyAge)
	for _, dir := range []string{old, forgotten} {
		if err := os.Chtimes(dir, long, long); err != nil {
			t.Fatal(err)
		}
	}
	if found := leftovers(t, base); !slices.Equal(found, []Leftover{{Path: old, Err: ErrNoOwner}}) {
		t.Fatalf("found %v, want a hint about %s", found, old)
	}
	if left := names(t, base); !slices.Equal(left, []string{"yt2aorg-1", "yt2aorg-2"}) {
		t.Fatalf("left are %v", left)
	}
}

// A yt-dlp whose program was killed goes on for a moment and adds files while
// the directory is deleted.
func TestWriterThatOutlivedItsRunDoesNotSaveTheDirectory(t *testing.T) {
	base := t.TempDir()
	for round, end := 0, time.Now().Add(time.Second); time.Now().Before(end); round++ {
		dir := abandon(t, base, "yt2aorg-"+strconv.Itoa(round), "video.mp4")
		stop, stopped := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(stopped)
			for n := 0; ; n++ {
				select {
				case <-stop:
					return
				default:
					_ = os.WriteFile(filepath.Join(dir, strconv.Itoa(n)), nil, 0o600)
					time.Sleep(10 * time.Microsecond) // deleting has to be faster
				}
			}
		}()
		_ = leftovers(t, base) // may fail
		close(stop)
		<-stopped
		for _, found := range leftovers(t, base) {
			if found.Err != nil {
				t.Fatalf("round %d, after the writer ended: %v", round, found)
			}
		}
		if left := names(t, base); len(left) != 0 {
			t.Fatalf("round %d: left are %v", round, left)
		}
	}
}

// The test after this one meets these moments only by chance.
func TestLockFileThatACleaningHasReached(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, lockName)
	lock, err := own(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if !untouched(lock, path) {
		t.Error("a new lock file does not count")
	}
	if err := lock.Truncate(1); err != nil {
		t.Fatal(err)
	}
	if untouched(lock, path) {
		t.Error("the lock file of a directory that is being deleted counts")
	}
	// Deleted, and in its place the one of somebody else.
	if err := lock.Truncate(0); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".old"); err != nil {
		t.Skipf("this system renames no open file: %v", err)
	}
	if untouched(lock, path) {
		t.Error("a deleted lock file counts")
	}
	write(t, path, "")
	if untouched(lock, path) {
		t.Error("the lock file of somebody else counts")
	}
}

// Another program may start, and look for leftovers, at any moment.
func TestNewDirectoriesSurviveACleaningAtTheSameTime(t *testing.T) {
	base := t.TempDir()
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
				_, _ = Dirs{}.RemoveLeftovers(base)
			}
		}
	}()
	defer func() {
		close(stop)
		<-stopped
	}()
	for end := time.Now().Add(time.Second); time.Now().Before(end); {
		dir, remove, err := Dirs{}.Create(base)
		if err != nil {
			t.Fatal(err)
		}
		runtime.Gosched()
		if _, err := os.Stat(filepath.Join(dir, lockName)); err != nil {
			t.Fatalf("a directory in use was deleted, or would never be: %v", err)
		}
		if err := remove(); err != nil {
			t.Fatal(err)
		}
	}
}

// Whatever cannot be opened as a lock file proves nothing.
func TestStrangeLockFileKeepsTheDirectory(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "yt2aorg-1")
	write(t, filepath.Join(dir, lockName, "file"), "x")
	if found := leftovers(t, base); len(found) != 1 || found[0].Path != dir || found[0].Err == nil {
		t.Fatalf("found %v", found)
	}
	if left := names(t, base); len(left) != 1 {
		t.Fatalf("left are %v", left)
	}
}

func TestErrorsWhileADirectoryIsMadeOrRemoved(t *testing.T) {
	base := filepath.Join(t.TempDir(), "work")
	_, remove := create(t, base)
	if err := os.RemoveAll(base); err != nil {
		t.Skipf("this system deletes no open file: %v", err)
	}
	if err := remove(); err == nil {
		t.Error("the missing work directory was not noticed")
	}
	if lock, err := own(base); err == nil {
		t.Errorf("own = %v without a directory", lock)
	}
}

func TestNoWorkDirectoryHasNoLeftovers(t *testing.T) {
	base := t.TempDir()
	if found := leftovers(t, filepath.Join(base, "missing")); found != nil {
		t.Fatalf("missing directory: %v", found)
	}
	file := filepath.Join(base, "file")
	write(t, file, "x")
	if _, err := (Dirs{}).RemoveLeftovers(file); err == nil {
		t.Fatal("a file was accepted as the work directory")
	}
	if _, _, err := (Dirs{}).Create(file); err == nil {
		t.Fatal("a directory was made in a file")
	}
}
