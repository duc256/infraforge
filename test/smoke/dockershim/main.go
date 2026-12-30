// Command dockershim stands in for the Docker CLI in tests. It passes every call
// to the real CLI, except while the file named by DOCKERSHIM_BROKEN exists: then
// it fails as if the engine were gone. The real engine is never disturbed.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
)

func main() {
	if _, err := os.Stat(os.Getenv("DOCKERSHIM_BROKEN")); err == nil {
		fmt.Fprintln(os.Stderr, "Cannot connect to the Docker daemon (simulated by dockershim)")
		os.Exit(1)
	}
	signal.Notify(make(chan os.Signal, 8), os.Interrupt) // the real CLI decides how to stop
	cmd := exec.Command(os.Getenv("DOCKERSHIM_REAL"), os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		os.Exit(max(exit.ExitCode(), 1))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
