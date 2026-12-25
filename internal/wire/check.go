package wire

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/budget"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/disk"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/tools"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/ytdlp"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

// Check implements cli.Checker.
func (w *wiring) Check(ctx context.Context, paths config.Paths) ([]cli.CheckItem, error) {
	cfg, warning, cfgErr := config.Load(paths.ConfigFile())
	items := []cli.CheckItem{configItem(paths, warning, cfgErr)}
	if cfgErr != nil {
		cfg = config.Default()
	}
	m := w.tools(paths)
	items = append(items,
		w.managedItem(ctx, m, tools.YtDlp),
		w.managedItem(ctx, m, tools.Deno),
		w.ffmpegItem(ctx, m, cfg),
		w.testedKeysItem(ctx, cfg),
		workDirItem(cfg, paths),
	)
	if cfg.Cookies != "" {
		items = append(items, cookiesItem(cfg.Cookies))
	}
	if cfg.MaxWork > 0 {
		items = append(items, storageCapItem(cfg))
	}
	if cfg.DataCap.Limit > 0 {
		items = append(items, dataCapItem(ctx, cfg, paths))
	}
	if cfg.RAMDisk != "off" {
		items = append(items, w.ramItem(cfg))
	}
	return append(items, w.routeItems(ctx, cfg, paths)...), nil
}

// storageCapItem shows the largest download that max_work allows.
func storageCapItem(cfg config.Config) cli.CheckItem {
	return explained(cli.CheckItem{Name: "storage cap", OK: true, Optional: true}, "check.storage_cap", "", "size", cfg.MaxWork.String())
}

// dataCapItem reports how much of the data cap this period has used; it
// warns at 80 % and fails at 100 %.
func dataCapItem(ctx context.Context, cfg config.Config, paths config.Paths) cli.CheckItem {
	it := cli.CheckItem{Name: "data cap"}
	limit := int64(min(uint64(cfg.DataCap.Limit), 1<<62)) // #nosec G115 -- capped
	b := budget.New(filepath.Join(paths.Data, "usage.json"), limit, budget.Period(cfg.DataCap.Period))
	remaining, _, err := b.Remaining(ctx)
	if err != nil {
		it.Detail = err.Error()
		return it
	}
	used := limit - remaining
	key, hint := "check.data_cap_"+string(cfg.DataCap.Period), ""
	switch {
	case remaining <= 0:
		hint = "check.data_cap_hint"
	case used >= limit-limit/5:
		it.OK, it.Optional = false, true
		key += "_80"
	default:
		it.OK = true
	}
	return explained(it, key, hint, "used", config.ByteSize(used).String(), "cap", cfg.DataCap.Limit.String()) // #nosec G115 -- used is not negative
}

// configItem reports whether config.yaml is valid. A user without one has no
// problem, but must not think that a file was read.
func configItem(paths config.Paths, warning string, err error) cli.CheckItem {
	it := cli.CheckItem{Name: "config file", OK: err == nil, Detail: paths.ConfigFile()}
	switch {
	case err != nil:
		it.Detail = err.Error()
		return explained(it, "", "check.config_hint")
	case warning != "":
		it.Detail += " (" + warning + ")"
	default:
		if _, err := os.Stat(paths.ConfigFile()); errors.Is(err, os.ErrNotExist) {
			return explained(it, "check.config_missing", "", "path", paths.ConfigFile())
		}
	}
	return it
}

// toolItem reports one external tool.
func (w *wiring) toolItem(ctx context.Context, m *tools.Manager, name string) cli.CheckItem {
	if item, ok := w.knownTools[name]; ok {
		return item
	}
	t, err := m.Detect(ctx, name)
	if err != nil {
		return explained(cli.CheckItem{Name: name}, "check.not_found", "")
	}
	detail := t.Version
	if detail == "" {
		detail = trimVersion(t.VersionLine)
	}
	return cli.CheckItem{Name: name, OK: true, Detail: detail + "  " + t.Path}
}

// managedItem reports yt-dlp or Deno, with the command that installs both here.
func (w *wiring) managedItem(ctx context.Context, m *tools.Manager, name string) cli.CheckItem {
	it, hint := w.toolItem(ctx, m, name), "check.setup_hint"
	if it.OK {
		return it
	}
	if name == tools.Deno {
		hint = "check.deno_hint"
	}
	return explained(it, it.DetailKey, hint, "command", w.place().command("setup", "--skip-keys"))
}

// joinsStreams reports whether downloads need ffmpeg to join video and audio.
func joinsStreams(cfg config.Config) bool {
	return domain.FetchOptions{Streams: domain.StreamMode(cfg.Streams)}.Mode() == domain.StreamsMux
}

// ffmpegItem reports ffmpeg. When streams stay separate, only live recordings
// need it.
func (w *wiring) ffmpegItem(ctx context.Context, m *tools.Manager, cfg config.Config) cli.CheckItem {
	it := w.toolItem(ctx, m, tools.FFmpeg)
	it.Optional = !joinsStreams(cfg)
	if it.OK {
		return it
	}
	why := ""
	if it.Optional {
		why = "_live"
	}
	// Several commands are a choice, not a list to run through.
	switch commands := w.place().ffmpeg(); len(commands) {
	case 0:
		return explained(it, it.DetailKey, "check.ffmpeg_page"+why)
	case 1:
		return explained(it, it.DetailKey, "check.ffmpeg_hint"+why, "command", commands[0])
	default:
		return explained(it, it.DetailKey, "check.ffmpeg_choice"+why, "commands", strings.Join(commands, "\n         "))
	}
}

// explained gives it messages that are shown in the user's language. An empty
// key keeps the text. Detail and Hint hold the English text.
func explained(it cli.CheckItem, detailKey, hintKey string, args ...string) cli.CheckItem {
	it.DetailKey, it.HintKey, it.Args = detailKey, hintKey, args
	bundle, err := i18n.Load()
	if err != nil {
		return it // the shipped catalogs always load, see the tests of i18n
	}
	return translated(bundle, i18n.Fallback, it)
}

// translated returns it with the texts of lang where it has messages.
func translated(bundle *i18n.Bundle, lang string, it cli.CheckItem) cli.CheckItem {
	values := map[string]string{}
	for i := 0; i+1 < len(it.Args); i += 2 {
		values[it.Args[i]] = it.Args[i+1]
	}
	if it.DetailKey != "" {
		it.Detail = bundle.T(lang, it.DetailKey, values)
	}
	if it.HintKey != "" {
		it.Hint = bundle.T(lang, it.HintKey, values)
	}
	return it
}

// cookiesFileName names the readiness check of the cookies file.
const cookiesFileName = "cookies file"

// cookiesItem reports whether the configured cookies file can be used.
func cookiesItem(path string) cli.CheckItem {
	it := cli.CheckItem{Name: cookiesFileName, Detail: path}
	abs, err := filepath.Abs(path)
	if err == nil {
		it.Detail = abs
		err = ytdlp.CheckCookies(abs)
	}
	if err != nil {
		it.Detail = err.Error()
		return explained(it, "", "check.cookies_hint")
	}
	it.OK = true
	return it
}

// testedKeysItem is keysItem after asking archive.org whether it accepts the
// keys. Only a refusal makes them bad: an outage says nothing about them. Keys
// that are missing or unreadable are not sent anywhere.
func (w *wiring) testedKeysItem(ctx context.Context, cfg config.Config) cli.CheckItem {
	it := w.keysItem(cfg)
	creds, err := w.credentials()
	if err != nil {
		return it
	}
	client, err := w.archiveClient(creds, 0)
	if err != nil {
		return it
	}
	source := creds.Source
	if creds.InsecureFile {
		source += " (chmod 600)"
	}
	switch err := client.CheckKeys(ctx); {
	case err == nil:
		return it
	case errors.Is(err, domain.ErrArchiveKeys):
		it.OK = false
		return w.keysToEnter(it, cfg, "check.keys_rejected", "check.keys_rejected_hint", "source", source)
	default:
		return explained(it, "check.keys_unchecked", "", "source", source)
	}
}

// keysToEnter explains keys that are missing or do not work, with the command that
// stores new ones. It names the web interface first where there is one: that is the
// easiest place to enter the keys, and the server uses them at once.
func (w *wiring) keysToEnter(it cli.CheckItem, cfg config.Config, detailKey, hintKey string, args ...string) cli.CheckItem {
	if cfg.Web.Enabled {
		hintKey += "_web"
	}
	return explained(it, detailKey, hintKey, append(args, "command", w.place().command("setup", "--skip-tools"))...)
}

// keysItem reports where the Internet Archive keys come from, never the keys.
func (w *wiring) keysItem(cfg config.Config) cli.CheckItem {
	it := cli.CheckItem{Name: "Internet Archive keys"}
	creds, err := w.credentials()
	switch {
	case errors.Is(err, iarchive.ErrNoCredentials):
		return w.keysToEnter(it, cfg, "check.keys_missing_detail", "check.keys_missing_hint")
	case err != nil:
		it.Detail = err.Error()
		return w.keysToEnter(it, cfg, "", "check.keys_broken_hint")
	}
	it.OK = true
	if creds.InsecureFile {
		return explained(it, "check.keys_readable", "", "source", creds.Source)
	}
	return explained(it, "check.keys_from", "", "source", creds.Source)
}

// uncheckedKeysItem is keysItem for the start of the server, which does not wait for
// an answer of archive.org. The first video does.
func (w *wiring) uncheckedKeysItem(cfg config.Config) cli.CheckItem {
	it := w.keysItem(cfg)
	if !it.OK {
		return it
	}
	if it.DetailKey == "check.keys_readable" {
		return it // this is more important
	}
	return explained(it, "check.keys_found", "", it.Args...)
}

const (
	// workDirName names the readiness check of the work directory, and fullDiskText is
	// its message when there is too little free space.
	workDirName  = "work directory"
	fullDiskText = "check.space"
)

// workDirItem reports free space in the work directory.
func workDirItem(cfg config.Config, paths config.Paths) cli.CheckItem {
	it := cli.CheckItem{Name: workDirName}
	dir, err := (&wiring{}).workDir(cfg, paths)
	if err == nil {
		err = ensureDirs(dir)
	}
	if err != nil {
		it.Detail = err.Error()
		return explained(it, "", "check.work_dir_hint")
	}
	free, err := disk.Free(dir)
	if err != nil {
		it.Detail = err.Error()
		return it
	}
	it.OK, it.Free = free > uint64(cfg.Reserve), clampInt64(free)
	if !it.OK {
		return explained(it, fullDiskText, "check.space_hint",
			"free", config.ByteSize(free).String(), "dir", filepath.Clean(dir), "reserve", cfg.Reserve.String())
	}
	return explained(it, "check.space_ok", "", "free", config.ByteSize(free).String(), "dir", filepath.Clean(dir))
}

// ramItem reports the RAM disk; it is optional.
func (w *wiring) ramItem(cfg config.Config) cli.CheckItem {
	it := cli.CheckItem{Name: "RAM disk", Optional: true}
	dir := w.ramDir(cfg)
	if dir == "" {
		return explained(it, "check.ram_unavailable", "")
	}
	free, err := disk.Free(dir)
	if err != nil {
		it.Detail = err.Error()
		return it
	}
	it.OK = true
	return explained(it, "check.space_ok", "", "free", config.ByteSize(free).String(), "dir", dir)
}
