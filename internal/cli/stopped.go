package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// interrupted reports a video without an outcome, because the user stopped the
// run while it was in work.
func interrupted(r app.Result) bool {
	return r.Status == app.StatusFailed && errors.Is(r.Err, context.Canceled)
}

// printInterrupted says what archive.org holds of such a video.
func (u *ui) printInterrupted(w io.Writer, r app.Result) {
	key := "cli.stopped.nothing"
	switch r.Upload.State() {
	case app.UploadNoMedia:
		key = "cli.stopped.no_video"
	case app.UploadIncomplete:
		key = "cli.stopped.incomplete"
	case app.UploadComplete:
		key = "cli.stopped.complete"
	}
	name := r.Identifier
	if name == "" {
		name = r.URL
	}
	_, _ = fmt.Fprintln(w, sanitize(fmt.Sprintf("%-10s %s", u.t("cli.status.stopped"), name)))
	_, _ = fmt.Fprintln(w, "           "+sanitize(u.t(key, "url", itemPage(domain.Job{Identifier: r.Identifier}),
		"files", strings.Join(r.Upload.Uploaded(), ", "), "missing", strings.Join(r.Upload.Missing(), ", "))))
}

// printHowToGoOn ends the report of a stopped run.
func (u *ui) printHowToGoOn(w io.Writer, rep app.Report) {
	key := "cli.stopped.again"
	if slices.ContainsFunc(rep.Results, func(r app.Result) bool {
		return interrupted(r) && r.Upload.State() == app.UploadNoMedia
	}) {
		key = "cli.stopped.again_fill"
	}
	_, _ = fmt.Fprintln(w, "\n"+u.t(key))
}
