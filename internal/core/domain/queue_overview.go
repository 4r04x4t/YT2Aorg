package domain

import "time"

// QueueOverview is what a job database holds, read without changing it. It tells what
// a stop of the server would cut off and what would be lost with the database.
type QueueOverview struct {
	// Format is the version of the database, which may be older than this program.
	Format int
	// Jobs counts the jobs of each state, and Problems the unfinished ones of each
	// kind of error.
	Jobs     map[JobState]int64
	Problems map[string]int64
	// Channels are the watched channels, Logins the saved login sessions.
	Channels, Logins int64
	// Uploading, Verifying, Downloading and Recording count what a server does now.
	Uploading, Verifying, Downloading, Recording int64
	// CutOff counts uploads that began, are not finished, and that nobody works on.
	CutOff int64
	// Refused counts the uploads that archive.org refused; Held says that one of them
	// stops all others until somebody decides.
	Refused int64
	Held    bool
	// Unsent is recorded footage that is not on archive.org.
	Unsent UnsentTotal
}

// UnsentTotal sums up recorded footage that exists only on this computer.
type UnsentTotal struct {
	Streams, Segments int64
	Bytes             int64
	Length            time.Duration
}

// firstWithJournal is the first format that can prove after a cut what was sent.
const firstWithJournal = 14

// Busy reports that a stop now would cut off an upload, or footage that cannot be
// fetched again. Waiting for archive.org to list a file is no such thing, except for
// old versions, which kept no record of what they had sent.
func (o QueueOverview) Busy() bool {
	return o.Uploading > 0 || o.Recording > 0 || o.Verifying > 0 && o.Format < firstWithJournal
}

// Waiting counts the jobs that a server still has to do or that wait for somebody.
func (o QueueOverview) Waiting() int64 {
	return o.Jobs[JobQueued] + o.Jobs[JobBlocked] + o.Jobs[JobNeedsSession]
}
