package domain

import "time"

// QueueOutlook tells what is left to do in the job queue. Jobs that a worker is
// busy with count too, because nobody finishes them when that worker is gone.
type QueueOutlook struct {
	// Videos and Streams are the unfinished video and live jobs.
	Videos  int
	Streams int
	// NeedSession counts the jobs that wait until their user adds a login.
	NeedSession int
	// Next is the video job that can run first, and NextAt is when. One that waits
	// for the end of a stream is named only when there is no other. For a job
	// that a worker holds, that is the end of its lease. NextAt is zero when
	// there is no such job.
	Next   Job
	NextAt time.Time
	// SpamHold names the job, or else the item, whose refusal by the spam check of archive.org keeps
	// every upload back, and every job but new recordings from starting, or is empty.
	SpamHold string
}

// StopCount counts the jobs that stand still in one state for one reason.
type StopCount struct {
	State JobState
	// Kind is the error kind of the jobs.
	Kind  string
	Count int
	// NextAt is when the first of them runs again; it is zero for jobs that do not.
	NextAt time.Time
}
