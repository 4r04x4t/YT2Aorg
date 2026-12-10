package cli

import (
	"context"
	"errors"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
)

// Runner archives the videos behind one link. *app.Archiver implements it.
type Runner interface {
	Archive(ctx context.Context, url string, opts app.Options) (app.Report, error)
}

// Deps are the outside pieces the commands need. main wires the real
// implementations; tests pass fakes.
type Deps struct {
	// Paths returns the directories for this user and platform.
	Paths func() (config.Paths, error)
	// NewRunner builds the archiving engine for cfg; onEvent receives
	// progress events.
	NewRunner func(ctx context.Context, cfg config.Config, paths config.Paths, onEvent func(app.Event)) (Runner, error)
}

// errNotWired reports a command whose dependency main did not provide.
var errNotWired = errors.New("this command is not available in this build")
