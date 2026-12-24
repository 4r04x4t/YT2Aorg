//go:build windows

package main

import (
	"context"
	"fmt"
	"os"

	"golang.org/x/sys/windows/svc"
)

const windowsServiceName = "YT2Aorg"

func runPlatform() int {
	isService, err := svc.IsWindowsService()
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "detect Windows service:", err)
		return 1
	}
	if !isService {
		return run()
	}
	if err := svc.Run(windowsServiceName, windowsService{}); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "run Windows service:", err)
		return 1
	}
	return 0
}

type windowsService struct{}

func (windowsService) Execute(
	args []string,
	changes <-chan svc.ChangeRequest,
	status chan<- svc.Status,
) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending, WaitHint: 30_000}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	cliArgs := []string{"serve"}
	if len(args) > 1 {
		cliArgs = append(cliArgs, args[1:]...)
	}
	go func() { done <- execute(ctx, cliArgs) }()
	status <- svc.Status{
		State:   svc.Running,
		Accepts: svc.AcceptStop | svc.AcceptShutdown,
	}
	for {
		select {
		case change := <-changes:
			switch change.Cmd {
			case svc.Interrogate:
				status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending, WaitHint: 120_000}
				cancel()
				code := <-done
				status <- svc.Status{State: svc.Stopped}
				return code != 0, uint32(code)
			}
		case code := <-done:
			status <- svc.Status{State: svc.Stopped}
			return code != 0, uint32(code)
		}
	}
}
