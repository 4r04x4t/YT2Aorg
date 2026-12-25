//go:build journeys && linux

package journeys

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
)

// The material of the Twitch channel is one long film in pieces of two seconds. A
// broadcast shows a range of them, so every broadcast shows something else. As in
// the live stream of the YouTube journeys, each picture and each second of sound
// carries its number, here for more than 24 seconds.
const (
	twitchDir    = "twitch" // inside mediaDir
	twitchPiece  = 2        // seconds
	twitchPieces = 60
	// twitchAdPieces show advertising: brighter than any number, and with a tone
	// that belongs to no second.
	twitchAdPieces = 5
	adSecond       = 24 * 24
	adTone         = 9000 // hertz

	// Pictures and sound may be this far from where they belong, in seconds.
	twitchShift = 0.1
	silence     = -1 // instead of the number of a second
)

func makeTwitchMedia(dir string) error {
	dir = filepath.Join(dir, twitchDir)
	if err := os.Mkdir(dir, 0o755); err != nil { // #nosec G301 -- read by the user of the sandbox
		return err
	}
	film := func(name string, pieces, clock int, pictures, sound string) error {
		return ffmpeg(dir, "-f", "lavfi", "-i", pictures, "-f", "lavfi", "-i", sound, "-t", strconv.Itoa(pieces*twitchPiece),
			"-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "ultrafast", "-g", "50", "-keyint_min", "50", "-sc_threshold", "0", "-bf", "0",
			"-c:a", "aac", "-output_ts_offset", strconv.Itoa(clock), "-f", "hls", "-hls_time", strconv.Itoa(twitchPiece), "-hls_list_size", "0",
			"-hls_segment_filename", name+"%d.ts", name+".m3u8")
	}
	return errors.Join(
		film("piece", twitchPieces, 1000, filmPictures(), numberedTones()),
		film("ad", twitchAdPieces, 7000, fmt.Sprintf("color=white:size=%dx%d:rate=%d", pictureWidth, pictureHeight, liveRate),
			fmt.Sprintf("sine=frequency=%d:sample_rate=%d", adTone, sampleRate)),
	)
}

// filmPictures is numberedPictures with a third number in the upper half: how often
// the 24 seconds of the lower half have passed.
func filmPictures() string {
	return fmt.Sprintf("color=size=%dx%d:rate=%d,format=yuv420p,geq=lum='%d+if(lt(Y,%d),%d*floor(N/%d),if(lt(X,%d),%d*mod(floor(N/%d),24),%d*mod(N,%d)))':cb=128:cr=128",
		pictureWidth, pictureHeight, liveRate, darkest, pictureHeight/2, secondStep, 24*liveRate, pictureWidth/2, secondStep, liveRate, placeStep, liveRate)
}

// length is that of a range of pieces in seconds.
func (s span) length() int { return (s.to - s.from) * twitchPiece }

// pictures returns the numbers of all pictures of ranges of pieces, one range
// after the other.
func pictures(spans ...span) []int {
	const each = twitchPiece * liveRate
	var numbers []int
	for _, s := range spans {
		for n := s.from * each; n < s.to*each; n++ {
			numbers = append(numbers, n)
		}
	}
	return numbers
}

// footage is what a file shows.
type footage struct {
	numbers []int     // of its pictures
	times   []float64 // when each is shown, in seconds from the beginning of the file
	heard   []int     // the second of the film whose tone is heard, or silence, for each tenth of a second
}

// readFootage plays a file. Pictures and sound are placed by their times in the
// file, so a hole in one of them does not hide.
func readFootage(path string) (footage, error) {
	raw, err := decode(path, "-map", "0:v", "-fps_mode", "passthrough", "-f", "rawvideo", "-pix_fmt", "yuv420p")
	if err != nil {
		return footage{}, err
	}
	var seen footage
	at := func(picture []byte, x, y int, step float64) int {
		return nearest(float64(picture[y*pictureWidth+x])-darkest, step)
	}
	const size = pictureWidth * pictureHeight * 3 / 2 // the brightness comes first
	for picture := range slices.Chunk(raw, size) {
		if len(picture) < size {
			return footage{}, errors.New("half a picture")
		}
		second := 24*at(picture, pictureWidth/4, pictureHeight/4, secondStep) + at(picture, pictureWidth/4, pictureHeight*3/4, secondStep)
		seen.numbers = append(seen.numbers, second*liveRate+at(picture, pictureWidth*3/4, pictureHeight*3/4, placeStep))
	}
	if seen.times, err = pictureTimes(path); err != nil {
		return footage{}, err
	}
	if len(seen.numbers) == 0 || len(seen.numbers) != len(seen.times) {
		return footage{}, fmt.Errorf("%d pictures at %d times", len(seen.numbers), len(seen.times))
	}
	// aresample fills holes with silence.
	sound, err := decode(path, "-map", "0:a", "-af", "aresample=async=1:first_pts=0", "-ac", "1", "-ar", strconv.Itoa(sampleRate), "-f", "s16le")
	if err != nil {
		return footage{}, err
	}
	for window := range slices.Chunk(sound, 2*sampleRate/windowsPerSecond) {
		tone := silence
		if isLoud(window) {
			tone = toneNumber(window)
		}
		seen.heard = append(seen.heard, tone)
	}
	return seen, nil
}

func isLoud(window []byte) bool {
	loudest := 0
	for i := 0; i+1 < len(window); i += 2 {
		value := int(int16(uint16(window[i]) | uint16(window[i+1])<<8)) // #nosec G115 -- a sample of 16 bits
		loudest = max(loudest, value, -value)
	}
	return loudest > 1000
}

// pictureTimes returns when each picture is shown.
func pictureTimes(path string) ([]float64, error) {
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "format=start_time:frame=pts_time", "-of", "json", path).Output() // #nosec G204 -- fixed arguments
	if err != nil {
		return nil, fmt.Errorf("read the times of %s: %w", filepath.Base(path), err)
	}
	var found struct {
		Format struct {
			Start float64 `json:"start_time,string"`
		} `json:"format"`
		Frames []struct {
			Time float64 `json:"pts_time,string"`
		} `json:"frames"`
	}
	if err := json.Unmarshal(out, &found); err != nil {
		return nil, err
	}
	times := make([]float64, 0, len(found.Frames))
	for _, frame := range found.Frames {
		times = append(times, frame.Time-found.Format.Start)
	}
	return times, nil
}

// inStep checks that every picture is shown at its place and that its second is
// heard at the same time. Where the film has a hole there must be silence. The
// sound may begin some seconds before the first picture, but not with another one.
func (f footage) inStep(before float64) error {
	begins := f.times[0] - seconds(f.numbers[0]) // the film on the clock of the file
	shown := make([]bool, len(f.heard))
	for i, number := range f.numbers {
		if off := f.times[i] - seconds(number) - begins; math.Abs(off) > twitchShift {
			return fmt.Errorf("the picture of second %.2f is shown %.2f seconds too late", seconds(number), off)
		}
		if tenth := int(f.times[i] * windowsPerSecond); tenth < len(shown) {
			shown[tenth] = true
		}
	}
	return f.soundInStep(shown, begins, before)
}

// soundInStep compares the sound with the film. shown tells which tenths of a second
// have pictures.
func (f footage) soundInStep(shown []bool, begins, before float64) error {
	for tenth := 1; tenth < len(f.heard)-3; tenth++ { // the encoder fades in and out
		heard, at := f.heard[tenth], float64(tenth)/windowsPerSecond
		second := at + 0.05 - begins
		_, all := pictured(shown, tenth, 1)
		some, _ := pictured(shown, tenth, 3)
		if at < f.times[0] && at >= f.times[0]-before {
			some, all = true, true
		}
		switch {
		case all && math.Abs(second-math.Round(second)) < 0.05+twitchShift:
			// between two seconds
		case all && heard != int(math.Floor(second)):
			return fmt.Errorf("at %.1f, with the pictures of second %.0f, the sound is that of second %d", at, math.Floor(second), heard)
		case !some && heard != silence:
			return fmt.Errorf("at %.1f there is the sound of second %d without pictures", at, heard)
		}
	}
	return nil
}

// pictured reports whether some or all of the tenths around one have pictures.
func pictured(shown []bool, tenth, around int) (some, all bool) {
	all = true
	for i := tenth - around; i <= tenth+around; i++ {
		there := i >= 0 && i < len(shown) && shown[i]
		some, all = some || there, all && there
	}
	return some, all
}

// showsFilm returns nil when the files, one after the other, show exactly the
// wanted pictures with their sound. A new file may repeat some seconds of the one
// before.
func showsFilm(paths []string, want []int, repeat int) error {
	next := 0 // place in want of the first picture that has not been seen
	for _, path := range paths {
		name := filepath.Base(path)
		seen, err := readFootage(path)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		first := slices.Index(want, seen.numbers[0])
		switch {
		case first < 0:
			return fmt.Errorf("%s begins with second %.2f, which does not belong there", name, seconds(seen.numbers[0]))
		case first > next:
			return fmt.Errorf("the film is missing from second %.2f to %.2f, where %s begins", seconds(want[next]), seconds(want[first]), name)
		case next-first > repeat*liveRate:
			return fmt.Errorf("%s repeats %.1f seconds", name, seconds(next-first))
		case first+len(seen.numbers) <= next:
			return fmt.Errorf("%s shows nothing new", name)
		}
		for i, number := range seen.numbers {
			if first+i >= len(want) || want[first+i] != number {
				return fmt.Errorf("%s: after the picture of second %.2f comes that of second %.2f", name, seconds(seen.numbers[max(i-1, 0)]), seconds(number))
			}
		}
		// A recording that goes on begins in the middle of a piece, with the sound at
		// once and with the picture at the next one that stands on its own. The file
		// before has these pictures.
		before := 0.0
		if next > 0 {
			before = twitchPiece
		}
		if err := seen.inStep(before); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		next = first + len(seen.numbers)
	}
	if next != len(want) {
		return fmt.Errorf("%.1f of %.1f seconds are there", seconds(next), seconds(len(want)))
	}
	return nil
}
