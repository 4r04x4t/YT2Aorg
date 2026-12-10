// Command yt2aorg archives online videos to the Internet Archive.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
)

func main() {
	os.Exit(run())
}

// run executes the CLI with a context that is cancelled on SIGINT or SIGTERM,
// so long-running commands can shut down cleanly.
func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return cli.Execute(ctx, os.Args[1:], os.Stdout, os.Stderr, buildinfo.Current(), cli.Deps{})
}
