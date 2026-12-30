package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/duc256/infraforge/internal/telemetry"
)

type fakeStore struct{ err error }

func (f fakeStore) Product(_ context.Context, id int) (Product, Timing, error) {
	timing := Timing{Acquire: time.Millisecond, Query: 2 * time.Millisecond}
	if id > 10 {
		return Product{}, timing, ErrNotFound
	}
	if f.err != nil {
		timing.Query = -1
	}
	return Product{ID: id, Name: "Product-7", PriceCents: 100}, timing, f.err
}

func (f fakeStore) PoolStats() (uint64, uint64) { return 3, 4 }

func TestTelemetryCountsOnlyProductRequests(t *testing.T) {
	for _, tc := range []struct {
		store             Store
		failures, queries uint64
	}{{fakeStore{}, 0, 2}, {fakeStore{errors.New("down")}, 2, 0}} {
		h := Handler(tc.store, 10)
		for _, path := range []string{"/products/7", "/products/8", "/readyz", "/products/abc"} {
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", path, nil))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", telemetry.Path, nil))
		var got telemetry.API
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Requests != 2 || got.Failures != tc.failures || got.Acquire.Count != 2 || got.Query.Count != tc.queries || got.EmptyAcquires != 3 {
			t.Errorf("got %+v", got)
		}
		if got.Handler.Count != 2 || got.Pings != 4 || got.Readiness != 1 || got.Snapshots != 1 || got.At.IsZero() || got.CPUNS == nil {
			t.Errorf("non-workload activity %+v", got)
		}
	}
}

func TestHandler(t *testing.T) {
	down := fakeStore{errors.New("down")}
	for _, tc := range []struct {
		store Store
		path  string
		code  int
		body  string
	}{
		{fakeStore{}, "/products/7", 200, `{"id":7,"name":"Product-7","price_cents":100}`},
		{fakeStore{}, "/products/11", 404, ""},
		{fakeStore{}, "/products/0", 400, ""},
		{fakeStore{}, "/products/abc", 400, ""},
		{down, "/products/7", 503, ""},
		{fakeStore{}, "/readyz", 200, ""},
		{down, "/readyz", 503, ""},
	} {
		w := httptest.NewRecorder()
		Handler(tc.store, 10).ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.body) {
			t.Errorf("%s: got %d %q, want %d %q", tc.path, w.Code, w.Body, tc.code, tc.body)
		}
	}
	// Ready only once the last seeded product exists.
	w := httptest.NewRecorder()
	Handler(fakeStore{}, 11).ServeHTTP(w, httptest.NewRequest("GET", "/readyz", nil))
	if w.Code != 503 {
		t.Errorf("incomplete seed reported ready: %d", w.Code)
	}
}
