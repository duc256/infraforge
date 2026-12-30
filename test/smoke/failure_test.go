package smoke

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/duc256/infraforge/internal/report"
)

// copyExample puts an example into a fresh directory whose name has spaces, so
// nothing of the checkout is near the working directory.
func copyExample(t *testing.T, name string) (dir string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repo, "examples", name))
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(t.TempDir(), "an unrelated folder")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func noBuildDir(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, "build")); err == nil {
		t.Error("the extracted service source was left in the run directory")
	}
}

// The executable needs nothing but Docker: no checkout, no Go, no assets.
func TestRunAwayFromTheCheckout(t *testing.T) {
	t.Parallel()
	exe, dir := build(t), copyExample(t, "smoke.json")
	cmd := exec.Command(exe, "run", "smoke.json")
	cmd.Dir = dir
	log, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	run := runDir(t, filepath.Join(dir, "runs"))
	if r := loadResult(t, run); r.Status != report.StatusCompleted || r.CleanupStatus != report.CleanupSucceeded {
		t.Errorf("status %s, cleanup %s", r.Status, r.CleanupStatus)
	}
	if !strings.Contains(string(log), "Outcome: COMPLETED") {
		t.Errorf("%s", log)
	}
	noBuildDir(t, run)
}

func TestInterruptWhileBuildingImages(t *testing.T) {
	t.Parallel()
	exe, out := build(t), t.TempDir()
	cmd, log := start(t, exe, out, "images:")
	if err := interrupt(cmd); err != nil {
		t.Fatal(err)
	}
	if code := waitExit(t, cmd, log); code != 130 {
		t.Errorf("exit code %d, want 130\n%s", code, log)
	}
	dir := runDir(t, out)
	if r := loadResult(t, dir); r.Status != report.StatusCancelled || r.CleanupStatus != report.CleanupNotAttempted {
		t.Errorf("status %s, cleanup %s\n%s", r.Status, r.CleanupStatus, log)
	}
	if left := owned(t, "infraforge-"+filepath.Base(dir)); len(left) > 0 {
		t.Errorf("leftovers: %v", left)
	}
	noBuildDir(t, dir)
}

// Real containers stay behind when the Docker CLI stops working during the run;
// "cleanup" must refuse to claim success until it works again.
func TestCleanupFailureAndRecovery(t *testing.T) {
	t.Parallel()
	exe, untouched, out := build(t), bystander(t), t.TempDir()
	tools := t.TempDir()
	shim := filepath.Join(tools, "docker"+filepath.Ext(exe))
	if out, err := exec.Command("go", "build", "-o", shim, "./dockershim").CombinedOutput(); err != nil {
		t.Skipf("the shim needs Go: %v\n%s", err, out)
	}
	real, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(tools, "broken")
	command := func(args ...string) (*exec.Cmd, *syncBuffer) {
		log := &syncBuffer{}
		cmd := exec.Command(exe, args...)
		cmd.Dir, cmd.Stdout, cmd.Stderr = repo, log, log
		cmd.Env = append(os.Environ(), "PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"),
			"DOCKERSHIM_REAL="+real, "DOCKERSHIM_BROKEN="+broken)
		return cmd, log
	}

	cmd, log := command("run", "examples/smoke.json", "--out", out)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Minute); !strings.Contains(log.String(), "measure:"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) || ended(log) {
			cmd.Process.Kill()
			t.Fatalf("never measured:\n%s", log)
		}
	}
	if err := os.WriteFile(broken, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := waitExit(t, cmd, log); code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
	t.Logf("%s", log)
	dir := runDir(t, out)
	project := "infraforge-" + filepath.Base(dir)
	r := loadResult(t, dir)
	if r.Status != report.StatusFailed || r.CleanupStatus != report.CleanupFailed || r.Metrics != nil {
		t.Errorf("status %s, cleanup %s, metrics %v", r.Status, r.CleanupStatus, r.Metrics)
	}
	for _, want := range []string{"cleanup failed, resources may remain", "infraforge cleanup"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("output lacks %q", want)
		}
	}
	if n := len(owned(t, project)); n < 5 {
		t.Errorf("only %d real resources remain; the test would prove nothing", n)
	}

	cmd, log = command("cleanup", dir)
	if err := cmd.Run(); err == nil || strings.Contains(log.String(), "clean:") {
		t.Errorf("cleanup claimed success without Docker: %v\n%s", err, log)
	}
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	for range 2 { // recovery works, and repeating it is harmless
		cmd, log = command("cleanup", dir)
		if err := cmd.Run(); err != nil {
			t.Errorf("%v\n%s", err, log)
		}
		t.Logf("%s", log)
	}
	if left := owned(t, project); len(left) > 0 {
		t.Errorf("leftovers: %v", left)
	}
	untouched()
}

// A frozen database never becomes ready, and never fails its probe for good. The run must give up on its own.
func TestReadinessTimeout(t *testing.T) {
	t.Parallel()
	exe, untouched, out := build(t), bystander(t), t.TempDir()
	cmd, log := start(t, exe, out, "provision:")
	project := "infraforge-" + filepath.Base(runDir(t, out))
	filter := []string{"--filter", "label=com.docker.compose.project=" + project, "--filter", "label=com.docker.compose.service=db"}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if ids := docker(t, append([]string{"ps", "--quiet"}, filter...)...); len(ids) == 1 {
			docker(t, "kill", "--signal", "STOP", ids[0])
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the database never started:\n%s", log)
		}
	}
	began := time.Now()
	stop := time.AfterFunc(4*time.Minute, func() { cmd.Process.Kill() })
	defer stop.Stop()
	cmd.Wait()
	took := time.Since(began).Round(time.Second)
	t.Logf("gave up after %v\n%s", took, log)
	if took < 100*time.Second || took > 200*time.Second {
		t.Errorf("gave up after %v, want about 120 s", took)
	}
	if code := cmd.ProcessState.ExitCode(); code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
	if r := loadResult(t, runDir(t, out)); r.Status != report.StatusFailed || r.CleanupStatus != report.CleanupSucceeded {
		t.Errorf("status %s, cleanup %s", r.Status, r.CleanupStatus)
	}
	if left := owned(t, project); len(left) > 0 {
		t.Errorf("leftovers: %v", left)
	}
	untouched()
}

// "infraforge run x.json | head -1" closes the output early.
func TestClosedOutputDoesNotAbandonTheRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no SIGPIPE")
	}
	t.Parallel()
	exe, out := build(t), t.TempDir()
	cmd := exec.Command(exe, "run", "examples/smoke.json", "--out", out)
	cmd.Dir = repo
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pipe.Read(make([]byte, 1))
	pipe.Close()
	if err := cmd.Wait(); err != nil {
		t.Errorf("%v", err)
	}
	dir := runDir(t, out)
	if r := loadResult(t, dir); r.Status != report.StatusCompleted || r.CleanupStatus != report.CleanupSucceeded {
		t.Errorf("status %s, cleanup %s", r.Status, r.CleanupStatus)
	}
	if left := owned(t, "infraforge-"+filepath.Base(dir)); len(left) > 0 {
		t.Errorf("leftovers: %v", left)
	}
}
