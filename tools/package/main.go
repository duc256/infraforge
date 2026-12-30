// Command package builds the distribution archives.
//
//	go run ./tools/package [-out dist]
//	go run ./tools/package -notices
//
// In a Git checkout it uses the committed files, in an extracted source archive
// the files on disk. Only files listed in packaging/public-source.txt are used.
// The same files and Go version give the same bytes. It never publishes anything.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/duc256/infraforge/internal/assets"
	"github.com/duc256/infraforge/internal/cli"
)

type target struct{ goos, goarch, executable, status string }

var targets = []target{
	{"windows", "amd64", "infraforge.exe", "primary tested platform: Windows 11 with Docker Desktop"},
	{"linux", "amd64", "infraforge", "experimental: cross-compiled and tested only in a containerized Linux environment"},
}

// archiveTime is every packaged file's time. A fixed value keeps archives
// reproducible without Git. Update it together with the version.
var archiveTime = time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)

const (
	listFile    = "packaging/public-source.txt"
	noticesFile = "THIRD-PARTY-NOTICES.txt"
	placeholder = "[COPYRIGHT HOLDER"
)

// compiled lists the paths whose files determine the executable. Tests count too:
// go:embed includes those next to the services.
var compiled = []string{".dockerignore", "assets.go", "build", "cmd", "contracts", "go.mod", "go.sum", "internal"}

type entry struct {
	name string
	data []byte
	mode os.FileMode
}

func main() {
	out := flag.String("out", "dist", "directory for the archives")
	update := flag.Bool("notices", false, "only rewrite "+noticesFile)
	flag.Parse()
	var err error
	if *update {
		var text []byte
		if text, err = notices("."); err == nil {
			err = os.WriteFile(noticesFile, text, 0o644)
		}
	} else {
		err = pack(*out)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// run returns a command's standard output.
func run(dir string, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env = dir, append(os.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w\n%s", name, args[0], err, &stderr)
	}
	return b, nil
}

func buildEnv(goos, goarch string) []string {
	return []string{"GOOS=" + goos, "GOARCH=" + goarch, "GOAMD64=v1", "CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off", "GOEXPERIMENT="}
}

func covers(root, file string) bool { return file == root || strings.HasPrefix(file, root+"/") }

// publicSource reads the listed files, and nothing else.
func publicSource() ([]entry, string, error) {
	read, origin := os.ReadFile, "files on disk"
	_, err := os.Stat(".git")
	inGit := err == nil
	if inGit {
		read = func(name string) ([]byte, error) { return run(".", nil, "git", "cat-file", "blob", "HEAD:"+name) }
		head, err := run(".", nil, "git", "rev-parse", "HEAD")
		if err != nil {
			return nil, "", err
		}
		status, err := run(".", nil, "git", "status", "--porcelain", "--untracked-files=no")
		if err != nil {
			return nil, "", err
		}
		origin = "committed files of " + strings.TrimSpace(string(head))
		if len(status) > 0 {
			origin += "; UNCOMMITTED CHANGES ARE NOT INCLUDED"
		}
	}
	list, err := read(listFile)
	if err != nil {
		return nil, "", err
	}
	var files []entry
	listed := map[string]bool{}
	folders := map[string]bool{}
	for line := range strings.Lines(string(list)) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !filepath.IsLocal(line) || path.Clean(line) != line || listed[line] {
			return nil, "", fmt.Errorf("%s: bad or repeated entry %q", listFile, line)
		}
		data, err := read(line)
		if err != nil {
			return nil, "", fmt.Errorf("%s lists %s: %w", listFile, line, err)
		}
		listed[line] = true
		if top, _, nested := strings.Cut(line, "/"); nested {
			folders[top] = true
		}
		files = append(files, entry{line, data, 0o644})
	}
	if inGit {
		// A new file next to public ones must be a decision, not an oversight.
		tracked, err := run(".", nil, "git", "ls-tree", "-r", "--name-only", "-z", "HEAD")
		if err != nil {
			return nil, "", err
		}
		for name := range strings.SplitSeq(string(tracked), "\x00") {
			if top, _, nested := strings.Cut(name, "/"); nested && folders[top] && !listed[name] {
				return nil, "", fmt.Errorf("%s is committed but not listed in %s", name, listFile)
			}
		}
	}
	slices.SortFunc(files, func(a, b entry) int { return strings.Compare(a.name, b.name) })
	return files, origin, nil
}

func find(files []entry, name string) ([]byte, error) {
	for _, f := range files {
		if f.name == name {
			return f.data, nil
		}
	}
	return nil, fmt.Errorf("%s is not listed in %s", name, listFile)
}

func pack(out string) error {
	files, origin, err := publicSource()
	if err != nil {
		return err
	}
	for _, name := range []string{"README.md", "RELEASE-NOTES.md", "packaging/README.md"} {
		data, err := find(files, name)
		if err != nil {
			return err
		}
		if !bytes.Contains(data, []byte(cli.Version)) {
			return fmt.Errorf("%s does not mention version %s", name, cli.Version)
		}
	}
	license, err := find(files, "LICENSE")
	if err != nil {
		return err
	}

	// Build from a copy that holds only the public files.
	tmp, err := os.MkdirTemp("", "infraforge-package-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	src := filepath.Join(tmp, "src")
	for _, f := range files {
		target := filepath.Join(src, filepath.FromSlash(f.name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, f.data, 0o644); err != nil {
			return err
		}
	}
	text, err := notices(src)
	if err != nil {
		return err
	}
	if have, err := find(files, noticesFile); err != nil {
		return err
	} else if !bytes.Equal(have, text) {
		return fmt.Errorf("%s is out of date; run: go run ./tools/package -notices", noticesFile)
	}

	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	var sums, manifest strings.Builder
	fmt.Fprintf(&manifest, "InfraForge %s: SHA-256 of every file in every archive.\n", cli.Version)
	write := func(name, folder string, entries []entry, archive []byte) error {
		fmt.Fprintf(&sums, "%s  %s\n", hash(archive), name)
		fmt.Fprintf(&manifest, "\n== %s, %d files, in folder %s\n%s", name, len(entries), folder, checksums(entries))
		return os.WriteFile(filepath.Join(out, name), archive, 0o644)
	}
	for _, t := range targets {
		entries, err := stage(src, tmp, t, files)
		if err != nil {
			return fmt.Errorf("%s/%s: %w", t.goos, t.goarch, err)
		}
		folder := fmt.Sprintf("infraforge-%s-%s-%s", cli.Version, t.goos, t.goarch)
		name, archiver := folder+".zip", zipped
		if t.goos != "windows" {
			name, archiver = folder+".tar.gz", tarred
		}
		archive, err := archiver(folder, entries)
		if err != nil {
			return err
		}
		if err := write(name, folder, entries, archive); err != nil {
			return err
		}
	}
	folder := "infraforge-" + cli.Version
	archive, err := zipped(folder, files)
	if err != nil {
		return err
	}
	if err := write(folder+"-source.zip", folder, files, archive); err != nil {
		return err
	}
	manifestName := folder + "-manifest.txt"
	if err := os.WriteFile(filepath.Join(out, manifestName), []byte(manifest.String()), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(&sums, "%s  %s\n", hash([]byte(manifest.String())), manifestName)
	if err := os.WriteFile(filepath.Join(out, "SHA256SUMS.txt"), []byte(sums.String()), 0o644); err != nil {
		return err
	}
	fmt.Printf("built from %s\n%s", origin, &sums)
	if bytes.Contains(license, []byte(placeholder)) {
		fmt.Println("DO NOT PUBLISH: LICENSE does not name the copyright holder yet")
	}
	return nil
}

func hash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func checksums(entries []entry) string {
	var b strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&b, "%s  %s\n", hash(e.data), e.name)
	}
	return b.String()
}

// sourceDigest identifies everything that determines the executable besides the
// Go toolchain: SHA-256 over the sorted "<sha256>  <path>" lines.
func sourceDigest(files []entry) string {
	var used []entry
	for _, f := range files {
		if slices.ContainsFunc(compiled, func(root string) bool { return covers(root, f.name) }) {
			used = append(used, f)
		}
	}
	return hash([]byte(checksums(used)))
}

// stage builds one executable and collects the archive's content.
func stage(src, tmp string, t target, files []entry) ([]entry, error) {
	digest := sourceDigest(files)
	exe := filepath.Join(tmp, t.executable)
	flags := []string{"-trimpath", "-buildvcs=false", "-ldflags=-s -w -X github.com/duc256/infraforge/internal/cli.sourceDigest=" + digest}
	if _, err := run(src, buildEnv(t.goos, t.goarch), "go", slices.Concat([]string{"build"}, flags, []string{"-o", exe, "./cmd/infraforge"})...); err != nil {
		return nil, err
	}
	binary, err := os.ReadFile(exe)
	if err != nil {
		return nil, err
	}
	info, err := buildinfo.Read(bytes.NewReader(binary))
	if err != nil {
		return nil, err
	}
	modules := map[string]string{}
	for _, m := range info.Deps {
		modules[m.Path] = m.Version
	}
	reference, err := assets.Load(os.DirFS(src))
	if err != nil {
		return nil, err
	}
	about, err := json.MarshalIndent(map[string]any{
		"name": "infraforge", "version": cli.Version,
		"platform": t.goos + "/" + t.goarch, "platform_status": t.status,
		"source_sha256":           digest,
		"reference_source_sha256": reference.Digest(),
		"executable_sha256":       hash(binary),
		"go_version":              info.GoVersion,
		"build_command":           "go run ./tools/package",
		"build_settings":          "CGO_ENABLED=0 GOAMD64=v1 " + strings.Join(flags, " "),
		"modules":                 modules,
		"signed":                  false,
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	entries := []entry{{t.executable, binary, 0o755}, {"BUILD-INFO.json", append(about, '\n'), 0o644}}
	for _, f := range files {
		name := f.name
		switch {
		case name == "packaging/README.md":
			name = "README.md"
		case name == "LICENSE", name == noticesFile, name == "RELEASE-NOTES.md",
			name == "contracts/experiment.schema.json", name == "contracts/result.schema.json",
			covers("examples", name):
		default:
			continue
		}
		entries = append(entries, entry{name, f.data, 0o644})
	}
	slices.SortFunc(entries, func(a, b entry) int { return strings.Compare(a.name, b.name) })
	return append(entries, entry{"SHA256SUMS.txt", []byte(checksums(entries)), 0o644}), nil
}

// notices reproduces the license of Go itself and of every module used by the
// executables or by the two services that Docker builds.
func notices(src string) ([]byte, error) {
	type module struct {
		dir      string
		packaged bool
	}
	modules := map[string]module{}
	for _, t := range targets {
		for _, command := range []string{"./cmd/infraforge", "./cmd/catalog-api", "./cmd/load-balancer"} {
			list, err := run(src, buildEnv(t.goos, t.goarch), "go", "list", "-deps",
				"-f", "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}\t{{.Dir}}{{end}}{{end}}", command)
			if err != nil {
				return nil, err
			}
			for line := range strings.Lines(string(list)) {
				if name, dir, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok {
					modules[name] = module{dir, modules[name].packaged || command == "./cmd/infraforge"}
				}
			}
		}
	}
	var b bytes.Buffer
	fmt.Fprint(&b, "Third-party software used by InfraForge\n\n"+
		"Modules marked \"executable\" are compiled into the InfraForge executable.\n"+
		"(go-winio only on Windows.) Modules marked \"services\" are not part of any\n"+
		"InfraForge archive: Docker downloads them on your computer when it builds the two\n"+
		"measured services. The golang and postgres container images are also downloaded\n"+
		"then. They come from their publishers under their own licenses.\n")
	add := func(title, dir string) error {
		found := false
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			upper := strings.ToUpper(e.Name())
			if e.IsDir() || !strings.HasPrefix(upper, "LICENSE") && !strings.HasPrefix(upper, "COPYING") && !strings.HasPrefix(upper, "NOTICE") && upper != "PATENTS" {
				continue
			}
			text, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				return err
			}
			found = true
			line := strings.Repeat("=", 78)
			fmt.Fprintf(&b, "\n%s\n%s: %s\n%s\n\n%s\n", line, title, e.Name(), line,
				strings.TrimSpace(strings.ReplaceAll(string(text), "\r\n", "\n")))
		}
		if !found {
			return fmt.Errorf("no license file found for %s", title)
		}
		return nil
	}
	root, err := run(src, nil, "go", "env", "GOROOT", "GOVERSION")
	if err != nil {
		return nil, err
	}
	goroot, version, _ := strings.Cut(strings.ReplaceAll(strings.TrimSpace(string(root)), "\r", ""), "\n")
	if err := add("The Go standard library, "+version+" (executable)", goroot); err != nil {
		return nil, err
	}
	var names []string
	for name := range modules {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		use := "services"
		if modules[name].packaged {
			use = "executable"
		}
		if err := add(name+" ("+use+")", modules[name].dir); err != nil {
			return nil, err
		}
	}
	return b.Bytes(), nil
}

func zipped(folder string, entries []entry) ([]byte, error) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, e := range entries {
		h := &zip.FileHeader{Name: folder + "/" + e.name, Method: zip.Deflate, Modified: archiveTime}
		h.SetMode(e.mode)
		w, err := z.CreateHeader(h)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(e.data); err != nil {
			return nil, err
		}
	}
	err := z.Close()
	return b.Bytes(), err
}

func tarred(folder string, entries []entry) ([]byte, error) {
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	t := tar.NewWriter(gz)
	for _, e := range entries {
		if err := t.WriteHeader(&tar.Header{
			Typeflag: tar.TypeReg, Name: folder + "/" + e.name, Size: int64(len(e.data)), Mode: int64(e.mode), ModTime: archiveTime,
		}); err != nil {
			return nil, err
		}
		if _, err := t.Write(e.data); err != nil {
			return nil, err
		}
	}
	if err := t.Close(); err != nil {
		return nil, err
	}
	err := gz.Close()
	return b.Bytes(), err
}
