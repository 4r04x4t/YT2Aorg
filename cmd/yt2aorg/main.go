// Command yt2aorg archives online videos to the Internet Archive.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/routeovpn"
	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/wire"
)

func main() {
	os.Exit(runPlatform())
}

// run executes the CLI with a context that is cancelled on SIGINT, SIGTERM
// or (on Unix) SIGHUP, so yt-dlp is stopped and partial files are removed
// when the terminal or SSH session closes.
func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), stopSignals...)
	defer stop()
	// A right that systemd gives the service is for openvpn only. When this fails, the
	// OpenVPN routes say so and are not used.
	_ = routeovpn.KeepRights()
	return execute(ctx, os.Args[1:])
}

// execute runs one CLI invocation with ctx and args independent of process
// globals, so the Windows service handler can reuse the same command tree.
func execute(ctx context.Context, args []string) int {
	info := buildinfo.Current()
	return cli.Execute(ctx, args, os.Stdout, os.Stderr, info, wire.Deps(wire.OS(), info))
}
