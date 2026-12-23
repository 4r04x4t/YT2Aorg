package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// liveListEntry is one line of ffmpeg's segment list. ffmpeg also writes it
// for a file that a full disk cut off, so it only announces that a segment is
// being closed.
type liveListEntry struct {
	sequence   int
	start, end float64
}

// segmenterEvent is something ffmpeg reported: the time at which an input
// begins, or a list entry.
type segmenterEvent struct {
	entry *liveListEntry
	input int
	start float64
}

// liveSegmenter is the ffmpeg process of one round. It does not end with a
// context, because it has to finish its last file.
type liveSegmenter struct {
	inputs []liveInput
	// events is closed after ffmpeg has ended; err is readable then.
	events chan segmenterEvent
	err    error
	kill   context.CancelFunc
}

// startLiveSegmenter starts ffmpeg with one input per source.
func (r *Runner) startLiveSegmenter(cut liveCut, inputs []liveInput) (*liveSegmenter, error) {
	for _, input := range inputs {
		cut.inputs = append(cut.inputs, input.args())
	}
	ctx, kill := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, r.ffmpegBinary(), liveFFmpegArgs(cut)...) //nolint:gosec // G204: operator-configured binary, arguments never pass through a shell
	tree := newLiveTree(cmd)
	cmd.Dir = cut.dir
	cmd.Env = r.ffmpegEnvironment()
	cmd.WaitDelay = waitDelay
	s := &liveSegmenter{inputs: inputs, events: make(chan segmenterEvent), kill: kill}
	log := &segmenterLog{events: s.events, tail: tailBuffer{limit: maxMessage}}
	stdout := &liveLines{fn: func(line string) {
		if entry, ok := parseListEntry(line, cut.id); ok {
			s.events <- segmenterEvent{entry: &entry}
		}
	}}
	cmd.Stdout, cmd.Stderr = stdout, &liveLines{fn: log.line}
	for _, input := range inputs {
		if err := input.attach(cmd); err != nil {
			kill()
			return nil, err
		}
	}
	if err := cmd.Start(); err != nil {
		kill()
		return nil, fmt.Errorf("start live ffmpeg: %w", err)
	}
	tree.started()
	for _, input := range inputs {
		input.started()
	}
	go func() {
		defer close(s.events)
		defer tree.release()
		defer kill()
		if err := cmd.Wait(); err != nil {
			s.err = fmt.Errorf("ffmpeg live recorder: %w: %s", err, strings.TrimSpace(log.tail.String()))
		}
	}()
	return s, nil
}

func parseListEntry(line, id string) (liveListEntry, bool) {
	fields := strings.Split(line, ",")
	if len(fields) != 3 {
		return liveListEntry{}, false
	}
	number, found := strings.CutPrefix(filepath.Base(strings.Trim(fields[0], `"`)), id+"-")
	sequence, errN := strconv.Atoi(strings.TrimSuffix(number, ".mkv"))
	start, errS := strconv.ParseFloat(fields[1], 64)
	end, errE := strconv.ParseFloat(fields[2], 64)
	if !found || errors.Join(errN, errS, errE) != nil {
		return liveListEntry{}, false
	}
	return liveListEntry{sequence: sequence, start: start, end: end}, true
}

var (
	segmenterInput = regexp.MustCompile(`^(?:\[info\] )?Input #(\d+),`)
	segmenterStart = regexp.MustCompile(`^(?:\[info\])?\s+Duration: .*, start: (-?[0-9.]+),`)
)

// segmenterLog reads ffmpeg's messages. Each fragment of a live stream repeats
// the file header, and ffmpeg complains every time; that noise is dropped so
// that the real error stays readable.
type segmenterLog struct {
	events chan<- segmenterEvent
	input  int
	tail   tailBuffer
}

func (l *segmenterLog) line(line string) {
	if match := segmenterInput.FindStringSubmatch(line); match != nil {
		l.input, _ = strconv.Atoi(match[1])
		return
	}
	if match := segmenterStart.FindStringSubmatch(line); match != nil {
		if start, err := strconv.ParseFloat(match[1], 64); err == nil {
			l.events <- segmenterEvent{input: l.input, start: start}
		}
		return
	}
	for _, noise := range []string{"duplicated MOOV Atom", "unknown-length element", "[info]"} {
		if strings.Contains(line, noise) {
			return
		}
	}
	_, _ = l.tail.Write([]byte(line + "\n"))
}
