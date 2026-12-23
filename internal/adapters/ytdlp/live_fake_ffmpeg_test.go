package ytdlp

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// fakeSegmenter scripts the ffmpeg of a fakeSite. It reads and writes the text
// media of the fake yt-dlp and follows the real one where the recorder relies
// on it: it blocks on the input that is behind, prints a list line before a
// segment is really complete, and answers a missing stream with an error.
type fakeSegmenter struct {
	// CutAt makes ffmpeg fail while it writes this segment number.
	CutAt int `json:"cutAt"`
	// Hang makes ffmpeg ignore the end of its input.
	Hang bool `json:"hang"`
}

// fakePacket is one line of the fake media.
type fakePacket struct {
	kind            string
	start, duration float64
}

func parseFakePacket(line string) (fakePacket, bool) {
	fields := strings.Fields(line)
	if len(fields) < 3 || fields[0] != "video" && fields[0] != "audio" {
		return fakePacket{}, false
	}
	start, errS := strconv.ParseFloat(fields[1], 64)
	duration, errD := strconv.ParseFloat(fields[2], 64)
	return fakePacket{kind: fields[0], start: start, duration: duration}, errors.Join(errS, errD) == nil
}

func readFakeMedia(path string) []fakePacket {
	data, err := os.ReadFile(path) //nolint:gosec // test helper
	if err != nil {
		return nil
	}
	var packets []fakePacket
	for line := range strings.Lines(string(data)) {
		if packet, ok := parseFakePacket(line); ok && strings.HasSuffix(line, "\n") {
			packets = append(packets, packet)
		}
	}
	return packets
}

func (s fakeSite) ffmpeg(args []string) int {
	switch argValue(args, "-f") {
	case "framecrc":
		return fakeInspect(argValue(args, "-i"))
	case "matroska":
		return fakeRepair(argValue(args, "-i"), args[len(args)-1], argValue(args, "-t"))
	default:
		return s.FFmpeg.segment(args, s.Dir)
	}
}

func fakeInspect(path string) int {
	packets := readFakeMedia(path)
	if len(packets) == 0 {
		fmt.Fprintln(os.Stderr, "Invalid data found when processing input")
		return 1
	}
	kinds := []string{"video", "audio"}
	for index, kind := range kinds {
		if slices.ContainsFunc(packets, func(p fakePacket) bool { return p.kind == kind }) {
			fmt.Printf("#tb %d: 1/1000\n#media_type %d: %s\n", index, index, kind)
		}
	}
	for _, packet := range packets {
		fmt.Printf("%d, %10.0f, %10.0f, %8.0f, 1, 0x00000000\n",
			slices.Index(kinds, packet.kind), packet.start*1000, packet.start*1000, packet.duration*1000)
	}
	return 0
}

func fakeRepair(from, to, length string) int {
	limit, err := strconv.ParseFloat(length, 64)
	if err != nil {
		limit = 1e18
	}
	var out strings.Builder
	for _, packet := range readFakeMedia(from) {
		if packet.start < limit {
			fmt.Fprintf(&out, "%s %.3f %.3f\n", packet.kind, packet.start, packet.duration)
		}
	}
	if out.Len() == 0 {
		return 1
	}
	if err := os.WriteFile(to, []byte(out.String()), 0o600); err != nil { //nolint:gosec // test helper
		return fakeFailure(err)
	}
	return 0
}

// fakeInput is one input of the fake ffmpeg with its next packet. Like the real
// one it reads ahead, here by one packet, while it waits for the other input.
type fakeInput struct {
	packets chan fakePacket // closed at the end of the input
	next    *fakePacket
}

func newFakeInput(media io.Reader, dir string) *fakeInput {
	input := &fakeInput{packets: make(chan fakePacket)}
	go input.read(bufio.NewReader(media), dir)
	return input
}

// read passes the packets on and creates the files that they name in dir.
func (i *fakeInput) read(lines *bufio.Reader, dir string) {
	defer close(i.packets)
	for {
		line, err := lines.ReadString('\n')
		if err != nil {
			return
		}
		packet, ok := parseFakePacket(line)
		if !ok {
			continue
		}
		if _, name, found := strings.Cut(line, " "+fakeArrival); found {
			_ = os.WriteFile(filepath.Join(dir, fakeArrival+strings.TrimSpace(name)), nil, 0o600)
		}
		i.packets <- packet
	}
}

func openFakeInput(address, dir string) (*fakeInput, error) {
	switch {
	case address == "pipe:0":
		return newFakeInput(os.Stdin, dir), nil
	case strings.HasPrefix(address, "pipe:"):
		return newFakeInput(os.NewFile(3, "input"), dir), nil
	default:
		response, err := http.Get(address) //nolint:gosec,bodyclose // test helper; the process ends with the input
		if err != nil {
			return nil, err
		}
		if response.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("input: %s", response.Status)
		}
		return newFakeInput(response.Body, dir), nil
	}
}

func (i *fakeInput) advance() {
	i.next = nil
	if packet, ok := <-i.packets; ok {
		i.next = &packet
	}
}

// fakeOutput writes the segments of the fake ffmpeg.
type fakeOutput struct {
	cutAt    int
	pattern  string
	number   int
	length   float64
	from     float64
	clock    bool
	kinds    map[string]bool
	file     *os.File
	opened   float64 // stream time at which the open segment begins
	first    float64
	end      float64
	segments int
}

// time is what the segment list shows for a stream time.
func (o *fakeOutput) time(stream float64) float64 {
	switch {
	case o.from > 0:
		return stream - o.from
	case o.clock:
		return stream
	default:
		return stream - o.first
	}
}

func (o *fakeOutput) closeSegment() {
	start := o.time(o.opened)
	if o.segments == 0 {
		start = 0
	}
	fmt.Printf("%s,%.6f,%.6f\n", filepath.Base(fmt.Sprintf(o.pattern, o.number)), start, o.time(o.end))
	_ = o.file.Close()
	o.segments++
	o.number++
	o.file = nil
}

func (o *fakeOutput) add(packet fakePacket) error {
	if !o.kinds[packet.kind] || packet.start < o.from {
		return nil
	}
	if o.file != nil && packet.start >= o.opened+o.length && (packet.kind == "video" || !o.kinds["video"]) {
		o.end = packet.start
		o.closeSegment()
	}
	if o.file == nil {
		if o.segments == 0 {
			o.first = packet.start
		}
		file, err := os.Create(fmt.Sprintf(o.pattern, o.number))
		if err != nil {
			return err
		}
		o.file, o.opened = file, packet.start
		if o.segments == 0 && o.from > 0 && packet.start < o.from+packet.duration {
			o.opened = o.from // real audio packets are short enough to begin there
		}
	}
	if o.cutAt == o.number && packet.start > o.opened {
		// The disk is full in the middle of a packet. The real ffmpeg writes
		// a list line even then.
		_, _ = o.file.WriteString("video 9")
		o.closeSegment()
		return errors.New("No space left on device")
	}
	o.end = max(o.end, packet.start+packet.duration)
	_, err := fmt.Fprintf(o.file, "%s %.3f %.3f\n", packet.kind, packet.start-o.opened, packet.duration)
	return err
}

// openFakeInputs opens the inputs one after the other, like the real ffmpeg.
func openFakeInputs(args []string, dir string) ([]*fakeInput, error) {
	var inputs []*fakeInput
	for index, arg := range args {
		if arg != "-i" {
			continue
		}
		input, err := openFakeInput(args[index+1], dir)
		if err != nil {
			return nil, err
		}
		input.advance()
		if input.next == nil {
			return nil, errors.New("Error opening input: Invalid data found when processing input")
		}
		fmt.Fprintf(os.Stderr, "[info] Input #%d, fake, from '%s':\n[info]   Duration: N/A, start: %.6f, bitrate: N/A\n",
			len(inputs), args[index+1], input.next.start)
		inputs = append(inputs, input)
	}
	return inputs, nil
}

func (s fakeSegmenter) segment(args []string, dir string) int {
	inputs, err := openFakeInputs(args, dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[error]", err)
		return 183
	}
	kinds := map[string]bool{}
	for index, arg := range args {
		if arg != "-map" {
			continue
		}
		parts := strings.Split(strings.TrimSuffix(args[index+1], "?"), ":")
		kind := map[string]string{"v": "video", "a": "audio"}[parts[1]]
		input, _ := strconv.Atoi(parts[0])
		if len(inputs) > 1 && inputs[input].next.kind != kind {
			fmt.Fprintln(os.Stderr, "[fatal] Stream map '' matches no streams.")
			return 234
		}
		kinds[kind] = true
	}
	out := &fakeOutput{cutAt: s.CutAt, pattern: args[len(args)-1], clock: slices.Contains(args, "-copyts"), kinds: kinds}
	out.number, _ = strconv.Atoi(argValue(args, "-segment_start_number"))
	out.length, _ = strconv.ParseFloat(argValue(args, "-segment_time"), 64)
	out.from, _ = strconv.ParseFloat(argValue(args, "-ss"), 64)
	if err := mixFakeInputs(inputs, out); err != nil {
		fmt.Fprintln(os.Stderr, "[error]", err)
		return 228
	}
	if s.Hang {
		time.Sleep(time.Minute)
	}
	if out.file != nil {
		out.closeSegment()
	}
	return 0
}

// mixFakeInputs reads the packets of all inputs in the order of their time, so
// an input that delivers nothing stops the others.
func mixFakeInputs(inputs []*fakeInput, out *fakeOutput) error {
	for {
		var earliest *fakeInput
		for _, input := range inputs {
			if input.next != nil && (earliest == nil || input.next.start < earliest.next.start) {
				earliest = input
			}
		}
		if earliest == nil {
			return nil
		}
		if err := out.add(*earliest.next); err != nil {
			return err
		}
		earliest.advance()
	}
}
