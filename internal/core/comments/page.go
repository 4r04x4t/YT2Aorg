package comments

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"iter"
	"strconv"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// maxIndent is the deepest visible level of replies.
const maxIndent = 4

// Page is what the readable page says about the comments.
type Page struct {
	// Title is the title of the video, and Source its public address.
	Title, Source string
	// Mode is how the comments were selected.
	Mode   domain.CommentMode
	Report domain.CommentsReport
	// FetchedAt is when the comments were fetched. Sites often tell only a
	// comment's age, which counts from then.
	FetchedAt time.Time
}

// Write writes the page for lines that Clean wrote. It has no script and
// refers to nothing outside itself.
func (p Page) Write(w io.Writer, lines io.Reader) error {
	page, err := template.New("comments").Parse(pageTemplate())
	if err != nil {
		return fmt.Errorf("parse comment page: %w", err)
	}
	out := bufio.NewWriter(w)
	var readErr error
	renderErr := page.Execute(out, struct {
		Page
		Summary  string
		Fetched  string
		Comments iter.Seq[viewComment]
	}{Page: p, Summary: Sentence(p.Report, p.Mode), Fetched: p.FetchedAt.UTC().Format("2006-01-02 15:04") + " UTC",
		Comments: func(yield func(viewComment) bool) { readErr = eachComment(lines, yield) }})
	if err := errors.Join(renderErr, readErr, out.Flush()); err != nil {
		return fmt.Errorf("write comment page: %w", err)
	}
	return nil
}

// Sentence says in English how many of how many comments there are and why some
// are missing.
func Sentence(report domain.CommentsReport, mode domain.CommentMode) string {
	count := strconv.Itoa(report.Count) + " comments"
	if report.Count == 1 {
		count = "1 comment"
	}
	if report.Cut == domain.CutNone {
		return count + "."
	}
	if report.Total > report.Count {
		count = strconv.Itoa(report.Count) + " of about " + strconv.Itoa(report.Total) + " comments"
	}
	switch report.Cut {
	case domain.CutLimit:
		count += "; the archive was set to keep no more than that"
	case domain.CutSize:
		count += "; the archive was set to keep no larger list"
	case domain.CutRoom:
		count += "; there was no room for more"
	case domain.CutStopped:
		count += "; fetching them ended early"
	case domain.CutFewer:
		return count + "; the page sent no more than that."
	}
	if mode == domain.CommentsTop {
		count += "; a selection by relevance, with a few replies each"
	}
	return count + "."
}

// viewComment is one comment as the page shows it.
type viewComment struct {
	Author, Text, When string
	// Indent is 0 for a comment and at least 1 for a reply.
	Indent int
	Likes  string
	Badges []string
}

// storedComment is the part of a comment the page needs.
type storedComment struct {
	ID        string      `json:"id"`
	Parent    string      `json:"parent"`
	Author    string      `json:"author"`
	Text      string      `json:"text"`
	Age       string      `json:"_time_text"`
	Timestamp json.Number `json:"timestamp"`
	Likes     json.Number `json:"like_count"`
	Uploader  bool        `json:"author_is_uploader"`
	Verified  bool        `json:"author_is_verified"`
	Pinned    bool        `json:"is_pinned"`
	Favorited bool        `json:"is_favorited"`
}

// eachComment passes the comments to yield in the order of the site: a comment,
// then its replies. Fields of an unexpected type are left empty.
func eachComment(lines io.Reader, yield func(viewComment) bool) error {
	in := bufio.NewScanner(lines)
	in.Buffer(make([]byte, 64<<10), 2*maxCommentBytes)
	levels := make(map[string]int)
	for in.Scan() {
		var comment storedComment
		var wrongType *json.UnmarshalTypeError
		if err := json.Unmarshal(in.Bytes(), &comment); err != nil && !errors.As(err, &wrongType) {
			return fmt.Errorf("%w: %v", domain.ErrInvalidInfo, err)
		}
		if !yield(comment.view(levels)) {
			return nil
		}
	}
	return in.Err()
}

func (c storedComment) view(levels map[string]int) viewComment {
	view := viewComment{Author: c.Author, Text: c.Text, When: c.when(), Badges: c.badges()}
	if isReply(c.Parent) {
		view.Indent = min(levels[c.Parent]+1, maxIndent)
	}
	if c.ID != "" {
		levels[c.ID] = view.Indent
	}
	if likes, err := c.Likes.Int64(); err == nil && likes > 0 {
		view.Likes = strconv.FormatInt(likes, 10) + " likes"
		if likes == 1 {
			view.Likes = "1 like"
		}
	}
	return view
}

// when is the age that the site showed, or else the date of the comment.
func (c storedComment) when() string {
	if c.Age != "" {
		return c.Age
	}
	const year9999 = 253402300799
	seconds, err := c.Timestamp.Float64()
	if err != nil || seconds <= 0 || seconds > year9999 {
		return ""
	}
	return time.Unix(int64(seconds), 0).UTC().Format("2006-01-02")
}

func (c storedComment) badges() []string {
	var badges []string
	for _, badge := range []struct {
		shown bool
		name  string
	}{
		{c.Pinned, "pinned"}, {c.Uploader, "uploader"}, {c.Verified, "verified"}, {c.Favorited, "liked by the uploader"},
	} {
		if badge.shown {
			badges = append(badges, badge.name)
		}
	}
	return badges
}

func pageTemplate() string {
	return `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
<title>{{.Title}} — comments</title>
<style>
:root{color-scheme:light dark;font-family:system-ui,sans-serif;line-height:1.45}body{margin:0;background:Canvas;color:CanvasText}
header,ol{max-width:50rem;margin:auto;padding:1rem}header{border-bottom:1px solid GrayText}h1{font-size:1.3rem;overflow-wrap:anywhere}
ol{list-style:none}li{padding:.6rem 0;border-bottom:1px solid color-mix(in srgb,CanvasText 15%,transparent)}
.r1{margin-inline-start:2rem}.r2{margin-inline-start:4rem}.r3{margin-inline-start:6rem}.r4{margin-inline-start:8rem}
small{color:GrayText}.text{white-space:pre-wrap;overflow-wrap:anywhere;margin:.2rem 0 0}
</style></head><body><header><h1 dir="auto">{{.Title}}</h1>
<p>{{.Summary}} Fetched {{.Fetched}}; ages count from then.</p>{{if .Source}}
<p><small>{{.Source}}</small></p>{{end}}</header><ol>
{{range .Comments}}<li{{if .Indent}} class="r{{.Indent}}"{{end}}><bdi><strong>{{.Author}}</strong></bdi>{{range .Badges}} <small>[{{.}}]</small>{{end}}{{if .When}} <small><bdi>{{.When}}</bdi></small>{{end}}{{if .Likes}} <small>{{.Likes}}</small>{{end}}<p class="text" dir="auto">{{.Text}}</p></li>
{{end}}</ol></body></html>
`
}
