package ytdlp

import (
	"context"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// passOn reports the progress of a media file to the receiver in ctx. Lines
// without a format are about thumbnails and subtitles; they would only make the
// progress of the video jump.
func (t *transfer) passOn(ctx context.Context, p Progress) {
	if p.FormatID == "" {
		return
	}
	ports.ReportProgress(ctx, ports.TransferProgress{
		Step: ports.StepDownload, File: t.fileOf(p.FormatID), Done: p.Downloaded, Total: p.Total,
		Estimated: p.TotalEstimated, BytesPerSecond: p.Speed, Left: p.ETA,
	})
}

// fileOf finds the file that a format is written to; yt-dlp's progress names
// only the format. It is empty when that is not clear.
func (t *transfer) fileOf(format string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, media := range t.media {
		for _, name := range append([]string{media.name}, media.streams...) {
			if strings.Contains(name, ".f"+format+".") {
				return name
			}
		}
	}
	if len(t.media) == 1 && len(t.media[0].streams) == 0 {
		return t.media[0].name
	}
	return ""
}
