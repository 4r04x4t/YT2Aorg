package ytdlp

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Some sites, such as Twitch, deliver HLS as fragmented MP4. yt-dlp joins the
// pieces to a file that has thousands of fragments and no length. Browsers load
// such a file for minutes before they play it, and archive.org shows no length.
// yt-dlp repairs MPEG-TS in an .mp4 file, but not this.

var (
	errNotMP4      = errors.New("not a readable MP4 file")
	errRepackaging = errors.New("the repackaged file is not complete")
)

// mp4Shape is what the boxes of an MP4 file tell without reading its media.
type mp4Shape struct {
	fragments bool  // the media is in fragments
	length    bool  // the header says how long the media is
	media     int64 // bytes of video and audio
}

// repackage gives fragmented MP4 files of a finished download one header with a
// length. The media itself is copied bit by bit. When that does not work, the
// file stays as the site delivered it, because a video that starts slowly is
// better than none. In separate mode all files stay as delivered. It fails only
// when ctx ends.
func (r *Runner) repackage(ctx context.Context, dl ports.Download, mode domain.StreamMode, warn func(string)) error {
	if mode == domain.StreamsSeparate {
		return nil
	}
	for i := range dl.Files {
		file := &dl.Files[i]
		switch strings.ToLower(filepath.Ext(file.Name)) {
		case ".mp4", ".m4a", ".m4v", ".mov":
		default:
			continue
		}
		shape, err := readMP4(file.Path)
		if err != nil || !shape.fragments || shape.length {
			continue
		}
		size, err := r.repackageFile(ctx, file.Path, shape.media)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			warn(fmt.Sprintf("%s stays in fragments and may start slowly in a browser: %v", file.Name, err))
			continue
		}
		file.Size = size
	}
	return nil
}

// repackageFile replaces a file only when the new one holds the same amount of
// media, and returns the new size.
func (r *Runner) repackageFile(ctx context.Context, path string, media int64) (int64, error) {
	// The name does not begin with the video ID, so that a file which a killed
	// process leaves here is never taken for a part of the video.
	repackaged := filepath.Join(filepath.Dir(path), "repackaged-"+filepath.Base(path))
	size, err := r.writeRepackaged(ctx, path, repackaged, media)
	if err != nil {
		return 0, errors.Join(err, removeIfExists(repackaged))
	}
	if err := moveFile(repackaged, path); err != nil {
		return 0, errors.Join(fmt.Errorf("replace the file in fragments: %w", err), removeIfExists(repackaged))
	}
	return size, nil
}

func (r *Runner) writeRepackaged(ctx context.Context, from, to string, media int64) (int64, error) {
	if err := r.runFFmpeg(ctx, repackageArgs(from, to), nil, maxMessage); err != nil {
		return 0, err
	}
	shape, err := readMP4(to)
	if err != nil {
		return 0, err
	}
	if shape.fragments || !shape.length || shape.media != media {
		return 0, fmt.Errorf("%w: %d of %d bytes of media", errRepackaging, shape.media, media)
	}
	info, err := os.Stat(to)
	if err != nil {
		return 0, fmt.Errorf("size of the repackaged file: %w", err)
	}
	return info.Size(), nil
}

func repackageArgs(from, to string) []string {
	return []string{
		"-hide_banner", "-nostdin", "-loglevel", "error", "-y",
		"-protocol_whitelist", "file", "-i", from,
		"-map", "0", "-dn", "-ignore_unknown", "-c", "copy", "-movflags", "+faststart", to,
	}
}

// readMP4 walks over the boxes of a file. It reads only their headers.
func readMP4(path string) (shape mp4Shape, err error) {
	file, err := os.Open(path) //nolint:gosec // G304: file yt-dlp or ffmpeg just wrote into our directory
	if err != nil {
		return shape, fmt.Errorf("open %s: %w", filepath.Base(path), err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return shape, fmt.Errorf("size of %s: %w", filepath.Base(path), err)
	}
	return shape, shape.read(file, 0, info.Size())
}

// read takes in the boxes between two places of the file.
func (s *mp4Shape) read(file io.ReaderAt, from, to int64) error {
	for from < to {
		kind, start, end, err := nextBox(file, from, to)
		if err != nil {
			return err
		}
		switch kind {
		case "moov":
			err = s.read(file, start, end)
		case "mvex":
			s.fragments = true
			err = s.read(file, start, end)
		case "moof":
			s.fragments = true
		case "mdat":
			s.media += end - start
		case "mvhd":
			// The length follows the times of creation and change and the time scale.
			err = s.readLength(file, start, end, 16, 24)
		case "mehd":
			err = s.readLength(file, start, end, 4, 4)
		}
		if err != nil {
			return err
		}
		from = end
	}
	return nil
}

// readLength looks for a length at the place that it has in the short (32 bits)
// or in the long form (64 bits) of a box. All bits set means unknown.
func (s *mp4Shape) readLength(file io.ReaderAt, start, end, short, long int64) error {
	var version [1]byte
	if _, err := file.ReadAt(version[:], start); err != nil {
		return fmt.Errorf("%w: %w", errNotMP4, err)
	}
	at, size := start+short, int64(4)
	if version[0] == 1 {
		at, size = start+long, 8
	}
	if at+size > end {
		return fmt.Errorf("%w: short header", errNotMP4)
	}
	value := make([]byte, size)
	if _, err := file.ReadAt(value, at); err != nil {
		return fmt.Errorf("%w: %w", errNotMP4, err)
	}
	known := false
	for _, b := range value {
		known = known || b != value[0]
	}
	s.length = s.length || known || value[0] != 0 && value[0] != 0xff
	return nil
}

// nextBox returns the kind of the box at from and where its content is.
func nextBox(file io.ReaderAt, from, to int64) (kind string, start, end int64, err error) {
	const short, long = 8, 16
	var header [long]byte
	if to-from < short {
		return "", 0, 0, fmt.Errorf("%w: cut off", errNotMP4)
	}
	if _, err := file.ReadAt(header[:min(long, to-from)], from); err != nil {
		return "", 0, 0, fmt.Errorf("%w: %w", errNotMP4, err)
	}
	size, head := uint64(binary.BigEndian.Uint32(header[:4])), int64(short)
	switch size {
	case 0: // up to the end of the file
		return string(header[4:8]), from + head, to, nil
	case 1:
		size, head = binary.BigEndian.Uint64(header[8:]), long
	}
	if size > math.MaxInt64 || int64(size) < head || int64(size) > to-from {
		return "", 0, 0, fmt.Errorf("%w: box of %d bytes at %d", errNotMP4, size, from)
	}
	return string(header[4:8]), from + head, from + int64(size), nil
}
