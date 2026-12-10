package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/config"
)

// commandConfig loads paths and config.yaml for commands that do not build an
// archiving runner themselves.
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
	}
	cfg, warning, err := config.Load(path)
	if err != nil {
		return config.Config{}, config.Paths{}, err
	}
	if warning != "" {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Warning:", warning)
	}
	return cfg, paths, nil
}
