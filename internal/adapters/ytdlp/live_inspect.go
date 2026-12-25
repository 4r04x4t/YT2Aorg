package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/childenv"
)

const (
	// liveGap is the longest pause between two packets of one stream, in
	// seconds, that does not count as missing media.
	liveGap = 3.0
	// liveSkew is how much further, in seconds, one stream of a segment may
	// reach than the other before the difference is cut off. The next round
	// repeats this much anyway.
	liveSkew = 10.0
	// liveEven is how far apart, in seconds, two streams may end at a normal
	// segment boundary.
	liveEven = 1.0
	// liveSeam is how exactly, in seconds, the end of one recording and the
	// beginning of the next can be compared.
	liveSeam = 0.1
	// liveRounding is how much larger than it is, in seconds, a distance between
	// two times of a segment can seem: Matroska rounds both to milliseconds. The
	// half millisecond keeps every distance clear of the limit, because the last
	// digit of a calculation depends on the processor.
	liveRounding = 0.0015
)

// longer reports whether a distance in a segment is above one of the limits.
func longer(distance, limit float64) bool { return distance > limit+liveRounding }

var (
	errLiveUnreadable = errors.New("live segment cannot be read")
	errLiveNoStream   = errors.New("announced stream is missing from the live segment")
	errFFmpegStart    = errors.New("start ffmpeg")
)

// liveSpan is what one stream of a segment covers, in seconds from the
// beginning of the file.
type liveSpan struct {
	end float64
	gap bool
}

// liveContent is what a segment file really holds.
type liveContent struct{ video, audio *liveSpan }

func (c liveContent) spans() []*liveSpan {
	return slices.DeleteFunc([]*liveSpan{c.video, c.audio}, func(s *liveSpan) bool { return s == nil })
}

func (c liveContent) shortest() float64 {
	end := math.Inf(1)
	for _, span := range c.spans() {
		end = min(end, span.end)
	}
	return end
}

func (c liveContent) longest() float64 {
	end := 0.0
	for _, span := range c.spans() {
		end = max(end, span.end)
	}
	return end
}

func (c liveContent) gap() bool {
	return slices.ContainsFunc(c.spans(), func(s *liveSpan) bool { return s.gap })
}

// lacks reports whether a stream the site announced has no packets.
func (c liveContent) lacks(want liveStreams) bool {
	return want.Video && c.video == nil || want.Audio && c.audio == nil
}

// inspectLive lists the packets of a segment. ffmpeg's exit status says
// nothing about completeness, so only the packets themselves count.
func (r *Runner) inspectLive(ctx context.Context, path string) (liveContent, error) {
	var parser framecrcParser
	stdout := &liveLines{fn: parser.line}
	err := r.runLiveFFmpeg(ctx, liveInspectArgs(path), stdout)
	stdout.flush()
	content := parser.content()
	if len(content.spans()) > 0 {
		return content, ctx.Err()
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return liveContent{}, err
	}
	return liveContent{}, errors.Join(ctx.Err(), fmt.Errorf("%w: %s", errLiveUnreadable, filepath.Base(path)))
}

// repairLive replaces a segment by the part of it that can be read, cut to
// length seconds when length is not 0.
func (r *Runner) repairLive(ctx context.Context, path string, length float64) error {
	repaired := path + ".repair"
	if err := r.runLiveFFmpeg(ctx, liveRepairArgs(path, repaired, length), nil); err != nil {
		return errors.Join(err, removeIfExists(repaired))
	}
	if err := moveFile(repaired, path); err != nil {
		return fmt.Errorf("replace live segment: %w", err)
	}
	return nil
}

// runLiveFFmpeg runs ffmpeg on local files only.
func (r *Runner) runLiveFFmpeg(ctx context.Context, args []string, stdout *liveLines) error {
	return r.runFFmpeg(ctx, args, stdout, maxMessage)
}

// runFFmpeg keeps so many bytes of the end of ffmpeg's messages in its error.
func (r *Runner) runFFmpeg(ctx context.Context, args []string, stdout *liveLines, messages int) error {
	cmd := exec.CommandContext(ctx, r.ffmpegBinary(), args...) //nolint:gosec // G204: operator-configured binary, arguments never pass through a shell
	tree := newLiveTree(cmd)
	defer tree.release()
	cmd.Env = r.ffmpegEnvironment()
	cmd.WaitDelay = waitDelay
	if stdout != nil {
		cmd.Stdout = stdout
	}
	stderr := &tailBuffer{limit: messages}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%w: %w", errFFmpegStart, err)
	}
	tree.started()
	if err := cmd.Wait(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// ffmpegBinary finds ffmpeg where yt-dlp finds it: in the PATH of the
// configured environment, which begins with YT2Aorg's own tool directory.
func (r *Runner) ffmpegBinary() string {
	name := r.opts.FFmpegBinary
	if filepath.Base(name) != name {
		return name
	}
	for _, entry := range r.opts.Env {
		path, found := strings.CutPrefix(entry, "PATH=")
		if !found {
			continue
		}
		for _, dir := range filepath.SplitList(path) {
			if !filepath.IsAbs(dir) {
				continue
			}
			if binary, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
				return binary
			}
		}
	}
	return name
}

func (r *Runner) ffmpegEnvironment() []string {
	// no_proxy keeps ffmpeg from asking a proxy for the loopback input.
	return childenv.Environment(slices.Concat(r.opts.Env, r.opts.FFmpegEnv, []string{"no_proxy=127.0.0.1"}))
}

// framecrcParser reads the output of ffmpeg's framecrc format: "#" header
// lines, then "stream, dts, pts, duration, size, checksum" for each packet.
type framecrcParser struct {
	streams map[string]*framecrcStream
}

type framecrcStream struct {
	kind string
	base float64 // seconds per time unit
	seen bool
	last float64
	span liveSpan
}

func (p *framecrcParser) stream(id string) *framecrcStream {
	if p.streams == nil {
		p.streams = make(map[string]*framecrcStream)
	}
	if p.streams[id] == nil {
		p.streams[id] = &framecrcStream{}
	}
	return p.streams[id]
}

func (p *framecrcParser) line(line string) {
	if header, found := strings.CutPrefix(line, "#"); found {
		p.header(header)
		return
	}
	fields := strings.Split(line, ",")
	if len(fields) < 4 {
		return
	}
	stream := p.stream(strings.TrimSpace(fields[0]))
	pts, err := strconv.ParseInt(strings.TrimSpace(fields[2]), 10, 64)
	if err != nil {
		return
	}
	duration, err := strconv.ParseInt(strings.TrimSpace(fields[3]), 10, 64)
	if err != nil {
		return
	}
	stream.packet(float64(pts)*stream.base, float64(duration)*stream.base)
}

func (p *framecrcParser) header(line string) {
	name, value, _ := strings.Cut(line, ":")
	key, id, _ := strings.Cut(name, " ")
	value = strings.TrimSpace(value)
	switch key {
	case "tb":
		numerator, denominator, _ := strings.Cut(value, "/")
		n, errN := strconv.ParseFloat(numerator, 64)
		d, errD := strconv.ParseFloat(denominator, 64)
		if errN == nil && errD == nil && d > 0 {
			p.stream(id).base = n / d
		}
	case "media_type":
		p.stream(id).kind = value
	}
}

func (s *framecrcStream) packet(start, duration float64) {
	if s.seen && longer(start-s.last, liveGap) {
		s.span.gap = true
	}
	s.seen = true
	s.last = max(s.last, start)
	s.span.end = max(s.span.end, start+duration)
}

func (p *framecrcParser) content() liveContent {
	var content liveContent
	for _, stream := range p.streams {
		switch {
		case !stream.seen:
		case stream.kind == "video":
			content.video = &stream.span
		case stream.kind == "audio":
			content.audio = &stream.span
		}
	}
	return content
}
