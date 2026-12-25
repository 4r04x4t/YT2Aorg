package iarchive

import (
	"context"
	"io"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// uploadReportEvery is the shortest time between two reports of one file. The
// body is read in small pieces, thousands of them per second.
const uploadReportEvery = 200 * time.Millisecond

// uploadReader reports how much of a file was sent. Every attempt has a reader
// of its own, so a new attempt starts at 0.
type uploadReader struct {
	io.Reader
	ctx      context.Context // the receiver of the reports is in there
	progress ports.TransferProgress
	last     time.Time
}

func reportUpload(ctx context.Context, file localFile, body io.Reader) io.Reader {
	reader := &uploadReader{
		Reader: body, ctx: ctx, last: time.Now(),
		progress: ports.TransferProgress{Step: ports.StepUpload, File: file.Name, Total: file.size},
	}
	ports.ReportProgress(ctx, reader.progress)
	return reader
}

// Read implements io.Reader.
func (r *uploadReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.progress.Done += int64(n)
	if now := time.Now(); err != nil || r.progress.Done == r.progress.Total || now.Sub(r.last) >= uploadReportEvery {
		r.last = now
		ports.ReportProgress(r.ctx, r.progress)
	}
	return n, err
}
