// Command autopilot finds jobs and prepares applications for approval.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
