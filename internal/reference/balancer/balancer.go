// Package balancer implements the round-robin reference load balancer.
package balancer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/duc256/infraforge/internal/httpx"
	"github.com/duc256/infraforge/internal/telemetry"
)

// Handler distributes GET /products/{id} over a fixed upstream list in strict
// rotation. It never retries: an upstream failure becomes 502.
func Handler(upstreams []*url.URL) (http.Handler, error) {
	if len(upstreams) == 0 {
		return nil, errors.New("at least one upstream is required")
	}
	transport := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		MaxIdleConns:          0, // bounded per host below
		MaxIdleConnsPerHost:   1024,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 35 * time.Second,
		DisableCompression:    true,
	}
	var next atomic.Uint64
	forwarded := make([]atomic.Uint64, len(upstreams))
	proxy := &httputil.ReverseProxy{
		Transport: httpx.NoRetry{Base: transport},
		Rewrite: func(r *httputil.ProxyRequest) {
			i := (next.Add(1) - 1) % uint64(len(upstreams))
			forwarded[i].Add(1)
			r.SetURL(upstreams[i])
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil { // client timeouts are expected under load
				log.Printf("upstream failed: %v", err)
			}
			w.WriteHeader(http.StatusBadGateway)
		},
	}
	probe := &http.Client{Transport: transport}
	mux := http.NewServeMux()
	var handler telemetry.Durations
	var readiness, snapshots atomic.Uint64
	mux.HandleFunc("GET /products/{id}", func(w http.ResponseWriter, r *http.Request) {
		began := time.Now()
		defer func() { handler.Observe(time.Since(began)) }()
		proxy.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		readiness.Add(1)
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		for _, u := range upstreams {
			if !ready(ctx, probe, u) {
				http.Error(w, "upstream not ready", http.StatusServiceUnavailable)
				return
			}
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET "+telemetry.Path, func(w http.ResponseWriter, r *http.Request) {
		s := telemetry.Stack{Forwarded: map[string]uint64{}, APIs: map[string]*telemetry.API{}}
		stats := make([]*telemetry.API, len(upstreams))
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		var wg sync.WaitGroup
		for i, u := range upstreams {
			wg.Go(func() { stats[i] = apiStats(ctx, probe, u) })
		}
		wg.Wait()
		for i, u := range upstreams {
			s.Forwarded[u.Hostname()], s.APIs[u.Hostname()] = forwarded[i].Load(), stats[i]
		}
		s.Handler = handler.Snapshot()
		s.Overhead = telemetry.Overhead{Readiness: readiness.Load(), Snapshots: snapshots.Add(1)}
		s.Process = telemetry.ReadProcess()
		json.NewEncoder(w).Encode(s)
	})
	return mux, nil
}

// apiStats returns nil when the replica does not answer in time.
func apiStats(ctx context.Context, c *http.Client, upstream *url.URL) *telemetry.API {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, upstream.JoinPath(telemetry.Path).String(), nil)
	if err != nil {
		return nil
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var s telemetry.API
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&s) != nil {
		return nil
	}
	return &s
}

func ready(ctx context.Context, c *http.Client, upstream *url.URL) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, upstream.JoinPath("readyz").String(), nil)
	if err != nil {
		return false
	}
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
