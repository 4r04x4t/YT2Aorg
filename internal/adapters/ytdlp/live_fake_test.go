package ytdlp

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The test binary also doubles as a whole live site: with fakeLiveEnv set it
// is the yt-dlp or the ffmpeg of a recording, depending on its arguments.
// Media is text, one packet per line: "video 12.000 2.000".
const fakeLiveEnv = "YT2AORG_FAKE_LIVE"

// fakeSite scripts what the tools of a recording do.
type fakeSite struct {
	// Dir holds the logs and the counters of the calls.
	Dir string `json:"dir"`
	// Probes are the answers to the format questions; the last one repeats.
	Probes []fakeProbe `json:"probes"`
	// Formats are the streams by format ID.
	Formats map[string]fakeFormat `json:"formats"`
	Chat    fakeChat              `json:"chat"`
	// Shows is the ID of the stream that each download meets; the last one
	// repeats. It only matters to one that wants a certain stream.
	Shows  []string      `json:"shows"`
	FFmpeg fakeSegmenter `json:"ffmpeg"`
}

type fakeProbe struct {
	ID       string       `json:"id"`
	Status   string       `json:"status"`
	Release  int64        `json:"release"`
	Duration float64      `json:"duration"`
	Formats  []liveFormat `json:"formats"`
	Chat     bool         `json:"chat"`
	Error    string       `json:"error"`
	// NeedsNow makes --live-from-start fail.
	NeedsNow bool   `json:"needsNow"`
	Delay    string `json:"delay"` // before the answer
}

type fakeFormat struct {
	Kinds    []string  `json:"kinds"`
	Begin    float64   `json:"begin"`
	Fragment float64   `json:"fragment"`
	Runs     []fakeRun `json:"runs"` // the last one repeats
}

// fakeRun is one yt-dlp process that downloads a format.
type fakeRun struct {
	Fragments int    `json:"fragments"` // how many exist now
	Missing   []int  `json:"missing"`
	Status    int    `json:"status"` // the HTTP status of missing fragments; 404 if not set
	Served    int    `json:"served"` // the first fragment that this process gets although it is missing
	Delay     string `json:"delay"`  // before each fragment
	Retry     string `json:"retry"`  // before a missing fragment is given up
	Pad       int    `json:"pad"`    // bytes per fragment
	Before    string `json:"before"`
	After     string `json:"after"` // stderr text at the end
	Stall     string `json:"stall"` // silence before the end
	// Together makes the process wait until ffmpeg has everything that this
	// process and the one for the other stream have written.
	Together bool `json:"together"`
	Exit     int  `json:"exit"`
	Restart  bool `json:"restart"` // ignores the resume files
}

type fakeChat struct {
	Lines []string `json:"lines"`
	Stall string   `json:"stall"`
	Exit  int      `json:"exit"`
	Error string   `json:"error"`
}

func fakeLiveMain(path string, args []string) int {
	data, err := os.ReadFile(path) //nolint:gosec // test helper reads its own config
	if err != nil {
		return fakeFailure(err)
	}
	var site fakeSite
	if err := json.Unmarshal(data, &site); err != nil {
		return fakeFailure(err)
	}
	tool := "yt-dlp"
	if slices.Contains(args, "-nostdin") {
		tool = "ffmpeg"
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fakeFailure(err)
	}
	entries, err := os.ReadDir(cwd)
	if err != nil {
		return fakeFailure(err)
	}
	call := fakeCall{Args: args, Dir: cwd, Files: len(entries), Pid: os.Getpid(), Env: os.Environ()}
	if err := call.write(filepath.Join(site.Dir, tool+".jsonl")); err != nil {
		return fakeFailure(err)
	}
	if tool == "ffmpeg" {
		return site.ffmpeg(args)
	}
	return site.ytdlp(args)
}

func fakeFailure(err error) int {
	fmt.Fprintln(os.Stderr, "ERROR: fake:", err)
	return 99
}

// fakeCall is one started process.
type fakeCall struct {
	Args  []string
	Dir   string
	Files int // entries of the working directory at the start
	Pid   int
	Env   []string
}

func (c fakeCall) write(path string) error {
	line, err := json.Marshal(c)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // test helper
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return errors.Join(err, f.Close())
}

// turn counts the calls of one kind and returns the index of this one.
func (s fakeSite) turn(kind string) int {
	for index := 0; ; index++ {
		f, err := os.OpenFile(filepath.Join(s.Dir, fmt.Sprintf("turn-%s-%d", kind, index)), //nolint:gosec // test helper
			os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = f.Close()
			return index
		}
		if !errors.Is(err, os.ErrExist) {
			return 0
		}
	}
}

func pick[T any](items []T, index int) T { return items[min(index, len(items)-1)] }

func (s fakeSite) ytdlp(args []string) int {
	switch {
	case slices.Contains(args, "--print"):
		return pick(s.Probes, s.turn("probe")).answer(args)
	case slices.Contains(args, "--write-subs"):
		return s.Chat.capture()
	}
	if wanted := argValue(args, "--match-filters"); wanted != "" && len(s.Shows) > 0 && wanted != "id="+pick(s.Shows, s.turn("filter")) {
		return 0 // the real one says so and fetches nothing
	}
	format, found := s.Formats[argValue(args, "-f")]
	if !found {
		fmt.Fprintln(os.Stderr, "ERROR: Requested format is not available")
		return 1
	}
	turn := s.turn("media-" + format.name())
	run := pick(format.Runs, turn)
	begun := func(done int) {
		name := filepath.Join(s.Dir, fmt.Sprintf("begun-%s-%d", format.name(), turn))
		_ = os.WriteFile(name, []byte(strconv.Itoa(done)), 0o600)
	}
	meeting, err := s.meeting(format)
	if err != nil {
		return fakeFailure(err)
	}
	return run.download(format, argValue(args, "-o"), begun, meeting)
}

// fakeArrival begins the name of a file that the fake ffmpeg creates when it has
// read the last fragment of a process. That fragment carries the name.
const fakeArrival = "arrived-"

// fakeMeeting lets the processes of one round wait for these files. How long the
// recorder needs to pass media on depends on the load of the machine, on the
// caller and on the size of the pipes, so a pause cannot take its place.
type fakeMeeting struct {
	dir    string
	own    string   // the file for this process
	others []string // the files of all processes of the round
}

// meeting recognizes the round by the directory that its processes share.
func (s fakeSite) meeting(format fakeFormat) (fakeMeeting, error) {
	cwd, err := os.Getwd()
	round := fakeArrival + filepath.Base(filepath.Dir(filepath.Dir(cwd))) + "-"
	m := fakeMeeting{dir: s.Dir, own: round + format.name(), others: []string{round + "video", round + "audio"}}
	if len(format.Kinds) > 1 {
		m.others = []string{m.own}
	}
	return m, err
}

func (m fakeMeeting) arrived(name string) error {
	return os.WriteFile(filepath.Join(m.dir, name), nil, 0o600)
}

func (m fakeMeeting) wait() error {
	missing := func(name string) bool {
		_, err := os.Stat(filepath.Join(m.dir, name))
		return err != nil
	}
	for range 6000 {
		if !slices.ContainsFunc(m.others, missing) {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return errors.New("the recorder did not pass the last fragments on within a minute")
}

// name tells the formats of a test apart in file names.
func (f fakeFormat) name() string { return strings.Join(f.Kinds, "-") }

func (p fakeProbe) answer(args []string) int {
	fakeSleep(p.Delay)
	if p.Error != "" && !slices.Contains(args, "--ignore-no-formats-error") {
		fmt.Fprintln(os.Stderr, "ERROR: [fake] "+p.Error)
		return 1
	}
	if p.NeedsNow && slices.Contains(args, "--live-from-start") {
		fmt.Fprintln(os.Stderr, "ERROR: [fake] --live-from-start is passed, but there are no formats that can be downloaded from the start.")
		return 1
	}
	info := map[string]any{"id": "video", "live_status": p.Status, "is_live": p.Status == "is_live"}
	if p.ID != "" {
		info["id"] = p.ID
	}
	if p.Release != 0 {
		info["release_timestamp"] = p.Release
	}
	if p.Duration != 0 {
		info["duration"] = p.Duration
	}
	answer := map[string]any{"info": info, "formats": p.Formats}
	if p.Chat {
		answer["chat"] = []string{"json"}
	}
	if err := json.NewEncoder(os.Stdout).Encode(answer); err != nil {
		return fakeFailure(err)
	}
	return 0
}

func (c fakeChat) capture() int {
	if err := os.WriteFile(chatFile, []byte(strings.Join(c.Lines, "\n")), 0o600); err != nil {
		return fakeFailure(err)
	}
	fakeSleep(c.Stall)
	if c.Error != "" {
		fmt.Fprintln(os.Stderr, "ERROR: "+c.Error)
	}
	return c.Exit
}

func fakeSleep(text string) {
	if pause, err := time.ParseDuration(text); err == nil {
		time.Sleep(pause)
	}
}

// download writes the fragments to stdout or, like the real yt-dlp, as files
// after the ones that media.ytdl calls done.
func (r fakeRun) download(format fakeFormat, output string, begun func(done int), meeting fakeMeeting) int {
	done, err := 0, error(nil)
	switch {
	case output == "-":
		// The real one keeps each fragment here for a moment.
		err = os.WriteFile("--Frag1", nil, 0o600)
	case !r.Restart:
		done, err = fakeResumeIndex()
	}
	if err != nil {
		return fakeFailure(err)
	}
	begun(done)
	fmt.Fprint(os.Stderr, r.Before)
	last := r.last(done)
	if last == 0 {
		err = meeting.arrived(meeting.own) // there is nothing to wait for
	}
	for number := done + 1; number <= r.Fragments; number++ {
		fakeSleep(r.Delay)
		if r.misses(number) {
			fakeSleep(r.Retry)
			fmt.Fprintf(os.Stderr, "[download] Got error: HTTP Error %d: No. Retrying fragment %d (1/1)...\n", cmp.Or(r.Status, 404), number)
			fmt.Fprintf(os.Stderr, "[download] fragment not found; Skipping fragment %d ...\n", number)
			continue
		}
		note := ""
		if number == last {
			note = meeting.own
		}
		if err := r.write(format, number, output, note); err != nil {
			return fakeFailure(err)
		}
	}
	if r.Together && err == nil {
		err = meeting.wait()
	}
	if err != nil {
		return fakeFailure(err)
	}
	fakeSleep(r.Stall)
	fmt.Fprint(os.Stderr, r.After)
	return r.Exit
}

// misses reports whether the site refuses a fragment.
func (r fakeRun) misses(number int) bool {
	return slices.Contains(r.Missing, number) && (r.Served == 0 || number < r.Served)
}

// last is the number of the last fragment after done that this process gets, or
// 0 if there is none.
func (r fakeRun) last(done int) int {
	for number := r.Fragments; number > done; number-- {
		if !r.misses(number) {
			return number
		}
	}
	return 0
}

func fakeResumeIndex() (int, error) {
	data, err := os.ReadFile(spoolName + ".ytdl")
	if err != nil {
		return 0, err
	}
	var state struct {
		Downloader struct {
			Fragment struct {
				Index int `json:"index"`
			} `json:"current_fragment"`
		} `json:"downloader"`
	}
	return state.Downloader.Fragment.Index, errors.Join(json.Unmarshal(data, &state), requirePartial())
}

// requirePartial fails like yt-dlp when the partial file is empty.
func requirePartial() error {
	info, err := os.Stat(spoolName + ".part")
	if err == nil && info.Size() == 0 {
		err = errors.New("inconsistent state of incomplete fragment download")
	}
	return err
}

// write writes one fragment. The note ends up in its last packet.
func (r fakeRun) write(format fakeFormat, number int, output, note string) error {
	var text strings.Builder
	// Without filling, the pipes between the processes would hold a whole
	// stream and hide how the recorder stops and starts them.
	pad := cmp.Or(r.Pad, 40<<10) / len(format.Kinds)
	start := format.Begin + float64(number-1)*format.Fragment
	for index, kind := range format.Kinds {
		fmt.Fprintf(&text, "%s %.3f %.3f %s", kind, start, format.Fragment, strings.Repeat("x", pad))
		if index == len(format.Kinds)-1 {
			text.WriteString(" " + note)
		}
		text.WriteString("\n")
	}
	if output == "-" {
		_, err := io.WriteString(os.Stdout, text.String())
		return err
	}
	fmt.Println(liveProgressLine)
	name := fmt.Sprintf("%s%d", spoolFragment, number)
	if err := os.WriteFile(name+".part", []byte(text.String()), 0o600); err != nil {
		return err
	}
	if err := os.Rename(name+".part", name); err != nil {
		return err
	}
	partial, err := os.OpenFile(spoolName+".part", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = partial.WriteString(text.String())
	return errors.Join(err, partial.Close())
}
