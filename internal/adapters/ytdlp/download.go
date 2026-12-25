package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Download downloads one video into dir at original quality, without any
// transcoding (D28), together with its info.json, description, thumbnail and
// subtitles, like tubeup does. dir must hold files of this one video only; it
// is created when missing. A relative dir is taken relative to the current
// working directory, and the returned file paths are absolute.
//
// In mux mode (default) the best video and best audio are joined losslessly
// into a container yt-dlp picks for their codecs. In separate mode they are
// kept as delivered, named <id>.f<format>.<ext>.
//
// The download succeeds only when every media file yt-dlp selected is whole.
// It fails with domain.ErrIncompleteDownload when one is missing, was not
// joined, or lost a fragment after the download had started, and with
// domain.ErrNeedsSpace as soon as the media outgrows opts.MaxFilesize. A
// thumbnail or subtitle that cannot be fetched is left out and reported to
// Options.OnWarning. An MP4 file that the site delivered in fragments is
// repackaged without a change of its media. Empty .description and
// .annotations.xml files are deleted.
func (r *Runner) Download(ctx context.Context, url, dir string, opts domain.FetchOptions) (ports.Download, error) {
	dl, _, err := r.download(ctx, url, dir, opts)
	return dl, err
}

// download is Download with more arguments for yt-dlp. started reports whether
// media had arrived.
func (r *Runner) download(
	ctx context.Context, url, dir string, opts domain.FetchOptions, more ...string,
) (dl ports.Download, started bool, err error) {
	// yt-dlp runs in dir and resolves -P against its own working directory,
	// so a relative dir would be applied twice (dir/dir).
	dir, err = filepath.Abs(dir)
	if err != nil {
		return dl, false, fmt.Errorf("resolve download directory: %w", err)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return dl, false, fmt.Errorf("create download directory: %w", err)
	}
	// The run has a context of its own, which ends before the files are repackaged.
	running, stop := context.WithCancel(ctx)
	t := &transfer{
		dir: dir, limit: opts.MaxFilesize, redactor: newRedactor(opts), opts: &r.opts, login: hasLogin(opts), stop: stop, started: hasParts(dir),
	}
	t.report = func(p Progress) { t.passOn(running, p) }
	wait := t.watchLimit(running)
	_, err = r.runSession(running, runCall{
		dir: dir, args: append(downloadArgs(dir, opts), more...), onLine: t.outputLine, onErrLine: t.errorLine,
	}, url, opts)
	stop()
	wait()
	started, _ = t.state()
	if halted := t.haltError(); halted != nil {
		return dl, started, halted
	}
	if err := t.lostPieces(err); err != nil {
		return dl, started, err
	}
	dl, err = t.collect()
	if err != nil {
		return dl, started, err
	}
	if err := r.repackage(ctx, dl, opts.Mode(), t.warn); err != nil {
		return ports.Download{}, started, err
	}
	return dl, started, nil
}

func hasLogin(opts domain.FetchOptions) bool { return !opts.Session.IsZero() || opts.CookiesFile != "" }

// hasParts reports whether an earlier attempt has left media that yt-dlp continues.
// The first piece that this attempt asks for can then be the one that is lost.
func hasParts(dir string) bool {
	names, err := regularFiles(dir)
	return err == nil && slices.ContainsFunc(names, func(name string) bool { return strings.HasSuffix(name, ".part") })
}

// lostPieces looks again at a run that failed only because parts of a file
// could not be fetched. When all media is whole, the file was a subtitle and
// the download is good, whatever the reason was. A rate limit (429) otherwise
// stays a bot check. yt-dlp also reports a fragment that is larger than
// --max-filesize as lost. When media had already arrived, the site is not
// blocking us: the part is gone or its signed URL has expired, so a retry
// with fresh URLs can help and a pause for a bot check would not.
func (t *transfer) lostPieces(err error) error {
	var ytErr *Error
	if !errors.As(err, &ytErr) || ytErr.pieces == otherFailure {
		return err
	}
	if t.allFinished() {
		t.warn("a subtitle file is incomplete: " + ytErr.Message)
		return nil
	}
	if ytErr.pieces == piecesLimited {
		return err
	}
	started, skipped := t.state()
	if skipped {
		return t.limitError()
	}
	if started {
		ytErr.Kind = domain.ErrIncompleteDownload
	}
	return err
}

// downloadArgs returns the arguments of a download into dir, without the
// session options and the URL that runSession appends.
func downloadArgs(dir string, opts domain.FetchOptions) []string {
	args := commonArgs()
	if opts.Mode() == domain.StreamsSeparate {
		args = append(args, "-f", "bv*,ba", "-P", dir,
			"-o", "%(id)s.f%(format_id)s.%(ext)s",
			// Side files are written once per video, not once per format.
			"-o", "infojson:%(id)s.%(ext)s",
			"-o", "description:%(id)s.%(ext)s",
			"-o", "thumbnail:%(id)s.%(ext)s",
			"-o", "subtitle:%(id)s.%(ext)s")
	} else {
		args = append(args, "-f", "bv*+ba/b", "-P", dir, "-o", "%(id)s.%(ext)s")
	}
	args = append(args,
		"--write-info-json", "--write-description", "--write-thumbnail",
		"--write-subs", "--sub-langs", "all,-live_chat",
		"--restrict-filenames", "--no-overwrites", "--continue",
		"--retries", "20", "--fragment-retries", "20",
		// A video with a hole must not pass as complete.
		"--abort-on-unavailable-fragments",
		// A subtitle that cannot be fetched must not stop the video; an error
		// in the media still makes yt-dlp exit with status 1.
		"--ignore-errors",
		// --print alone would silence yt-dlp's other output.
		"--no-quiet", "--print", selectedTemplate, "--print", finishedTemplate,
		"--no-playlist", "--newline", "--progress-template", "download:"+progressTemplate)
	if hasLogin(opts) {
		// Some extractors hand HLS straight to ffmpeg, which gets the cookies as an
		// argument that every local user can read.
		args = append(args, "--downloader", "m3u8:native")
	}
	if opts.MaxFilesize > 0 {
		args = append(args, "--max-filesize", strconv.FormatInt(opts.MaxFilesize, 10))
	}
	return args
}
