package ytdlp

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// progressPrefix marks YT2Aorg's machine-readable progress lines.
const progressPrefix = "yt2aorg-progress"

// progressTemplate is passed as --progress-template "download:<template>".
// yt-dlp prints "NA" for missing values.
const progressTemplate = progressPrefix +
	" %(progress.status)s %(progress.downloaded_bytes)s %(progress.total_bytes)s" +
	" %(progress.total_bytes_estimate)s %(progress.speed)s %(progress.eta)s %(info.format_id)s"

// Progress is one progress report of a running download. A video may report
// several files in turn (subtitles, video stream, audio stream).
type Progress struct {
	// Status is yt-dlp's status: "downloading", "finished" or "error".
	Status string
	// FormatID is the format being downloaded, "" for side files.
	FormatID string
	// Downloaded is the number of bytes downloaded so far.
	Downloaded int64
	// Total is the file size in bytes, or 0 when unknown.
	Total int64
	// TotalEstimated reports that Total is yt-dlp's estimate.
	TotalEstimated bool
	// Speed is the download speed in bytes per second, or 0 when unknown.
	Speed float64
	// ETA is the estimated time left, or 0 when unknown.
	ETA time.Duration
}

// parseProgress parses a line printed with progressTemplate.
func parseProgress(line string) (Progress, bool) {
	fields := strings.Fields(line)
	if len(fields) != 8 || fields[0] != progressPrefix {
		return Progress{}, false
	}
	p := Progress{
		Status:     fields[1],
		Downloaded: int64(number(fields[2])),
		Total:      int64(number(fields[3])),
		Speed:      number(fields[5]),
		ETA:        time.Duration(number(fields[6]) * float64(time.Second)),
	}
	if p.Total == 0 {
		p.Total = int64(number(fields[4]))
		p.TotalEstimated = p.Total > 0
	}
	if fields[7] != "NA" {
		p.FormatID = fields[7]
	}
	return p, true
}

// number parses a yt-dlp number; "NA" and garbage are 0.
func number(s string) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	return v
}
