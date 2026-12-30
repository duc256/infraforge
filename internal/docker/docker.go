// Package docker implements the orchestrator's Runtime with the Docker CLI.
// Commands use argument arrays only; nothing is passed through a shell.
package docker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/duc256/infraforge/internal/assets"
	"github.com/duc256/infraforge/internal/compose"
	"github.com/duc256/infraforge/internal/orchestrator"
	"github.com/duc256/infraforge/internal/planner"
)

const (
	projectLabel  = "com.docker.compose.project"
	serviceLabel  = "com.docker.compose.service"
	postgresImage = "postgres:18-alpine@sha256:8b91ad9fee480dd9c050dd82285299bd6922db2a7cf19afb00fdb936ec561ce5"

	minComposeMajor, minComposeMinor = 2, 24 // inline configs, start_interval
	maxOutputBytes                   = 4 << 20
	maxLogBytes                      = 1 << 20
)

// Runtime drives a local Docker engine.
type Runtime struct {
	source    *assets.Source
	password  string // database owner
	appSecret string // the API's restricted role
	endpoint  string // set by Preflight
	probe     *http.Client

	engineOnce sync.Once
	engine     *http.Client
}

var _ orchestrator.Runtime = (*Runtime)(nil)

// New returns a runtime that builds reference images from source, which may be
// nil for operations that need no images.
func New(source *assets.Source) (*Runtime, error) {
	secret := make([]byte, 48)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	return &Runtime{
		source:   source,
		password: hex.EncodeToString(secret[:24]), appSecret: hex.EncodeToString(secret[24:]),
		// No proxy: these requests must stay on loopback.
		probe: &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 5 * time.Second},
	}, nil
}

// Preflight implements orchestrator.Runtime. It has no side effects.
func (r *Runtime) Preflight(ctx context.Context) (orchestrator.Host, error) {
	var h orchestrator.Host
	if _, err := exec.LookPath("docker"); err != nil {
		return h, errors.New("docker was not found on PATH; install Docker (on Windows, Docker Desktop)")
	}
	endpoint, err := r.docker(ctx, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	if err != nil {
		return h, err
	}
	if e := strings.TrimSpace(string(endpoint)); !strings.HasPrefix(e, "npipe://") && !strings.HasPrefix(e, "unix://") {
		return h, errors.New("the active Docker context is not a local engine; InfraForge only runs locally")
	} else {
		r.endpoint = e
	}
	raw, err := r.docker(ctx, "info", "--format", "{{json .}}")
	if err != nil {
		return h, fmt.Errorf("the Docker engine is not reachable; start Docker and retry: %w", err)
	}
	var info struct {
		ID, ServerVersion, OSType, OperatingSystem, KernelVersion, Architecture string
		NCPU, ContainersRunning                                                 int
		MemTotal                                                                int64
		ServerErrors                                                            []string
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return h, fmt.Errorf("parse docker info: %w", err)
	}
	if len(info.ServerErrors) > 0 || info.ID == "" {
		return h, errors.New("the Docker engine is not reachable; start Docker and retry")
	}
	if info.OSType != "linux" {
		return h, fmt.Errorf("Docker is in %s container mode; switch Docker Desktop to Linux containers", info.OSType)
	}
	version, err := r.docker(ctx, "compose", "version", "--short")
	if err != nil {
		return h, fmt.Errorf("Docker Compose is not available: %w", err)
	}
	composeVersion := strings.TrimPrefix(strings.TrimSpace(string(version)), "v")
	if !supportedCompose(composeVersion) {
		return h, fmt.Errorf("Docker Compose %s is too old; %d.%d or newer is required", composeVersion, minComposeMajor, minComposeMinor)
	}
	return orchestrator.Host{
		DaemonID: info.ID, ServerVersion: info.ServerVersion, ComposeVersion: composeVersion,
		OperatingSystem: info.OperatingSystem, KernelVersion: info.KernelVersion, Architecture: info.Architecture,
		CPUs: info.NCPU, MemoryBytes: info.MemTotal, RunningContainers: info.ContainersRunning,
	}, nil
}

func supportedCompose(v string) bool {
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 2 {
		return false
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	return err1 == nil && err2 == nil &&
		(major > minComposeMajor || major == minComposeMajor && minor >= minComposeMinor)
}

// PrepareImages builds the reference services and makes PostgreSQL available.
// Images are a shared build cache and are intentionally kept after a run.
// The source is extracted into the run directory only while building.
func (r *Runtime) PrepareImages(ctx context.Context, p orchestrator.Project) (compose.Images, error) {
	images := compose.Images{Database: postgresImage}
	if r.source == nil {
		return images, errors.New("no reference service source is available")
	}
	if err := os.Mkdir(p.BuildDir(), 0o755); err != nil {
		return images, err
	}
	defer os.RemoveAll(p.BuildDir())
	buildContext := filepath.Join(p.BuildDir(), "context")
	if err := r.source.Extract(buildContext); err != nil {
		return images, fmt.Errorf("extract reference service source: %w", err)
	}
	if _, err := r.docker(ctx, "image", "inspect", "--format", "{{.Id}}", postgresImage); err != nil {
		if _, err := r.docker(ctx, "pull", "--quiet", postgresImage); err != nil {
			return images, err
		}
	}
	var err error
	if images.API, err = r.build(ctx, buildContext, "catalog-api"); err != nil {
		return images, err
	}
	images.Balancer, err = r.build(ctx, buildContext, "load-balancer")
	return images, err
}

// build returns the immutable image ID, so a concurrent rebuild of the tag
// cannot change what a run uses.
func (r *Runtime) build(ctx context.Context, dir, target string) (string, error) {
	idFile := filepath.Join(filepath.Dir(dir), target+".id")
	_, err := r.docker(ctx, "build", "--progress", "plain", "--provenance=false",
		"--file", filepath.Join(dir, filepath.FromSlash(assets.Dockerfile)),
		"--target", target, "--tag", "infraforge/"+target+":dev", "--iidfile", idFile, dir)
	if err != nil {
		return "", fmt.Errorf("build %s: %w", target, err)
	}
	id, err := os.ReadFile(idFile)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(id)), nil
}

// Provision implements orchestrator.Runtime.
func (r *Runtime) Provision(ctx context.Context, p orchestrator.Project) error {
	if _, err := r.compose(ctx, p, "config", "--quiet"); err != nil {
		return fmt.Errorf("generated Compose file was rejected: %w", err)
	}
	wait := strconv.Itoa(int(orchestrator.ReadinessTimeout / time.Second))
	_, err := r.compose(ctx, p, "up", "--detach", "--no-build", "--pull", "never", "--wait", "--wait-timeout", wait)
	return explain(err)
}

// explain adds what to do about engine errors that a user can fix.
func explain(err error) error {
	if err == nil {
		return nil
	}
	for text, advice := range map[string]string{
		"address pools have been fully subnetted": "Docker has no free network addresses. List networks with \"docker network ls\" and remove ones you no longer need",
		"timeout waiting for dependencies":        fmt.Sprintf("the services were not ready within %v; see diagnostics/services.log in the run directory", orchestrator.ReadinessTimeout),
		"no space left on device":                 "Docker's disk is full. Free some space in Docker and retry",
	} {
		if strings.Contains(err.Error(), text) {
			return fmt.Errorf("%s: %w", advice, err)
		}
	}
	return err
}

// Endpoint resolves the balancer's dynamic port and confirms that the whole
// stack answers through it.
func (r *Runtime) Endpoint(ctx context.Context, p orchestrator.Project) (string, error) {
	out, err := r.compose(ctx, p, "port", "balancer", strconv.Itoa(planner.ServicePort))
	if err != nil {
		return "", err
	}
	host, port, err := net.SplitHostPort(strings.TrimSpace(string(out)))
	if err != nil || host != "127.0.0.1" || port == "0" {
		return "", fmt.Errorf("balancer is not published on loopback as expected (got %q)", strings.TrimSpace(string(out)))
	}
	url := "http://" + net.JoinHostPort(host, port)
	for deadline := time.Now().Add(15 * time.Second); ; {
		if err = r.Ready(ctx, url); err == nil {
			return url, nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("balancer is healthy in Docker but not reachable from the host: %w", err)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func checkReady(ctx context.Context, c *http.Client, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

// Inspect implements orchestrator.Runtime. Raw inspect output contains the
// database password, so only selected fields leave this function.
func (r *Runtime) Inspect(ctx context.Context, project string) ([]orchestrator.Container, error) {
	ids, err := r.list(ctx, "container", project)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	raw, err := r.docker(ctx, append([]string{"container", "inspect"}, ids...)...)
	if err != nil {
		return nil, err
	}
	var found []struct {
		ID    string
		Image string
		State struct {
			Status    string
			ExitCode  int
			OOMKilled bool
			Health    *struct{ Status string }
		}
		Config     struct{ Labels map[string]string }
		HostConfig struct{ NanoCpus, Memory int64 }
	}
	if err := json.Unmarshal(raw, &found); err != nil {
		return nil, fmt.Errorf("parse container inspect: %w", err)
	}
	out := make([]orchestrator.Container, 0, len(found))
	for _, c := range found {
		oc := orchestrator.Container{
			ID: c.ID, Service: c.Config.Labels[serviceLabel], ImageID: c.Image, State: c.State.Status,
			ExitCode: c.State.ExitCode, OOMKilled: c.State.OOMKilled,
			NanoCPUs: c.HostConfig.NanoCpus, Memory: c.HostConfig.Memory,
		}
		if c.State.Health != nil {
			oc.Health = c.State.Health.Status
		}
		out = append(out, oc)
	}
	return out, nil
}

// Logs returns recent service logs with the run's passwords removed.
func (r *Runtime) Logs(ctx context.Context, p orchestrator.Project) ([]byte, error) {
	out, err := r.compose(ctx, p, "logs", "--no-color", "--timestamps", "--tail", "200")
	if len(out) > maxLogBytes {
		out = out[len(out)-maxLogBytes:]
	}
	return []byte(r.redact(string(out))), err
}

// Down implements orchestrator.Runtime.
func (r *Runtime) Down(ctx context.Context, p orchestrator.Project) error {
	_, err := r.compose(ctx, p, "down", "--volumes", "--remove-orphans", "--timeout", "5")
	return err
}

// removal order matters: containers hold networks and volumes in use.
var resourceKinds = []string{"container", "network", "volume"}

// Resources implements orchestrator.Runtime.
func (r *Runtime) Resources(ctx context.Context, project string) ([]orchestrator.Resource, error) {
	var out []orchestrator.Resource
	for _, kind := range resourceKinds {
		ids, err := r.list(ctx, kind, project)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			out = append(out, orchestrator.Resource{Kind: kind, ID: id})
		}
	}
	return out, nil
}

func (r *Runtime) list(ctx context.Context, kind, project string) ([]string, error) {
	if project == "" {
		return nil, errors.New("refusing to list resources without a project")
	}
	args := []string{kind, "ls", "--quiet", "--filter", "label=" + projectLabel + "=" + project}
	if kind == "container" {
		args = append(args, "--all", "--no-trunc")
	}
	out, err := r.docker(ctx, args...)
	return strings.Fields(string(out)), err
}

// Remove deletes exactly the given resources.
func (r *Runtime) Remove(ctx context.Context, resources []orchestrator.Resource) error {
	var errs []error
	for _, kind := range resourceKinds {
		args := []string{kind, "rm"}
		if kind == "container" {
			args = append(args, "--force", "--volumes")
		}
		fixed := len(args)
		for _, res := range resources {
			if res.Kind == kind {
				args = append(args, res.ID)
			}
		}
		if len(args) > fixed {
			_, err := r.docker(ctx, args...)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (r *Runtime) compose(ctx context.Context, p orchestrator.Project, args ...string) ([]byte, error) {
	return r.docker(ctx, append([]string{
		"compose", "--ansi", "never", "--progress", "plain",
		"--project-name", p.Name, "--project-directory", p.Dir, "--file", p.File,
	}, args...)...)
}

// progressLine matches Compose's routine progress, which would bury the error.
var progressLine = regexp.MustCompile(`(?m)^ *(Network|Volume|Container|Config) \S+ (Creating|Created|Starting|Started|Waiting|Healthy|Running|Stopping|Stopped|Removing|Removed) *\r?\n?`)

// docker runs one CLI command, returning bounded stdout.
func (r *Runtime) docker(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = append(sanitizedEnv(os.Environ()), compose.PasswordVariable+"="+r.password, compose.AppPasswordVariable+"="+r.appSecret)
	isolate(cmd)
	cmd.WaitDelay = 10 * time.Second // then the process is killed
	stdout, stderr := &tail{max: maxOutputBytes}, &tail{max: 8 << 10}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return stdout.buf, fmt.Errorf("docker %s: %w", args[0], ctx.Err())
	}
	if err != nil {
		detail := r.redact(strings.TrimSpace(progressLine.ReplaceAllString(string(stderr.buf), "")))
		return stdout.buf, fmt.Errorf("docker %s failed (%w): %s", args[0], err, detail)
	}
	if stdout.dropped {
		return stdout.buf, fmt.Errorf("docker %s produced more than %d bytes", args[0], maxOutputBytes)
	}
	return stdout.buf, nil
}

func (r *Runtime) redact(s string) string {
	return strings.NewReplacer(r.password, "[redacted]", r.appSecret, "[redacted]").Replace(s)
}

// sanitizedEnv drops inherited variables that could redirect or alter the
// generated Compose project.
func sanitizedEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		name = strings.ToUpper(name)
		if strings.HasPrefix(name, "COMPOSE_") || strings.HasPrefix(name, "INFRAFORGE_") ||
			strings.HasPrefix(name, "BUILDX_") || strings.HasPrefix(name, "BUILDKIT_") ||
			name == "DOCKER_DEFAULT_PLATFORM" || name == "DOCKER_BUILDKIT" {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// tail keeps the last max bytes written to it.
type tail struct {
	max     int
	buf     []byte
	dropped bool
}

var _ io.Writer = (*tail)(nil)

func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if extra := len(t.buf) - t.max; extra > 0 {
		t.buf = append(t.buf[:0], t.buf[extra:]...)
		t.dropped = true
	}
	return len(p), nil
}
