package wire

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/budget"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/disk"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/tools"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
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
		w.toolItem(ctx, m, tools.YtDlp, "run `yt2aorg setup`"),
		w.toolItem(ctx, m, tools.Deno, "run `yt2aorg setup` (YouTube needs Deno to solve its JavaScript challenges)"),
		w.toolItem(ctx, m, tools.FFmpeg, ffmpegHint(w.sys.GOOS)),
		w.keysItem(),
		workDirItem(cfg, paths),
	)
	if cfg.MaxWork > 0 {
		items = append(items, cli.CheckItem{Name: "storage cap", OK: true, Optional: true,
			Detail: fmt.Sprintf("largest download in progress: %s", cfg.MaxWork)})
	}
	if cfg.DataCap.Limit > 0 {
		items = append(items, dataCapItem(ctx, cfg, paths))
	}
	if cfg.RAMDisk != "off" {
		items = append(items, w.ramItem(cfg))
	}
	return items, nil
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
	it.Detail = fmt.Sprintf("%s of %s used this %s", config.ByteSize(used), cfg.DataCap.Limit, cfg.DataCap.Period) // #nosec G115 -- used is not negative
	switch {
	case remaining <= 0:
		it.Hint = "the cap is used up; archiving resumes in the next period"
	case used >= limit-limit/5:
		it.OK, it.Optional = false, true
		it.Detail += " (80% reached)"
	default:
		it.OK = true
	}
	return it
}

// configItem reports whether config.yaml is valid.
func configItem(paths config.Paths, warning string, err error) cli.CheckItem {
	it := cli.CheckItem{Name: "config file", OK: err == nil, Detail: paths.ConfigFile()}
	switch {
	case err != nil:
		it.Detail = err.Error()
		it.Hint = "fix the file, see docs/config.md"
	case warning != "":
		it.Detail += " (" + warning + ")"
	}
	return it
}

// toolItem reports one external tool.
func (w *wiring) toolItem(ctx context.Context, m *tools.Manager, name, hint string) cli.CheckItem {
	t, err := m.Detect(ctx, name)
	if err != nil {
		return cli.CheckItem{Name: name, Detail: "not found", Hint: hint}
	}
	detail := t.Version
	if detail == "" {
		detail = trimVersion(t.VersionLine)
	}
	return cli.CheckItem{Name: name, OK: true, Detail: detail + "  " + t.Path}
}

// ffmpegHint lists how to install ffmpeg on goos.
func ffmpegHint(goos string) string {
	var cmds []string
	for _, h := range tools.FFmpegHints(goos) {
		cmds = append(cmds, h.Command)
	}
	if len(cmds) == 0 {
		return "install ffmpeg from https://ffmpeg.org/download.html"
	}
	return "install ffmpeg: " + strings.Join(cmds, "  or  ")
}

// keysItem reports where the Internet Archive keys come from, never the keys.
func (w *wiring) keysItem() cli.CheckItem {
	it := cli.CheckItem{Name: "Internet Archive keys"}
	creds, err := w.credentials()
	switch {
	case errors.Is(err, iarchive.ErrNoCredentials):
		it.Detail = "not configured (needed to upload; dry runs work without)"
		it.Hint = "run `yt2aorg setup`, or set IA_ACCESS_KEY_ID and IA_SECRET_ACCESS_KEY"
	case err != nil:
		it.Detail = err.Error()
		it.Hint = "fix or recreate the file with `yt2aorg setup`"
	default:
		it.OK = true
		it.Detail = "from " + creds.Source
		if creds.InsecureFile {
			it.Detail += " (readable by other users: chmod 600 it)"
		}
	}
	return it
}

// workDirItem reports free space in the work directory.
func workDirItem(cfg config.Config, paths config.Paths) cli.CheckItem {
	it := cli.CheckItem{Name: "work directory"}
	dir, err := (&wiring{}).workDir(cfg, paths)
	if err == nil {
		err = ensureDirs(dir)
	}
	if err != nil {
		it.Detail = err.Error()
		it.Hint = "set work_dir in config.yaml to a writable directory"
		return it
	}
	free, err := disk.Free(dir)
	if err != nil {
		it.Detail = err.Error()
		return it
	}
	it.OK = free > uint64(cfg.Reserve)
	it.Detail = fmt.Sprintf("%s free in %s", config.ByteSize(free), filepath.Clean(dir))
	if !it.OK {
		it.Hint = "free up space or set work_dir to a larger disk"
	}
	return it
}

// ramItem reports the RAM disk; it is optional.
func (w *wiring) ramItem(cfg config.Config) cli.CheckItem {
	it := cli.CheckItem{Name: "RAM disk", Optional: true}
	dir := w.ramDir(cfg)
	if dir == "" {
		it.Detail = "not available or not private to this user; the work directory is used"
		return it
	}
	free, err := disk.Free(dir)
	if err != nil {
		it.Detail = err.Error()
		return it
	}
	it.OK = true
	it.Detail = fmt.Sprintf("%s free in %s", config.ByteSize(free), dir)
	return it
}
