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
	// CookiesFile is a local Netscape cookies.txt for a logged-in session.
	// It is never part of serialized job options.
	CookiesFile string `json:"-"`
	// Session names a stored login session, which takes the place of CookiesFile.
	// It is chosen for every run and never part of serialized job options.
	Session SessionRef `json:"-"`
	// Proxy is a local http://, https:// or socks5:// proxy URL.
	// It is never part of serialized job options.
	Proxy string `json:"-"`
	// Route keeps the requests for one video on one of the configured routes. nil
	// chooses anew for every call. It is never part of serialized job options.
	Route *RouteTicket `json:"-"`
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

// Durable returns fetch settings that are safe to persist with a queued job.
func (o FetchOptions) Durable() FetchOptions {
	o.CookiesFile = ""
	o.Session = SessionRef{}
	o.Proxy = ""
	o.Route = nil
	return o
}

// Mode returns the effective stream mode.
func (o FetchOptions) Mode() StreamMode {
	if o.Streams == "" {
		return StreamsMux
	}
	return o.Streams
}
