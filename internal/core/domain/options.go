package domain

import "time"

// StreamMode selects how the original video and audio streams are stored.
type StreamMode string

const (
	// StreamsMux joins the best video and best audio losslessly (stream copy)
	// into one container. This is the default.
	StreamsMux StreamMode = "mux"
	// StreamsSeparate keeps the video and audio files exactly as delivered.
	StreamsSeparate StreamMode = "separate"
)

// FetchOptions controls how videos are resolved and downloaded.
type FetchOptions struct {
	// CookiesFile is a Netscape cookies.txt for a logged-in session, or "".
	CookiesFile string `json:"cookies_file,omitempty"`
	// Proxy is an http://, https:// or socks5:// proxy URL, or "".
	Proxy string `json:"proxy,omitempty"`
	// Streams selects muxing or separate streams; "" means StreamsMux.
	Streams StreamMode `json:"streams,omitempty"`
	// MaxFilesize, when positive, makes the downloader refuse media larger
	// than this many bytes (used when the size is not known in advance).
	MaxFilesize int64 `json:"max_filesize,omitempty"`
	// SleepRequests adds a pause between metadata requests for this job. A
	// retried bot-check job raises this value before contacting the site
	// again.
	SleepRequests time.Duration `json:"sleep_requests,omitempty"`
}

// Mode returns the effective stream mode.
func (o FetchOptions) Mode() StreamMode {
	if o.Streams == "" {
		return StreamsMux
	}
	return o.Streams
}
