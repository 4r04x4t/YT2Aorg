package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// The video comes first: extras take only room that nobody needs.
func TestExtrasTakeOnlyRoomThatIsLeft(t *testing.T) {
	video := int64(len(`media`) + len(`{"id":"aaaaaaaaaaa"}`))
	tests := map[string]struct {
		change func(e *extrasEnv, a *Archiver)
		reason error
	}{
		"disk is full": {func(_ *extrasEnv, a *Archiver) {
			a.Disk, a.ReserveBytes = fakeDisk{free: 5000}, 1000
		}, domain.ErrNeedsSpace},
		"storage cap": {func(_ *extrasEnv, a *Archiver) { a.MaxWorkBytes = 1000 }, domain.ErrNeedsSpace},
		"data cap": {func(_ *extrasEnv, a *Archiver) {
			a.Budget = &fakeBudget{limited: true, remaining: 300_000 + 3*video}
		}, domain.ErrDataCap},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			e := newExtrasEnv(t)
			a := e.archiver()
			test.change(e, a)
			res := e.run(a, extrasOptions())
			if len(res.Warnings) != 2 || !errors.Is(res.Warnings[0], test.reason) || !errors.Is(res.Warnings[1], test.reason) {
				t.Fatalf("warnings = %v", res.Warnings)
			}
			if len(e.commentRequests)+len(e.chatRequests) != 0 {
				t.Error("the site was asked for extras that have no room")
			}
		})
	}
}

// With little room, the comments are cut. The item must not blame the settings
// for it, and the job says what was short.
func TestExtrasShrinkToTheRoomThereIs(t *testing.T) {
	tests := map[string]struct {
		change func(*Archiver)
		reason error
	}{
		"storage cap": {func(a *Archiver) { a.MaxWorkBytes = 1_000_000 }, domain.ErrNeedsSpace},
		"data cap":    {func(a *Archiver) { a.Budget = &fakeBudget{limited: true, remaining: 1_000_000} }, domain.ErrDataCap},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			e := newExtrasEnv(t)
			e.setInfo(videoURL, "aaaaaaaaaaa", `"comment_count":4000`)
			e.comments.content = manyComments(5_000)
			a := e.archiver()
			test.change(a)
			res := e.run(a, extrasOptions())
			report := res.Extras.Comments
			if report == nil || report.Cut != domain.CutRoom || report.Count < 100 || report.Count > 3_000 {
				t.Fatalf("report = %+v", report)
			}
			if len(res.Warnings) != 1 || !strings.HasPrefix(res.Warnings[0].Error(), "comments not complete: ") || !errors.Is(res.Warnings[0], test.reason) {
				t.Errorf("warnings = %v", res.Warnings)
			}
			if notes := e.items[0].Metadata["notes"]; len(notes) != 1 || !strings.HasSuffix(notes[0], "of about 4000 comments; there was no room for more.") {
				t.Errorf("notes = %q", notes)
			}
		})
	}
}

// Not even one comment fits.
func TestExtrasWithoutRoomForOneComment(t *testing.T) {
	for _, own := range []bool{true, false} {
		e := newExtrasEnv(t)
		e.comments.content = `{"comments":[{"text":"` + strings.Repeat("a", 300_000) + `"}],"comment_count":1}`
		a, opts := e.archiver(), extrasOptions()
		opts.Chat = domain.ChatOff
		want := domain.ErrNeedsSpace
		if own {
			opts.Comments.MaxBytes, want = 1000, errTooLarge
		} else {
			a.MaxWorkBytes = 600_000
		}
		res := e.run(a, opts)
		if len(res.Warnings) != 1 || !errors.Is(res.Warnings[0], want) || res.Extras.Comments != nil || e.files["aaaaaaaaaaa.comments.html"] != "" {
			t.Errorf("own limit %t: %v, %+v", own, res.Warnings, res.Extras.Comments)
		}
	}
}

func TestExtrasWithASmallOwnLimit(t *testing.T) {
	e := newExtrasEnv(t)
	opts := extrasOptions()
	opts.Comments.MaxBytes = 10_000
	if res := e.run(e.archiver(), opts); res.Extras.Comments == nil || len(res.Warnings) != 0 {
		t.Fatalf("a limit of the user counts as missing room: %v", res.Warnings)
	}
}

// Escaping can make a page several times larger than what it shows. It must not
// use up the room that the video still needs for its upload.
func TestExtrasLeaveOutPagesThatOutgrowTheirRoom(t *testing.T) {
	for _, plenty := range []bool{true, false} {
		t.Run(fmt.Sprintf("plenty of room %t", plenty), func(t *testing.T) {
			e := newExtrasEnv(t)
			e.comments.content = `{"comments":[` + strings.TrimSuffix(strings.Repeat(`{"text":"`+strings.Repeat("<", 9_900)+`"},`, 50), ",") +
				`],"comment_count":50}`
			a := e.archiver()
			opts := extrasOptions()
			opts.Chat = domain.ChatOff
			if !plenty {
				a.MaxWorkBytes = 1_000_000
			}
			res := e.run(a, opts)
			_, page := e.files["aaaaaaaaaaa.comments.html"]
			if page != plenty || len(e.info().Comments) == 0 || (len(res.Warnings) == 0) != plenty {
				t.Fatalf("page = %t, %d comments, warnings %v", page, len(e.info().Comments), res.Warnings)
			}
			if !plenty && !strings.HasPrefix(res.Warnings[0].Error(), "comments without a readable page: not enough free disk space") {
				t.Errorf("warning = %v", res.Warnings[0])
			}

			e = newExtrasEnv(t)
			e.chat.content = strings.Replace(oneChatEvent, "<b>hi</b>", strings.Repeat("<", 1_100_000), 1)
			a = e.archiver()
			opts.Chat, opts.Comments = domain.ChatMessages, domain.CommentOptions{}
			if !plenty {
				a.MaxWorkBytes = 4_000_000
			}
			res = e.run(a, opts)
			if res.Extras.Chat == nil || res.Extras.Chat.Page != plenty || e.files["aaaaaaaaaaa.live_chat.json"] != e.chat.content {
				t.Fatalf("chat = %+v, warnings %v", res.Extras.Chat, res.Warnings)
			}
			if _, page := e.files["aaaaaaaaaaa.live_chat.html"]; page != plenty {
				t.Errorf("files = %q", e.names())
			}
		})
	}
}

func TestExtrasCountTowardsTheDataCap(t *testing.T) {
	e := newExtrasEnv(t)
	a := e.archiver()
	budget := &fakeBudget{limited: true, remaining: 1 << 40}
	a.Budget = budget
	e.run(a, extrasOptions())
	var uploaded int64
	for _, content := range e.files {
		uploaded += int64(len(content))
	}
	downloaded := int64(len("media") + len(e.downloader.infos[videoURL].Raw) + len(threeComments) + len(oneChatEvent) + len("picture"))
	if budget.recorded != uploaded+downloaded {
		t.Errorf("recorded %d bytes, want %d uploaded + %d downloaded", budget.recorded, uploaded, downloaded)
	}
}

// budgetFails cannot write down the bytes of the given calls.
type budgetFails struct {
	fakeBudget
	calls []int
	n     int
}

func (b *budgetFails) Record(ctx context.Context, n int64) error {
	b.n++
	if slices.Contains(b.calls, b.n) {
		return errors.New("write usage.json: input/output error")
	}
	return b.fakeBudget.Record(ctx, n)
}

func (b *budgetFails) RecordIfAvailable(ctx context.Context, n int64) (bool, error) {
	return true, b.Record(ctx, n)
}

// The accounting of an extra must not cost the finished video, and no byte may
// be forgotten.
func TestExtrasAccountingFailureKeepsTheVideo(t *testing.T) {
	record := func(calls ...int) (int64, []Status, []Result) {
		e := newExtrasEnv(t)
		a := e.archiver()
		budget := &budgetFails{fakeBudget: fakeBudget{limited: true, remaining: 1 << 40}, calls: calls}
		a.Budget = budget
		rep, err := a.Archive(t.Context(), channelURL, extrasOptions())
		if err != nil {
			t.Fatal(err)
		}
		return budget.recorded, statuses(rep), rep.Results
	}
	all, _, _ := record()
	// The calls are for the first video, its comments, chat, pictures and upload,
	// and then the same for the second one.
	for _, calls := range [][]int{{}, {2}, {3}, {4}, {2, 3, 4}, {4, 7}} {
		recorded, got, results := record(calls...)
		if !slices.Equal(got, []Status{StatusDone, StatusDone}) || len(results[0].Warnings) != 0 || recorded != all {
			t.Errorf("failures %v: %v, %v; recorded %d of %d bytes", calls, got, results[0].Err, recorded, all)
		}
	}
	if _, got, _ := record(4, 5); got[0] != StatusFailed {
		t.Errorf("an upload that cannot be recorded: %v", got)
	}
}

// A replay takes room as it grows. Another video gets what the replay does not
// need yet, and all of it once the size is known.
func TestExtrasLeaveRoomForOtherVideos(t *testing.T) {
	e := newExtrasEnv(t)
	a := e.archiver()
	a.Workers, a.MaxWorkBytes, a.Disk = 2, 1_600_000_000, fakeDisk{free: 1 << 40}
	claimed := func(size int64) (bool, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()
		cl, err := a.claim(ctx, domain.Info{Filesize: size}, domain.StreamsSeparate)
		if err == nil {
			a.release(cl)
		}
		return err == nil, err
	}
	waiting := make(chan error, 1)
	e.chat.during = func(_ context.Context, dir string) error {
		if ok, err := claimed(1_400_000_000); !ok {
			t.Errorf("another video waits for a chat replay that has only begun: %v", err)
		}
		go func() {
			cl, err := a.claim(t.Context(), domain.Info{Filesize: 1_450_000_000}, domain.StreamsSeparate)
			a.release(cl)
			waiting <- err
		}()
		if err := os.WriteFile(filepath.Join(dir, "growing"), nil, 0o600); err != nil {
			return err
		}
		if err := os.Truncate(filepath.Join(dir, "growing"), 100_000_000); err != nil {
			return err
		}
		// The room for 100 MB is three times as much, twice for the next step.
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if ok, _ := claimed(1_300_000_000); !ok {
				break
			}
			if time.Now().After(deadline) {
				t.Error("the room does not grow with the replay")
				break
			}
		}
		return os.Remove(filepath.Join(dir, "growing"))
	}
	e.avatarDuring = func(context.Context) {
		select {
		case err := <-waiting:
			if err != nil {
				t.Errorf("the waiting video got no room: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("another video waits although the size of the replay is known")
		}
	}
	e.uploading = func() {
		if ok, err := claimed(1_599_000_000); !ok {
			t.Errorf("the upload holds more room than its files need: %v", err)
		}
	}
	opts := extrasOptions()
	opts.Comments = domain.CommentOptions{}
	if res := e.run(a, opts); len(res.Warnings) != 0 {
		t.Fatalf("warnings = %v", res.Warnings)
	}
}

// decreasingBudget counts down what is recorded.
type decreasingBudget struct{ left int64 }

func (b *decreasingBudget) Remaining(context.Context) (int64, bool, error) { return b.left, true, nil }
func (b *decreasingBudget) Record(_ context.Context, n int64) error {
	b.left -= n
	return nil
}

func (b *decreasingBudget) RecordIfAvailable(ctx context.Context, n int64) (bool, error) {
	return true, b.Record(ctx, n)
}

// The room for an extra covers its download and its upload. What is already
// downloaded and recorded must not be subtracted a second time.
func TestSideRoomCountsEveryByteOnce(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "video"), make([]byte, 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	budget := &decreasingBudget{left: 100_000}
	a := &Archiver{WorkDir: dir, Disk: fakeDisk{free: 1 << 30}, Budget: budget}
	claimed := func(size int64) claim {
		cl, err := a.claim(t.Context(), domain.Info{Filesize: size}, domain.StreamsSeparate)
		if err != nil {
			t.Fatal(err)
		}
		return cl
	}
	other, mine := claimed(10_000), claimed(1000)
	// 100,000 bytes, less twice the other video and the upload of this one.
	const most = 100_000 - 20_000 - 1000
	room, err := a.extraRoom(t.Context(), &mine, dir, 1<<30, 0)
	if err != nil || room.bytes != most || !errors.Is(room.short, domain.ErrDataCap) {
		t.Fatalf("room = %+v, %v; want %d", room, err, most)
	}
	a.chargeExtra(t.Context(), 30_000)
	room.charged += 30_000
	room.bytes = 0 // resize never takes away what there was
	if err := room.resize(t.Context(), 1<<30); err != nil || room.bytes != most {
		t.Errorf("room after the download = %d, %v; want %d", room.bytes, err, most)
	}
	if left := budget.left - a.claims.data; left != 0 {
		t.Errorf("%d bytes are left for others", left)
	}
	if err := room.resize(t.Context(), 40_000); err != nil || room.bytes != 40_000 || room.short != nil {
		t.Errorf("smaller room = %+v, %v", room, err)
	}
	a.release(mine)
	a.release(other)
	if a.claims.data != 0 || a.claims.total != 0 {
		t.Errorf("claims stay: %+v", &a.claims.data)
	}
}

// Bytes that could not be recorded yet are gone all the same.
func TestDataLeftWithoutOwedBytes(t *testing.T) {
	a := &Archiver{Budget: &decreasingBudget{left: 100_000}}
	a.claims.owed = 5000
	if left, err := a.dataLeft(t.Context()); err != nil || left.bytes != 95_000 {
		t.Errorf("left = %+v, %v", left, err)
	}
}

// What the extra has written is part of its room, although the disk shows it as
// used.
func TestSideRoomCountsWrittenFiles(t *testing.T) {
	dir := t.TempDir()
	a := &Archiver{WorkDir: dir, Disk: fakeDisk{free: 50_000}}
	mine := claim{dir: dir}
	room, err := a.extraRoom(t.Context(), &mine, dir, 1<<30, 0)
	if err != nil || room.bytes != 50_000 {
		t.Fatalf("room = %+v, %v", room, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "chat"), make([]byte, 20_000), 0o600); err != nil {
		t.Fatal(err)
	}
	a.Disk, room.bytes = fakeDisk{free: 30_000}, 0
	if err := room.resize(t.Context(), 1<<30); err != nil || room.bytes != 50_000 {
		t.Errorf("room = %d, %v", room.bytes, err)
	}
}

// An endless replay must not fill the disk; what arrived is kept.
func TestExtrasStopAReplayThatIsTooLarge(t *testing.T) {
	tests := map[string]struct {
		size   int64
		change func(*Archiver)
		reason error
	}{
		"storage cap": {5_000_000, func(a *Archiver) { a.MaxWorkBytes = 10_000_000 }, domain.ErrNeedsSpace},
		"data cap": {5_000_000, func(a *Archiver) {
			a.Budget = &fakeBudget{limited: true, remaining: 10_000_000}
		}, domain.ErrDataCap},
		"never ends": {maxChatReplay + 1, func(*Archiver) {}, errTooLarge},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			e := newExtrasEnv(t)
			e.chat.during = func(ctx context.Context, dir string) error {
				file, err := os.Create(filepath.Join(dir, "endless")) //nolint:gosec // G304: directory from the test
				if err != nil {
					return err
				}
				defer func() { _ = file.Close() }()
				if err := file.Truncate(test.size); err != nil {
					return err
				}
				<-ctx.Done()
				return context.Cause(ctx)
			}
			a := e.archiver()
			test.change(a)
			opts := extrasOptions()
			opts.Comments, opts.Chat = domain.CommentOptions{}, domain.ChatMessages
			res := e.run(a, opts)
			if len(res.Warnings) != 1 || !errors.Is(res.Warnings[0], test.reason) {
				t.Fatalf("warnings = %v", res.Warnings)
			}
		})
	}
}
