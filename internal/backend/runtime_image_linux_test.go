//go:build linux

package backend

import (
	"bytes"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Images of this test binary linked with a build number, standing in for the
// package's old and new agent-heavy binaries. Each build is linked once per run.
var (
	imageMu    sync.Mutex
	imageCache = map[int]string{}
	imageDir   string
)

func builtImage(t *testing.T, build int) string {
	t.Helper()
	imageMu.Lock()
	defer imageMu.Unlock()
	if path, ok := imageCache[build]; ok {
		return path
	}
	if imageDir == "" {
		dir, err := os.MkdirTemp("", "images")
		if err != nil {
			t.Fatal(err)
		}
		imageDir = dir
		// The directory belongs to the process, not to the first test that asked.
		testCleanups = append(testCleanups, func() { os.RemoveAll(dir) })
	}
	path := filepath.Join(imageDir, "image-"+strconv.Itoa(build))
	args := []string{"test", "-c", "-p", "2", "-o", path, "-ldflags", "-X github.com/Dunky13/agent-job-queue/internal/buildinfo.build=" + strconv.Itoa(build)}
	if raceBuild {
		args = append(args, "-race")
	}
	cmd := exec.Command("go", append(args, ".")...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("linking build %d: %v\n%s", build, err, out)
	}
	imageCache[build] = path
	return path
}

func copyImage(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(to, data, 0o700); err != nil {
		t.Fatal(err)
	}
}

// installImage is replacing the binary on disk the way a package upgrade does:
// a new file renamed over the old name, which running processes keep open.
func installImage(t *testing.T, from, to string) {
	t.Helper()
	next := to + ".next"
	copyImage(t, from, next)
	if err := os.Rename(next, to); err != nil {
		t.Fatal(err)
	}
}

func readProc(t *testing.T, pid int, name string) string {
	t.Helper()
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimRight(string(data), "\n\x00")
}

func sameImage(t *testing.T, pid int, want os.FileInfo) bool {
	t.Helper()
	info, err := os.Stat("/proc/" + strconv.Itoa(pid) + "/exe")
	return err == nil && os.SameFile(info, want)
}

func listedAs(t *testing.T, tool string, args ...string) string {
	t.Helper()
	path, err := exec.LookPath(tool)
	if err != nil {
		t.Fatalf("%s is required for this check (install procps): %v", tool, err)
	}
	out, err := exec.Command(path, args...).Output()
	if err != nil {
		t.Fatalf("%s %v: %v", tool, args, err)
	}
	return string(out)
}

func imageFixture(t *testing.T, oldImage string) (*daemonFixture, string) {
	t.Helper()
	var installed string
	f := daemonAcceptanceImage(t, func(root string) string {
		if err := os.MkdirAll(filepath.Join(root, "bin"), 0o700); err != nil {
			t.Fatal(err)
		}
		installed = filepath.Join(root, "bin", "agent-heavy")
		copyImage(t, oldImage, installed)
		return installed
	})
	return f, installed
}

// TestReplacedBinaryKeepsWorkersAndCLIsOnTheDaemonsBuild is the spec's WP3 check
// for a package upgrade: the binary on disk is replaced while the daemon runs.
func TestReplacedBinaryKeepsWorkersAndCLIsOnTheDaemonsBuild(t *testing.T) {
	oldImage, newImage := builtImage(t, 400), builtImage(t, 500)
	f, installed := imageFixture(t, oldImage)
	oldInfo, err := os.Stat(installed)
	if err != nil {
		t.Fatal(err)
	}
	installImage(t, newImage, installed)

	// version --build reports the build of the binary on disk, not of the daemon.
	if out := f.cli("version", "--build").wait(t, 0); strings.TrimSpace(out) != "500" {
		t.Fatalf("version --build of the new binary: %q", out)
	}

	script := `echo $PPID > ppid; : > started; while [ ! -f release ]; do sleep .05; done`
	client := f.launch("/bin/sh", "-c", script)
	fixtureUntil(t, 20*time.Second, func() bool { return f.fileExists("started") })
	client.stillRunning(t)
	worker, err := strconv.Atoi(strings.TrimSpace(readFile(t, filepath.Join(f.root, "ppid"))))
	if err != nil {
		t.Fatal(err)
	}
	clientPID := client.command.Process.Pid

	// The new CLI re-executed into the old daemon's image, and the daemon's new
	// worker runs that same image, though the file on disk is now the new build.
	if sameImage(t, clientPID, oldInfo) == false {
		t.Errorf("the CLI did not re-execute into the daemon's image: %s", readProc(t, clientPID, "cmdline"))
	}
	if !strings.Contains(readProc(t, clientPID, "cmdline"), "--reexec-build=400") {
		t.Errorf("the re-execution marker is not an argument: %q", readProc(t, clientPID, "cmdline"))
	}
	for _, name := range f.environment {
		if strings.Contains(name, "reexec") {
			t.Errorf("the marker must never be in the environment: %s", name)
		}
	}
	if !sameImage(t, worker, oldInfo) {
		t.Errorf("the new worker does not run the daemon's build")
	}
	if current, err := os.Stat(installed); err != nil || os.SameFile(current, oldInfo) {
		t.Fatalf("the file on disk must be the new build: %v", err)
	}
	if !strings.HasPrefix(readProc(t, worker, "cmdline"), installed+"\x00execute-attempt\x00") {
		t.Errorf("the worker lost its real argv[0]: %q", readProc(t, worker, "cmdline"))
	}

	// ps and pgrep show agent-heavy, not exe.
	for _, pid := range []int{clientPID, worker} {
		if name := readProc(t, pid, "comm"); name != "agent-heavy" {
			t.Errorf("process %d is named %q", pid, name)
		}
		id := strconv.Itoa(pid)
		if name := strings.TrimSpace(listedAs(t, "ps", "-o", "comm=", "-p", id)); name != "agent-heavy" {
			t.Errorf("ps names process %d %q", pid, name)
		}
		if !slicesContainsPID(listedAs(t, "pgrep", "-x", "agent-heavy"), id) {
			t.Errorf("pgrep -x agent-heavy does not list %d", pid)
		}
	}

	if err = os.WriteFile(filepath.Join(f.root, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	client.wait(t, 0)
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func slicesContainsPID(listing, pid string) bool {
	for _, line := range strings.Fields(listing) {
		if line == pid {
			return true
		}
	}
	return false
}

// TestRunWaitingAcrossARestartIntoANewerBuildFinishesOnce: a waiting run is
// never resubmitted when the daemon restarts as the newer build (an update
// restart, ADR 0005, which keeps the running job).
func TestRunWaitingAcrossARestartIntoANewerBuildFinishesOnce(t *testing.T) {
	oldImage, newImage := builtImage(t, 400), builtImage(t, 500)
	f, installed := imageFixture(t, oldImage)
	installImage(t, newImage, installed)

	// The new CLI re-executes into the old daemon. One job holds the only slot and
	// the second waits behind it.
	holder := f.launch("/bin/sh", "-c", `: > holding; while [ ! -f release ]; do sleep .05; done`)
	fixtureUntil(t, 20*time.Second, func() bool { return f.fileExists("holding") })
	waiting := f.launch("/bin/sh", "-c", `echo ran >> runs; exit 0`)
	f.waitJobs(2)
	waiting.stillRunning(t)
	if !strings.Contains(readProc(t, waiting.command.Process.Pid, "cmdline"), "--reexec-build=400") {
		t.Fatalf("the waiting CLI did not start as the daemon's build: %q", readProc(t, waiting.command.Process.Pid, "cmdline"))
	}

	// The daemon restarts into the newer build while both callers wait.
	f.prepared()
	queueRestartFixture(t, f)
	holder.stillRunning(t)
	waiting.stillRunning(t)
	if report, err := f.gate.QueueControl("build", nil); err != nil {
		t.Fatal(err)
	} else if build, _ := integer(report["build"]); build != 500 {
		t.Fatalf("the restarted daemon runs build %d, want 500", build)
	}
	// A new CLI meets the new daemon: same build, no re-execution.
	undrain := f.cli("undrain")
	undrain.wait(t, 0)
	if err := os.WriteFile(filepath.Join(f.root, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	holder.wait(t, 0)
	waiting.wait(t, 0)

	if runs := strings.Fields(readFile(t, filepath.Join(f.root, "runs"))); len(runs) != 1 {
		t.Fatalf("the job ran %d times", len(runs))
	}
	if ids := f.taskIDs(); len(ids) != 2 {
		t.Fatalf("a second queue job appeared for the waiting run: %v", ids)
	}
}

// TestReleaseBuildIgnoresTheTestOnlyHomeOverride links the real command, which is
// not a test binary, and shows that $HOME and the test runtime root do nothing in
// it: without a paths record it fails closed and creates nothing under $HOME.
func TestReleaseBuildIgnoresTheTestOnlyHomeOverride(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "agent-heavy")
	if out, err := exec.Command("go", "build", "-p", "2", "-o", binary, "../../cmd/agent-heavy").CombinedOutput(); err != nil {
		t.Fatalf("building the command: %v\n%s", err, out)
	}
	// The release binary reads the passwd home, which no environment can redirect:
	// never run it against a real installation.
	if account, err := user.Current(); err != nil {
		t.Fatal(err)
	} else if _, err := os.Lstat(filepath.Join(account.HomeDir, ".local/state/agent-heavy/paths.json")); err == nil {
		t.Fatalf("%s holds a real Agent Queue paths record; run this test as a user without one", account.HomeDir)
	}
	home, err := os.MkdirTemp("", "rh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	command := exec.Command(binary, "status")
	command.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "AGENT_HEAVY_TEST_RUNTIME_ROOT=" + home}
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err = command.Run(); err == nil || !strings.Contains(stderr.String(), "no valid paths record") {
		t.Fatalf("a release build must refuse to run without a record: %v %q", err, stderr.String())
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatalf("the release build wrote under $HOME: %v %v", entries, err)
	}
}

// TestDaemonReportsOnlyItsEmbeddedBuild: an untracked daemon reports 0 even when a
// build-info.json on disk (which a package upgrade replaces) names another build.
func TestDaemonReportsOnlyItsEmbeddedBuild(t *testing.T) {
	f := restartFixture(t, 390)
	report, err := f.gate.QueueControl("build", nil)
	if err != nil {
		t.Fatal(err)
	}
	if build, ok := integer(report["build"]); !ok || build != 0 {
		t.Fatalf("the daemon reported build %v from disk instead of its image", report["build"])
	}
}

// TestDaemonlessCommandsRunPromptlyWithoutADaemon: a tracked CLI with no daemon
// lets drain through at once and does not stop status at the probe.
func TestDaemonlessCommandsRunPromptlyWithoutADaemon(t *testing.T) {
	image := builtImage(t, 400)
	root, err := os.MkdirTemp("/tmp", "queue-go-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	environment := []string{"HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"),
		"AGENT_HEAVY_STATE=" + filepath.Join(root, "state"), "AGENT_HEAVY_CONFIG=" + filepath.Join(root, "config.yml"),
		"AGENT_HEAVY_LEGACY_SLOT=" + filepath.Join(root, "slot")}
	run := func(args ...string) (string, error) {
		command := exec.Command(image, args...)
		command.Env = environment
		var out bytes.Buffer
		command.Stdout, command.Stderr = &out, &out
		err := command.Run()
		return out.String(), err
	}
	if out, err := run("drain", "--for=1h"); err != nil {
		t.Fatalf("drain needs no daemon: %v %s", err, out)
	}
	out, err := run("status")
	if err == nil || strings.Contains(out, "cannot be checked") {
		t.Fatalf("status must reach its own daemon error, not the probe's: %v %s", err, out)
	}
	if out, err := run("undrain", "--force"); err != nil {
		t.Fatalf("undrain --force needs no daemon: %v %s", err, out)
	}
}

// TestDaemonlessCommandsFailClosedWhileALockHolderIsUnreachable: a process holds
// the daemon lock but serves no socket, so a tracked CLI cannot exempt drain.
func TestDaemonlessCommandsFailClosedWhileALockHolderIsUnreachable(t *testing.T) {
	image := builtImage(t, 400)
	root, err := os.MkdirTemp("/tmp", "queue-go-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	state := filepath.Join(root, "state")
	if err = os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(state, "queue-daemon.lock")
	if err = os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	holder := exec.Command("flock", "-x", lock, "sleep", "300")
	if err = holder.Start(); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("flock (util-linux) is needed to hold the lock: %v", err)
		}
		t.Skipf("flock (util-linux) is needed to hold the lock: %v", err)
	}
	t.Cleanup(func() { _ = holder.Process.Kill(); _ = holder.Wait() })
	until := func() bool {
		busy, err := installInspectLock(state, "queue-daemon.lock")
		return err == nil && busy
	}
	fixtureUntil(t, 10*time.Second, until)
	command := exec.Command(image, "drain")
	command.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"), "AGENT_HEAVY_STATE=" + state,
		"AGENT_HEAVY_CONFIG=" + filepath.Join(root, "config.yml"), "AGENT_HEAVY_LEGACY_SLOT=" + filepath.Join(root, "slot")}
	out, err := command.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 125 || !strings.Contains(string(out), "cannot be checked") {
		t.Fatalf("an unreachable lock holder must fail the probe closed: %v %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(state, "drain.json")); err == nil {
		t.Fatal("drain wrote its file before the probe passed")
	}
}

// TestRunWaitingOutADrainProbesBeforeSubmitting: a tracked run that waits out a
// drain with no daemon must not submit to an older daemon that came back first.
func TestRunWaitingOutADrainProbesBeforeSubmitting(t *testing.T) {
	oldImage, newImage := builtImage(t, 400), builtImage(t, 500)
	f, installed := imageFixture(t, oldImage)
	oldCopy := filepath.Join(f.root, "bin", "agent-heavy-old")
	copyImage(t, oldImage, oldCopy)
	installImage(t, newImage, installed)

	f.cli("drain").wait(t, 0)
	f.stopDaemon()
	waiting := f.launch("/bin/sh", "-c", `echo ran >> runs; : > started; while [ ! -f release ]; do sleep .05; done`)
	waiting.stderrHas(t, "draining")
	waiting.stillRunning(t)

	// The older daemon returns first, and the drain is lifted.
	f.executable = oldCopy
	queueRestartFixture(t, f)
	f.executable = installed
	f.cli("undrain").wait(t, 0)
	fixtureUntil(t, 20*time.Second, func() bool { return f.fileExists("started") })
	if !strings.Contains(readProc(t, waiting.command.Process.Pid, "cmdline"), "--reexec-build=400") {
		t.Fatalf("the waiting run submitted as the newer build: %q", readProc(t, waiting.command.Process.Pid, "cmdline"))
	}
	if err := os.WriteFile(filepath.Join(f.root, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waiting.wait(t, 0)
	if runs := strings.Fields(readFile(t, filepath.Join(f.root, "runs"))); len(runs) != 1 {
		t.Fatalf("the job ran %d times", len(runs))
	}
}
