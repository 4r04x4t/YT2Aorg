package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const livePollInterval = time.Second

// Record implements ports.LiveRecorder. yt-dlp writes the stream to stdout and
// ffmpeg stream-copies it into bounded Matroska segments. The callback uploads
// and deletes each closed segment before the next one is exposed.
func (r *Runner) Record(
	ctx context.Context,
	request ports.LiveRecordRequest,
	onSegment func(context.Context, domain.LiveSegment) error,
) (ports.LiveRecordResult, error) {
	if err := validateLiveRequest(request); err != nil {
		return ports.LiveRecordResult{}, err
	}
	if err := os.MkdirAll(request.Dir, 0o700); err != nil {
		return ports.LiveRecordResult{}, fmt.Errorf("create live work directory: %w", err)
	}
	// FFmpeg's segment muxer can overwrite numbered files even with -n.
	leftovers, err := closedLiveSegments(request.Dir, request.ID)
	if err != nil {
		return ports.LiveRecordResult{}, err
	}
	if len(leftovers) != 0 {
		return ports.LiveRecordResult{}, fmt.Errorf("live recording has unrecovered segment files in %s", request.Dir)
	}
	ytArgs, cleanup, err := r.finishArgs(
		liveYtDlpArgs(request),
		request.URL,
		request.Fetch,
	)
	if err != nil {
		return ports.LiveRecordResult{}, err
	}
	defer cleanup()

	processes, err := r.startLiveProcesses(ctx, ytArgs, request)
	if err != nil {
		return ports.LiveRecordResult{}, err
	}
	if err := r.waitLiveProcesses(ctx, processes, request, onSegment); err != nil {
		return ports.LiveRecordResult{}, err
	}
	files, err := collectLiveFiles(request)
	if err != nil {
		return ports.LiveRecordResult{}, err
	}
	return ports.LiveRecordResult{
		LiveFromStart:   request.ResumeSequence == 1,
		FirstCapturedAt: time.Now().UTC(),
		Ended:           true,
		Files:           files,
	}, nil
}

type liveProcesses struct {
	cancel   context.CancelFunc
	finished chan liveProcessResult
}

func (r *Runner) startLiveProcesses(
	ctx context.Context,
	ytArgs []string,
	request ports.LiveRecordRequest,
) (*liveProcesses, error) {
	runCtx, cancel := context.WithCancel(ctx)
	yt := exec.CommandContext(runCtx, r.opts.Binary, ytArgs...) //nolint:gosec // operator binary and argv
	ffArgs := liveFFmpegArgs(request)
	ff := exec.CommandContext(runCtx, r.opts.FFmpegBinary, ffArgs...) //nolint:gosec // operator binary and argv
	setProcessGroup(yt)
	setProcessGroup(ff)
	pipe, err := yt.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("connect yt-dlp live output: %w", err)
	}
	ff.Stdin = pipe
	ytStderr := &tailBuffer{limit: stderrLimit}
	ffStderr := &tailBuffer{limit: stderrLimit}
	yt.Stderr, ff.Stderr = ytStderr, ffStderr
	yt.Env = append(os.Environ(), r.opts.Env...)
	ff.Env = append(append(os.Environ(), r.opts.Env...), r.opts.FFmpegEnv...)
	yt.WaitDelay, ff.WaitDelay = waitDelay, waitDelay
	if err := yt.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start live yt-dlp: %w", err)
	}
	if err := ff.Start(); err != nil {
		_ = yt.Process.Kill()
		_ = yt.Wait()
		cancel()
		return nil, fmt.Errorf("start live ffmpeg: %w", err)
	}
	processes := &liveProcesses{
		cancel:   cancel,
		finished: make(chan liveProcessResult, 2),
	}
	go func() {
		processes.finished <- liveProcessResult{
			name: "yt-dlp", err: yt.Wait(), stderr: ytStderr.String(),
		}
	}()
	go func() {
		processes.finished <- liveProcessResult{
			name: "ffmpeg", err: ff.Wait(), stderr: ffStderr.String(),
		}
	}()
	return processes, nil
}

func (r *Runner) waitLiveProcesses(
	ctx context.Context,
	processes *liveProcesses,
	request ports.LiveRecordRequest,
	onSegment func(context.Context, domain.LiveSegment) error,
) error {
	defer processes.cancel()
	ticker := time.NewTicker(livePollInterval)
	defer ticker.Stop()
	remaining := 2
	reported := make(map[int]bool)
	var processErr error
	for remaining > 0 {
		select {
		case <-ctx.Done():
			processes.cancel()
		case <-ticker.C:
			if err := r.flushLiveSegments(ctx, request, false, reported, onSegment); err != nil {
				processErr = errors.Join(processErr, err)
				processes.cancel()
			}
		case result := <-processes.finished:
			remaining--
			processErr = errors.Join(processErr, r.liveProcessError(ctx, request, result))
			if processErr != nil {
				processes.cancel()
			}
		}
	}
	if processErr == nil {
		processErr = r.flushLiveSegments(ctx, request, true, reported, onSegment)
	}
	if processErr != nil {
		return processErr
	}
	return ctx.Err()
}

func (r *Runner) liveProcessError(
	ctx context.Context,
	request ports.LiveRecordRequest,
	result liveProcessResult,
) error {
	if result.err == nil || ctx.Err() != nil {
		return nil
	}
	if result.name == "yt-dlp" {
		return r.failure(result.err, result.stderr, newRedactor(request.Fetch))
	}
	return fmt.Errorf("ffmpeg live recorder: %w: %s",
		result.err, strings.TrimSpace(result.stderr))
}

type liveProcessResult struct {
	name   string
	err    error
	stderr string
}

func (r *Runner) flushLiveSegments(
	ctx context.Context,
	request ports.LiveRecordRequest,
	final bool,
	reported map[int]bool,
	onSegment func(context.Context, domain.LiveSegment) error,
) error {
	segments, err := closedLiveSegments(request.Dir, request.ID)
	if err != nil {
		return err
	}
	if !final && len(segments) > 0 {
		segments = segments[:len(segments)-1]
	}
	for _, file := range segments {
		if reported[file.sequence] {
			continue
		}
		if err := onSegment(ctx, domain.LiveSegment{
			JobID: request.JobID, Sequence: file.sequence, Name: filepath.Base(file.path),
			Path: file.path, Size: file.size,
			StartedAt: file.modified.Add(-request.SegmentDuration),
			EndedAt:   file.modified, LiveFromStart: request.ResumeSequence == 1,
			CapturedAt: file.modified.Add(-request.SegmentDuration),
		}); err != nil {
			return err
		}
		reported[file.sequence] = true
	}
	return nil
}

func validateLiveRequest(request ports.LiveRecordRequest) error {
	switch {
	case request.JobID == "" || request.ID == "" || request.URL == "":
		return errors.New("live recorder needs job ID, video ID and URL")
	case !validLiveID(request.ID):
		return errors.New("live recorder video ID cannot be used in a portable filename")
	case request.Dir == "":
		return errors.New("live recorder work directory is empty")
	case request.SegmentDuration <= 0:
		return errors.New("live recorder segment duration must be positive")
	case request.ResumeSequence < 1:
		return errors.New("live recorder resume sequence must be positive")
	default:
		return nil
	}
}

func validLiveID(id string) bool {
	if len(id) == 0 || len(id) > 200 || !utf8.ValidString(id) ||
		strings.HasPrefix(id, ".") || strings.HasSuffix(id, ".") {
		return false
	}
	for _, r := range id {
		if r != '-' && r != '_' && r != '.' && !unicode.IsLetter(r) && !unicode.IsNumber(r) {
			return false
		}
	}
	return !reservedLiveName(id)
}

func reservedLiveName(id string) bool {
	base, _, _ := strings.Cut(id, ".")
	base = strings.ToUpper(base)
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	for _, prefix := range []string{"COM", "LPT"} {
		if suffix, found := strings.CutPrefix(base, prefix); found &&
			utf8.RuneCountInString(suffix) == 1 && strings.Contains("123456789¹²³", suffix) {
			return true
		}
	}
	return false
}

func liveYtDlpArgs(request ports.LiveRecordRequest) []string {
	args := append(commonArgs(),
		"--wait-for-video", "60", "--live-from-start",
		"--no-playlist", "--no-overwrites",
		"-f", "bv*+ba/b", "--merge-output-format", "mkv",
		"-o", "-",
		"--no-part",
		"--retries", "20", "--fragment-retries", "20",
	)
	if request.Chat != "" && request.Chat != domain.ChatOff {
		args = append(args,
			"--write-subs", "--sub-langs", "live_chat",
			"-o", "subtitle:"+filepath.Join(escapeLiveTemplateDir(request.Dir), request.ID+".%(ext)s"))
	}
	return args
}

func escapeLiveTemplateDir(dir string) string {
	return strings.ReplaceAll(dir, "%", "%%")
}

func liveFFmpegArgs(request ports.LiveRecordRequest) []string {
	pattern := filepath.Join(escapeLiveTemplateDir(request.Dir), request.ID+"-%06d.mkv")
	return []string{
		"-hide_banner", "-loglevel", "warning", "-nostdin",
		"-i", "pipe:0", "-map", "0", "-c", "copy",
		"-f", "segment", "-segment_format", "matroska",
		"-segment_time", strconv.FormatFloat(request.SegmentDuration.Seconds(), 'f', -1, 64),
		"-segment_start_number", strconv.Itoa(request.ResumeSequence),
		"-reset_timestamps", "1", "-y", pattern,
	}
}

type closedLiveFile struct {
	sequence int
	path     string
	size     int64
	modified time.Time
}

func closedLiveSegments(dir, id string) ([]closedLiveFile, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read live segment directory: %w", err)
	}
	prefix, suffix := id+"-", ".mkv"
	var files []closedLiveFile
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
			continue
		}
		number := strings.TrimSuffix(strings.TrimPrefix(name, prefix), suffix)
		sequence, err := strconv.Atoi(number)
		if err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, fmt.Errorf("stat live segment %s: %w", name, err)
		}
		files = append(files, closedLiveFile{
			sequence: sequence, path: filepath.Join(dir, name),
			size: info.Size(), modified: info.ModTime(),
		})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].sequence < files[j].sequence })
	return files, nil
}

func collectLiveFiles(request ports.LiveRecordRequest) ([]domain.File, error) {
	name := request.ID + ".live_chat.json"
	path := filepath.Join(request.Dir, name)
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stat live chat: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("live chat %s is not a regular file", path)
	}
	return []domain.File{{Name: name, Path: path, Size: info.Size()}}, nil
}

var _ ports.LiveRecorder = (*Runner)(nil)
