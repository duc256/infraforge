package docker

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSanitizedEnv(t *testing.T) {
	got := sanitizedEnv([]string{
		"PATH=x", "COMPOSE_FILE=evil.yaml", "compose_project_name=other", "COMPOSE_PROFILES=x",
		"DOCKER_DEFAULT_PLATFORM=linux/arm64", "INFRAFORGE_DB_PASSWORD=known", "DOCKER_HOST=npipe:////./pipe/x",
	})
	if want := []string{"PATH=x", "DOCKER_HOST=npipe:////./pipe/x"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestSupportedCompose(t *testing.T) {
	for v, want := range map[string]bool{
		"5.8.1": true, "2.24.0": true, "2.30.3-desktop.1": true, "2.23.9": false, "1.29.2": false, "dev": false, "": false,
	} {
		if supportedCompose(v) != want {
			t.Errorf("supportedCompose(%q) != %v", v, want)
		}
	}
}

func TestTailKeepsTheEnd(t *testing.T) {
	w := &tail{max: 5}
	for _, s := range []string{"abc", "def", "g"} {
		w.Write([]byte(s))
	}
	if string(w.buf) != "cdefg" || !w.dropped {
		t.Errorf("got %q dropped=%v", w.buf, w.dropped)
	}
}

func TestRedactRemovesBothPasswords(t *testing.T) {
	r, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.redact("a " + r.password + " b " + r.appSecret); got != "a [redacted] b [redacted]" || r.password == r.appSecret {
		t.Errorf("got %q", got)
	}
}

// fakeEngine serves canned stats in place of the Docker Engine API.
func fakeEngine(t *testing.T, body string) *Runtime {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1.41/containers/abc/stats" || r.URL.Query().Get("one-shot") != "true" {
			t.Errorf("unexpected engine request %s", r.URL)
		}
		io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	r, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	r.engineOnce.Do(func() {
		r.engine = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "tcp", s.Listener.Addr().String())
		}}}
	})
	return r
}

func TestContainerStats(t *testing.T) {
	const good = `{"id":"abc","read":"2026-12-30T00:00:00Z","cpu_stats":{"cpu_usage":{"total_usage":5000000},
		"throttling_data":{"periods":9,"throttled_periods":4,"throttled_time":7000}},"memory_stats":{"usage":300,"stats":{"inactive_file":100}}}`
	s, err := fakeEngine(t, good).ContainerStats(t.Context(), "abc")
	if err != nil || s.CPU != 5*time.Millisecond || s.Periods != 9 || s.ThrottledPeriods != 4 || s.Throttled != 7*time.Microsecond || s.Memory != 200 {
		t.Errorf("%+v, %v", s, err)
	}
	// Docker 28 leaves the ID out of one-shot answers.
	if got, err := fakeEngine(t, strings.Replace(good, `"id":"abc",`, "", 1)).ContainerStats(t.Context(), "abc"); err != nil || got != s {
		t.Errorf("answer without an ID: %+v, %v", got, err)
	}
	for name, body := range map[string]string{
		"different container": strings.Replace(good, `"abc"`, `"xyz"`, 1),
		"stopped container":   `{"id":"abc","read":"0001-01-01T00:00:00Z"}`,
		"not JSON":            `oops`,
	} {
		if s, err := fakeEngine(t, body).ContainerStats(t.Context(), "abc"); err == nil {
			t.Errorf("%s: accepted %+v", name, s)
		}
	}
}

func TestListRequiresProject(t *testing.T) {
	r, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.list(t.Context(), "container", ""); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Errorf("got %v", err)
	}
}

func TestExplain(t *testing.T) {
	cause := errors.New("daemon: all predefined address pools have been fully subnetted")
	if err := explain(cause); !errors.Is(err, cause) || !strings.Contains(err.Error(), "docker network ls") {
		t.Errorf("got %v", err)
	}
	if other := errors.New("other"); explain(other) != other || explain(nil) != nil {
		t.Error("unrelated results changed")
	}
}

func TestProgressIsNotPartOfTheError(t *testing.T) {
	in := " Network x_edge Creating \n Container x-db-1 Started \n Container x-db-1 Error dependency db failed to start\ndependency failed to start: x\n"
	want := " Container x-db-1 Error dependency db failed to start\ndependency failed to start: x\n"
	if got := progressLine.ReplaceAllString(in, ""); got != want {
		t.Errorf("got %q", got)
	}
}
