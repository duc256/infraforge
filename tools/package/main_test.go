package main

import (
	"path"
	"slices"
	"strings"
	"testing"
)

func TestSourceDigestCoversOnlyWhatIsCompiled(t *testing.T) {
	digest := func(change string) string {
		var files []entry
		for _, name := range []string{"LICENSE", "README.md", "cmd/infraforge/main.go", "go.mod", "internal/a/a.go", "internal/a/a_test.go", "internal/a/testdata/x.json", "internals/x.go"} {
			data := "content"
			if name == change {
				data = "changed"
			}
			files = append(files, entry{name: name, data: []byte(data)})
		}
		return sourceDigest(files)
	}
	original := digest("")
	for name, matters := range map[string]bool{
		"LICENSE": false, "README.md": false, "internals/x.go": false,
		"cmd/infraforge/main.go": true, "go.mod": true, "internal/a/a.go": true, "internal/a/a_test.go": true, "internal/a/testdata/x.json": true,
	} {
		if changed := digest(name) != original; changed != matters {
			t.Errorf("changing %s: digest changed is %v, want %v", name, changed, matters)
		}
	}
}

// Everything the compiler reads from this module must be part of the digest.
func TestDigestIncludesEveryCompiledFile(t *testing.T) {
	const root = "../.."
	for _, target := range targets {
		out, err := run(root, buildEnv(target.goos, target.goarch), "go", "list", "-deps",
			"-f", `{{if .Module}}{{if .Module.Main}}{{$p := .ImportPath}}{{range .GoFiles}}{{$p}}/{{.}}{{"\n"}}{{end}}{{range .EmbedFiles}}{{$p}}/{{.}}{{"\n"}}{{end}}{{end}}{{end}}`,
			"./cmd/infraforge")
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for line := range strings.Lines(string(out)) {
			name := strings.TrimPrefix(strings.TrimSpace(line), "github.com/duc256/infraforge/")
			if name == "" {
				continue
			}
			count++
			if !slices.ContainsFunc(compiled, func(r string) bool { return covers(r, path.Clean(name)) }) {
				t.Errorf("%s/%s compiles %s, which the source digest ignores", target.goos, target.goarch, name)
			}
		}
		if count < 50 {
			t.Errorf("only %d compiled files found for %s", count, target.goos)
		}
	}
}
