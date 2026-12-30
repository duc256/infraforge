// Package benchmark is InfraForge's closed-loop HTTP load engine and its
// window-cohort-v1 metrics.
package benchmark

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/duc256/infraforge/internal/clock"
	"github.com/duc256/infraforge/internal/httpx"
)

// ErrAttemptLimit aborts a run that would exceed the request cap.
var ErrAttemptLimit = errors.New("request attempt limit reached; increase think_time_ms or reduce users/duration")

const (
	maxBodyBytes = 64 << 10
	// drainGrace is how long past the contract's drain bound the engine waits
	// before declaring itself broken.
	drainGrace = 5 * time.Second
)

// Config describes a closed workload.
type Config struct {
	BaseURL      string
	Users        int
	ProductCount int
	Seed         uint32
	ThinkTime    time.Duration
	Timeout      time.Duration
	Warmup       time.Duration
	Duration     time.Duration
	MaxAttempts  int
	OnPhase      func(string) // optional; called at warmup, measure and drain; must not block
}

// Run generates the workload and returns every finished attempt. On
// cancellation or abort it returns an error and no attempts, so partial data
// cannot be mistaken for a complete measurement.
func Run(ctx context.Context, cfg Config) ([]Attempt, error) {
	transport := &http.Transport{
		// Proxy is deliberately unset: traffic must stay on loopback. Dialing is
		// bounded by each request's own timeout, so it needs no separate limit.
		MaxIdleConns:        cfg.Users,
		MaxIdleConnsPerHost: cfg.Users,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  true,
	}
	defer transport.CloseIdleConnections()

	ctx, abort := context.WithCancelCause(ctx)
	defer abort(nil)

	e := &engine{cfg: cfg, rt: httpx.NoRetry{Base: transport}, abort: abort, end: cfg.Warmup + cfg.Duration}
	perUser := make([][]Attempt, cfg.Users)
	start := make(chan struct{})
	var users sync.WaitGroup
	for u := range cfg.Users {
		users.Go(func() {
			<-start
			perUser[u] = e.user(ctx, u)
		})
	}
	e.watch = clock.Start()
	close(start)

	finished := make(chan struct{})
	go func() { users.Wait(); close(finished) }()
	e.supervise(ctx, finished)

	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	return slices.Concat(perUser...), nil
}

type engine struct {
	cfg      Config
	rt       http.RoundTripper
	abort    context.CancelCauseFunc
	watch    clock.Stopwatch
	end      time.Duration
	attempts atomic.Int64
}

// supervise announces phases and enforces the drain bound. It returns only
// after every user goroutine has exited.
func (e *engine) supervise(ctx context.Context, finished <-chan struct{}) {
	type step struct {
		at time.Duration
		do func()
	}
	phase := func(name string) func() {
		return func() {
			if e.cfg.OnPhase != nil {
				e.cfg.OnPhase(name)
			}
		}
	}
	var steps []step
	if e.cfg.Warmup > 0 {
		steps = append(steps, step{0, phase("warmup")})
	}
	steps = append(steps,
		step{e.cfg.Warmup, phase("measure")},
		step{e.end, phase("drain")},
		step{e.end + e.cfg.Timeout + drainGrace, func() {
			e.abort(errors.New("outstanding requests did not drain within the request timeout"))
		}})
	for _, s := range steps {
		// Users may stop before the window closes, when their next request would
		// start after it. The window is still observed to its end.
		usersDone := finished
		if s.at <= e.end {
			usersDone = nil
		}
		select {
		case <-time.After(s.at - e.watch.Elapsed()):
			s.do()
		case <-usersDone:
			return
		case <-ctx.Done():
			<-finished
			return
		}
	}
	<-finished
}

// user runs one closed-loop virtual user: request, think, repeat.
func (e *engine) user(ctx context.Context, index int) []Attempt {
	products := NewProductStream(e.cfg.Seed, index, e.cfg.ProductCount)
	think := time.NewTimer(0)
	<-think.C
	defer think.Stop()
	var out []Attempt
	for ctx.Err() == nil {
		if e.watch.Elapsed() >= e.end {
			return out
		}
		if e.attempts.Add(1) > int64(e.cfg.MaxAttempts) {
			e.abort(ErrAttemptLimit)
			return nil
		}
		a, admitted := e.request(ctx, products.Next())
		if !admitted {
			return out
		}
		out = append(out, a)
		if e.cfg.ThinkTime == 0 {
			continue
		}
		if e.watch.Elapsed()+e.cfg.ThinkTime >= e.end {
			return out // the next start would fall after admission closes
		}
		think.Reset(e.cfg.ThinkTime)
		select {
		case <-think.C:
		case <-ctx.Done():
			return nil
		}
	}
	return nil
}

// request issues one attempt. It reports false if admission closed first.
func (e *engine) request(ctx context.Context, productID int) (Attempt, bool) {
	ctx, cancel := context.WithTimeout(ctx, e.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.cfg.BaseURL+"/products/"+strconv.Itoa(productID), nil)
	if err != nil {
		e.abort(fmt.Errorf("build request: %w", err))
		return Attempt{}, false
	}
	a := Attempt{Start: e.watch.Elapsed()}
	if a.Start >= e.end {
		return Attempt{}, false
	}
	status, body, err := e.exchange(req)
	a.End = e.watch.Elapsed()
	a.Outcome = classify(a.End-a.Start, e.cfg.Timeout, status, body, productID, err)
	return a, true
}

// exchange performs the request without redirects or retries and reads a
// bounded body.
func (e *engine) exchange(req *http.Request) (int, []byte, error) {
	resp, err := e.rt.RoundTrip(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err == nil && len(body) > maxBodyBytes {
		err = errors.New("response body too large")
	}
	return resp.StatusCode, body, err
}

func classify(elapsed, timeout time.Duration, status int, body []byte, wantID int, err error) Outcome {
	// The deadline wins ties, even over a response that arrived.
	if elapsed >= timeout || errors.Is(err, context.DeadlineExceeded) {
		return TimedOut
	}
	if err != nil || status != http.StatusOK {
		return Failed
	}
	var product struct {
		ID *int `json:"id"`
	}
	if json.Unmarshal(body, &product) != nil || product.ID == nil || *product.ID != wantID {
		return Failed
	}
	return Succeeded
}
