package cli

import (
	"context"
	"errors"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
)

// Runner archives the videos behind links as one run. *app.Archiver
// implements it.
type Runner interface {
	ArchiveMany(ctx context.Context, urls []string, opts app.Options) (app.Report, error)
}

// Deps are the outside pieces the commands need. main wires the real
// implementations; tests pass fakes.
type Deps struct {
	// Paths returns the directories for this user and platform.
	Paths func() (config.Paths, error)
	// NewRunner builds the archiving engine for cfg; upload is false for dry
	// runs (no Internet Archive keys needed); onEvent receives progress events.
	NewRunner func(ctx context.Context, cfg config.Config, paths config.Paths, upload bool, onEvent func(app.Event)) (Runner, error)
	// Checker runs `yt2aorg check`.
	Checker Checker
	// Setup and Prompt run `yt2aorg setup`.
	Setup  Setup
	Prompt Prompt
	// Lang forces the message language ("en", "hu"); "" detects it.
	Lang string
}

// errNotWired reports a command whose dependency main did not provide.
var errNotWired = errors.New("this command is not available in this build")

// CheckItem is the result of one readiness check.
type CheckItem struct {
	// Name of what was checked, e.g. "yt-dlp".
	Name string
	// OK reports whether the check passed.
	OK bool
	// Optional checks only warn when they fail.
	Optional bool
	// Detail is a version, a path or what went wrong. Never a secret.
	Detail string
	// Hint tells the user how to fix a failed check.
	Hint string
}

// Checker verifies that tools, keys and directories are ready.
type Checker interface {
	Check(ctx context.Context, paths config.Paths) ([]CheckItem, error)
}

// Setup installs tools and stores Internet Archive keys.
type Setup interface {
	// InstallTools installs or updates yt-dlp and Deno into paths.Bin.
	InstallTools(ctx context.Context, paths config.Paths, progress func(string)) error
	// HasCredentials reports whether Internet Archive keys are configured.
	HasCredentials() bool
	// SaveCredentials writes the keys to the internetarchive ia.ini with
	// owner-only permissions and returns its path.
	SaveCredentials(ctx context.Context, access, secret string) (string, error)
}

// Prompt reads answers from the user.
type Prompt interface {
	// Line reads one line of visible input.
	Line(question string) (string, error)
	// Secret reads one line without echoing it.
	Secret(question string) (string, error)
}
