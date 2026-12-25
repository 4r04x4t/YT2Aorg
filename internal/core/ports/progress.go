package ports

import (
	"context"
	"time"
)

// Steps of a transfer.
const (
	StepDownload = "download"
	StepUpload   = "upload"
)

// TransferProgress is how far the transfer of one file is.
type TransferProgress struct {
	// Step is StepDownload or StepUpload.
	Step string
	// File is the base name of the file, or empty.
	File string
	// Done and Total are bytes; Total 0 is unknown.
	Done, Total int64
	// Estimated reports that Total is a guess of the site.
	Estimated bool
	// BytesPerSecond and Left are 0 when unknown.
	BytesPerSecond float64
	Left           time.Duration
}

type progressKey struct{}

// WithProgress returns a context whose transfers report to report. The caller
// decides how often it passes a report on; adapters report whatever they learn.
func WithProgress(ctx context.Context, report func(TransferProgress)) context.Context {
	return context.WithValue(ctx, progressKey{}, report)
}

// ReportProgress passes progress to the receiver in ctx. It does nothing
// without one.
func ReportProgress(ctx context.Context, progress TransferProgress) {
	if report, ok := ctx.Value(progressKey{}).(func(TransferProgress)); ok && report != nil {
		report(progress)
	}
}

type archiveWaitKey struct{}

// WithArchiveWait returns a context whose uploads tell waits how long they wait
// before they ask an overloaded archive again. It is called before every such
// wait, on the goroutine of the upload, and must not block.
func WithArchiveWait(ctx context.Context, waits func(time.Duration)) context.Context {
	return context.WithValue(ctx, archiveWaitKey{}, waits)
}

// ReportArchiveWait passes a wait to the receiver in ctx. It does nothing without
// one.
func ReportArchiveWait(ctx context.Context, wait time.Duration) {
	if waits, ok := ctx.Value(archiveWaitKey{}).(func(time.Duration)); ok && waits != nil {
		waits(wait)
	}
}
