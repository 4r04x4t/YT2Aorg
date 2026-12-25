package app

import (
	"context"
	"errors"
	"slices"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// UploadState says what an item holds after an upload that did not end normally.
type UploadState int

const (
	// UploadNone means that the upload sent nothing.
	UploadNone UploadState = iota
	// UploadNoMedia means that the item may exist, without the video.
	UploadNoMedia
	// UploadIncomplete means that the item holds one of several streams.
	UploadIncomplete
	// UploadComplete means that archive.org has received every file.
	UploadComplete
)

// UploadProgress says how far the upload of a video got. A nil UploadProgress
// means that it did not begin.
type UploadProgress struct {
	files     []string // in the order of the upload
	confirmed int      // so many of them have arrived
}

// NewUploadProgress describes an upload of files, in this order, of which the
// first ones have arrived.
func NewUploadProgress(files []string, confirmed int) *UploadProgress {
	return &UploadProgress{files: files, confirmed: min(max(confirmed, 0), len(files))}
}

// Uploaded names the files that archive.org has confirmed.
func (p *UploadProgress) Uploaded() []string {
	if p == nil {
		return nil
	}
	return p.files[:p.confirmed]
}

// Missing names the files that archive.org has not confirmed.
func (p *UploadProgress) Missing() []string {
	if p == nil {
		return nil
	}
	return p.files[p.confirmed:]
}

// State sums the progress up.
func (p *UploadProgress) State() UploadState {
	switch {
	case p == nil:
		return UploadNone
	case len(p.Missing()) == 0:
		return UploadComplete
	case slices.ContainsFunc(p.Uploaded(), domain.IsMediaFile):
		return UploadIncomplete
	default:
		return UploadNoMedia
	}
}

// watch lets res follow the upload of a command, so that a user who interrupts it learns
// what the item holds.
func (plan *sending) watch(res *Result) {
	names := make([]string, len(plan.files))
	for i, file := range plan.files {
		names[i] = file.Name
	}
	confirmed := 0
	noted := plan.steps
	if noted.Announce == nil {
		nothing := func(context.Context) error { return nil }
		noted = ports.UploadSteps{Announce: func(context.Context, domain.SentFile) error { return nil },
			HandOver: nothing, TurnDown: nothing, Accept: nothing}
	}
	plan.steps = noted
	plan.steps.Announce = func(ctx context.Context, file domain.SentFile) error {
		res.Upload = NewUploadProgress(names, confirmed)
		return noted.Announce(ctx, file)
	}
	plan.steps.Accept = func(ctx context.Context) error {
		confirmed++
		res.Upload = NewUploadProgress(names, confirmed)
		return noted.Accept(ctx)
	}
}

// uploadFailed notes that the archive stored nothing.
func (r *Result) uploadFailed(err error) {
	if errors.Is(err, domain.ErrNothingUploaded) {
		r.Upload = nil
	}
}
