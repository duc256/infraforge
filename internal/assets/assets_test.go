package assets

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/duc256/infraforge"
)

func load(t *testing.T) *Source {
	t.Helper()
	s, err := Load(infraforge.Reference)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The embedded source must be what a checkout would build, or a released
// executable would measure something other than the reviewed services.
func TestEmbeddedSourceEqualsCheckout(t *testing.T) {
	embedded := load(t)
	checkout, err := Load(os.DirFS("../.."))
	if err != nil {
		t.Fatal(err)
	}
	if embedded.Digest() != checkout.Digest() || len(embedded.Paths()) < 10 {
		t.Errorf("embedded %v\ncheckout %v", embedded.Paths(), checkout.Paths())
	}
	for _, p := range embedded.Paths() {
		if strings.HasSuffix(p, "_test.go") {
			t.Errorf("test file %s would be extracted", p)
		}
	}
}

// Every path that Docker is allowed to see must be shipped, and nothing else.
func TestAllowlistMatchesDockerignore(t *testing.T) {
	raw, err := os.ReadFile("../../.dockerignore")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".dockerignore", Dockerfile} // used by Docker, not copied into the image
	for _, line := range strings.Fields(string(raw)) {
		if p, ok := strings.CutPrefix(line, "!"); ok {
			want = append(want, p)
		}
	}
	got := slices.Clone(roots)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("roots %v, .dockerignore allows %v", got, want)
	}
}

func TestExtract(t *testing.T) {
	s := load(t)
	dir := filepath.Join(t.TempDir(), "with space", "context")
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.Extract(dir); err != nil {
		t.Fatal(err)
	}
	again, err := Load(os.DirFS(dir))
	if err != nil || again.Digest() != s.Digest() {
		t.Errorf("extracted content differs: %v", err)
	}
	if err := s.Extract(dir); err == nil {
		t.Error("extracted over an existing directory")
	}
}

func TestExtractRefusesEscapingPaths(t *testing.T) {
	parent := t.TempDir()
	s := &Source{files: []file{{"../escaped", []byte("x")}}}
	if err := s.Extract(filepath.Join(parent, "context")); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Errorf("got %v", err)
	}
	if _, err := os.Stat(filepath.Join(parent, "escaped")); err == nil {
		t.Error("wrote outside the directory")
	}
}

func TestLoadReportsMissingFiles(t *testing.T) {
	if _, err := Load(fstest.MapFS{"go.mod": {}}); err == nil {
		t.Error("incomplete source accepted")
	}
}
