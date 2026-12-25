//go:build journeys && linux

package journeys

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Every picture and every second of sound of the fake live stream tells its
// place in the stream. So a recording can be compared with the stream itself:
// a total length would not show that a part is missing and another one is
// there twice.
const (
	pictureWidth, pictureHeight = 160, 90
	// The left half of a picture is as bright as its second, the right half as
	// its place within the second. Video keeps brightness between 16 and 235.
	darkest, secondStep, placeStep = 16, 9, 8
	// The sound is one tone per second, each toneStep higher than the last.
	lowestTone, toneStep = 300, 50 // hertz
	sampleRate           = 48000
	windowsPerSecond     = 10
	// repeatLimit is how much a new part may repeat after an interruption:
	// 10 seconds on purpose (ADR-0013), and up to one fragment more, because a
	// part begins with a whole fragment.
	repeatLimit = 10 + liveFragment // seconds
)

func numberedPictures() string {
	return fmt.Sprintf("color=size=%dx%d:rate=%d,format=yuv420p,geq=lum='%d+if(lt(X,%d),%d*floor(N/%d),%d*mod(N,%d))':cb=128:cr=128",
		pictureWidth, pictureHeight, liveRate, darkest, pictureWidth/2, secondStep, liveRate, placeStep, liveRate)
}

func numberedTones() string {
	return fmt.Sprintf("aevalsrc=0.5*sin(2*PI*(%d+%d*floor(t))*t):sample_rate=%d", lowestTone, toneStep, sampleRate)
}

// recordingError tells what is wrong with an item that should hold the whole
// live stream, in one or more parts.
func (w *world) recordingError(identifier string) error {
	w.t.Helper()
	w.archive.mu.Lock()
	defer w.archive.mu.Unlock()
	found := w.archive.items[identifier]
	if found == nil {
		return fmt.Errorf("archive.org has no item %s", identifier)
	}
	found.checkPrivate(w)
	names := found.names()
	slices.Sort(names) // the order in which archive.org plays them
	var parts []string
	for _, name := range names {
		if !isMedia(name) {
			continue
		}
		path, err := playable(w, found.file(name))
		if err != nil {
			return err
		}
		parts = append(parts, path)
	}
	return errors.Join(wholeStream(parts), w.streamPageError(found, strings.TrimPrefix(identifier, "youtube-")), found.unverified())
}

// streamPageError compares the files next to the footage with the page as it is
// after the stream.
func (w *world) streamPageError(found *item, id string) error {
	w.site.mu.Lock()
	page := *w.site.videos[id]
	w.site.mu.Unlock()
	for _, suffix := range []string{".info.json", ".description", ".jpg"} {
		if file := found.file(id + suffix); file == nil || len(file.body) == 0 {
			return fmt.Errorf("archive.org has only %v, without %s", found.names(), id+suffix)
		}
	}
	var info struct {
		Title  string
		Status string `json:"live_status"`
	}
	if err := json.Unmarshal(found.file(id+".info.json").body, &info); err != nil {
		return fmt.Errorf("info.json: %w", err)
	}
	if info.Title != page.title || info.Status != "was_live" {
		return fmt.Errorf("info.json is about %q (%s), but the page says %q and the stream is over", info.Title, info.Status, page.title)
	}
	if text := string(found.file(id + ".description").body); !strings.Contains(text, "About "+page.title) {
		return fmt.Errorf("the description is %q", text)
	}
	return nil
}

// wholeStream returns nil when the files, one after another, show the fake
// stream from its first picture to its last.
func wholeStream(parts []string) error {
	next := 0 // the first picture that is still missing
	for _, part := range parts {
		name := filepath.Base(part)
		pictures, err := pictureNumbers(part)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		first, last := pictures[0], pictures[len(pictures)-1]
		switch {
		case first > next:
			return fmt.Errorf("the stream is missing from second %.1f to %.1f, where %s begins", seconds(next), seconds(first), name)
		case next-first > repeatLimit*liveRate:
			return fmt.Errorf("%s repeats %.1f seconds", name, seconds(next-first))
		case last < next:
			return fmt.Errorf("%s ends at second %.1f and shows nothing new", name, seconds(last))
		}
		if err := soundFits(part, first, last); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		next = last + 1
	}
	if next != liveLength*liveRate {
		return fmt.Errorf("the recording ends after %.1f of %d seconds", seconds(next), liveLength)
	}
	return nil
}

func seconds(pictures int) float64 { return float64(pictures) / liveRate }

// pictureNumbers reads the number of every picture of a file. They have to
// follow each other.
func pictureNumbers(path string) ([]int, error) {
	raw, err := decode(path, "-map", "0:v", "-fps_mode", "passthrough", "-f", "rawvideo", "-pix_fmt", "yuv420p")
	if err != nil {
		return nil, err
	}
	const size = pictureWidth * pictureHeight * 3 / 2
	const middle = pictureHeight / 2 * pictureWidth
	var numbers []int
	for picture := range slices.Chunk(raw, size) {
		if len(picture) < size {
			return nil, errors.New("half a picture")
		}
		second := nearest(float64(picture[middle+pictureWidth/4])-darkest, secondStep)
		place := nearest(float64(picture[middle+pictureWidth*3/4])-darkest, placeStep)
		number := second*liveRate + place
		if n := len(numbers); n > 0 && number != numbers[n-1]+1 {
			return nil, fmt.Errorf("after the picture of second %.2f comes that of second %.2f", seconds(numbers[n-1]), seconds(number))
		}
		numbers = append(numbers, number)
	}
	if len(numbers) == 0 {
		return nil, errors.New("there is no picture")
	}
	return numbers, nil
}

// soundFits checks that the sound of a file belongs to its pictures: every
// whole second is there once and in order, and nothing from elsewhere.
func soundFits(path string, first, last int) error {
	raw, err := decode(path, "-map", "0:a", "-ac", "1", "-ar", fmt.Sprint(sampleRate), "-f", "s16le")
	if err != nil {
		return err
	}
	heard := map[int]int{} // windows per second of the stream
	previous := -1
	windows := slices.Collect(slices.Chunk(raw, 2*sampleRate/windowsPerSecond))
	for i, window := range windows {
		if i == 0 || i >= len(windows)-2 {
			continue // the encoder fades in and out
		}
		second := toneNumber(window)
		if second < previous || second < first/liveRate-1 || second > last/liveRate+1 {
			return fmt.Errorf("the sound of second %d is at %.1f, where the pictures are those of seconds %.1f to %.1f",
				second, float64(i)/windowsPerSecond, seconds(first), seconds(last))
		}
		previous = second
		heard[second]++
	}
	for second := (first + liveRate - 1) / liveRate; (second+1)*liveRate <= last+1; second++ {
		if n := heard[second]; n < windowsPerSecond-3 || n > windowsPerSecond+2 {
			return fmt.Errorf("%d of %d tenths of the sound of second %d are there", n, windowsPerSecond, second)
		}
	}
	return nil
}

// toneNumber tells which second of the stream a piece of sound is from, by
// counting how often the wave crosses zero.
func toneNumber(window []byte) int {
	crossings, above := 0, false
	for i := 0; i+1 < len(window); i += 2 {
		now := binary.LittleEndian.Uint16(window[i:]) < 1<<15 // not negative
		if i > 0 && now != above {
			crossings++
		}
		above = now
	}
	return nearest(float64(crossings)*windowsPerSecond/2-lowestTone, toneStep)
}

func nearest(value, step float64) int { return int(math.Round(value / step)) }

// decode returns what ffmpeg makes of a file.
func decode(path string, args ...string) ([]byte, error) {
	args = append(append([]string{"-v", "error", "-i", path}, args...), "-")
	out, err := exec.Command("ffmpeg", args...).Output() // #nosec G204 -- fixed arguments
	if err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	return out, nil
}
