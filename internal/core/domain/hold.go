package domain

import (
	"fmt"
	"time"
)

// UploadHold says why nothing may be sent to the Internet Archive: its spam check has
// refused an upload, and every further one of the account can make that worse. Only the
// owner lifts it. The zero value means that uploads are open.
type UploadHold struct {
	// Job is the job that was refused, or empty when it still runs or there is none.
	Job string
	// Item is the identifier of the item.
	Item string
	// Message is what archive.org said.
	Message string
	Since   time.Time
}

// Open reports that uploads may be sent.
func (h UploadHold) Open() bool { return h.Name() == "" }

// Name is what the owner has to name to lift the hold: the job, or else the item.
func (h UploadHold) Name() string {
	if h.Job != "" {
		return h.Job
	}
	return h.Item
}

// Err is an ErrUploadsHeld that names the refused upload, or nil when uploads are open.
func (h UploadHold) Err() error {
	if h.Open() {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrUploadsHeld, h.Name())
}

// UnsentFootage is what is recorded of one stream and not on the Internet Archive yet.
type UnsentFootage struct {
	Job string
	// Recording tells that the stream is being recorded now.
	Recording bool
	Segments  int
	Bytes     int64
	Length    time.Duration
}
