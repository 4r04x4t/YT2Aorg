package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// archiveFlags are the command-line options of `yt2aorg archive`.
type archiveFlags struct {
	configPath     string
	collection     string
	cookies        string
	proxy          string
	streams        string
	batchFile      string
	meta           []string
	sections       string
	dryRun         bool
	membersOnly    bool
	fillIncomplete bool
	extras         extrasFlags
}

// newArchiveCmd returns the "archive" command.
func newArchiveCmd(deps Deps, u *ui) *cobra.Command {
	var f archiveFlags
	cmd := &cobra.Command{
		Use:   "archive <url>...",
		Short: "Archive videos, playlists or channels to the Internet Archive",
		Long: "Archive every video behind the given links. Videos are processed one after another:\n" +
			"each is downloaded, uploaded, verified and deleted before the next one starts.\n" +
			"Videos already on archive.org are skipped.\n\n" +
			"Exit codes: 0 all archived or skipped, 1 error, 3 some videos failed or are blocked.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runArchive(cmd, deps, u, f, args)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.configPath, "config", "", "configuration file (default: <config dir>/config.yaml)")
	fl.StringVar(&f.collection, "collection", "", "Internet Archive collection (required for more than one video)")
	fl.StringVar(&f.cookies, "cookies", "", "Netscape cookies.txt of your own logged-in session")
	fl.StringVar(&f.proxy, "proxy", "", "proxy URL (http, https, socks5, socks5h)")
	fl.StringVar(&f.streams, "streams", "", "mux (join best video and audio losslessly) or separate")
	fl.StringVar(&f.batchFile, "batch-file", "", "file with one URL per line (# starts a comment)")
	fl.StringArrayVar(&f.meta, "meta", nil, "custom metadata key=value (repeatable)")
	fl.BoolVar(&f.dryRun, "dry-run", false, "show what would be uploaded without downloading")
	fl.BoolVar(&f.membersOnly, "include-members-only", false, "archive members-only videos you may publish")
	fl.StringVar(&f.sections, "sections", "", "channel sections for channel links: "+sectionNames()+" or all (default videos,shorts,streams)")
	fl.BoolVar(&f.fillIncomplete, "fill-incomplete", false, "upload into existing items of yours that have no media file")
	f.extras.add(cmd, "config.yaml")
	return cmd
}

// runArchive loads settings, then archives every URL in order.
func runArchive(cmd *cobra.Command, deps Deps, u *ui, f archiveFlags, args []string) error {
	if deps.Paths == nil || deps.NewRunner == nil {
		return errNotWired
	}
	inputs, err := collectURLs(args, f.batchFile)
	if err != nil {
		return err
	}
	sections, err := parseSections(f.sections)
	if err != nil {
		return err
	}
	urls, err := expandLinks(inputs, sections)
	if err != nil {
		return err
	}
	cfg, opts, err := resolveSettings(cmd, deps, f)
	if err != nil {
		return err
	}
	if len(urls) > 1 && opts.Collection == "" {
		return errCollection
	}
	paths, err := deps.Paths()
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	runner, err := deps.NewRunner(cmd.Context(), cfg, paths, !opts.DryRun, func(ev app.Event) { u.printEvent(out, ev) })
	if err != nil {
		return err
	}
	rep, err := runner.ArchiveMany(cmd.Context(), urls, opts)
	u.printSummary(out, rep)
	switch {
	case errors.Is(err, app.ErrCollectionRequired):
		return errCollection
	case err != nil:
		return err
	case rep.HasFailures():
		return errIncomplete
	}
	return nil
}

// errCollection explains why a collection is required.
var errCollection = errors.New("more than one video: set --collection (dumping many videos into the community collections is not allowed)")

// resolveSettings merges the config file with the command-line flags; flags
// that were set win.
func resolveSettings(cmd *cobra.Command, deps Deps, f archiveFlags) (config.Config, app.Options, error) {
	path := f.configPath
	if path == "" {
		paths, err := deps.Paths()
		if err != nil {
			return config.Config{}, app.Options{}, err
		}
		path = paths.ConfigFile()
	}
	cfg, warning, err := config.Load(path)
	if err != nil {
		return config.Config{}, app.Options{}, err
	}
	if warning != "" {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Warning:", warning)
	}
	changed := cmd.Flags().Changed
	if changed("collection") {
		cfg.Collection = f.collection
	}
	if changed("cookies") {
		cfg.Cookies = f.cookies
	}
	if cfg.Cookies != "" {
		abs, err := cookiesPath(cfg.Cookies)
		if err != nil {
			return config.Config{}, app.Options{}, err
		}
		cfg.Cookies = abs
	}
	if changed("proxy") {
		cfg.Proxy = f.proxy
	}
	if changed("streams") {
		cfg.Streams = f.streams
	}
	if changed("include-members-only") {
		cfg.IncludeMembersOnly = f.membersOnly
	}
	if err := cfg.Validate(); err != nil {
		return config.Config{}, app.Options{}, err
	}
	meta, err := parseMeta(f.meta)
	if err != nil {
		return config.Config{}, app.Options{}, err
	}
	opts := app.Options{
		Collection:         cfg.Collection,
		DryRun:             f.dryRun,
		FillIncomplete:     f.fillIncomplete,
		IncludeMembersOnly: cfg.IncludeMembersOnly,
		Meta:               meta,
		Comments:           cfg.CommentOptions(),
		Chat:               cfg.ChatMode(),
		Fetch: domain.FetchOptions{
			CookiesFile: cfg.Cookies,
			Proxy:       cfg.Proxy,
			Streams:     domain.StreamMode(cfg.Streams),
		},
	}
	if err := f.extras.apply(cmd, &opts.Comments, &opts.Chat); err != nil {
		return config.Config{}, app.Options{}, err
	}
	return cfg, opts, nil
}

// cookiesPath makes the cookies file absolute (yt-dlp runs in other
// directories) and checks that it is a readable regular file.
func cookiesPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("cookies file: %w", err)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("cookies file: %w", err)
	}
	if !st.Mode().IsRegular() {
		return "", fmt.Errorf("cookies file %s is not a regular file", abs)
	}
	return abs, nil
}

// parseMeta turns key=value pairs into metadata; a key may repeat.
func parseMeta(pairs []string) (map[string][]string, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	meta := map[string][]string{}
	for _, p := range pairs {
		key, value, ok := strings.Cut(p, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || value == "" {
			return nil, fmt.Errorf("--meta %q: expected key=value", p)
		}
		meta[key] = append(meta[key], value)
	}
	return meta, nil
}

// collectURLs returns the arguments followed by the batch file's URLs.
func collectURLs(args []string, batchFile string) ([]string, error) {
	urls := append([]string(nil), args...)
	if batchFile != "" {
		file, err := os.Open(batchFile) // #nosec G304 -- the user names their own list
		if err != nil {
			return nil, fmt.Errorf("batch file: %w", err)
		}
		defer func() { _ = file.Close() }()
		more, err := readURLList(file)
		if err != nil {
			return nil, fmt.Errorf("batch file: %w", err)
		}
		urls = append(urls, more...)
	}
	if len(urls) == 0 {
		return nil, errors.New("give at least one URL or --batch-file")
	}
	return urls, nil
}

// readURLList reads one URL per line, skipping blank lines and # comments.
func readURLList(r io.Reader) ([]string, error) {
	var urls []string
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		urls = append(urls, line)
	}
	return urls, sc.Err()
}

// printEvent prints one progress line.
func (u *ui) printEvent(w io.Writer, ev app.Event) {
	name := ev.Identifier
	if name == "" {
		name = ev.URL
	}
	if ev.Title != "" {
		name += " (" + ev.Title + ")"
	}
	_, _ = fmt.Fprintln(w, u.t("cli.event."+string(ev.Kind), "name", sanitize(name)))
}

// printSummary prints one line per video and the totals.
func (u *ui) printSummary(w io.Writer, rep app.Report) {
	for _, r := range rep.Results {
		u.printResult(w, r)
	}
	n := func(s app.Status) string { return strconv.Itoa(rep.Count(s)) }
	_, _ = fmt.Fprintln(w, "\n"+u.t("cli.summary", "done", n(app.StatusDone), "planned", n(app.StatusPlanned),
		"skipped", n(app.StatusSkipped), "blocked", n(app.StatusBlocked), "failed", n(app.StatusFailed)))
}

// printResult prints the outcome of one video, with a hint where there is one.
func (u *ui) printResult(w io.Writer, r app.Result) {
	name := r.Identifier
	if name == "" {
		name = r.URL
	}
	line := fmt.Sprintf("%-10s %s", u.t("cli.status."+string(r.Status)), name)
	if r.ItemURL != "" {
		line += "  " + r.ItemURL
	}
	if r.Err != nil {
		reason := r.Err.Error()
		if errors.Is(r.Err, domain.ErrAlreadyArchived) {
			reason = u.t("cli.reason.already_archived")
		}
		line += "  (" + reason + ")"
	}
	_, _ = fmt.Fprintln(w, sanitize(line))
	if key := hintKey(r.Err); key != "" {
		_, _ = fmt.Fprintln(w, "           "+u.t("cli.hint", "text", u.t(key)))
	}
	u.printExtras(w, r)
	if r.Status == app.StatusPlanned {
		printMetadata(w, r.Metadata)
	}
}

// hintKey returns the message key of a hint for a video that was not archived
// for a reason the user can do something about.
func hintKey(err error) string {
	switch {
	case errors.Is(err, domain.ErrBotCheck):
		return "cli.hint.bot_check"
	case errors.Is(err, domain.ErrAgeRestricted):
		return "cli.hint.age_restricted"
	case errors.Is(err, domain.ErrMembersOnly):
		return "cli.hint.members_only"
	case errors.Is(err, domain.ErrNeedsSpace):
		return "cli.hint.needs_space"
	case errors.Is(err, domain.ErrDataCap):
		return "cli.hint.data_cap"
	case errors.Is(err, domain.ErrIncompleteItem):
		return "cli.hint.incomplete"
	case errors.Is(err, domain.ErrArchiveBusy):
		return "cli.hint.archive_busy"
	case errors.Is(err, domain.ErrArchiveSpam):
		return "cli.hint.archive_spam"
	case errors.Is(err, domain.ErrArchiveRefused):
		return "cli.hint.archive_refused"
	}
	return ""
}

// printMetadata prints planned metadata with sorted keys.
func printMetadata(w io.Writer, md domain.Metadata) {
	keys := make([]string, 0, len(md))
	for k := range md {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		_, _ = fmt.Fprintf(w, "           %s: %s\n", sanitize(k), sanitize(strings.Join(md[k], "; ")))
	}
}

// sanitize removes control characters (terminal escape sequences, carriage
// returns, newlines) from text that came from a website.
func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || (r >= 0x80 && r <= 0x9f) {
			return -1
		}
		return r
	}, s)
}
