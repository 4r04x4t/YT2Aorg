package domain

import (
	"encoding/json"
	"fmt"
)

// Info is the subset of yt-dlp's info.json that YT2Aorg relies on. Field names
// follow yt-dlp. Raw keeps the complete original document so nothing is lost
// when the file is uploaded.
type Info struct {
	ID             string   `json:"id"`
	DisplayID      string   `json:"display_id"`
	Extractor      string   `json:"extractor"`
	ExtractorKey   string   `json:"extractor_key"`
	Title          string   `json:"title"`
	WebpageURL     string   `json:"webpage_url"`
	OriginalURL    string   `json:"original_url"`
	Uploader       string   `json:"uploader"`
	UploaderURL    string   `json:"uploader_url"`
	Creator        string   `json:"creator"`
	Channel        string   `json:"channel"`
	ChannelID      string   `json:"channel_id"`
	ChannelURL     string   `json:"channel_url"`
	UploadDate     string   `json:"upload_date"`
	Description    *string  `json:"description"`
	Categories     []string `json:"categories"`
	Tags           []string `json:"tags"`
	License        string   `json:"license"`
	Availability   string   `json:"availability"`
	AgeLimit       int      `json:"age_limit"`
	LiveStatus     string   `json:"live_status"`
	IsLive         bool     `json:"is_live"`
	WasLive        bool     `json:"was_live"`
	Duration       float64  `json:"duration"`
	Filesize       int64    `json:"filesize"`
	FilesizeApprox int64    `json:"filesize_approx"`
	Ext            string   `json:"ext"`
	Type           string   `json:"_type"`

	// Raw is the complete info.json document as read.
	Raw json.RawMessage `json:"-"`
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

// EstimatedSize returns the exact or approximate size in bytes, or 0 when
// yt-dlp reported neither.
func (i Info) EstimatedSize() int64 {
	if i.Filesize > 0 {
		return i.Filesize
	}
	return i.FilesizeApprox
}
