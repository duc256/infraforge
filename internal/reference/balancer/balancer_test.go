package balancer

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/duc256/infraforge/internal/telemetry"
)

func backend(t *testing.T, h http.HandlerFunc) *url.URL {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	u, _ := url.Parse(s.URL)
	return u
}

func front(t *testing.T, upstreams ...*url.URL) string {
	t.Helper()
	h, err := Handler(upstreams)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestStrictRotation(t *testing.T) {
	var ups []*url.URL
	for i := range 3 {
		ups = append(ups, backend(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, i, r.URL.Path) }))
	}
	base := front(t, ups...)
	for i := range 9 {
		if _, body := get(t, base+"/products/5"); body != fmt.Sprint(i%3, "/products/5") {
			t.Errorf("request %d went to %q", i, body)
		}
	}
}

func TestFailuresAreNotRetried(t *testing.T) {
	var healthy atomic.Int64
	dead := backend(t, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	ok := backend(t, func(http.ResponseWriter, *http.Request) { healthy.Add(1) })
	base := front(t, dead, ok)
	if code, _ := get(t, base+"/products/1"); code != http.StatusBadGateway || healthy.Load() != 0 {
		t.Errorf("status %d, healthy upstream saw %d requests", code, healthy.Load())
	}
}

func TestReadinessNeedsEveryUpstreamAndPathsAreLimited(t *testing.T) {
	ok := backend(t, func(w http.ResponseWriter, r *http.Request) {})
	bad := backend(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) })
	if code, _ := get(t, front(t, ok, ok)+"/readyz"); code != 200 {
		t.Errorf("all ready: %d", code)
	}
	if code, _ := get(t, front(t, ok, bad)+"/readyz"); code != 503 {
		t.Errorf("one not ready: %d", code)
	}
	if code, _ := get(t, front(t, ok)+"/admin"); code != 404 {
		t.Errorf("unexpected path: %d", code)
	}
	if _, err := Handler(nil); err == nil {
		t.Error("empty upstream list accepted")
	}
}

func TestTelemetryCountsForwardingAndMarksMissingReplicas(t *testing.T) {
	up := backend(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == telemetry.Path {
			json.NewEncoder(w).Encode(telemetry.API{Requests: 7})
		}
	})
	up.Host = "127.0.0.1:" + up.Port()
	silent := backend(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) })
	silent.Host = "localhost:" + silent.Port()
	base := front(t, up, silent)
	for range 5 {
		get(t, base+"/products/1")
	}
	get(t, base+"/readyz")
	_, body := get(t, base+telemetry.Path)
	var s telemetry.Stack
	if err := json.Unmarshal([]byte(body), &s); err != nil {
		t.Fatal(err)
	}
	if s.Forwarded["127.0.0.1"] != 3 || s.Forwarded["localhost"] != 2 {
		t.Errorf("forwarded %v", s.Forwarded)
	}
	if s.APIs["127.0.0.1"] == nil || s.APIs["127.0.0.1"].Requests != 7 || s.APIs["localhost"] != nil {
		t.Errorf("replicas %v", s.APIs)
	}
	if s.Handler.Count != 5 || s.Readiness != 1 || s.Snapshots != 1 || s.At.IsZero() || s.CPUNS == nil {
		t.Errorf("non-workload activity %+v", s)
	}
}
