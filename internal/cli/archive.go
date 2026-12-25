package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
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
	route          string
	streams        string
	batchFile      string
	meta           []string
	sections       string
	dryRun         bool
	membersOnly    bool
	fillIncomplete bool
	planDetails    bool
	limit          uint
	json           bool
	extras         extrasFlags
}

// addLimit defines the flags of commands that work through a list step by step.
func (f *archiveFlags) addLimit(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.UintVar(&f.limit, "limit", 0, "take at most this many videos that archive.org does not have yet; the same command goes on with the next ones")
	fl.BoolVar(&f.json, "json", false, "print one JSON object per line, for other programs")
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
	fl.StringVar(&f.collection, "collection", "", "Internet Archive collection, required for more than one video: your own, opensource_movies or test_collection")
	fl.StringVar(&f.cookies, "cookies", "", "Netscape cookies.txt of your own logged-in session")
	fl.StringVar(&f.proxy, "proxy", "", "proxy URL (http, https, socks5, socks5h); takes the place of the proxy and the routes in config.yaml")
	addRouteFlag(cmd, &f.route)
	fl.StringVar(&f.streams, "streams", "", "mux (join best video and audio losslessly) or separate")
	fl.StringVar(&f.batchFile, "batch-file", "", "file with one URL per line (# starts a comment)")
	fl.StringArrayVar(&f.meta, "meta", nil, "custom metadata key=value (repeatable)")
	fl.BoolVar(&f.dryRun, "dry-run", false, "show what would be uploaded without downloading; of a channel or a long list only the first video is looked at")
	fl.BoolVar(&f.planDetails, "plan-details", false, "with --dry-run: look at every video, which takes as many requests to the site as archiving")
	fl.BoolVar(&f.membersOnly, "include-members-only", false, "no longer used: see channels set --members-only")
	fl.StringVar(&f.sections, "sections", "", "channel sections for channel links: "+sectionNames()+" or all (default videos,shorts,streams); "+twitchSectionHelp)
	fl.BoolVar(&f.fillIncomplete, "fill-incomplete", false, "upload into existing items of yours that have no media file")
	f.addLimit(cmd)
	f.extras.add(cmd, "config.yaml")
	return cmd
}

// runArchive loads settings, then archives every URL in order.
func runArchive(cmd *cobra.Command, deps Deps, u *ui, f archiveFlags, args []string) error {
	if deps.Paths == nil || deps.NewRunner == nil {
		return errNotWired
	}
	if f.planDetails && !f.dryRun {
		return errPlanDetails
	}
	list, err := f.linkList(args)
	if err != nil {
		return err
	}
	urls := list.urls
	cfg, opts, err := resolveSettings(cmd, deps, f)
	if err != nil {
		return err
	}
	u.noteMembersFlag(cmd, cfg.IncludeMembersOnly)
	if err := list.usable(opts); err != nil {
		return err
	}
	u.warnTestCollection(cmd.ErrOrStderr(), opts.Collection, urls...)
	paths, err := deps.Paths()
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	lines := runOutput{u: u, out: out, json: f.json}
	runner, err := deps.NewRunner(cmd.Context(), cfg, paths, !opts.DryRun, lines.archiveEvent)
	if err != nil {
		return err
	}
	rep, err := runner.ArchiveMany(cmd.Context(), urls, opts)
	rep.Results = append(list.broken, rep.Results...)
	if !f.json {
		u.printReport(out, rep, newTwitchPlan(urls, rep), cmd.Context().Err() != nil)
	}
	lines.archived(rep, opts.DryRun, err, u.planNotes(opts, rep, max(len(urls), len(rep.Results))))
	if err != nil {
		return err
	}
	if rep.HasFailures() {
		return errIncomplete
	}
	return nil
}

// errPlanDetails reports a flag that has nothing to do.
var errPlanDetails = errors.New("--plan-details needs --dry-run")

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
		return config.Config{}, app.Options{}, &configError{err}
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
	if err := useWayFlags(cmd, &cfg); err != nil {
		return config.Config{}, app.Options{}, err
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
		Collection:     cfg.Collection,
		DryRun:         f.dryRun,
		PlanDetails:    f.planDetails,
		Limit:          int(min(f.limit, math.MaxInt32)),
		FillIncomplete: f.fillIncomplete,
		Meta:           meta,
		Comments:       cfg.CommentOptions(),
		Chat:           cfg.ChatMode(),
		Fetch: domain.FetchOptions{
			CookiesFile: cfg.Cookies,
			Proxy:       lookupProxy(cfg),
			Streams:     domain.StreamMode(cfg.Streams),
		},
	}
	if err := f.extras.apply(cmd, &opts.Comments, &opts.Chat); err != nil {
		return config.Config{}, app.Options{}, err
	}
	return cfg, opts, nil
}

// addRouteFlag defines --route for a command that asks video sites.
func addRouteFlag(cmd *cobra.Command, name *string) {
	cmd.Flags().StringVar(name, "route", "", "use only this route of routes.order in config.yaml")
	cmd.MarkFlagsMutuallyExclusive("proxy", "route")
}

// useWayFlags applies --proxy and --route.
func useWayFlags(cmd *cobra.Command, cfg *config.Config) error {
	if flag := cmd.Flags().Lookup("proxy"); flag != nil && flag.Changed {
		cfg.UseProxy(flag.Value.String())
	}
	return useRouteFlag(cmd, cfg)
}

// lookupProxy is the proxy of a command that no routes take the place of.
func lookupProxy(cfg config.Config) string {
	if cfg.UsesRoutes() {
		return ""
	}
	return cfg.Proxy
}

// useRouteFlag applies --route where a command has it.
func useRouteFlag(cmd *cobra.Command, cfg *config.Config) error {
	flag := cmd.Flags().Lookup("route")
	if flag == nil || !flag.Changed {
		return nil
	}
	return cfg.UseRoute(flag.Value.String())
}

// cookiesPath makes the cookies file absolute (yt-dlp runs in other
// directories) and checks that it is a readable regular file.
func cookiesPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", &cookiesError{path: p, cause: err}
	}
	st, err := os.Stat(abs)
	if err != nil {
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err // the message names the path already
		}
		return "", &cookiesError{path: abs, cause: err}
	}
	if !st.Mode().IsRegular() {
		return "", &cookiesError{path: abs, cause: errors.New("not a regular file")}
	}
	return abs, nil
}

// cookiesError is a cookies file that cannot be used. Execute prints it in the
// user's language.
type cookiesError struct {
	path  string
	cause error
}

func (e *cookiesError) Error() string {
	return fmt.Sprintf("%v: %s: %v", domain.ErrCookiesFile, e.path, e.cause)
}

func (e *cookiesError) Unwrap() []error { return []error{domain.ErrCookiesFile, e.cause} }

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
		return nil, errNoLinks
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

// printResult prints the outcome of one video with a hint for blocked ones.
func (u *ui) printResult(w io.Writer, r app.Result) {
	name := r.Identifier
	if name == "" {
		name = r.URL
	}
	line := fmt.Sprintf("%-10s %s", u.t("cli.status."+string(r.Status)), name)
	if r.Status == app.StatusPlanned && r.Metadata == nil && r.Title != "" {
		line += "  " + r.Title
	}
	if r.ItemURL != "" {
		line += "  " + r.ItemURL
	}
	if r.Err != nil {
		line += "  (" + u.reasonText(r.Err) + ")"
	}
	_, _ = fmt.Fprintln(w, sanitize(line))
	key := resultHint(r)
	u.printCause(w, r, key != "")
	if key != "" {
		_, _ = fmt.Fprintln(w, "           "+u.t("cli.hint", "text", u.hintText(key, r)))
	}
	u.printWhen(w, r)
	u.printExtras(w, r)
	if r.Status == app.StatusPlanned {
		printMetadata(w, r.Metadata)
	}
}

// hintText is the text of a hint for one video.
func (u *ui) hintText(key string, r app.Result) string {
	retry := r.Identifier
	var earlier *app.SentEarlierError
	if errors.As(r.Err, &earlier) && earlier.Job != "" {
		retry = earlier.Job
	}
	return u.t(key, "site", sanitize(app.SiteOf(r.URL)), "retry", sanitize(retry))
}

// hintKey returns the message key of a hint for a blocked, skipped or failed
// video.
func hintKey(err error) string {
	if key := accessHint(err); key != "" {
		return key
	}
	var earlier *app.SentEarlierError
	if errors.As(err, &earlier) && earlier.Job != "" {
		return "cli.hint.sent_earlier_job"
	}
	if earlier != nil || errors.Is(err, domain.ErrUploadUnanswered) {
		return "cli.hint.sent_earlier"
	}
	for _, hint := range []struct {
		cause error
		key   string
	}{
		{domain.ErrRateLimited, "cli.hint.rate_limited"}, // comes before the error it wraps
		{domain.ErrBotCheck, "cli.hint.bot_check"},
		{domain.ErrAgeRestricted, "cli.hint.age_restricted"},
		{domain.ErrAccessUnverified, "cli.hint.access_unverified"},
		{domain.ErrNeedsSpace, "cli.hint.needs_space"}, // also a full disk
		{domain.ErrDataCap, "cli.hint.data_cap"},
		{domain.ErrIncompleteItem, "cli.hint.incomplete"},
		{domain.ErrPartialItem, "cli.hint.partial_item"},
		{domain.ErrSiteUnreachable, "cli.hint.site_unreachable"},
		{domain.ErrArchiveKeys, "cli.hint.archive_keys"}, // comes before the error it wraps
		{domain.ErrArchiveAccess, "cli.hint.archive_access"},
		{domain.ErrArchiveBusy, "cli.hint.archive_busy"},
		{domain.ErrArchiveDown, "cli.hint.archive_down"},
		{domain.ErrUploadsHeld, "cli.hint.uploads_held"},
		{domain.ErrArchiveSpam, "cli.hint.archive_spam"}, // comes before the error it wraps
		{domain.ErrArchiveRefused, "cli.hint.archive_refused"},
		{domain.ErrUploadUnlisted, "cli.hint.upload_unlisted"},
		{domain.ErrIdentifierTaken, "cli.hint.identifier_taken"},
		{domain.ErrItemUncertain, "cli.hint.item_uncertain"},
		{domain.ErrRemoteFileDiffers, "cli.hint.remote_file_differs"},
		{app.ErrItemPending, "cli.hint.item_pending"},
		{domain.ErrCookiesFile, "cli.hint.cookies_file"},
		{domain.ErrPrivateLink, "cli.hint.private_link"},
		{domain.ErrRouteDown, "cli.hint.route_down"},
		{domain.ErrRouteNotAllowed, "cli.hint.route_not_allowed"},
		{domain.ErrRoutesForbidden, "cli.hint.routes_forbidden"},
	} {
		if errors.Is(err, hint.cause) {
			return hint.key
		}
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

// sanitize makes one line of text that came from a website or a program: lines
// are joined with a space, and other control characters, such as those of
// terminal escape sequences, are removed.
func sanitize(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' || r == '\t' })
	if len(parts) == 1 && parts[0] == s {
		return withoutControls(s)
	}
	lines := parts[:0]
	for _, part := range parts {
		if line := strings.TrimSpace(withoutControls(part)); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, " ")
}

func withoutControls(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || (r >= 0x80 && r <= 0x9f) {
			return -1
		}
		return r
	}, s)
}
