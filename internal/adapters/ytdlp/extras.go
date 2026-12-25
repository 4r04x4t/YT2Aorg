package ytdlp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// commentsFile is written by yt-dlp's --print-to-file as soon as it has the
	// comments. The template escapes everything outside ASCII: a comment may hold
	// half an emoji, which yt-dlp cannot write in any other way.
	commentsFile     = "comments.json"
	commentsTemplate = "video:%(.{id,extractor,comments,comment_count})j"

	chatStem = "chat"
	chatFile = chatStem + ".live_chat.json"

	// interruptGrace is how long yt-dlp may take to write what it has after it was
	// asked to stop.
	interruptGrace = 30 * time.Second
	// maxChatLine is the longest chat line that is looked for at the end of an
	// unfinished file.
	maxChatLine = 8 << 20
)

var _ ports.ExtrasFetcher = (*Runner)(nil)

// Comments implements ports.ExtrasFetcher with a yt-dlp run of its own. When the
// time is over, yt-dlp is interrupted as with Ctrl+C, which makes it write the
// comments it has. Systems without that signal lose them.
func (r *Runner) Comments(ctx context.Context, request ports.CommentsRequest) (string, error) {
	dir, err := privateDir(request.Dir)
	if err != nil {
		return "", err
	}
	loss, refusal := "", ""
	runCtx, stop := limitTime(ctx, request.Timeout, r.grace)
	defer stop()
	call := runCall{dir: dir, args: commentsArgs(request.Comments), refused: func() bool { return refusal != "" }, onErrLine: func(line string) {
		switch {
		case refusal == "" && warnsOfBotCheck(line):
			refusal = message(strings.TrimPrefix(line, "WARNING:"), newRedactor(request.Fetch))
			stop() // no more requests to a site that asks for a bot check
		case loss == "" && losesComments(line):
			loss = newRedactor(request.Fetch).redact(line)
		}
	}}
	var timer *time.Timer
	if request.Timeout > 0 {
		call.onStart = func(process *os.Process) {
			timer = time.AfterFunc(request.Timeout, func() { _ = interrupt(process) })
		}
	}
	_, err = r.runSession(runCtx, call, request.URL, request.Fetch)
	interrupted := timer != nil && !timer.Stop()
	err = extraError(ctx, err, interrupted, request.Timeout)
	path := existingFile(filepath.Join(dir, commentsFile))
	switch {
	case refusal != "" && ctx.Err() == nil:
		err = &Error{Kind: domain.ErrBotCheck, Message: refusal, ExitCode: -1}
	case err != nil:
	case path == "":
		err = fmt.Errorf("%w: yt-dlp wrote no comments", domain.ErrIncompleteDownload)
	case loss != "":
		err = fmt.Errorf("%w: %s", domain.ErrIncompleteDownload, loss)
	}
	return path, err
}

// losesComments recognises the warnings after which yt-dlp leaves out comments
// and still ends normally. The caller also compares the numbers, because an
// update of yt-dlp can change these texts.
func losesComments(line string) bool {
	line = normalize(line)
	return containsAny(line, []string{"comments looping", "for a comment reply thread", "incomplete data received. giving up"})
}

// warnsOfBotCheck recognises the warning that YouTube's page asks for a bot
// check. It is only a warning because of --ignore-no-formats-error. A refused
// request that yt-dlp is going to repeat is none.
func warnsOfBotCheck(line string) bool {
	line = normalize(line)
	return strings.HasPrefix(line, "warning:") && containsAny(line, pageRefusals())
}

// commentsOnly makes yt-dlp's YouTube code read the page of the video and nothing
// else before the comments. It would also ask the player of several apps for the
// media, which takes six more requests; without them it finds no formats, which
// must not count as an error then.
func commentsOnly() []string {
	return []string{"player_client=web,-web_embedded,-web_creator", "player_skip=js,configs", "skip=hls,dash,translated_subs"}
}

// commentsArgs returns the arguments of a run that fetches only comments. The
// limits are YouTube's; other sites send what they have.
func commentsArgs(comments domain.CommentOptions) []string {
	comments = comments.WithDefaults()
	replies, order := "all", "new"
	if comments.Mode == domain.CommentsTop {
		replies, order = strconv.Itoa(domain.TopReplies), "top"
	}
	return append(commonArgs(), "--quiet", "--skip-download", "--no-playlist",
		// An info.json, which yt-dlp otherwise adds, would hold them a second time.
		"--write-comments", "--no-write-info-json", "--print-to-file", commentsTemplate, commentsFile,
		// A page of comments without its data is an error and not the end of them.
		"--extractor-args", "youtube:"+strings.Join(slices.Concat([]string{"raise_incomplete_data=1", "comment_sort=" + order,
			"max_comments=" + strconv.Itoa(comments.Limit) + ",all,all," + replies}, commentsOnly()), ";"),
		"--ignore-no-formats-error",
		// An error in the middle keeps the comments before it.
		"--ignore-errors")
}

// ChatReplay implements ports.ExtrasFetcher. yt-dlp gets the metadata of the
// finished download, so it asks the site only for the chat.
func (r *Runner) ChatReplay(ctx context.Context, request ports.ChatReplayRequest) (string, error) {
	dir, err := privateDir(request.Dir)
	if err != nil {
		return "", err
	}
	// The metadata was not downloaded for the chat, so it does not belong into Dir,
	// whose size is what the chat costs.
	info, err := r.writeInfo(request.VideoDir, request.Info.Raw)
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(info) }()
	runCtx, stop := limitTime(ctx, request.Timeout, 0)
	defer stop()
	call := runCall{dir: dir, args: append(chatReplayArgs(), "--load-info-json", info)}
	_, err = r.runSession(runCtx, call, request.Info.WebpageURL, request.Fetch)
	err = extraError(ctx, err, false, request.Timeout)
	path := filepath.Join(dir, chatFile)
	if existingFile(path) != "" {
		return path, err
	}
	kept, keepErr := keepChat(path+".part", path)
	switch {
	case keepErr != nil:
		return "", errors.Join(err, keepErr)
	case err == nil:
		// yt-dlp gives up without an error when the site stops answering.
		err = fmt.Errorf("%w: the chat replay ended early", domain.ErrIncompleteDownload)
	}
	if !kept {
		return "", err
	}
	// Once the chat had begun, a refused part of it says nothing about us.
	var ytErr *Error
	if errors.As(err, &ytErr) && ytErr.pieces == piecesGone {
		ytErr.Kind = domain.ErrIncompleteDownload
	}
	return path, err
}

func chatReplayArgs() []string {
	return append(commonArgs(), "--quiet", "--skip-download", "--no-playlist",
		"--write-subs", "--sub-langs", "live_chat",
		"--retries", "20", "--fragment-retries", "20", "--ignore-errors",
		"-o", chatStem+".%(ext)s")
}

// keepChat moves the complete lines of an unfinished chat file to path. kept is
// false when there are none.
func keepChat(part, path string) (kept bool, err error) {
	file, err := os.OpenFile(part, os.O_RDWR, 0) // #nosec G304 -- yt-dlp's own file in our directory
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("open unfinished chat: %w", err)
	}
	size, err := completeLines(file)
	if err == nil {
		err = file.Truncate(size)
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return false, fmt.Errorf("keep unfinished chat: %w", err)
	}
	if size == 0 {
		return false, nil
	}
	if err := os.Rename(part, path); err != nil {
		return false, fmt.Errorf("keep unfinished chat: %w", err)
	}
	return true, nil
}

// completeLines returns the size of file up to its last line break.
func completeLines(file *os.File) (int64, error) {
	info, err := file.Stat()
	if err != nil {
		return 0, err
	}
	start := max(info.Size()-maxChatLine, 0)
	end := make([]byte, info.Size()-start)
	if _, err := file.ReadAt(end, start); err != nil && !errors.Is(err, io.EOF) {
		return 0, err
	}
	last := bytes.LastIndexByte(end, '\n')
	if last < 0 {
		return 0, nil
	}
	return start + int64(last) + 1, nil
}

// extraError says what ended a run. The caller's own cancellation stays what it
// is; everything that the time limit caused is context.DeadlineExceeded.
func extraError(ctx context.Context, err error, interrupted bool, timeout time.Duration) error {
	switch {
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case interrupted, errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%w: stopped after %s", context.DeadlineExceeded, timeout)
	}
	return err
}

// limitTime returns a context that ends grace after the timeout.
func limitTime(ctx context.Context, timeout, grace time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, timeout+grace)
}

// privateDir creates dir for this user only and returns its absolute path:
// yt-dlp runs in it.
func privateDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve directory: %w", err)
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return "", fmt.Errorf("create directory: %w", err)
	}
	return abs, nil
}

// existingFile returns path when it is a regular file, otherwise "".
func existingFile(path string) string {
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return path
}
