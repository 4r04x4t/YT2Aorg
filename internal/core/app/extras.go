package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/livechat"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

const (
	// DefaultExtrasTimeout ends the fetching of one extra, so that a slow site
	// cannot hold up a finished download for long.
	DefaultExtrasTimeout = 30 * time.Minute

	infoJSONSuffix = ".info.json"
)

// ExtrasPipeline archives what a page shows next to its video: the comments and
// the chat replay. It runs when the download is finished, so that nothing it
// meets can fail, slow down or outlive the video's own transfer.
type ExtrasPipeline struct {
	Fetcher ports.ExtrasFetcher
	// Chat renders the replay page and collects the pictures.
	Chat *livechat.Processor
	// Timeout ends the comments, the chat replay and the collecting of its
	// pictures, each on its own; 0 means DefaultExtrasTimeout. A long chat of
	// Twitch gets more, see chatTimeout.
	Timeout time.Duration
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
}

func (p *ExtrasPipeline) timeout() time.Duration { return positiveOr(p.Timeout, DefaultExtrasTimeout) }

func (p *ExtrasPipeline) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// ExtrasPlan says which extras of a video are going to be archived.
type ExtrasPlan struct {
	// Comments is not Enabled when the page shows no comment.
	Comments domain.CommentOptions
	// CommentCount is how many comments the page announces, 0 when unknown.
	CommentCount int
	// Chat is not Enabled when the video has no chat replay.
	Chat domain.ChatMode
	// Recording means that the video is recorded live, and its chat with it.
	Recording bool
	// Twitch means that the chat comes from Twitch. It is fetched after the end,
	// also that of a recording, and its pictures show emotes and no people.
	Twitch bool
	// NoComments means that comments were wanted from a site that has none, and NoChat
	// the same for the chat of a stream that Twitch does not keep.
	NoComments bool
	NoChat     bool
}

// PlanRecording says what a live recording gets besides the video. Comments
// come only with finished videos.
func PlanRecording(chat domain.ChatMode) ExtrasPlan {
	return ExtrasPlan{Chat: chat, Recording: true}
}

// PlanExtras decides from the metadata of a video what there is to archive
// under the given settings.
func PlanExtras(info domain.Info, comments domain.CommentOptions, chat domain.ChatMode) ExtrasPlan {
	if twitch.FromHere(info.Extractor) {
		return planTwitch(info, comments, chat)
	}
	var page struct {
		Comments  any                          `json:"comment_count"`
		Subtitles map[string][]json.RawMessage `json:"subtitles"`
	}
	// A field of an unexpected type counts as not there.
	_ = json.Unmarshal(info.Raw, &page)
	hasChat := len(page.Subtitles["live_chat"]) > 0
	switch {
	case info.LiveStatus == "is_upcoming", info.LiveStatus == "is_live" && hasChat:
		return PlanRecording(chat)
	case info.LiveStatus == "is_live":
		return PlanRecording(domain.ChatOff)
	}
	var plan ExtrasPlan
	count, known := page.Comments.(float64)
	if comments.Enabled() && (!known || count > 0) {
		plan.Comments = comments.WithDefaults()
		plan.CommentCount = int(min(count, 1e15))
	}
	if chat.Enabled() && hasChat {
		plan.Chat = chat
	}
	return plan
}

// Empty reports whether nothing but the video is archived.
func (p ExtrasPlan) Empty() bool { return !p.Comments.Enabled() && !p.Chat.Enabled() }

// addExtras fetches the extras of a finished download and adds them to dl,
// whose info.json must already be free of private data. Whatever goes wrong
// becomes a warning in res. Only the end of ctx is an error.
func (a *Archiver) addExtras(ctx context.Context, res *Result, dl *ports.Download, dir string, opts Options) error {
	res.Plan = PlanExtras(dl.Info, opts.Comments, opts.Chat)
	if res.Plan.Empty() {
		return nil
	}
	a.emit(opts, EventExtras, res)
	run := extrasRun{a: a, res: res, dl: dl, video: dir, dir: filepath.Join(dir, "extras"), opts: opts}
	if res.Plan.Comments.Enabled() {
		run.comments(ctx)
	}
	if res.Plan.Chat.Enabled() && ctx.Err() == nil {
		run.chat(ctx)
	}
	// The video now needs room only for the files that are there. If this fails,
	// it keeps more until it is finished.
	_, _ = a.extraRoom(ctx, opts.claim, dir, 0, 0)
	return ctx.Err()
}

// extrasRun fetches the extras of one video.
type extrasRun struct {
	a     *Archiver
	res   *Result
	dl    *ports.Download
	video string // the directory of the video
	dir   string // the directory of the extras in it
	opts  Options
}

func (r *extrasRun) warn(extra Extra, gap Gap, err error) {
	r.res.Warnings = append(r.res.Warnings, &ExtraWarning{Extra: extra, Gap: gap, Err: err})
}

// infoFile returns the position of the info.json in the download and the name
// that all files of the video start with.
func (r *extrasRun) infoFile() (index int, stem string, err error) {
	for i, file := range r.dl.Files {
		if stem, ok := strings.CutSuffix(file.Name, infoJSONSuffix); ok {
			return i, stem, nil
		}
	}
	return 0, "", errors.New("the download has no info.json")
}

// request claims room and fetches one extra in a directory of its own. fetch is
// stopped when it outgrows its part of the room. The returned file has a path
// when there is one, also together with an error.
func (r *extrasRun) request(
	ctx context.Context, name string, want roomWanted, fetch func(ctx context.Context, dir string) (string, error),
) (raw domain.File, room *sideRoom, err error) {
	switch {
	case r.a.Extras == nil || r.a.Extras.Fetcher == nil:
		return raw, nil, errors.New("this is not supported here")
	case r.res.botChecked():
		return raw, nil, fmt.Errorf("not requested: %w", domain.ErrBotCheck)
	}
	room, err = r.a.extraRoom(ctx, r.opts.claim, r.video, want.first+want.other, want.least+want.other)
	if err != nil {
		return raw, nil, err
	}
	dir := filepath.Join(r.dir, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return raw, nil, fmt.Errorf("create work directory: %w", err)
	}
	raw.Path, err = withinSize(ctx, dir,
		func(ctx context.Context, size int64) error { return room.follow(ctx, size, want) },
		func(ctx context.Context) (string, error) { return fetch(ctx, dir) })
	if size, sizeErr := dirSize(dir); sizeErr == nil {
		r.charge(ctx, room, size)
	}
	if raw.Path != "" {
		info, statErr := os.Stat(raw.Path)
		if statErr != nil {
			return domain.File{}, nil, errors.Join(err, fmt.Errorf("fetched file: %w", statErr))
		}
		raw.Size = info.Size()
	}
	return raw, room, err
}

// charge counts downloaded bytes of an extra.
func (r *extrasRun) charge(ctx context.Context, room *sideRoom, size int64) {
	r.a.chargeExtra(ctx, size)
	room.charged += size
}

// writeExtra writes a private file. When that fails the file is deleted, unless
// keep is set.
func writeExtra(path string, keep bool, write func(io.Writer) error) (domain.File, error) {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) // #nosec G304 -- file in our own work directory
	if err != nil {
		return domain.File{}, fmt.Errorf("create %s: %w", filepath.Base(path), err)
	}
	buffered := bufio.NewWriterSize(out, 256<<10)
	err = errors.Join(write(buffered), buffered.Flush())
	info, statErr := out.Stat()
	err = errors.Join(err, statErr, out.Close())
	if err != nil && !keep {
		_ = os.Remove(path)
		return domain.File{}, err
	}
	file := domain.File{Name: filepath.Base(path), Path: path}
	if info != nil {
		file.Size = info.Size()
	}
	return file, err
}

// orFailed makes sure that a missing extra has a reason.
func orFailed(err error) error {
	if err == nil {
		return errors.New("nothing was fetched")
	}
	return err
}
