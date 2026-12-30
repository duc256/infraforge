package benchmark

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

func echo(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintf(w, `{"id":%s}`, strings.TrimPrefix(r.URL.Path, "/products/"))
}

func config(url string) Config {
	return Config{
		BaseURL: url, Users: 4, ProductCount: 1000, Seed: 42, ThinkTime: 5 * ms, Timeout: 200 * ms,
		Warmup: 100 * ms, Duration: 300 * ms, MaxAttempts: 100_000,
	}
}

func TestClassify(t *testing.T) {
	good := []byte(`{"id":7}`)
	for name, tc := range map[string]struct {
		elapsed time.Duration
		status  int
		body    []byte
		err     error
		want    Outcome
	}{
		"success":             {99 * ms, 200, good, nil, Succeeded},
		"tie goes to timeout": {100 * ms, 200, good, nil, TimedOut},
		"late failure":        {150 * ms, 500, nil, nil, TimedOut},
		"context deadline":    {99 * ms, 0, nil, context.DeadlineExceeded, TimedOut},
		"connection error":    {5 * ms, 0, nil, errors.New("refused"), Failed},
		"wrong status":        {5 * ms, 201, good, nil, Failed},
		"wrong product":       {5 * ms, 200, []byte(`{"id":8}`), nil, Failed},
		"missing id":          {5 * ms, 200, []byte(`{}`), nil, Failed},
		"not JSON":            {5 * ms, 200, []byte(`<html>`), nil, Failed},
	} {
		if got := classify(tc.elapsed, 100*ms, tc.status, tc.body, 7, tc.err); got != tc.want {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

func TestRunClosedLoop(t *testing.T) {
	var active, peak, served atomic.Int64
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		defer active.Add(-1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		served.Add(1)
		time.Sleep(2 * ms)
		echo(w, r)
	})
	var mu sync.Mutex
	var phases []string
	cfg := config(url)
	cfg.OnPhase = func(p string) { mu.Lock(); phases = append(phases, p); mu.Unlock() }
	attempts, err := Run(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(attempts)) != served.Load() {
		t.Errorf("%d attempts recorded but %d served", len(attempts), served.Load())
	}
	if peak.Load() > int64(cfg.Users) {
		t.Errorf("%d concurrent requests for %d users", peak.Load(), cfg.Users)
	}
	for _, a := range attempts {
		if a.Start < 0 || a.Start >= cfg.Warmup+cfg.Duration || a.End < a.Start || a.Outcome != Succeeded {
			t.Fatalf("bad attempt %+v", a)
		}
	}
	c, _ := Aggregate(attempts, cfg.Warmup, cfg.Duration)
	if c.Successful == 0 || c.Attempted != c.Successful {
		t.Errorf("counts %+v", c)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(phases, []string{"warmup", "measure", "drain"}) {
		t.Errorf("phases %v", phases)
	}
}

func TestRunDrainsAndTimesOut(t *testing.T) {
	url := serve(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	cfg := config(url)
	began := time.Now()
	attempts, err := Run(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if limit := cfg.Warmup + cfg.Duration + cfg.Timeout + time.Second; time.Since(began) > limit {
		t.Errorf("drain took too long: %v", time.Since(began))
	}
	c, m := Aggregate(attempts, cfg.Warmup, cfg.Duration)
	if c.Attempted == 0 || c.Timeouts != c.Attempted || c.Successful != 0 || m.P50LatencyMS != nil {
		t.Errorf("counts %+v", c)
	}
}

func TestRunDoesNotFollowRedirects(t *testing.T) {
	var hits atomic.Int64
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "/products/1", http.StatusFound)
	})
	attempts, err := Run(t.Context(), config(url))
	if err != nil || int64(len(attempts)) != hits.Load() || attempts[0].Outcome != Failed {
		t.Errorf("attempts %d, hits %d, err %v", len(attempts), hits.Load(), err)
	}
}

func TestRunStopsAtAttemptLimit(t *testing.T) {
	cfg := config(serve(t, echo))
	cfg.ThinkTime, cfg.MaxAttempts = 0, 50
	attempts, err := Run(t.Context(), cfg)
	if !errors.Is(err, ErrAttemptLimit) || attempts != nil {
		t.Errorf("got %d attempts, err %v", len(attempts), err)
	}
}

func TestCancelReturnsPromptlyWithoutLeaks(t *testing.T) {
	url := serve(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(t.Context())
	cfg := config(url)
	cfg.Users, cfg.Timeout, cfg.Duration = 50, 30*time.Second, 60*time.Second
	time.AfterFunc(100*ms, cancel)
	began := time.Now()
	attempts, err := Run(ctx, cfg)
	if !errors.Is(err, context.Canceled) || attempts != nil {
		t.Errorf("got %d attempts, err %v", len(attempts), err)
	}
	if time.Since(began) > 3*time.Second {
		t.Errorf("cancellation took %v", time.Since(began))
	}
	for deadline := time.Now().Add(5 * time.Second); runtime.NumGoroutine() > before+5; {
		if time.Now().After(deadline) {
			t.Fatalf("goroutines leaked: %d before, %d after", before, runtime.NumGoroutine())
		}
		time.Sleep(10 * ms)
	}
}

func TestRunObservesTheWholeWindow(t *testing.T) {
	cfg := config(serve(t, echo))
	cfg.ThinkTime = time.Minute // every user stops after its first request
	began := time.Now()
	attempts, err := Run(t.Context(), cfg)
	if err != nil || len(attempts) != cfg.Users {
		t.Fatalf("%d attempts, %v", len(attempts), err)
	}
	if got := time.Since(began); got < cfg.Warmup+cfg.Duration {
		t.Errorf("returned after %v, before the window closed", got)
	}
}
