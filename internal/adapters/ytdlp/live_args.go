package ytdlp

import (
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// liveSelector is the quality rule of the project: the best video with the
// best audio, or the best combined format.
const liveSelector = "bv*+ba/b"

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

// usableFormatID reports whether exactFormat can quote an ID. Anything else
// could change the meaning of the selector.
func usableFormatID(id string) bool {
	return id != "" && !strings.ContainsAny(id, `"\`) && !strings.ContainsFunc(id, unicode.IsControl)
}

// exactFormat selects one format by its literal ID.
func exactFormat(id string) string { return `b*[format_id="` + id + `"]` }

func fromStartArg(fromStart bool) string {
	if fromStart {
		return "--live-from-start"
	}
	return "--no-live-from-start"
}

// liveProbeArgs print only the fields the recorder reads. A full -J would
// list every fragment of every format of a stream that has just ended.
func liveProbeArgs(fromStart, allowNoFormats bool) []string {
	const format = "format_id,protocol,vcodec,acodec,target_duration,is_from_start,cookies"
	template := `{"info":%(.{id,live_status,is_live,release_timestamp,duration,` + format + `})j,` +
		`"formats":%(requested_formats.:.{` + format + `}|null)j,` +
		`"chat":%(subtitles.live_chat.:.ext|null)j}`
	args := append(commonArgs(), "--no-warnings", "--no-playlist", fromStartArg(fromStart),
		"-f", liveSelector, "--print", template)
	if allowNoFormats {
		args = append(args, "--ignore-no-formats-error")
	}
	return args
}

// liveMediaArgs download one format, or two that yt-dlp merges itself.
// Connection errors are retried without a limit because the recorder has its
// own watchdog; refused fragments are given up after a few retries.
func liveMediaArgs(selector string, fromStart bool, patience livePatience) []string {
	return append(commonArgs(), "--no-playlist", fromStartArg(fromStart), "-f", selector,
		"--retries", "infinite", "--retry-sleep", "http:exp=1:30",
		"--fragment-retries", strconv.Itoa(patience.retries), "--retry-sleep", "fragment:"+patience.pause,
	)
}

// livePipeOutput makes yt-dlp write the media to standard output.
func livePipeOutput() []string { return []string{"--no-progress", "-o", "-"} }

// spoolOutput makes yt-dlp keep every fragment as a file. The progress lines
// have no meaning, but writing them ends yt-dlp when this program is gone.
func spoolOutput() []string {
	return []string{
		"-o", spoolName, "--keep-fragments", "--fixup", "never",
		"--newline", "--progress-delta", "1", "--progress-template", "download:" + liveProgressLine,
	}
}

// liveChatArgs download only the live chat, as chat.live_chat.json in the
// working directory. It does not matter whether the video has formats that begin
// now. onlyLive skips a stream that has ended, whose replay would repeat what
// is captured already.
func liveChatArgs(onlyLive bool) []string {
	args := append(commonArgs(), "--no-playlist", "--no-progress", "--skip-download", "--no-part",
		"--ignore-no-formats-error",
		"--write-subs", "--sub-langs", "live_chat", "-o", "chat.%(ext)s")
	if onlyLive {
		args = append(args, "--match-filters", "is_live")
	}
	return args
}

// oneFragmentAtATime overrides the configured number of parallel fragments.
// With more than one, yt-dlp hands over nothing until a live stream has ended.
// args end with "--" and the URL.
func oneFragmentAtATime(args []string) []string {
	return slices.Insert(args, len(args)-2, "--concurrent-fragments", "1")
}

func escapeLiveTemplateDir(dir string) string {
	return strings.ReplaceAll(dir, "%", "%%")
}

// liveCut is what ffmpeg has to do in one recording round.
type liveCut struct {
	dir, id   string
	inputs    [][]string // options that open each input
	maps      []string
	keepClock bool    // keep the stream's own clock, which both inputs share
	keepGaps  bool    // what is left out of the input must stay visible
	from      float64 // drop media before this time; 0 keeps everything
	length    time.Duration
	sequence  int
}

func liveFFmpegArgs(cut liveCut) []string {
	args := []string{"-hide_banner", "-nostats", "-loglevel", "level+info", "-nostdin"}
	if cut.keepClock {
		args = append(args, "-copyts")
	}
	if cut.keepGaps {
		// ffmpeg closes gaps of more than 10 seconds otherwise, one stream at a
		// time, and the sound no longer fits the picture.
		args = append(args, "-dts_delta_threshold", "1000000")
	}
	for _, input := range cut.inputs {
		args = append(args, input...)
	}
	for _, stream := range cut.maps {
		args = append(args, "-map", stream)
	}
	args = append(args, "-c", "copy")
	if cut.from > 0 {
		args = append(args, "-ss", formatSeconds(cut.from))
	}
	return append(args,
		"-f", "segment", "-segment_format", "matroska",
		"-segment_format_options", "avoid_negative_ts=make_zero",
		"-segment_time", formatSeconds(cut.length.Seconds()),
		"-segment_start_number", strconv.Itoa(cut.sequence),
		"-reset_timestamps", "1",
		"-segment_list", "pipe:1", "-segment_list_type", "csv",
		"-y", filepath.Join(escapeLiveTemplateDir(cut.dir), cut.id+"-%06d.mkv"),
	)
}

// liveInspectArgs print one line per packet of a segment.
func liveInspectArgs(path string) []string {
	return []string{
		"-hide_banner", "-loglevel", "error", "-nostdin",
		"-i", path, "-map", "0", "-c", "copy", "-f", "framecrc", "pipe:1",
	}
}

// liveRepairArgs rewrite a segment without its damaged or one-sided end. A
// length of 0 keeps everything that can be read.
func liveRepairArgs(from, to string, length float64) []string {
	args := []string{
		"-hide_banner", "-loglevel", "error", "-nostdin", "-y",
		"-i", from, "-map", "0", "-c", "copy",
	}
	if length > 0 {
		args = append(args, "-t", formatSeconds(length))
	}
	return append(args, "-f", "matroska", to)
}

func formatSeconds(seconds float64) string {
	return strconv.FormatFloat(seconds, 'f', -1, 64)
}
