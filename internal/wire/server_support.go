package wire

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/url"
	"path"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/disk"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/supportbundle"
	"github.com/4r04x4t/YT2Aorg/internal/config"
)

// The parts that the installer collects as root, because the account of the service may
// not read them. private.txt holds names of the computer and its users: they are looked
// for, and never packed.
const (
	partJournal = "journal.log"
	partUnit    = "unit.txt"
	partService = "service.txt"
	partSystem  = "system.txt"
	partPrivate = "private.txt"
)

// Support implements cli.ServerCare.
func (c serverCare) Support(
	ctx context.Context, cfg config.Config, problem error, paths config.Paths, in io.Reader, out io.Writer,
) error {
	collected := map[string]string{}
	var err error
	if in != nil {
		if collected, err = supportbundle.ReadParts(in, partJournal, partUnit, partService, partSystem, partPrivate); err != nil {
			return err
		}
	}
	database, err := jobDatabasePath(cfg.Server.Database, paths.Data)
	if err != nil {
		return err
	}
	texts, err := sqlstore.ReadPrivateTexts(ctx, database)
	damaged := err != nil && !errors.Is(err, fs.ErrNotExist)
	known, err := c.w.knownSecrets(cfg, paths, texts, strings.Fields(collected[partPrivate]))
	if err != nil {
		return fmt.Errorf("no file was made, because a secret of the server cannot be read, so nobody could tell whether the file holds it: %w", err)
	}
	scrubber := supportbundle.NewScrubber(known)
	parts := []supportbundle.Part{
		{Name: "versions.txt", Text: scrubber.Text(c.versions(ctx, cfg, paths))},
		{Name: "state.txt", Text: scrubber.Figures(c.state(ctx, cfg, paths, damaged))},
		{Name: "problems.txt", Text: scrubber.Log(problemLines(texts.Problems))},
		{Name: "settings.txt", Text: scrubber.Text(settingLines(cfg, problem))},
	}
	for name, clean := range map[string]func(string) string{
		partJournal: scrubber.Log, partUnit: scrubber.Unit, partService: scrubber.Figures, partSystem: scrubber.Figures,
	} {
		if text := collected[name]; text != "" {
			parts = append(parts, supportbundle.Part{Name: name, Text: clean(text)})
		}
	}
	slices.SortFunc(parts, func(a, b supportbundle.Part) int { return strings.Compare(a.Name, b.Name) })
	readme := scrubber.Text(supportReadme(parts, scrubber.Removed, damaged))
	parts = append([]supportbundle.Part{{Name: "README.txt", Text: readme}}, parts...)
	bundle, err := supportbundle.Pack(parts, scrubber, c.w.now())
	if err != nil {
		return err
	}
	_, err = out.Write(bundle)
	return err
}

func (c serverCare) versions(ctx context.Context, cfg config.Config, paths config.Paths) string {
	lines := []string{
		"yt2aorg: " + c.w.info.String(), "go: " + runtime.Version(), "system: " + c.w.sys.GOOS + "/" + c.w.sys.GOARCH,
		"made: " + c.w.now().UTC().Format("2006-01-02 15:04 UTC"), "",
	}
	status, err := c.w.queueStatus(ctx, cfg, paths)
	if err != nil {
		return strings.Join(append(lines, "the parts of the server cannot be checked: "+err.Error()), "\n") + "\n"
	}
	for _, check := range status.Checks {
		state := "missing"
		switch {
		case check.OK:
			state = "ok"
		case check.Optional:
			state = "warning"
		}
		lines = append(lines, fmt.Sprintf("%s: %s, %s", check.Name, state, check.Detail))
	}
	return strings.Join(append(lines, "telegram bot: "+strconv.FormatBool(status.BotEnabled)+" "+status.BotReason), "\n") + "\n"
}

func (c serverCare) state(ctx context.Context, cfg config.Config, paths config.Paths, damaged bool) string {
	overview, err := c.Overview(ctx, cfg, paths)
	if err != nil {
		return "the job list cannot be read: " + err.Error() + "\n"
	}
	lines := []string{"format of the job list: " + strconv.Itoa(overview.Format), "damaged: " + strconv.FormatBool(damaged)}
	count := func(name string, n int64) { lines = append(lines, name+": "+strconv.FormatInt(n, 10)) }
	for _, state := range slices.Sorted(maps.Keys(overview.Jobs)) {
		count("jobs, "+string(state), overview.Jobs[state])
	}
	for _, kind := range slices.Sorted(maps.Keys(overview.Problems)) {
		count("unfinished jobs with the problem "+kind, overview.Problems[kind])
	}
	count("uploading now", overview.Uploading)
	count("waiting for archive.org to list a file now", overview.Verifying)
	count("downloading now", overview.Downloading)
	count("recording now", overview.Recording)
	count("uploads that were cut off", overview.CutOff)
	count("refused uploads", overview.Refused)
	lines = append(lines, "all uploads on hold: "+strconv.FormatBool(overview.Held))
	count("watched channels", overview.Channels)
	count("saved logins", overview.Logins)
	count("segments not on archive.org", overview.Unsent.Segments)
	mega := func(name string, bytes int64) { count(name+", MB", bytes/1e6) }
	mega("size of these segments", overview.Unsent.Bytes)
	count("downloads that wait for their upload", int64(overview.Downloads.Count))
	mega("size of these downloads", overview.Downloads.Bytes)
	count("videos in the private folder", int64(overview.Private.Count))
	if work, err := c.w.workDir(cfg, paths); err == nil {
		if free, err := (disk.Space{}).Free(work); err == nil {
			mega("free space for videos", int64(free)) // #nosec G115 -- far below the limit
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

func problemLines(problems []sqlstore.ProblemText) string {
	if len(problems) == 0 {
		return "No job has a message about a problem.\n"
	}
	var out strings.Builder
	for _, one := range problems {
		message := strings.Join(strings.Fields(one.Message), " ")
		_, _ = fmt.Fprintf(&out, "%d x %s, %s: %s\n", one.Count, one.State, one.Kind, message)
	}
	return out.String()
}

// namedSettings are the settings whose values may be a name, an address or a path. Of
// these a bundle says only whether they are set.
var namedSettings = map[string]bool{
	"collection": true, "work_dir": true, "ramdisk": true, "cookies": true, "proxy": true, "server.database": true,
	"telegram.token_file": true, "telegram.public_url": true, "web.listen": true, "web.public_url": true, "web.trusted_proxies": true,
}

// settingLines lists the settings that differ from the usual ones.
func settingLines(cfg config.Config, problem error) string {
	if problem != nil {
		return "config.yaml has a mistake, so its settings are not known: " + problem.Error() + "\n"
	}
	lines := []string{"Settings that are not mentioned here have their usual values."}
	usual := config.Default()
	for _, table := range settingTables() {
		for _, row := range table.rows {
			value := row.value(cfg)
			switch {
			case value == row.value(usual):
			case row.hidden || namedSettings[row.key]:
				lines = append(lines, row.key+": set (the value was left out)")
			default:
				lines = append(lines, row.key+": "+value)
			}
		}
	}
	return strings.Join(append(lines, "web.enabled: "+strconv.FormatBool(cfg.Web.Enabled)), "\n") + "\n"
}

func supportReadme(parts []supportbundle.Part, removed int, damaged bool) string {
	names := make([]string, len(parts))
	for i, part := range parts {
		names[i] = part.Name
	}
	text := `This file was made by "yt2aorg server support" for the developers of YT2Aorg.

What is in it: ` + strings.Join(names, ", ") + `

What was left out, on purpose:
- the keys of archive.org, the Telegram token, passwords, cookies and login sessions
- the links and titles of videos, the names of items, collections and channels
- e-mail addresses, IP addresses, and the IDs of chats and users
- the job list itself, config.yaml itself, videos, and every file not named above
- of the log: what is older than the installer asked for, and unknown fields

Removed from the texts: ` + strconv.Itoa(removed) + ` places. They show marks such as <secret>, <private>, <left out>.
The finished file was searched for the real keys, tokens, cookies and names of this server, and holds none.
Titles that the server does not know, for example in a message of a website, cannot be recognised.
Have a look into the files before you send them.
`
	if damaged {
		text += "\nThe job list is damaged or cannot be read. Links and titles in the log were removed by their form only.\n"
	}
	return text + `
Magyarul: ez a fájl a fejlesztőknek készült. Kulcsok, tokenek, jelszavak, sütik, bejelentkezések, hivatkozások,
címek, nevek, e-mail-címek és csevegésazonosítók nincsenek benne. Elküldés előtt nézzen bele.
`
}

// knownSecrets collects everything that must not be in a bundle. A secret that is there
// but cannot be read is an error.
func (w *wiring) knownSecrets(
	cfg config.Config, paths config.Paths, texts sqlstore.PrivateTexts, names []string,
) (supportbundle.Known, error) {
	known := supportbundle.Known{Private: append(names, texts.Texts...), Numbers: texts.Numbers}
	for _, text := range texts.Texts {
		known.Private = append(known.Private, videoNames(text)...)
	}
	known.Secrets = append(known.Secrets, texts.Sealed...)
	// Everybody may know these, and developers need them.
	known.Private = slices.DeleteFunc(known.Private, func(text string) bool {
		return text == "opensource_movies" || text == "test_collection"
	})
	for _, user := range cfg.Telegram.Users {
		known.Numbers = append(known.Numbers, user.ID)
	}
	for _, name := range []string{cfg.Collection, cfg.Telegram.PublicURL, cfg.Web.PublicURL, hostOf(cfg.Telegram.PublicURL), hostOf(cfg.Web.PublicURL)} {
		if name != "opensource_movies" && name != "test_collection" {
			known.Private = append(known.Private, name)
		}
	}
	if host, _, err := net.SplitHostPort(cfg.Web.Listen); err == nil && host != "127.0.0.1" && host != "0.0.0.0" {
		known.Private = append(known.Private, host)
	}
	known.Private = append(known.Private, cfg.Web.TrustedProxies...)
	if proxy, err := url.Parse(cfg.Proxy); err == nil && cfg.Proxy != "" {
		password, _ := proxy.User.Password()
		known.Secrets = append(known.Secrets, cfg.Proxy, password, proxy.User.Username())
		known.Private = append(known.Private, proxy.Hostname())
	}
	err := w.fileSecrets(cfg, paths, texts.Sealed, &known)
	return known, err
}

// videoNames returns the ID of a video in its link or in the name of its item. Messages
// name files after it alone.
func videoNames(text string) (names []string) {
	candidates := []string{}
	if parsed, err := url.Parse(text); err == nil && parsed.Host != "" {
		candidates = append(candidates, path.Base(parsed.Path))
		for _, values := range parsed.Query() {
			candidates = append(candidates, values...)
		}
	}
	for _, candidate := range slices.Clone(append(candidates, text)) {
		if _, id, found := strings.Cut(candidate, "-"); found && !strings.ContainsAny(id, " /") {
			candidates = append(candidates, id)
		}
	}
	for _, candidate := range candidates {
		// Ordinary words, such as "videos" at the end of a link, stay readable.
		if strings.ContainsAny(candidate, "0123456789") || strings.ToLower(candidate) != candidate {
			names = append(names, candidate)
		}
	}
	return names
}

func hostOf(address string) string {
	parsed, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return parsed.Hostname()
}
