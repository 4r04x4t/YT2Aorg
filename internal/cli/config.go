package cli

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/config"
)

// commandConfig loads paths and config.yaml for commands that do not build an
// archiving runner themselves. The cookies path becomes absolute, because
// yt-dlp runs in other directories. Only serve refuses a cookies file that
// cannot be used, since all of its jobs would fail; with the web interface it
// starts, keeps the queue paused and explains it there. Commands such as
// `jobs list` work without it, and those that do run yt-dlp once, such as
// `channels add`, fail with the same reason.
func commandConfig(cmd *cobra.Command, deps Deps, explicit string) (config.Config, config.Paths, error) {
	if deps.Paths == nil {
		return config.Config{}, config.Paths{}, errNotWired
	}
	paths, err := deps.Paths()
	if err != nil {
		return config.Config{}, config.Paths{}, err
	}
	path := explicit
	if path == "" {
		path = paths.ConfigFile()
	} else if paths.File, err = filepath.Abs(explicit); err != nil {
		return config.Config{}, config.Paths{}, fmt.Errorf("configuration file: %w", err)
	}
	cfg, warning, err := config.Load(path)
	if err != nil {
		return config.Config{}, config.Paths{}, &configError{err}
	}
	if err := useRouteFlag(cmd, &cfg); err != nil {
		return config.Config{}, config.Paths{}, err
	}
	if warning != "" {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Warning:", warning)
	}
	if cfg.Cookies != "" {
		if cfg.Cookies, err = filepath.Abs(cfg.Cookies); err != nil {
			return config.Config{}, config.Paths{}, fmt.Errorf("cookies file: %w", err)
		}
		if _, err := cookiesPath(cfg.Cookies); err != nil && cmd.Name() == "serve" && !cfg.Web.Enabled {
			return config.Config{}, config.Paths{}, err
		}
	}
	return cfg, paths, nil
}
