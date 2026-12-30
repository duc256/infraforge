// Package catalog implements the catalog-api-v1 reference application.
package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/duc256/infraforge/internal/telemetry"
)

// ErrNotFound reports an ID outside the dataset.
var ErrNotFound = errors.New("product not found")

type Product struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	PriceCents int    `json:"price_cents"`
}

// Timing separates waiting for a pooled connection from running the query. A
// phase that was not completed is negative.
type Timing struct{ Acquire, Query time.Duration }

// Store reads products; the production implementation is PostgreSQL.
type Store interface {
	Product(ctx context.Context, id int) (Product, Timing, error)
	// PoolStats returns the pool's cumulative counts of waits for a connection
	// and of liveness pings.
	PoolStats() (emptyAcquires, pings uint64)
}

// Handler serves GET /products/{id} and /readyz. Readiness reads the last
// seeded product, proving that the database is reachable and fully seeded.
//
// Only product requests are counted in the telemetry, so readiness probes do
// not distort it.
func Handler(store Store, productCount int) http.Handler {
	var requests, failures, readiness, snapshots atomic.Uint64
	var acquire, query, handler telemetry.Durations
	mux := http.NewServeMux()
	mux.HandleFunc("GET /products/{id}", func(w http.ResponseWriter, r *http.Request) {
		began := time.Now()
		id, err := strconv.Atoi(r.PathValue("id"))
		if err != nil || id < 1 {
			http.Error(w, "invalid product id", http.StatusBadRequest)
			return
		}
		defer func() { handler.Observe(time.Since(began)) }()
		p, timing, err := store.Product(r.Context(), id)
		if timing.Acquire >= 0 {
			acquire.Observe(timing.Acquire)
		}
		if timing.Query >= 0 {
			query.Observe(timing.Query)
		}
		requests.Add(1)
		switch {
		case errors.Is(err, ErrNotFound):
			http.Error(w, "product not found", http.StatusNotFound)
			return
		case err != nil:
			failures.Add(1)
			if r.Context().Err() == nil {
				log.Printf("product query failed: %v", err)
			}
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(p); err != nil && r.Context().Err() == nil {
			log.Printf("write response: %v", err)
		}
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		readiness.Add(1)
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if _, _, err := store.Product(ctx, productCount); err != nil {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET "+telemetry.Path, func(w http.ResponseWriter, r *http.Request) {
		empty, pings := store.PoolStats()
		json.NewEncoder(w).Encode(telemetry.API{
			Requests: requests.Load(), Failures: failures.Load(),
			Acquire: acquire.Snapshot(), EmptyAcquires: empty, Query: query.Snapshot(), Handler: handler.Snapshot(), Pings: pings,
			Overhead: telemetry.Overhead{Readiness: readiness.Load(), Snapshots: snapshots.Add(1)}, Process: telemetry.ReadProcess(),
		})
	})
	return mux
}
