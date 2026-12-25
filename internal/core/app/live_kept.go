package app

import (
	"errors"
	"fmt"
)

// ErrLiveKept is the ErrLiveNotFinished for a running stream that the site already
// keeps as a video (domain.Info.KeptBySite). A queued job waits for its end.
var ErrLiveKept = fmt.Errorf("%w; the site keeps it as a video, which can be archived after the end", ErrLiveNotFinished)

// ErrLiveHandedOver ends a recording job, without anything published, because the
// site keeps a public video of the stream after all. A video job archives that.
var ErrLiveHandedOver = errors.New("the site keeps a video of this stream after all, and another job archives it")
