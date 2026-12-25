package ytdlp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

var _ ports.DetailsFetcher = (*Runner)(nil)

// Details implements ports.DetailsFetcher with a yt-dlp run that downloads no
// media. A thumbnail that cannot be fetched is reported to Options.OnWarning.
func (r *Runner) Details(ctx context.Context, request ports.DetailsRequest) (ports.Download, error) {
	dir, err := privateDir(request.Dir)
	if err != nil {
		return ports.Download{}, err
	}
	runCtx, stop := limitTime(ctx, request.Timeout, 0)
	defer stop()
	t := &transfer{dir: dir, redactor: newRedactor(request.Fetch), opts: &r.opts, stop: stop}
	_, err = r.runSession(runCtx, runCall{dir: dir, args: detailsArgs(), onErrLine: t.sideFileLine}, request.URL, request.Fetch)
	if err := extraError(ctx, err, false, request.Timeout); err != nil {
		return ports.Download{}, err
	}
	return collectDetails(dir)
}

// detailsArgs do not ask for yt-dlp's own info.json: for a long stream that has
// just ended it would list every fragment of every format, which can be more than
// a gigabyte. A template takes only the named fields.
func detailsArgs() []string {
	return append(commonArgs(), "--quiet", "--skip-download", "--no-playlist", "-f", "bv*+ba/b",
		"--no-write-info-json", "--write-description", "--write-thumbnail",
		"--restrict-filenames", "-o", "%(id)s.%(ext)s",
		"--print-to-file", `video:{"info":%(.{`+detailFields()+`})j,"formats":%(formats.:.{`+detailFormatFields()+`})j}`,
		"%(id)s"+infoJSONSuffix)
}

// sideFileLine reports the warnings of yt-dlp that concern the thumbnail.
func (t *transfer) sideFileLine(line string) {
	if strings.HasPrefix(line, "WARNING:") && aboutSideFile(strings.ToLower(line)) {
		t.warn(strings.TrimSpace(strings.TrimPrefix(line, "WARNING:")))
	}
}

// collectDetails lists the files that a run without media left in dir.
func collectDetails(dir string) (ports.Download, error) {
	names, err := regularFiles(dir)
	if err != nil {
		return ports.Download{}, err
	}
	base, err := videoBase(names)
	if err != nil {
		return ports.Download{}, err
	}
	info, err := joinDetails(filepath.Join(dir, base+infoJSONSuffix))
	if err != nil {
		return ports.Download{}, err
	}
	if err := removeEmptySideFiles(dir, base, info); err != nil {
		return ports.Download{}, err
	}
	files, err := listFiles(dir, names)
	if err != nil {
		return ports.Download{}, err
	}
	return ports.Download{Info: info, Files: files}, nil
}

// joinDetails turns what detailsArgs made yt-dlp print into an ordinary info.json.
func joinDetails(path string) (domain.Info, error) {
	printed, err := os.ReadFile(path) // #nosec G304 -- file yt-dlp just wrote into our directory
	if err != nil {
		return domain.Info{}, fmt.Errorf("read info.json: %w", err)
	}
	var parts struct {
		Info    map[string]json.RawMessage `json:"info"`
		Formats []json.RawMessage          `json:"formats"`
	}
	if err := json.Unmarshal(printed, &parts); err != nil {
		return domain.Info{}, fmt.Errorf("%w: %v", domain.ErrInvalidInfo, err)
	}
	whole := make(map[string]any, len(parts.Info)+1)
	for field, value := range parts.Info {
		whole[field] = value
	}
	if len(parts.Formats) > 0 {
		whole["formats"] = parts.Formats
	}
	var joined bytes.Buffer
	encoder := json.NewEncoder(&joined)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(whole); err != nil {
		return domain.Info{}, fmt.Errorf("%w: %v", domain.ErrInvalidInfo, err)
	}
	info, err := domain.ParseInfo(joined.Bytes())
	if err != nil {
		return domain.Info{}, err
	}
	if err := os.WriteFile(path, joined.Bytes(), 0o600); err != nil {
		return domain.Info{}, fmt.Errorf("write info.json: %w", err)
	}
	return info, nil
}
