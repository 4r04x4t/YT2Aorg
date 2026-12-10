//go:build !unix

package main

import (
	"os"
	"syscall"
)

// stopSignals end a run cleanly.
var stopSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}
