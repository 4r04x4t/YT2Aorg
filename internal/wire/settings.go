package wire

import (
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
)

// settingRow is one line of the settings page. Only what stands in this table
// is ever shown, so a new setting with a secret cannot appear by accident; a
// test fails for a setting that is neither here nor in unlistedSettings.
type settingRow struct {
	key   string
	value func(config.Config) string
	// hidden settings are only shown as set.
	hidden bool
}

type settingTable struct {
	id   string
	rows []settingRow
}

func settingTables() []settingTable {
	number := func(value func(config.Config) int) func(config.Config) string {
		return func(c config.Config) string { return strconv.Itoa(value(c)) }
	}
	size := func(value func(config.Config) config.ByteSize) func(config.Config) string {
		return func(c config.Config) string { return sizeText(value(c)) }
	}
	span := func(value func(config.Config) config.Duration) func(config.Config) string {
		return func(c config.Config) string { return spanText(value(c).Std()) }
	}
	yes := func(value func(config.Config) bool) func(config.Config) string {
		return func(c config.Config) string { return strconv.FormatBool(value(c)) }
	}
	return []settingTable{
		{"archive", []settingRow{
			{key: "collection", value: func(c config.Config) string { return c.Collection }},
			{key: "streams", value: func(c config.Config) string { return c.Streams }},
			{key: "comments", value: func(c config.Config) string { return c.Comments }},
			{key: "comments_limit", value: number(func(c config.Config) int { return c.CommentsLimit })},
			{key: "chat", value: func(c config.Config) string { return c.Chat }},
			{key: "twitch.live", value: func(c config.Config) string { return c.Twitch.Live }},
			{key: "work_dir", value: func(c config.Config) string { return c.WorkDir }},
			{key: "ramdisk", value: func(c config.Config) string { return c.RAMDisk }},
			{key: "cookies", value: func(c config.Config) string { return c.Cookies }},
			{key: "proxy", value: func(c config.Config) string { return c.Proxy }, hidden: true},
			{key: "routes.order", value: func(c config.Config) string { return strings.Join(c.Routes.Order, ", ") }},
			{key: "routes.named", value: routesText},
		}},
		{"limits", []settingRow{
			{key: "reserve", value: size(func(c config.Config) config.ByteSize { return c.Reserve })},
			{key: "max_work", value: size(func(c config.Config) config.ByteSize { return c.MaxWork })},
			{key: "data_cap.limit", value: size(func(c config.Config) config.ByteSize { return c.DataCap.Limit })},
			{key: "data_cap.period", value: func(c config.Config) string { return string(c.DataCap.Period) }},
			{key: "threads.downloads", value: number(func(c config.Config) int { return c.Threads.Downloads })},
			{key: "threads.uploads", value: number(func(c config.Config) int { return c.Threads.Uploads })},
			{key: "threads.fragments", value: number(func(c config.Config) int { return c.Threads.Fragments })},
			{key: "threads.live", value: number(func(c config.Config) int { return c.Threads.Live })},
			{key: "rate_limit.download", value: size(func(c config.Config) config.ByteSize { return c.RateLimit.Download })},
			{key: "rate_limit.upload", value: size(func(c config.Config) config.ByteSize { return c.RateLimit.Upload })},
			{key: "rate_limit.sleep_requests", value: span(func(c config.Config) config.Duration { return c.RateLimit.SleepRequests })},
			{key: "rate_limit.sleep_min", value: span(func(c config.Config) config.Duration { return c.RateLimit.SleepMin })},
			{key: "rate_limit.sleep_max", value: span(func(c config.Config) config.Duration { return c.RateLimit.SleepMax })},
			{key: "rate_limit.sites", value: sitePausesText},
			{key: "comments_max_size", value: size(func(c config.Config) config.ByteSize { return c.CommentsMaxSize })},
			{key: "extras_timeout", value: span(func(c config.Config) config.Duration { return c.ExtrasTimeout })},
		}},
		{"queue", []settingRow{
			{key: "server.database", value: func(c config.Config) string { return c.Server.Database }},
			{key: "server.max_attempts", value: number(func(c config.Config) int { return c.Server.MaxAttempts })},
			{key: "server.retention", value: span(func(c config.Config) config.Duration { return c.Server.Retention })},
			{key: "log.level", value: func(c config.Config) string { return c.Log.Level }},
			{key: "log.format", value: func(c config.Config) string { return c.Log.Format }},
		}},
		{"telegram", []settingRow{
			{key: "telegram.users", value: number(func(c config.Config) int { return len(c.Telegram.Users) })},
			{key: "telegram.token_file", value: func(c config.Config) string { return c.Telegram.TokenFile }, hidden: true},
			{key: "telegram.public_url", value: func(c config.Config) string { return c.Telegram.PublicURL }},
			{key: "telegram.allow_generic_urls", value: yes(func(c config.Config) bool { return c.Telegram.AllowGenericURLs })},
			{key: "telegram.max_queued_jobs", value: number(func(c config.Config) int { return c.Telegram.MaxQueuedJobs })},
			{key: "telegram.max_pending_previews", value: number(func(c config.Config) int { return c.Telegram.MaxPendingPreviews })},
			{key: "telegram.max_entries_per_link", value: number(func(c config.Config) int { return c.Telegram.MaxEntriesPerLink })},
			{key: "telegram.max_concurrent_resolves", value: number(func(c config.Config) int { return c.Telegram.MaxConcurrentResolves })},
			{key: "telegram.resolve_timeout", value: span(func(c config.Config) config.Duration { return c.Telegram.ResolveTimeout })},
			{key: "telegram.preview_ttl", value: span(func(c config.Config) config.Duration { return c.Telegram.PreviewTTL })},
		}},
		{"web", []settingRow{
			{key: "web.listen", value: func(c config.Config) string { return c.Web.Listen }},
			{key: "web.public_url", value: func(c config.Config) string { return c.Web.PublicURL }},
			{key: "web.trusted_proxies", value: func(c config.Config) string { return strings.Join(c.Web.TrustedProxies, ", ") }},
			{key: "web.login_ttl", value: span(func(c config.Config) config.Duration { return c.Web.LoginTTL })},
			{key: "web.session_ttl", value: span(func(c config.Config) config.Duration { return c.Web.SessionTTL })},
		}},
	}
}

// sitePausesText lists the sites with pauses of their own, for example
// "twitch.tv: 5s-15s".
func sitePausesText(c config.Config) string {
	var sites []string
	for _, site := range slices.Sorted(maps.Keys(c.RateLimit.Sites)) {
		pause := c.RateLimit.Sites[site]
		sites = append(sites, site+": "+spanText(pause.SleepMin.Std())+"-"+spanText(pause.SleepMax.Std()))
	}
	return strings.Join(sites, ", ")
}

// routesText names the routes with their kind and nothing else, for example "home: proxy".
func routesText(c config.Config) string {
	var routes []string
	for _, name := range slices.Sorted(maps.Keys(c.Routes.Named)) {
		routes = append(routes, name+": "+c.Routes.Named[name].Type)
	}
	return strings.Join(routes, ", ")
}

// unlistedSettings are left out on purpose: details of the queue that nobody has to
// look at, paths of key files, and a setting that no longer decides anything.
func unlistedSettings() []string {
	return []string{
		"include_members_only", "routes.check.address", "routes.check.speed",
		"server.lease", "server.heartbeat", "server.poll", "server.backoff_base", "server.backoff_max",
		"telegram.webhook_listen", "web.enabled", "web.tls_cert", "web.tls_key",
	}
}

// settings shows the configuration that the server runs with.
func (i *interfaces) settings() app.Settings {
	file := i.paths.ConfigFile()
	_, err := os.Stat(file)
	here := i.w.place()
	shown := app.Settings{File: file, Exists: err == nil, Edit: here.edit(file, err == nil), Restart: here.restart()}
	defaults, current := config.Default(), i.cfg
	// A path that is not set shows where the files really are.
	effective := map[string]string{}
	if dir, err := i.w.workDir(current, i.paths); err == nil {
		effective["work_dir"] = dir
	}
	if path, err := jobDatabasePath(current.Server.Database, i.paths.Data); err == nil {
		effective["server.database"] = path
	}
	for _, table := range settingTables() {
		group := app.SettingsGroup{ID: table.id}
		for _, row := range table.rows {
			value := row.value(current)
			item := app.Setting{Key: row.key, Value: value, Default: value == row.value(defaults)}
			if row.hidden {
				item.Hidden, item.Value = value != "", ""
			} else if path, ok := effective[row.key]; ok {
				item.Value = path
			}
			group.Items = append(group.Items, item)
		}
		shown.Groups = append(shown.Groups, group)
	}
	return shown
}

// sizeText writes a size as it may stand in config.yaml; no limit is empty.
func sizeText(size config.ByteSize) string {
	if size == 0 {
		return ""
	}
	for _, unit := range []struct {
		bytes config.ByteSize
		name  string
	}{{1e12, "TB"}, {1e9, "GB"}, {1e6, "MB"}, {1e3, "kB"}} {
		if size%unit.bytes == 0 {
			return strconv.FormatUint(uint64(size/unit.bytes), 10) + unit.name
		}
	}
	return strconv.FormatUint(uint64(size), 10)
}

// spanText writes 720h instead of 720h0m0s.
func spanText(span time.Duration) string {
	text := span.String()
	if strings.HasSuffix(text, "m0s") {
		text = strings.TrimSuffix(text, "0s")
	}
	if strings.HasSuffix(text, "h0m") {
		text = strings.TrimSuffix(text, "0m")
	}
	return text
}
