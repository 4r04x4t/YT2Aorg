package wire

import (
	"context"
	"os"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/tools"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// whenReady runs component as soon as the setup is complete. Without a gate
// that is at once.
func whenReady(gate *app.Readiness, component ServerComponent) ServerComponent {
	if gate == nil {
		return component
	}
	return func(ctx context.Context) error {
		if gate.WaitReady(ctx) != nil {
			return nil // the server stops
		}
		return component(ctx)
	}
}

// readinessParts maps the names of the checks to the parts of the setup page.
func readinessParts() []struct{ id, check string } {
	return []struct{ id, check string }{
		{app.PartArchiveKeys, "Internet Archive keys"},
		{app.PartYtDlp, tools.YtDlp},
		{app.PartDeno, tools.Deno},
		{app.PartFFmpeg, tools.FFmpeg},
		{app.PartWorkDir, workDirName},
		{app.PartCookiesFile, cookiesFileName},
	}
}

// readinessItems turns the checks of the server into the parts of the setup
// page, with the commands that repair them here. A part without a check, such
// as a cookies file that is not configured, is left out.
func (w *wiring) readinessItems(cfg config.Config, checks []cli.CheckItem, denoRequired bool) []app.ReadinessItem {
	here := w.place()
	var items []app.ReadinessItem
	for _, part := range readinessParts() {
		for _, check := range checks {
			if check.Name != part.check {
				continue
			}
			item := app.ReadinessItem{ID: part.id, OK: check.OK, Required: true, Commands: []string{}}
			if item.OK || part.id == app.PartWorkDir || part.id == app.PartCookiesFile {
				item.Detail = readinessDetail(part.id, check)
			}
			switch part.id {
			case app.PartDeno:
				item.Required = denoRequired
			case app.PartFFmpeg:
				item.Required = joinsStreams(cfg)
			case app.PartWorkDir:
				// A full disk is no missing part: the queue waits by itself until there is
				// room, and a video that is downloaded already can still be uploaded.
				item.Required = check.DetailKey != fullDiskText
			}
			if !item.OK {
				item.Commands = repairCommands(here, part.id)
			}
			if part.id == app.PartWorkDir && check.Free > 0 {
				item.Free = check.Free
			}
			items = append(items, item)
		}
	}
	return items
}

// readinessDetail keeps the version of a tool, the place of the keys, or the
// folder for downloads, without the words around them: the page may be in
// another language.
func readinessDetail(id string, check cli.CheckItem) string {
	value := ""
	switch id {
	case app.PartYtDlp, app.PartDeno, app.PartFFmpeg:
		value, _, _ = strings.Cut(check.Detail, "  ")
	case app.PartArchiveKeys:
		value = checkValue(check, "source")
	case app.PartWorkDir:
		value = checkValue(check, "dir")
	}
	if value == "" {
		return check.Detail
	}
	return value
}

// checkValue is what a check says in the place of a name in its texts, or "".
func checkValue(check cli.CheckItem, name string) string {
	for at := 0; at+1 < len(check.Args); at += 2 {
		if check.Args[at] == name {
			return check.Args[at+1]
		}
	}
	return ""
}

func repairCommands(here place, id string) []string {
	switch id {
	case app.PartYtDlp, app.PartDeno:
		return []string{here.command("setup", "--skip-keys")}
	case app.PartFFmpeg:
		return here.ffmpeg()
	default:
		return []string{} // the page explains what to do
	}
}

// checkReadiness looks at everything the server needs. The tools in known were
// fine a moment ago and are not run again: starting yt-dlp every few seconds
// costs more than looking for a missing file.
func (w *wiring) checkReadiness(
	ctx context.Context, cfg config.Config, paths config.Paths, known map[string]app.ReadinessItem, denoRequired bool,
) []app.ReadinessItem {
	// A PATH that cannot be changed only means that a new tool is found later.
	_ = w.extendPath()
	again := *w
	again.knownTools = make(map[string]cli.CheckItem)
	for _, part := range readinessParts() {
		if item, ok := known[part.id]; ok {
			again.knownTools[part.check] = cli.CheckItem{Name: part.check, OK: true, Detail: item.Detail}
		}
	}
	status, err := again.queueStatus(ctx, cfg, paths)
	if err != nil {
		return nil // a database path that is not allowed ends the start before
	}
	return w.readinessItems(cfg, status.Checks, denoRequired)
}

// denoRequired decides whether a missing Deno pauses the queue: only on a new
// installation, so that the setup is complete at once, and only where Deno
// exists. An older server that archives other sites without it goes on.
func (w *wiring) denoRequired(ctx context.Context, cfg config.Config, paths config.Paths) bool {
	musl := w.sys.Exists != nil && w.sys.GOOS == "linux" && w.sys.Exists("/etc/alpine-release")
	if _, err := tools.DenoAsset(w.sys.GOOS, w.sys.GOARCH, musl); err != nil {
		return false
	}
	path, err := jobDatabasePath(cfg.Server.Database, paths.Data)
	if err != nil {
		return false
	}
	if _, err := os.Stat(path); err != nil {
		return os.IsNotExist(err)
	}
	store, err := sqlstore.Open(ctx, path)
	if err != nil {
		return false
	}
	defer func() { _ = store.Close() }()
	return newInstallation(ctx, store)
}

// newInstallation reports a store without any finished job and without a
// channel that was ever checked. The jobs alone do not tell, because finished
// ones are deleted after a while.
func newInstallation(ctx context.Context, store *sqlstore.Store) bool {
	jobs, err := store.List(ctx, domain.JobFilter{States: []domain.JobState{
		domain.JobDone, domain.JobFailed, domain.JobSkipped, domain.JobBlocked, domain.JobNeedsSession,
	}}, domain.JobPage{Limit: 1})
	if err != nil || len(jobs) > 0 {
		return false
	}
	channels, err := store.ListChannels(ctx, domain.ChannelFilter{}, domain.ChannelPage{Limit: 200})
	if err != nil {
		return false
	}
	for _, channel := range channels {
		if !channel.LastChecked.IsZero() {
			return false
		}
	}
	return true
}
