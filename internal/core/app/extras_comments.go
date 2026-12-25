package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/4r04x4t/YT2Aorg/internal/core/comments"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// commentCopies is the room that comments need as a multiple of their size
	// limit: the cleaned list, the info.json, the page and a margin, on the disk
	// and in the transfer. rawComment is the room for one comment as yt-dlp writes
	// it, before any limit of size applies.
	commentCopies  = 5
	rawComment     = 2_000
	minCommentRoom = 100_000
)

// comments fetches the comments, adds them to the info.json and writes the
// readable page.
func (r *extrasRun) comments(ctx context.Context) {
	limits := r.res.Plan.Comments
	most := commentCopies*limits.MaxBytes + rawComment*int64(limits.Limit)
	raw, room, err := r.request(ctx, "comments", roomWanted{first: most, most: most, least: commentCopies * minCommentRoom, copies: 1},
		func(ctx context.Context, dir string) (string, error) {
			return r.a.Extras.Fetcher.Comments(ctx, ports.CommentsRequest{
				URL: r.res.URL, Dir: dir, Fetch: r.opts.Fetch, Comments: limits, Timeout: r.a.Extras.timeout(),
			})
		})
	if ctx.Err() != nil {
		return
	}
	if raw.Path == "" {
		r.warn(ExtraComments, GapAll, orFailed(err))
		return
	}
	if err := r.archiveComments(ctx, raw, room, limits, err); err != nil {
		r.warn(ExtraComments, GapAll, err)
	}
}

// archiveComments adds the fetched comments to the download. fetchErr is what
// ended the fetching early, if anything. An error means that no comment is
// archived.
func (r *extrasRun) archiveComments(
	ctx context.Context, raw domain.File, room *sideRoom, limits domain.CommentOptions, fetchErr error,
) error {
	limits, short := r.commentLimits(ctx, raw, room, limits)
	list, sum, cleanErr := r.cleanComments(raw.Path, limits)
	if sum.Finished && errors.Is(fetchErr, context.DeadlineExceeded) {
		fetchErr = nil // the time was over just when everything had arrived
	}
	gap := errors.Join(fetchErr, cleanErr)
	sum.Finished = sum.Finished && gap == nil
	if sum.Cut == domain.CutSize && short != nil {
		sum.Cut, gap = domain.CutRoom, errors.Join(gap, short)
	}
	switch {
	case !describes(sum, r.dl.Info):
		return fmt.Errorf("%w (%s %s)", errOtherVideo, sum.Extractor, sum.ID)
	case sum.Count == 0:
		return r.noComments(sum, gap)
	}
	report := r.commentsReport(sum, limits)
	if err := r.addComments(ctx, list, report, raw, room); err != nil {
		return errors.Join(gap, err)
	}
	r.res.Extras.Comments = &report
	if gap != nil {
		r.warn(ExtraComments, GapPart, gap)
	}
	return nil
}

// noComments says why there is not a single comment, or returns nil when nobody
// wrote one.
func (r *extrasRun) noComments(sum comments.Summary, gap error) error {
	switch {
	case gap != nil:
		return gap
	case sum.Cut != domain.CutNone:
		return fmt.Errorf("%w: the first comment exceeds the size limit", errTooLarge)
	case r.res.Plan.CommentCount > 0:
		return errNoneSent
	case sum.Offered:
		r.res.Extras.Comments = &domain.CommentsReport{}
	}
	return nil
}

// describes reports whether the comments belong to the downloaded video. A link
// such as "the newest video" can lead to another one a moment later.
func describes(sum comments.Summary, info domain.Info) bool {
	return (sum.ID == "" || sum.ID == info.ID) && (sum.Extractor == "" || sum.Extractor == info.Extractor)
}

// commentLimits lowers the size limit to what there is room for now that raw is
// there. short says why when that is less than the settings allow.
func (r *extrasRun) commentLimits(
	ctx context.Context, raw domain.File, room *sideRoom, limits domain.CommentOptions,
) (_ domain.CommentOptions, short error) {
	// The info.json takes one part of the room and the page, with its escaped
	// text, normally less than two and a half.
	want := raw.Size + limits.MaxBytes*7/2
	if err := room.resize(ctx, want); err != nil {
		return limits, err
	}
	if room.bytes >= want {
		return limits, nil
	}
	limits.MaxBytes = max((room.bytes-raw.Size)*2/7, 1)
	return limits, room.reason()
}

// commentsReport says how many of how many comments were kept, and why not all.
func (r *extrasRun) commentsReport(sum comments.Summary, limits domain.CommentOptions) domain.CommentsReport {
	report := domain.CommentsReport{Count: sum.Count, Total: r.res.Plan.CommentCount, Cut: sum.Cut}
	missing := report.Total - report.Count
	switch {
	case report.Cut != domain.CutNone:
	case !sum.Finished:
		report.Cut = domain.CutStopped
	case report.Count >= limits.Limit && (missing > 0 || report.Total == 0):
		report.Cut = domain.CutLimit
	case limits.Mode == domain.CommentsTop && missing > 0 && sum.LongestThread >= domain.TopReplies:
		report.Cut = domain.CutSelection
	case missing > hiddenComments(report.Total):
		report.Cut = domain.CutFewer
	}
	return report
}

// hiddenComments is how many of the comments that a page announces may be
// missing without a reason: sites also count the ones that they hide.
func hiddenComments(announced int) int { return 2 + announced/20 }

// cleanComments writes the usable comments of raw to a file and deletes raw.
func (r *extrasRun) cleanComments(raw string, limits domain.CommentOptions) (path string, sum comments.Summary, err error) {
	in, err := os.Open(raw) // #nosec G304 -- file in our own work directory
	if err != nil {
		return "", sum, fmt.Errorf("open comments: %w", err)
	}
	list, err := writeExtra(filepath.Join(r.dir, "comments.jsonl"), true, func(w io.Writer) error {
		var err error
		sum, err = comments.Clean(w, in, limits)
		return err
	})
	return list.Path, sum, errors.Join(err, in.Close(), os.Remove(raw))
}

// addComments replaces the info.json of the download by one with the comments
// and adds the page. The comments are worth archiving without the page.
func (r *extrasRun) addComments(
	ctx context.Context, list string, report domain.CommentsReport, raw domain.File, room *sideRoom,
) error {
	index, stem, err := r.infoFile()
	if err != nil {
		return err
	}
	plain, err := os.ReadFile(r.dl.Files[index].Path) // #nosec G304 -- file in our own work directory
	if err != nil {
		return fmt.Errorf("read info.json: %w", err)
	}
	info, err := r.fromList(list, stem+infoJSONSuffix, func(w io.Writer, lines io.Reader) error {
		return comments.Merge(w, plain, lines, report)
	})
	if err != nil {
		return err
	}
	size := raw.Size + info.Size - int64(len(plain))
	if err := room.fits(ctx, size); err != nil {
		return err
	}
	r.dl.Files = slices.Clone(r.dl.Files)
	r.dl.Files[index] = info
	page := comments.Page{Title: r.dl.Info.Title, Source: published(r.a.Items, r.dl.Info, Options{}).WebpageURL,
		Mode: r.res.Plan.Comments.Mode, Report: report, FetchedAt: r.a.Extras.now()}
	html, err := r.fromList(list, stem+".comments.html", page.Write)
	if err == nil {
		err = room.fits(ctx, size+html.Size)
	}
	if err != nil {
		r.warn(ExtraComments, GapPage, err)
		return nil
	}
	r.dl.Files = append(r.dl.Files, html)
	return nil
}

// fromList writes a file of the item from the list of cleaned comments.
func (r *extrasRun) fromList(list, name string, write func(io.Writer, io.Reader) error) (domain.File, error) {
	in, err := os.Open(list) // #nosec G304 -- file in our own work directory
	if err != nil {
		return domain.File{}, fmt.Errorf("open comments: %w", err)
	}
	defer func() { _ = in.Close() }()
	return writeExtra(filepath.Join(r.dir, name), false, func(w io.Writer) error { return write(w, in) })
}
