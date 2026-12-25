package domain

import (
	"errors"
	"fmt"
)

// Problems with the copy of a job queue that is kept in another directory, such
// as a cloud drive, so that another computer can go on with it.
var (
	// ErrNoQueueCopy reports a directory without a usable copy.
	ErrNoQueueCopy = errors.New("there is no complete copy of the job queue")
	// ErrQueueCopyDamaged is the ErrNoQueueCopy for a directory that has copies,
	// none of which can be used.
	ErrQueueCopyDamaged = fmt.Errorf("%w, what is there is damaged", ErrNoQueueCopy)
	// ErrQueueCopyTooNew reports a copy whose format only a newer program knows. It is
	// whole, so nobody may put it aside.
	ErrQueueCopyTooNew = errors.New("a newer version of yt2aorg made this copy of the job queue")
	// ErrQueueCopyInUse reports that another session works with the copy right now.
	ErrQueueCopyInUse = errors.New("another session still works with this copy of the job queue")
	// ErrQueueCopyTakenOver reports that the copy belongs to another session,
	// although that may have ended. It has to be read before this queue may
	// replace it.
	ErrQueueCopyTakenOver = errors.New("another session has gone on with this copy of the job queue")
	// ErrQueueCopyUnreachable reports a directory that does not answer or cannot be
	// written before the work has begun. Nobody knows then who uses the copy.
	ErrQueueCopyUnreachable = errors.New("the directory for the copy of the job queue cannot be used")
)

// ErrQueueTooNew reports a job queue whose format only a newer program knows.
var ErrQueueTooNew = errors.New("a newer version of yt2aorg made this job queue")
