// Package assets selects, identifies and extracts the source files from which
// Docker builds the reference service images.
package assets

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Dockerfile is the build definition's path inside the source.
const Dockerfile = "build/reference.Dockerfile"

// roots is the allowlist. It must match assets.go and .dockerignore.
var roots = []string{
	".dockerignore", "go.mod", "go.sum", Dockerfile,
	"cmd/catalog-api", "cmd/load-balancer",
	"internal/hostinfo", "internal/httpx", "internal/reference", "internal/telemetry",
}

type file struct {
	path string
	data []byte
}

// Source is a complete in-memory copy of the reference service source, so what
// is identified is exactly what is built.
type Source struct {
	files  []file
	digest string
}

// Load reads the allowlisted files, without tests, from src.
func Load(src fs.FS) (*Source, error) {
	s := &Source{}
	for _, root := range roots {
		err := fs.WalkDir(src, root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.HasSuffix(path, "_test.go") {
				return err
			}
			if !d.Type().IsRegular() {
				return fmt.Errorf("%s is not a regular file", path)
			}
			data, err := fs.ReadFile(src, path)
			s.files = append(s.files, file{path, data})
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("reference service source: %w", err)
		}
	}
	slices.SortFunc(s.files, func(a, b file) int { return strings.Compare(a.path, b.path) })
	h := sha256.New()
	for _, f := range s.files {
		fmt.Fprintf(h, "%x  %s\n", sha256.Sum256(f.data), f.path)
	}
	s.digest = hex.EncodeToString(h.Sum(nil))
	return s, nil
}

// Digest identifies the content: SHA-256 over the sorted "<sha256>  <path>" lines.
func (s *Source) Digest() string { return s.digest }

// Paths lists the files in order.
func (s *Source) Paths() []string {
	var out []string
	for _, f := range s.files {
		out = append(out, f.path)
	}
	return out
}

// Extract writes the files into dir, which must not exist yet. Nothing outside
// dir is touched and no existing file is ever replaced.
func (s *Source) Extract(dir string) error {
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	for _, f := range s.files {
		if !filepath.IsLocal(filepath.FromSlash(f.path)) {
			return fmt.Errorf("unsafe asset path %q", f.path)
		}
		target := filepath.Join(dir, filepath.FromSlash(f.path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		_, err = out.Write(f.data)
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
	}
	return nil
}
