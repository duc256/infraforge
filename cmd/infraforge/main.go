// Command infraforge compiles, runs and measures local architecture experiments.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/duc256/infraforge/internal/cli"
)

func main() {
	// Signals stay captured for the whole process, so a second Ctrl+C cannot
	// interrupt cleanup. On Windows, closing the console arrives as SIGTERM.
	stops := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) { // keep "nohup infraforge ..." working
		stops = append(stops, syscall.SIGHUP)
	}
	// On Unix, writing to a closed pipe (as in "infraforge run x.json | head")
	// would otherwise kill the process and abandon its containers.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)

	ctx, stop := signal.NotifyContext(context.Background(), stops...)
	code := cli.Main(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
