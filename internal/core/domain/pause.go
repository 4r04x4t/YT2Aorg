package domain

import "time"

// SitePause says that a site is not contacted before Until, because it asked for
// a bot check. The jobs of other sites go on.
type SitePause struct {
	// Site is the domain, such as "youtube.com".
	Site  string
	Until time.Time
	// Since is when the site asked last.
	Since time.Time
}

// QueuePause is a SitePause as it concerns one chat.
type QueuePause struct {
	SitePause
	UserID, ChatID int64
	// Jobs counts the jobs of the chat that wait for the site.
	Jobs int
}
