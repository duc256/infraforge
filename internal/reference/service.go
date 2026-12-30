// Package reference holds the runtime shared by the trusted reference services.
package reference

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const (
	listenAddress = ":8080"
	readyURL      = "http://127.0.0.1:8080/readyz"
)

// Main dispatches the container's "healthcheck" subcommand or runs serve until
// SIGTERM. Images are built from scratch, so the binary is its own probe.
func Main(serve func(ctx context.Context) error) {
	log.SetFlags(log.LstdFlags | log.LUTC)
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		if err := probe(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx); err != nil {
		log.Fatal(err)
	}
}

func probe() error {
	client := http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get(readyURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("not ready: status %d", resp.StatusCode)
	}
	return nil
}

// ListenAndServe serves h with bounded timeouts until ctx is cancelled. The
// write timeout exceeds the contract's largest request timeout (30 s) and the
// idle timeout exceeds every client's, so servers never cause spurious failures.
func ListenAndServe(ctx context.Context, h http.Handler) error {
	srv := &http.Server{
		Addr: listenAddress, Handler: h,
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      40 * time.Second,
		IdleTimeout:       180 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}
