package domain

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// Info is the subset of yt-dlp's info.json that YT2Aorg relies on. Field names
// follow yt-dlp. Raw keeps the complete original document so nothing is lost
// when the file is uploaded.
type Info struct {
	ID           string   `json:"id"`
	DisplayID    string   `json:"display_id"`
	Extractor    string   `json:"extractor"`
	ExtractorKey string   `json:"extractor_key"`
	Title        string   `json:"title"`
	WebpageURL   string   `json:"webpage_url"`
	OriginalURL  string   `json:"original_url"`
	Uploader     string   `json:"uploader"`
	UploaderID   string   `json:"uploader_id"`
	UploaderURL  string   `json:"uploader_url"`
	Creator      string   `json:"creator"`
	Channel      string   `json:"channel"`
	ChannelID    string   `json:"channel_id"`
	ChannelURL   string   `json:"channel_url"`
	UploadDate   string   `json:"upload_date"`
	Description  *string  `json:"description"`
	Categories   []string `json:"categories"`
	Tags         []string `json:"tags"`
	License      string   `json:"license"`
	Availability string   `json:"availability"`
	AgeLimit     int      `json:"age_limit"`
	LiveStatus   string   `json:"live_status"`
	IsLive       bool     `json:"is_live"`
	WasLive      bool     `json:"was_live"`
	// ReleaseTimestamp is the Unix time of a scheduled or started stream; 0
	// when the site does not tell.
	ReleaseTimestamp int64   `json:"release_timestamp"`
	Duration         float64 `json:"duration"`
	Filesize         int64   `json:"filesize"`
	FilesizeApprox   int64   `json:"filesize_approx"`
	// Tbr is the total bitrate in kbit/s.
	Tbr float64 `json:"tbr"`
	// RequestedFormats are the formats yt-dlp selected to merge (video and
	// audio); empty when a single format was selected.
	RequestedFormats []Format `json:"requested_formats"`
	Ext              string   `json:"ext"`
	Type             string   `json:"_type"`

	// Raw is the complete info.json document as read.
	Raw json.RawMessage `json:"-"`

	// StreamID and KeptBySite are set by a resolver and are not part of
	// yt-dlp's document. StreamID is the number of the stream that the video is a
	// copy of, on sites that give the two different numbers.
	StreamID string `json:"-"`
	// KeptBySite reports a running stream of which the site already keeps a video
	// that begins with the stream. That video is archived after the end, and the
	// stream need not be recorded.
	KeptBySite bool `json:"-"`
}

// ParseInfo decodes a yt-dlp info.json document. It requires the fields that
// every archived item needs: id, extractor and webpage_url.
func ParseInfo(data []byte) (Info, error) {
	var info Info
	if err := json.Unmarshal(data, &info); err != nil {
		return Info{}, fmt.Errorf("%w: %v", ErrInvalidInfo, err)
	}
	switch {
	case info.ID == "":
		return Info{}, fmt.Errorf("%w: missing id", ErrInvalidInfo)
	case info.Extractor == "":
		return Info{}, fmt.Errorf("%w: missing extractor", ErrInvalidInfo)
	case info.WebpageURL == "":
		return Info{}, fmt.Errorf("%w: missing webpage_url", ErrInvalidInfo)
	}
	info.Raw = append(json.RawMessage(nil), data...)
	return info, nil
}

// NamedByFile reports whether yt-dlp's extractor takes the video ID from the
// file or page name in the link ("video" for https://a.example/x/video.mp4), as
// it does for direct links and unknown sites. Such an ID does not say which
// video it is; only the link does.
func NamedByFile(extractor string) bool {
	extractor = strings.ToLower(extractor)
	return extractor == "generic" || extractor == "html5" || extractor == "html5mediaembed" ||
		strings.HasPrefix(extractor, "generic:")
}

// Format is one media format yt-dlp selected.
type Format struct {
	FormatID       string  `json:"format_id"`
	Filesize       int64   `json:"filesize"`
	FilesizeApprox int64   `json:"filesize_approx"`
	Tbr            float64 `json:"tbr"`
}

// size returns the format's size in bytes: exact, approximate, or bitrate
// times duration; 0 when unknown.
func (f Format) size(duration float64) (int64, error) {
	return sizeOf(f.Filesize, f.FilesizeApprox, f.Tbr, duration)
}

// EstimatedSize returns the expected download size in bytes: the sum of the
// selected formats (each from its exact size, approximate size, or bitrate
// times duration), or 0 when any part is unknown. Unrepresentable estimates
// return ErrInvalidInfo rather than wrapping.
func (i Info) EstimatedSize() (int64, error) {
	if len(i.RequestedFormats) == 0 {
		return sizeOf(i.Filesize, i.FilesizeApprox, i.Tbr, i.Duration)
	}
	var total int64
	var unknown bool
	for _, f := range i.RequestedFormats {
		n, err := f.size(i.Duration)
		if err != nil {
			return 0, err
		}
		if n <= 0 {
			unknown = true
			continue
		}
		if n > math.MaxInt64-total {
			return 0, fmt.Errorf("%w: selected format sizes exceed supported range", ErrInvalidInfo)
		}
		total += n
	}
	if unknown {
		return 0, nil
	}
	return total, nil
}

// Streams reports how many media streams the download consists of.
func (i Info) Streams() int {
	return max(len(i.RequestedFormats), 1)
}

// sizeOf picks the best available size; kbit/s × seconds ÷ 8 × 1000 bytes.
func sizeOf(exact, approx int64, tbr, duration float64) (int64, error) {
	switch {
	case exact > 0:
		return exact, nil
	case approx > 0:
		return approx, nil
	case tbr > 0 && duration > 0:
		bytes := tbr * duration * 1000 / 8
		if bytes >= float64(math.MaxInt64) {
			return 0, fmt.Errorf("%w: bitrate estimate exceeds supported range", ErrInvalidInfo)
		}
		return int64(bytes), nil
	}
	return 0, nil
}
