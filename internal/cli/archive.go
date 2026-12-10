package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// archiveFlags are the command-line options of `yt2aorg archive`.
type archiveFlags struct {
	configPath  string
	collection  string
	cookies     string
	proxy       string
	streams     string
	batchFile   string
	meta        []string
	dryRun      bool
	membersOnly bool
}

// newArchiveCmd returns the "archive" command.
func newArchiveCmd(deps Deps) *cobra.Command {
	var f archiveFlags
	cmd := &cobra.Command{
		Use:   "archive <url>...",
		Short: "Archive videos, playlists or channels to the Internet Archive",
		Long: "Archive every video behind the given links. Videos are processed one after another:\n" +
			"each is downloaded, uploaded, verified and deleted before the next one starts.\n" +
			"Videos already on archive.org are skipped.\n\n" +
			"Exit codes: 0 all archived or skipped, 1 error, 3 some videos failed or are blocked.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runArchive(cmd, deps, f, args)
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
	return cmd
}

// runArchive loads settings, then archives every URL in order.
func runArchive(cmd *cobra.Command, deps Deps, f archiveFlags, args []string) error {
	if deps.Paths == nil || deps.NewRunner == nil {
		return errNotWired
	}
	urls, err := collectURLs(args, f.batchFile)
	if err != nil {
		return err
	}
	cfg, opts, err := resolveSettings(cmd, deps, f)
	if err != nil {
		return err
	}
	if len(urls) > 1 && opts.Collection == "" {
		return errors.New("more than one link: set --collection (dumping many videos into the community collections is not allowed)")
	}
	paths, err := deps.Paths()
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	runner, err := deps.NewRunner(cmd.Context(), cfg, paths, func(ev app.Event) { printEvent(out, ev) })
	if err != nil {
		return err
	}
	var total app.Report
	for _, url := range urls {
		rep, err := runner.Archive(cmd.Context(), url, opts)
		total.Results = append(total.Results, rep.Results...)
		if err == nil {
			continue
		}
		if fatal(err) {
			printSummary(out, total)
			return err
		}
		// One bad link (unavailable, unsupported) must not stop a bulk list.
		total.Results = append(total.Results, app.ResultFor(url, err))
	}
	printSummary(out, total)
	if total.HasFailures() {
		return errIncomplete
	}
	return nil
}

// fatal reports errors that stop the whole run rather than one link.
func fatal(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, app.ErrCollectionRequired)
}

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
		IncludeMembersOnly: cfg.IncludeMembersOnly,
		Meta:               meta,
		Fetch: domain.FetchOptions{
			CookiesFile: cfg.Cookies,
			Proxy:       cfg.Proxy,
			Streams:     domain.StreamMode(cfg.Streams),
		},
	}
	return cfg, opts, nil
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
func printEvent(w io.Writer, ev app.Event) {
	name := ev.Identifier
	if name == "" {
		name = ev.URL
	}
	if ev.Title != "" {
		name += " (" + ev.Title + ")"
	}
	_, _ = fmt.Fprintf(w, "%-12s %s\n", ev.Kind, name)
}

// printSummary prints one line per video and the totals.
func printSummary(w io.Writer, rep app.Report) {
	for _, r := range rep.Results {
		printResult(w, r)
	}
	_, _ = fmt.Fprintf(w, "\n%d done, %d planned, %d skipped, %d blocked, %d failed\n",
		rep.Count(app.StatusDone), rep.Count(app.StatusPlanned), rep.Count(app.StatusSkipped),
		rep.Count(app.StatusBlocked), rep.Count(app.StatusFailed))
}

// printResult prints the outcome of one video with a hint for blocked ones.
func printResult(w io.Writer, r app.Result) {
	name := r.Identifier
	if name == "" {
		name = r.URL
	}
	line := fmt.Sprintf("%-8s %s", r.Status, name)
	if r.ItemURL != "" {
		line += "  " + r.ItemURL
	}
	if r.Err != nil {
		line += "  (" + r.Err.Error() + ")"
	}
	_, _ = fmt.Fprintln(w, line)
	if hint := hintFor(r.Err); hint != "" {
		_, _ = fmt.Fprintln(w, "         hint: "+hint)
	}
	if r.Status == app.StatusPlanned {
		printMetadata(w, r.Metadata)
	}
}

// hintFor suggests what to do about a blocked or skipped video.
func hintFor(err error) string {
	switch {
	case errors.Is(err, domain.ErrBotCheck):
		return "the site asked to confirm you are not a bot; wait, or retry with --cookies from your own logged-in browser session or another --proxy"
	case errors.Is(err, domain.ErrAgeRestricted):
		return "age-restricted: retry with --cookies from an age-verified account"
	case errors.Is(err, domain.ErrMembersOnly):
		return "members-only: archived only with --include-members-only and a member session, for content you may publish"
	case errors.Is(err, domain.ErrNeedsSpace):
		return "free up disk space or use a work directory on a larger disk"
	case errors.Is(err, domain.ErrDataCap):
		return "the data cap for this period is used up; it resets at the start of the next period"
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
		_, _ = fmt.Fprintf(w, "         %s: %s\n", k, strings.Join(md[k], "; "))
	}
}
