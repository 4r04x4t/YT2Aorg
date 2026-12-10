//go:build unix

package main

import (
	"os"
	"syscall"
)

// stopSignals end a run cleanly; SIGHUP arrives when the terminal closes.
var stopSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
