package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// extrasFlags select what is archived next to a video.
type extrasFlags struct {
	comments        string
	commentsLimit   int
	commentsMaxSize string
	chat            string
}

// add defines the flags. file is the configuration that applies without them.
func (f *extrasFlags) add(cmd *cobra.Command, file string) {
	fl := cmd.Flags()
	fl.StringVar(&f.comments, "comments", "", "comments of each video: off, top or all (default: comments in "+file+")")
	fl.IntVar(&f.commentsLimit, "comments-limit", 0, fmt.Sprintf(
		"most comments per video, replies included (default: comments_limit in %s, else %d for top and %d for all)",
		file, domain.DefaultTopComments, domain.DefaultAllComments))
	fl.StringVar(&f.commentsMaxSize, "comments-max-size", "", "most bytes that comments may add to the info.json (default: comments_max_size in "+file+")")
	fl.StringVar(&f.chat, "chat", "", "chat of streams: off, messages or messages+avatars (default: chat in "+file+")")
}

// apply overrides the settings whose flags were given.
func (f *extrasFlags) apply(cmd *cobra.Command, comments *domain.CommentOptions, chat *domain.ChatMode) error {
	changed := cmd.Flags().Changed
	if changed("comments") {
		comments.Mode = domain.CommentMode(f.comments)
	}
	if changed("comments-limit") {
		comments.Limit = f.commentsLimit
	}
	if changed("comments-max-size") {
		size, err := config.ParseByteSize(f.commentsMaxSize)
		if err != nil {
			return fmt.Errorf("--comments-max-size: %w", err)
		}
		comments.MaxBytes = int64(min(uint64(size), 1<<62))
	}
	if changed("chat") {
		*chat = domain.ChatMode(f.chat)
	}
	if err := comments.Validate(); err != nil {
		return err
	}
	return chat.Validate()
}

func (u *ui) extras() app.ExtrasText { return app.ExtrasText{Bundle: u.bundle, Lang: u.lang} }

// printExtras prints what is archived next to a video and what is missing.
func (u *ui) printExtras(w io.Writer, r app.Result) {
	line := func(key, name, text string) {
		if text != "" {
			_, _ = fmt.Fprintln(w, "           "+sanitize(u.t(key, name, text)))
		}
	}
	if r.Status == app.StatusPlanned {
		line("cli.extras.planned", "extras", u.extras().Plan(r.Plan))
	}
	line("cli.extras.archived", "extras", u.extras().Archived(r.Extras))
	for _, warning := range r.Warnings {
		line("cli.extras.warning", "text", u.extras().Warning(warning))
	}
}
