//go:build integration

package ytdlp

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// flashTimes are irregular, because regular ones hide a shift by a multiple of
// their distance. None is close to the end of a segment.
var flashTimes = []float64{1.1, 5.3, 8.7, 13.2, 14.9, 19.3, 23.1, 26.5, 31.2, 33.4, 37.1, 42.6, 45.3, 47.2, 52.9, 55.4, 58.5}

// makeIrregularMedia adds segments to dir/hls: "live<n>.ts" with a flash and a
// beep at the flashTimes, "liveagain<n>.ts" with the same on another clock, and
// "livead<n>.ts", which is all white and never silent.
func makeIrregularMedia(t *testing.T, dir string) {
	t.Helper()
	windows := make([]string, len(flashTimes))
	for i, at := range flashTimes {
		windows[i] = fmt.Sprintf("between(t,%g,%g)", at, at+0.4)
	}
	on := strings.Join(windows, "+")
	irregular := filepath.Join(dir, "irregular")
	if err := os.Mkdir(irregular, 0o700); err != nil {
		t.Fatal(err)
	}
	encode := func(name, video, sound string, clock int) {
		runFFmpeg(t, irregular, "-hide_banner", "-loglevel", "error", "-nostdin", "-y", "-f", "lavfi", "-i", video, "-f", "lavfi", "-i", sound,
			"-t", strconv.Itoa(siteLength), "-c:v", "libx264", "-preset", "ultrafast", "-g", "50", "-keyint_min", "50", "-sc_threshold", "0", "-bf", "0",
			"-c:a", "aac", "-output_ts_offset", strconv.Itoa(clock),
			"-f", "hls", "-hls_time", "2", "-hls_list_size", "0", "-hls_segment_filename", name+"%d.ts", name+".m3u8")
	}
	flashes := "color=c=black:s=160x90:r=25,drawbox=c=white:t=fill:enable='" + on + "',format=yuv420p"
	beeps := "sine=frequency=1000:sample_rate=48000,volume='if(" + on + ",1,0)':eval=frame"
	encode("live", flashes, beeps, 1000)
	encode("liveagain", flashes, beeps, 50)
	encode("livead", "color=c=white:s=160x90:r=25,format=yuv420p", "sine=frequency=400:sample_rate=48000", 7000)
}

// irregularStream shows the whole broadcast in one playlist, so that a test does
// not take a minute.
func irregularStream(t *testing.T, media string) (*localTwitch, *realRecording) {
	site := newLocalTwitch(t, media)
	site.folder = "irregular"
	site.stream = runningStream(time.Now(), 28, 30)
	site.stream.window, site.stream.waiting = 30, true
	site.started = site.stream.started
	return site, recordTwitch(t, site)
}

// events returns when the recording flashes and beeps, on the clock of the
// recording, and the number of its pictures.
func (r *realRecording) events() (flashes, beeps []float64, pictures int) {
	r.t.Helper()
	for _, segment := range r.taken {
		start := segment.StartedAt.Sub(r.taken[0].StartedAt).Seconds()
		report := runFFmpeg(r.t, r.kept, "-hide_banner", "-nostdin", "-i", segment.Path,
			"-vf", "blackdetect=d=0.08:pic_th=0.9", "-af", "silencedetect=noise=-30dB:d=0.08", "-f", "null", "-")
		length := segment.EndedAt.Sub(segment.StartedAt).Seconds()
		collect := func(found []float64) (list []float64) {
			for _, at := range found {
				if at < length-0.2 {
					list = append(list, start+at)
				}
			}
			return list
		}
		flashes, beeps = append(flashes, collect(times(blackEnd, report))...), append(beeps, collect(times(silenceEnd, report))...)
		for _, line := range strings.Split(runFFmpeg(r.t, r.kept, "-hide_banner", "-loglevel", "error", "-nostdin", "-i", segment.Path,
			"-map", "0:v", "-c", "copy", "-f", "framecrc", "-"), "\n") {
			if strings.HasPrefix(line, "0,") {
				pictures++
			}
		}
	}
	return flashes, beeps, pictures
}

func twitchAdvertising(t *testing.T, media string) {
	for name, tc := range map[string]struct {
		first, count int
	}{
		"none":             {0, 0},
		"4 s at the start": {0, 2}, "4 s in the middle": {8, 2}, "4 s at the end": {28, 2},
		"10 s at the start": {0, 5}, "10 s in the middle": {9, 5}, "10 s at the end": {25, 5},
		"30 s at the start": {0, 15}, "30 s in the middle": {6, 15}, "30 s at the end": {15, 15},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			site, recording := irregularStream(t, media)
			site.stream.ads = map[int]bool{}
			for number := tc.first; number < tc.first+tc.count; number++ {
				site.stream.ads[number] = true
			}
			recording.checkWithoutAdvertising(site, tc.first, tc.count)
		})
	}
}

// checkWithoutAdvertising records the stream, of which count segments from first on
// are advertising.
func (r *realRecording) checkWithoutAdvertising(site *localTwitch, first, count int) {
	t := r.t
	t.Helper()
	result := r.mustRecord()
	if !result.Ended {
		t.Errorf("result %+v", result)
	}
	adBegins, adEnds := float64(first*siteFragment), float64((first+count)*siteFragment)
	begins := 0.0
	if first == 0 {
		begins = adEnds
	}
	r.checkEvents(count, func(at float64) (when float64, shown bool) { return at - begins, at < adBegins || at >= adEnds })
	if fetched := site.asked("live " + twitchStream + "/ad"); fetched > 0 {
		t.Errorf("%d segments of advertising were fetched", fetched)
	}
	if began := site.started.Add(time.Duration(begins) * time.Second); result.FirstCapturedAt.Sub(began).Abs() > time.Second {
		t.Errorf("first captured at %s, want %s: the playlist tells it", result.FirstCapturedAt, began)
	}
	var gaps []recordingGap
	if count > 0 && first > 0 && first+count < 30 {
		gaps = []recordingGap{{At: adBegins, Length: adEnds - adBegins, Reason: "advertising"}}
	}
	nearly := func(a, b recordingGap) bool {
		return math.Abs(a.At-b.At) < 0.3 && math.Abs(a.Length-b.Length) < 0.3 && a.Reason == b.Reason
	}
	if report := readReport(t, result); report.Advertising != "removed" || !slices.EqualFunc(report.Gaps, gaps, nearly) {
		t.Errorf("report %+v, want gaps %+v", report, gaps)
	}
}

// checkEvents compares the flashes and beeps of the recording with those of the
// stream. seen tells when one is in the recording. missing segments are not there.
func (r *realRecording) checkEvents(missing int, seen func(at float64) (when float64, shown bool)) {
	r.t.Helper()
	var want []float64
	for _, at := range flashTimes {
		if when, shown := seen(at); shown {
			want = append(want, when)
		}
	}
	flashes, beeps, pictures := r.events()
	same := func(a, b float64) bool { return math.Abs(a-b) < 0.13 }
	if !slices.EqualFunc(flashes, want, same) {
		r.t.Errorf("flashes %.2f\nwant    %.2f", flashes, want)
	}
	if !slices.EqualFunc(beeps, want, same) {
		r.t.Errorf("beeps   %.2f\nwant    %.2f", beeps, want)
	}
	if expected := 25 * (siteLength - missing*siteFragment); pictures != expected {
		r.t.Errorf("%d pictures, want %d: exactly the stream without the advertising", pictures, expected)
	}
}

// The encoder of the streamer starts again in the middle.
func twitchNewClock(t *testing.T, media string) {
	site, recording := irregularStream(t, media)
	site.stream.newClock = 13
	result := recording.mustRecord()
	if !result.Ended {
		t.Errorf("result %+v", result)
	}
	flashes, beeps, pictures := recording.events()
	if len(flashes) != len(flashTimes) || !slices.EqualFunc(flashes, beeps, func(a, b float64) bool { return math.Abs(a-b) < 0.13 }) {
		t.Errorf("flashes %.2f\nbeeps   %.2f", flashes, beeps)
	}
	if pictures != 25*siteLength {
		t.Errorf("%d pictures, want %d", pictures, 25*siteLength)
	}
	if report := readReport(t, result); report.Advertising != "unknown" {
		t.Errorf("report %+v; it may have been advertising without a mark", report)
	}
	if lists := site.asked("gql StreamMetadata"); lists > 6 {
		t.Errorf("the channel was asked %d times", lists)
	}
}

// A playlist that is not understood is recorded by yt-dlp, with everything in it.
func twitchUnexpectedPlaylist(t *testing.T, media string) {
	site := newLocalTwitch(t, media)
	site.stream = runningStream(time.Now(), 4, 30) // yt-dlp may need long to start
	site.stream.waiting = true
	site.stream.odd = `#EXT-X-DATERANGE:ID="stitched-ad-1",START-DATE="2026-12-23T15:39:12Z"`
	recording := recordTwitch(t, site)
	result := recording.mustRecord()
	if !result.Ended {
		t.Errorf("result %+v", result)
	}
	recording.checkRecorded(14)
	if report := readReport(t, result); report.Advertising != "unknown" {
		t.Errorf("report %+v", report)
	}
}
