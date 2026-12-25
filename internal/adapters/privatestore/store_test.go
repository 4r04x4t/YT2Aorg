package privatestore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

var when = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

// work writes the files of a finished download.
func work(t *testing.T, files map[string]string) []domain.File {
	t.Helper()
	dir := t.TempDir()
	var list []domain.File
	for _, name := range []string{"v.info.json", "v.description", "v.mkv", "chat/index.html", "seg-1.mkv", "seg-2.mkv"} {
		content, ok := files[name]
		if !ok {
			continue
		}
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil { //nolint:gosec // G306: as yt-dlp does
			t.Fatal(err)
		}
		list = append(list, domain.File{Name: name, Path: path, Size: int64(len(content))})
	}
	return list
}

func item(files []domain.File) domain.KeptItem {
	return domain.KeptItem{
		Item:  domain.Item{Identifier: "youtube-v", Metadata: domain.Metadata{"title": {"A <b>film</b>"}, "collection": {"a", "b"}}, Files: files},
		Title: "A <b>film</b>", URL: "https://www.youtube.com/watch?v=v", Site: "youtube.com", VideoID: "v", Extractor: "youtube",
		ChannelID: "UCx", Channel: "Name", Availability: "subscriber_only", AgeLimit: 18, OwnerID: 7, CapturedAt: when,
	}
}

func video() map[string]string {
	return map[string]string{"v.info.json": `{"id":"v"}`, "v.description": "text", "v.mkv": "film", "chat/index.html": "<p>"}
}

func TestKeepACompleteItem(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	store := New(dir)
	files := work(t, video())
	want := item(files)
	if err := store.Keep(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	for _, file := range files { // the work directory is deleted afterwards
		if err := os.Remove(file.Path); err != nil {
			t.Fatal(err)
		}
	}
	got, err := New(dir).Kept(t.Context(), "youtube-v")
	if err != nil {
		t.Fatal(err)
	}
	for i, file := range got.Files {
		raw, err := os.ReadFile(file.Path)
		if err != nil || string(raw) != video()[file.Name] || file.Size != int64(len(raw)) {
			t.Errorf("%s: %q, %v", file.Name, raw, err)
		}
		wantMode(t, file.Path, 0o600)
		got.Files[i].Path = files[i].Path
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	wantMode(t, dir, 0o700)
	wantHas(t, store, "youtube-v", true)
	wantHas(t, store, "youtube-w", false)
}

// wantMode checks who may read a file or directory, where the system knows that.
func wantMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s has mode %v, want %v", path, got, want)
	}
}

// wantHas checks whether the folder has a complete item.
func wantHas(t *testing.T, store *Store, identifier string, want bool) {
	t.Helper()
	if has, err := store.Has(t.Context(), identifier); err != nil || has != want {
		t.Errorf("Has(%s) = %t, %v; want %t", identifier, has, err, want)
	}
}

// wantNoItems checks that the list of complete items is empty.
func wantNoItems(t *testing.T, store *Store) {
	t.Helper()
	if items, err := store.KeptItems(t.Context()); err != nil || len(items) != 0 {
		t.Errorf("listed: %v, %v", items, err)
	}
}

func TestKeepAgain(t *testing.T) {
	store := New(t.TempDir())
	if err := store.Keep(t.Context(), item(work(t, video()))); err != nil {
		t.Fatal(err)
	}
	if err := store.Keep(t.Context(), item(work(t, video()))); err != nil {
		t.Errorf("the same item again: %v", err)
	}
	changed := video()
	changed["v.mkv"] = "Film"
	if err := store.Keep(t.Context(), item(work(t, changed))); !errors.Is(err, domain.ErrRemoteFileDiffers) {
		t.Errorf("another video: %v", err)
	}
	if raw := content(t, store, "v.mkv"); raw != "film" {
		t.Errorf("the kept file was replaced by %q", raw)
	}
}

func content(t *testing.T, store *Store, name string) string {
	t.Helper()
	kept, err := store.read("youtube-v")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range kept.Files {
		if file.Name == name {
			raw, err := os.ReadFile(file.Path)
			if err != nil {
				t.Fatal(err)
			}
			return string(raw)
		}
	}
	return ""
}

func TestKeepNeedsEveryFile(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	for name, spoil := range map[string]func(*domain.KeptItem){
		"a file is gone":              func(k *domain.KeptItem) { k.Files[1].Path += ".gone" },
		"a file has another size":     func(k *domain.KeptItem) { k.Files[2].Size++ },
		"a file is a link":            func(k *domain.KeptItem) { k.Files[2].Path = link(t, k.Files[2].Path) },
		"no files":                    func(k *domain.KeptItem) { k.Files = nil },
		"a name twice":                func(k *domain.KeptItem) { k.Files[1].Name = k.Files[0].Name },
		"a name outside":              func(k *domain.KeptItem) { k.Files[0].Name = "../../escape" },
		"an absolute name":            func(k *domain.KeptItem) { k.Files[0].Name = "/etc/escape" },
		"an identifier outside":       func(k *domain.KeptItem) { k.Identifier = "../escape" },
		"an identifier that is a dot": func(k *domain.KeptItem) { k.Identifier = ".." },
		"a hidden identifier":         func(k *domain.KeptItem) { k.Identifier = ".new-1" },
		"no identifier":               func(k *domain.KeptItem) { k.Identifier = "" },
	} {
		t.Run(name, func(t *testing.T) {
			broken := item(work(t, video()))
			spoil(&broken)
			if err := store.Keep(t.Context(), broken); err == nil {
				t.Fatal("it was kept")
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 0 {
				t.Errorf("left behind: %v", entries)
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "escape")); err == nil {
				t.Error("a file was written outside the folder")
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := store.Keep(ctx, item(work(t, video()))); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: %v", err)
	}
}

func link(t *testing.T, target string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, path); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	return path
}

func TestKeepRemovesUnfinishedCopies(t *testing.T) {
	dir := t.TempDir()
	for name, age := range map[string]time.Duration{draftPrefix + "old": 25 * time.Hour, draftPrefix + "running": time.Hour} {
		path := filepath.Join(dir, name)
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-age)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	store := New(dir)
	if err := store.Keep(t.Context(), item(work(t, video()))); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, draftPrefix+"old")); err == nil {
		t.Error("an old draft is still there")
	}
	if _, err := os.Stat(filepath.Join(dir, draftPrefix+"running")); err != nil {
		t.Error("the draft of another process was deleted")
	}
	if items, err := store.KeptItems(t.Context()); err != nil || len(items) != 1 {
		t.Errorf("items = %d, %v", len(items), err)
	}
}

func TestKeptItems(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	if items, err := New(filepath.Join(dir, "missing")).KeptItems(t.Context()); err != nil || len(items) != 0 {
		t.Errorf("without a folder: %v, %v", items, err)
	}
	for i, id := range []string{"a", "b", "c"} {
		kept := item(work(t, video()))
		kept.Identifier, kept.CapturedAt = id, when.Add(time.Duration(i)*time.Hour)
		if err := store.Keep(t.Context(), kept); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "b", manifestName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a note"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	items, err := store.KeptItems(t.Context())
	if err == nil || !strings.Contains(err.Error(), "b") {
		t.Errorf("the damaged item is not reported: %v", err)
	}
	if len(items) != 2 || items[0].Identifier != "c" || items[1].Identifier != "a" {
		t.Errorf("items = %+v", items)
	}
}

func TestPublishingAndForgetting(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	if err := store.Keep(t.Context(), item(work(t, video()))); err != nil {
		t.Fatal(err)
	}
	if err := store.NotePublishing(t.Context(), "youtube-v", when); err != nil {
		t.Fatal(err)
	}
	if kept, err := store.Kept(t.Context(), "youtube-v"); err != nil || !kept.PublishingSince.Equal(when) || len(kept.Files) != 4 {
		t.Errorf("kept = %+v, %v", kept, err)
	}
	if err := store.Forget(t.Context(), "youtube-v"); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("left behind: %v", entries)
	}
	for name, err := range map[string]error{
		"kept": func() error { _, err := store.Kept(t.Context(), "youtube-v"); return err }(), "forget": store.Forget(t.Context(), "youtube-v"),
		"note": store.NotePublishing(t.Context(), "youtube-v", when), "outside": store.Forget(t.Context(), "../"+filepath.Base(dir)),
	} {
		if !errors.Is(err, domain.ErrKeptItemNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestVerify(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(path string) error
		want   error
	}{
		{"as it was stored", func(string) error { return nil }, nil},
		{"other content of the same size", func(path string) error { return os.WriteFile(path, []byte("FILM"), 0o600) }, domain.ErrKeptItemDamaged},
		{"cut off", func(path string) error { return os.Truncate(path, 2) }, domain.ErrKeptItemDamaged},
		{"missing", os.Remove, domain.ErrKeptItemDamaged},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := New(t.TempDir())
			if err := store.Keep(t.Context(), item(work(t, video()))); err != nil {
				t.Fatal(err)
			}
			kept, err := store.Kept(t.Context(), "youtube-v")
			if err != nil {
				t.Fatal(err)
			}
			for _, file := range kept.Files {
				if file.Name == "v.mkv" {
					if err := tt.change(file.Path); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := store.Verify(t.Context(), "youtube-v"); !errors.Is(err, tt.want) || (err == nil) != (tt.want == nil) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
	if err := New(t.TempDir()).Verify(t.Context(), "youtube-v"); !errors.Is(err, domain.ErrKeptItemNotFound) {
		t.Errorf("unknown item: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	store := New(t.TempDir())
	if err := store.Keep(t.Context(), item(work(t, video()))); err != nil {
		t.Fatal(err)
	}
	if err := store.Verify(ctx, "youtube-v"); !errors.Is(err, context.Canceled) || errors.Is(err, domain.ErrKeptItemDamaged) {
		t.Errorf("stopped: %v", err)
	}
}

func TestDamagedManifestOpensNothing(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	if err := store.Keep(t.Context(), item(work(t, video()))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "youtube-v", manifestName)
	raw, err := os.ReadFile(path) // #nosec G304 -- a file of this test
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(map[string]any){
		"a file outside":     func(m map[string]any) { m["files"].([]any)[0].(map[string]any)["name"] = "../../../secret" },
		"another identifier": func(m map[string]any) { m["identifier"] = "youtube-w" },
		"a newer format":     func(m map[string]any) { m["version"] = 99 },
	} {
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		change(doc)
		spoiled, _ := json.Marshal(doc)
		if err := os.WriteFile(path, spoiled, 0o600); err != nil {
			t.Fatal(err)
		}
		if kept, err := store.Kept(t.Context(), "youtube-v"); err == nil {
			t.Errorf("%s: read %+v", name, kept)
		}
	}
}

// segment is one file of the recording of item(nil).
func segment(t *testing.T, name, content string) domain.Item {
	t.Helper()
	return domain.Item{Identifier: "youtube-v", Metadata: item(nil).Metadata, Files: work(t, map[string]string{name: content})}
}

func TestRecordingBegins(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	about := item(nil)
	recording := store.Recording(about)
	info := domain.Info{ID: "v"}
	if _, found, err := recording.Find(t.Context(), info); err != nil || found {
		t.Fatalf("found before the start: %t, %v", found, err)
	}
	first := segment(t, "seg-1.mkv", "one")
	if present, err := recording.Present(t.Context(), first); err != nil || present {
		t.Fatalf("present before the start: %t, %v", present, err)
	}
	if err := recording.Append(t.Context(), first); err == nil {
		t.Error("appended to an item that does not exist")
	}
	for name, step := range map[string]error{
		"upload": recording.Upload(t.Context(), first), "upload again": recording.Upload(t.Context(), first),
		"verify": recording.Verify(t.Context(), first),
	} {
		if step != nil {
			t.Fatalf("%s: %v", name, step)
		}
	}
	recording = New(dir).Recording(about) // the server restarts
	if existing, found, err := recording.Find(t.Context(), info); err != nil || !found || !existing.HasMedia || existing.Identifier != "youtube-v" {
		t.Errorf("after the restart: %+v, %t, %v", existing, found, err)
	}
	wantHas(t, store, "youtube-v", false) // it is not finished
	wantNoItems(t, store)
	if err := recording.Upload(t.Context(), domain.Item{Identifier: "youtube-other", Files: first.Files}); err == nil {
		t.Error("a recording wrote to another item")
	}
}

func TestRecordingGrowsAndEnds(t *testing.T) {
	store := New(t.TempDir())
	about := item(nil)
	recording := store.Recording(about)
	if err := recording.Upload(t.Context(), segment(t, "seg-1.mkv", "one")); err != nil {
		t.Fatal(err)
	}
	second := segment(t, "seg-2.mkv", "two")
	if err := recording.Append(t.Context(), second); err != nil {
		t.Fatal(err)
	}
	if err := recording.Append(t.Context(), segment(t, "seg-2.mkv", "TWO")); !errors.Is(err, domain.ErrRemoteFileDiffers) {
		t.Errorf("another file under the same name: %v", err)
	}
	if _, err := recording.Present(t.Context(), segment(t, "seg-2.mkv", "TWO")); !errors.Is(err, domain.ErrRemoteFileDiffers) {
		t.Errorf("comparing another file: %v", err)
	}
	if err := recording.Finish(t.Context()); err != nil {
		t.Fatal(err)
	}
	kept, err := store.Kept(t.Context(), "youtube-v")
	if err != nil || len(kept.Files) != 2 || kept.Title != about.Title || content(t, store, "seg-1.mkv") != "one" {
		t.Errorf("kept = %+v, %v", kept, err)
	}
	if err := os.Truncate(kept.Files[1].Path, 1); err != nil {
		t.Fatal(err)
	}
	if err := recording.Verify(t.Context(), second); err == nil {
		t.Error("a damaged file was verified")
	}
}

func TestAnEmptyRecordingIsNotInTheWay(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "private"))
	about := domain.KeptItem{Item: domain.Item{Identifier: "youtube-x", Metadata: domain.Metadata{"title": {"T"}}}}
	recording := store.Recording(about)
	for range 2 { // a restart begins again
		if err := recording.Begin(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if begun, err := recording.Begun(t.Context()); err != nil || !begun {
		t.Fatalf("begun = %t, %v", begun, err)
	}
	if _, found, err := recording.Find(t.Context(), domain.Info{}); err != nil || found {
		t.Fatalf("a recording without a segment counts as an item: %t, %v", found, err)
	}
	wantNoItems(t, store)
	path := filepath.Join(t.TempDir(), "v.mkv")
	if err := os.WriteFile(path, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	about.Files = []domain.File{{Name: "v.mkv", Path: path, Size: 5}}
	if err := store.Keep(t.Context(), about); err != nil {
		t.Fatal(err)
	}
	wantHas(t, store, "youtube-x", true)
	if err := recording.Begin(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantHas(t, store, "youtube-x", true) // a new recording does not replace the kept video
	bad := store.Recording(domain.KeptItem{Item: domain.Item{Identifier: "../x"}})
	if err := bad.Begin(t.Context()); err == nil {
		t.Error("a path was accepted as an identifier")
	}
}
