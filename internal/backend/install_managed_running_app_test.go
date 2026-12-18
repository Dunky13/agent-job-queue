//go:build unix

package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/appservices"
	"github.com/Dunky13/agent-job-queue/internal/lifeline"
)

const fixtureSupervisingApp = "fixture-supervising-app"
const fixturePhoneService = "fixture-phone-service"

// fixtureSuperviseHelpers stands in for the menu bar app: it starts the bundle's real
// `agent-heavy supervise` with a lifeline and a command channel it keeps open, as the app does,
// and stops it before it exits. Supervise starts the helpers.
func fixtureSuperviseHelpers(helper string, phone ...string) int {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM)
	supervise := exec.Command(helper, "supervise")
	supervise.Stdout, supervise.Stderr = io.Discard, os.Stderr
	commands, err := supervise.StdinPipe()
	if err != nil {
		return 1
	}
	if _, err := lifeline.Attach(supervise); err != nil {
		return 1
	}
	if err := supervise.Start(); err != nil {
		return 1
	}
	fmt.Printf("supervise %d\n", supervise.Process.Pid)
	<-stop
	_, _ = io.WriteString(commands, "{\"command\":\"stop\"}\n")
	_ = supervise.Wait()
	return 0
}

// fixtureHoldPhoneService holds what a running phone service holds: its lifetime
// lock and an active ownership record, which it clears when asked to stop.
func fixtureHoldPhoneService(state string) int {
	lock, err := installLock(state, "supervisor.lock")
	if err != nil {
		return 1
	}
	defer lock.Close()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM)
	record := filepath.Join(state, "processes.json")
	if err := WritePrivate(record, Object{"active": true}); err != nil {
		return 1
	}
	<-stop
	if err := WritePrivate(record, Object{"active": false}); err != nil {
		return 1
	}
	return 0
}

// runningApp is a real process tree holding real locks. Only Service Management,
// codesign and the native quit request are mocked; lsof, the kernel's process
// records and the daemon's RPC are the real ones.
type runningApp struct {
	*managedFixture
	helper   string
	process  *exec.Cmd
	exited   chan error
	finished bool
	quits    int
	phone    bool
}

func runningAppFixture(t *testing.T, start bool) *runningApp {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("recognising a running app requires macOS process records")
	}
	m := managedTestFixture(t)
	i := m.installer
	managedShortHome(t, i)
	i.path += ":/usr/bin:/bin"
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"agent-heavy", "AgentQueue"} {
		if err := os.WriteFile(filepath.Join(i.app, "Contents/MacOS", name), raw, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, service := range []string{"queue", "resources", "remote"} {
		m.statuses[service] = "notFound"
	}
	a := &runningApp{managedFixture: m, helper: filepath.Join(i.app, "Contents/MacOS/agent-heavy")}
	quit := m.controller.prepare
	// A separate installer without the fixture's command fake runs the real lsof.
	m.host.holders = installMacOSHost{&installer{}}.LockHolders
	m.controller.prepare = func(ctx context.Context, app string) ([]byte, error) {
		a.quits++
		a.stop(t)
		return quit(ctx, app)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := i.execute(ctx); err != nil {
		t.Fatal("initial setup", err)
	}
	// Only the real daemon answers from here on.
	i.queueSnapshot = nil
	if start {
		a.start(t)
	}
	t.Cleanup(func() { a.stop(t) })
	return a
}

func (a *runningApp) environment() []string {
	return a.installer.commandEnvironment([]string{a.helper, "status", "--json"})
}

func (a *runningApp) start(t *testing.T) {
	t.Helper()
	i := a.installer
	arguments := []string{fixtureSupervisingApp, a.helper}
	remote := filepath.Join(i.state, "remote")
	if a.phone {
		arguments = append(arguments, filepath.Join(i.app, "Contents/MacOS/agent-remote"), remote)
	}
	a.process = exec.Command(filepath.Join(i.app, "Contents/MacOS/AgentQueue"), arguments...)
	a.process.Env = a.environment()
	if a.phone {
		// Supervise runs this stand-in for agent-remote when remote.json turns phone access on.
		a.process.Env = append(a.process.Env, "AGENT_HEAVY_TEST_REMOTE="+filepath.Join(i.app, "Contents/MacOS/agent-remote"))
	}
	if err := a.process.Start(); err != nil {
		t.Fatal(err)
	}
	a.exited = make(chan error, 1)
	go func(process *exec.Cmd, exited chan error) { exited <- process.Wait() }(a.process, a.exited)
	fixtureUntil(t, 30*time.Second, func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, err := i.managedSnapshot(ctx)
		daemon, _ := installInspectLock(i.state, "queue-daemon.lock")
		controller, _ := installInspectLock(i.state, "resource-controller.lock")
		phone, _ := installInspectLock(remote, "supervisor.lock")
		return err == nil && daemon && controller && phone == a.phone
	})
}

func (a *runningApp) stop(t *testing.T) {
	t.Helper()
	if a.process == nil || a.finished {
		return
	}
	a.finished = true
	_ = a.process.Process.Signal(syscall.SIGTERM)
	select {
	case <-a.exited:
	case <-time.After(20 * time.Second):
		_ = a.process.Process.Kill()
		<-a.exited
		t.Error("fixture app did not stop its helpers")
	}
}

func (a *runningApp) requireUntouched(t *testing.T) {
	t.Helper()
	i := a.installer
	if a.quits != 0 || a.finished {
		t.Fatal("the running app was quit")
	}
	managedRequireNoServiceMutation(t, a.calls)
	for _, filename := range []string{filepath.Join(i.home, ".local/bin/agent-heavy"), filepath.Join(i.root, "installation.json")} {
		if _, err := os.Lstat(filename); err != nil {
			t.Fatal("refusal retired", filename, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(i.root, "install-in-progress.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("refusal wrote a pending marker", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := i.managedSnapshot(ctx); err != nil {
		t.Fatal("the running daemon stopped answering", err)
	}
}

func removalContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestManagedRemovalOfRunningAppQuitsItOnceDrained(t *testing.T) {
	a := runningAppFixture(t, true)
	i := a.installer
	finished := exec.Command(a.helper, "run", "--label", "Finished before removal", "--", "/usr/bin/true")
	finished.Env = a.environment()
	if output, err := finished.CombinedOutput(); err != nil {
		t.Fatalf("fixture job: %v: %s", err, output)
	}
	fixtureUntil(t, 10*time.Second, func() bool { return i.requireLegacyCleanup() == nil })
	bundle := installBundleSnapshot(t, i.app)
	managedRemovalTarget(i)
	a.calls = nil
	if err := i.execute(removalContext(t)); err != nil {
		t.Fatal("removal of a running drained app", err)
	}
	if a.quits != 1 || !a.finished {
		t.Fatal("removal did not quit the app once", a.quits)
	}
	quit := slices.IndexFunc(a.calls, func(args []string) bool { return args[0] == "controller" && args[1] == "prepare-app-replacement" })
	unregister := slices.IndexFunc(a.calls, func(args []string) bool { return controllerCall(args, "unregister", "login") })
	checked := slices.IndexFunc(a.calls, func(args []string) bool { return args[0] == "host" && args[1] == "lock-holders" })
	if checked < 0 || quit < checked || unregister < quit {
		t.Fatal("removal must check the holder, then quit, then unregister", checked, quit, unregister)
	}
	for _, name := range []string{"queue-daemon.lock", "resource-controller.lock"} {
		if busy, err := installInspectLock(i.state, name); err != nil || busy {
			t.Fatal("a helper outlived the app", name, busy, err)
		}
	}
	for _, filename := range []string{filepath.Join(i.home, ".local/bin/agent-heavy"), filepath.Join(i.root, "installation.json"), filepath.Join(i.root, "install-in-progress.json")} {
		if _, err := os.Lstat(filename); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("removal retained", filename, err)
		}
	}
	if _, err := os.Stat(QueueDatabasePath(i.state)); err != nil {
		t.Fatal("removal lost the queue store", err)
	}
	if !reflect.DeepEqual(bundle, installBundleSnapshot(t, i.app)) {
		t.Fatal("removal changed the app")
	}
}

func TestManagedRemovalOfRunningAppStopsItsPhoneService(t *testing.T) {
	a := runningAppFixture(t, false)
	i := a.installer
	raw, err := os.ReadFile(a.helper)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(i.app, "Contents/MacOS/agent-remote"), raw, 0700); err != nil {
		t.Fatal(err)
	}
	integrationTestWrite(t, filepath.Join(i.config, "remote.json"), []byte(`{"enabled":true}`))
	a.phone = true
	a.start(t)
	managedRemovalTarget(i)
	a.calls = nil
	if err := i.execute(removalContext(t)); err != nil {
		t.Fatal("a phone service the app supervises blocked removal", err)
	}
	if a.quits != 1 {
		t.Fatal("removal did not quit the app", a.quits)
	}
	if busy, err := installInspectLock(filepath.Join(i.state, "remote"), "supervisor.lock"); err != nil || busy {
		t.Fatal("the phone service outlived the app", busy, err)
	}
	if settings, err := ReadPrivate(filepath.Join(i.config, "remote.json")); err != nil || settings["enabled"] != true {
		t.Fatal("removal changed the phone access choice", settings, err)
	}
}

func TestManagedRemovalOfRunningAppRefusesActiveJobs(t *testing.T) {
	a := runningAppFixture(t, true)
	i := a.installer
	started, release := filepath.Join(i.home, "started"), filepath.Join(i.home, "release")
	job := exec.Command(a.helper, "run", "--label", "Active during removal", "--", "/bin/sh", "-c", `touch "$1"; while [ ! -f "$2" ]; do sleep .05; done`, "fixture", started, release)
	job.Env = a.environment()
	if err := job.Start(); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { finished <- job.Wait() }()
	t.Cleanup(func() {
		_ = os.WriteFile(release, nil, 0600)
		<-finished
	})
	fixtureUntil(t, 20*time.Second, func() bool { _, err := os.Stat(started); return err == nil })
	managedRemovalTarget(i)
	a.calls = nil
	err := i.execute(removalContext(t))
	var drain *installDrainPendingError
	if !errors.As(err, &drain) || !strings.Contains(err.Error(), "active or queued jobs") || !strings.Contains(err.Error(), "left running") {
		t.Fatal("active jobs did not refuse removal clearly", err)
	}
	if strings.Contains(err.Error(), "unowned") {
		t.Fatal("a healthy running app was called unowned", err)
	}
	a.requireUntouched(t)
	if _, statErr := os.Stat(release); statErr == nil {
		t.Fatal("fixture job was released early")
	}
	select {
	case err := <-finished:
		finished <- err
		t.Fatal("the active job ended during the refusal", err)
	default:
	}
}

// A helper's forked child holds the lifetime lock until it execs, so a listing
// can name a process that is gone when it is read.
func TestManagedHeldByAppDisregardsOnlyAHolderThatLeftTheListing(t *testing.T) {
	a := runningAppFixture(t, true)
	i := a.installer
	gone := exec.Command("/usr/bin/true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	dead := gone.Process.Pid
	listing := a.host.holders
	lock := filepath.Join(i.state, "resource-controller.lock")
	failure := errors.New("lsof failed")
	for name, test := range map[string]struct {
		holders func(call int, owned []int) ([]int, error)
		want    string
	}{
		"transient beside the helper": {holders: func(call int, owned []int) ([]int, error) {
			if call == 1 {
				return append([]int{dead}, owned...), nil
			}
			return owned, nil
		}},
		"still listed": {holders: func(_ int, owned []int) ([]int, error) {
			return append([]int{dead}, owned...), nil
		}, want: "cannot be read"},
		"second listing fails": {holders: func(call int, owned []int) ([]int, error) {
			if call == 1 {
				return append([]int{dead}, owned...), nil
			}
			return nil, failure
		}, want: "cannot be read"},
		"helper joins the second listing": {holders: func(call int, owned []int) ([]int, error) {
			if call == 1 {
				return []int{dead}, nil
			}
			return owned, nil
		}},
		"only a transient": {holders: func(call int, owned []int) ([]int, error) {
			if call == 1 {
				return []int{dead}, nil
			}
			return nil, nil
		}, want: "no holder found"},
		"live stranger leaves": {holders: func(call int, owned []int) ([]int, error) {
			if call == 1 {
				return append([]int{os.Getpid()}, owned...), nil
			}
			return owned, nil
		}},
		"stranger joins the second listing": {holders: func(call int, owned []int) ([]int, error) {
			if call == 1 {
				return append([]int{dead}, owned...), nil
			}
			return append([]int{os.Getpid()}, owned...), nil
		}, want: "runs "},
		"two transients list once more": {holders: func(call int, owned []int) ([]int, error) {
			if call > 2 {
				return nil, failure
			}
			if call == 1 {
				return append([]int{dead, os.Getpid()}, owned...), nil
			}
			return owned, nil
		}},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			a.host.holders = func(ctx context.Context, path string) ([]int, error) {
				// The real helper alone: its own short-lived children are
				// the subject here, so each case states them itself.
				holders, err := listing(ctx, path)
				if err != nil {
					return holders, err
				}
				owned := slices.DeleteFunc(holders, func(pid int) bool { return installAppOwnsHolder(i.app, "agent-heavy", pid) != nil })
				calls++
				return test.holders(calls, owned)
			}
			err := i.managedHeldByApp(removalContext(t), i.app, lock, "agent-heavy")
			if test.want == "" && err != nil || test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
				t.Fatalf("held by app: %v, want %q", err, test.want)
			}
		})
	}
}

func TestManagedRemovalRefusesWhenDrainCannotBeVerified(t *testing.T) {
	a := runningAppFixture(t, true)
	i := a.installer
	i.queueSnapshot = func(context.Context) (Object, error) { return nil, errors.New("daemon did not answer") }
	managedRemovalTarget(i)
	a.calls = nil
	err := i.execute(removalContext(t))
	if err == nil || !strings.Contains(err.Error(), "Cannot verify") {
		t.Fatal("an unverified queue authorized quitting the app", err)
	}
	i.queueSnapshot = nil
	a.requireUntouched(t)
}

func TestManagedRemovalRefusesUnownedLockHolder(t *testing.T) {
	t.Run("another process", func(t *testing.T) {
		a := runningAppFixture(t, false)
		i := a.installer
		held, err := installLock(i.state, "queue-daemon.lock")
		if err != nil {
			t.Fatal(err)
		}
		defer held.Close()
		managedRemovalTarget(i)
		a.calls = nil
		err = i.execute(removalContext(t))
		if err == nil || !strings.Contains(err.Error(), "unowned queue process") {
			t.Fatal("a foreign lock holder was accepted", err)
		}
		if !strings.Contains(err.Error(), "holder") || !strings.Contains(err.Error(), " runs ") {
			t.Fatal("the refusal did not name the missing evidence", err)
		}
		if a.quits != 0 {
			t.Fatal("an unowned holder authorized quitting the app")
		}
		managedRequireNoServiceMutation(t, a.calls)
	})
	t.Run("this app's helper without this app", func(t *testing.T) {
		a := runningAppFixture(t, false)
		i := a.installer
		daemon := exec.Command(a.helper, "daemon")
		daemon.Env = a.environment()
		if err := daemon.Start(); err != nil {
			t.Fatal(err)
		}
		exited := make(chan error, 1)
		go func() { exited <- daemon.Wait() }()
		t.Cleanup(func() {
			_ = daemon.Process.Signal(syscall.SIGTERM)
			<-exited
		})
		fixtureUntil(t, 20*time.Second, func() bool {
			busy, _ := installInspectLock(i.state, "queue-daemon.lock")
			return busy
		})
		managedRemovalTarget(i)
		a.calls = nil
		err := i.execute(removalContext(t))
		if err == nil || !strings.Contains(err.Error(), "unowned queue process") {
			t.Fatal("a helper this app does not supervise was accepted", err)
		}
		if !strings.Contains(err.Error(), "parent") || !strings.Contains(err.Error(), " runs ") {
			t.Fatal("the refusal did not name the missing evidence", err)
		}
		if a.quits != 0 {
			t.Fatal("an unowned holder authorized quitting the app")
		}
		managedRequireNoServiceMutation(t, a.calls)
	})
}

func TestManagedSetupAndPreflightNameARunningApp(t *testing.T) {
	a := runningAppFixture(t, true)
	i := a.installer
	a.calls = nil
	report := i.preflight(removalContext(t))
	if !preflightIDs(report)["app-running"] || preflightIDs(report)["managed-setup-blocked"] {
		t.Fatalf("preflight did not name the running app: %+v", report)
	}
	for _, issue := range report.Issues {
		if strings.Contains(issue.Detail, "unowned") {
			t.Fatalf("a healthy running app was called unowned: %+v", issue)
		}
	}
	if err := i.execute(removalContext(t)); !errors.Is(err, errInstallAppRunning) {
		t.Fatal("setup beside a running app did not refuse by name", err)
	}
	a.requireUntouched(t)
}

func TestManagedPreflightStillReportsUnownedLockHolder(t *testing.T) {
	a := runningAppFixture(t, false)
	i := a.installer
	held, err := installLock(i.state, "queue-daemon.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	report := i.preflight(removalContext(t))
	if preflightIDs(report)["app-running"] || !preflightIDs(report)["managed-setup-blocked"] || !strings.Contains(report.Issues[0].Detail, "unowned") {
		t.Fatalf("preflight excused an unowned holder: %+v", report)
	}
}

func TestManagedRemovalWaitsBrieflyForSchedulingLock(t *testing.T) {
	m := managedTestFixture(t)
	i := m.installer
	if err := m.run(t); err != nil {
		t.Fatal(err)
	}
	held, err := installLock(i.state, "scheduling.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	managedRemovalTarget(i)
	time.AfterFunc(300*time.Millisecond, func() { held.Close() })
	if err := i.execute(removalContext(t)); err != nil {
		t.Fatal("a helper's brief hold on scheduling.lock failed removal", err)
	}
}

// Only the user can clear a running copy, so automatic setup stops and says so
// rather than waiting. Native code treats the issue the same way, and Retry works.
func TestInstallerAutomaticSetupStopsForARunningApp(t *testing.T) {
	a := runningAppFixture(t, true)
	i := a.installer
	a.calls = nil
	if err := i.repairAndExecute(removalContext(t)); err == nil || !strings.Contains(err.Error(), "requires review") || !strings.Contains(err.Error(), "Agent Queue is running") {
		t.Fatal("automatic setup did not stop for a running app", err)
	}
	a.requireUntouched(t)
	a.stop(t)
	if err := i.repairAndExecute(removalContext(t)); err != nil {
		t.Fatal("setup could not continue once the app quit", err)
	}
}

func TestInstallerNewerCopyBesideRunningRecordedAppStops(t *testing.T) {
	a := runningAppFixture(t, true)
	i := a.installer
	recorded := i.app
	dropped := filepath.Join(i.home, "Applications/Agent Queue dragged.app")
	if err := installCopyTree(recorded, dropped); err != nil {
		t.Fatal(err)
	}
	managedBundleBuild(t, i, dropped, "124")
	i.app = dropped
	a.calls = nil
	report := i.preflight(removalContext(t))
	// The fixture's helpers can also hold scheduling.lock, which adds installer-busy.
	running := slices.IndexFunc(report.Issues, func(issue installPreflightIssue) bool { return issue.ID == "app-running" })
	if running < 0 || len(report.Issues[running].Actions) != 0 {
		t.Fatalf("a newer copy did not name the running recorded app: %+v", report)
	}
	if err := i.repairAndExecute(removalContext(t)); err == nil || !strings.Contains(err.Error(), "requires review") {
		t.Fatal("a newer copy did not stop for the running recorded app", err)
	}
	a.requireUntouched(t)
	if metadata, err := appservices.Load(i.home); err != nil || metadata == nil || metadata.App != recorded {
		t.Fatal("the recorded app changed", metadata, err)
	}
}

// Nothing is left to finish a row once the app has quit, so retrying cannot clear
// it. Opening the app does, because setup does not wait for the supervised queue.
func TestManagedRemovalRefusalAfterTheQuitSaysToReopen(t *testing.T) {
	a := runningAppFixture(t, true)
	i := a.installer
	quit := a.controller.prepare
	a.controller.prepare = func(ctx context.Context, app string) ([]byte, error) {
		output, err := quit(ctx, app)
		if a.quits == 1 {
			store, storeErr := openQueueStore(i.state, false)
			if storeErr != nil {
				t.Fatal(storeErr)
			}
			defer store.close()
			if _, storeErr = store.db.Exec("INSERT INTO queue_jobs(id,token,task,phase) VALUES(41,'fixture','{}','outcome')"); storeErr != nil {
				t.Fatal(storeErr)
			}
		}
		return output, err
	}
	managedRemovalTarget(i)
	for attempt := range 2 {
		err := i.execute(removalContext(t))
		if err == nil || !strings.Contains(err.Error(), "Open Agent Queue, then run removal again") {
			t.Fatal("refusal after the quit gave no way forward", attempt, err)
		}
		for _, filename := range []string{filepath.Join(i.root, "install-in-progress.json"), filepath.Join(i.root, "installation.json"), filepath.Join(i.home, ".local/bin/agent-heavy")} {
			if _, statErr := os.Lstat(filename); statErr != nil {
				t.Fatal("refusal after the quit retired custody", filename, statErr)
			}
		}
	}
	i.unregisterServices = false
	if err := i.execute(removalContext(t)); err != nil {
		t.Fatal("opening the app could not finish setup", err)
	}
	if _, err := os.Lstat(filepath.Join(i.root, "install-in-progress.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("setup kept the marker", err)
	}
}

// A helper that outlives the quit is named, not reported as another installer.
func TestManagedRemovalHeldLifetimeLockNamesIt(t *testing.T) {
	a := runningAppFixture(t, true)
	i := a.installer
	quit := a.controller.prepare
	a.controller.prepare = func(ctx context.Context, app string) ([]byte, error) {
		output, err := quit(ctx, app)
		if a.quits == 1 {
			lock, lockErr := installLock(i.state, "queue-daemon.lock")
			if lockErr != nil {
				t.Fatal(lockErr)
			}
			t.Cleanup(func() { lock.Close() })
		}
		return output, err
	}
	managedRemovalTarget(i)
	err := i.execute(removalContext(t))
	if err == nil || !strings.Contains(err.Error(), "it still holds queue-daemon.lock") || !strings.Contains(err.Error(), "Run removal again") {
		t.Fatal("a held lifetime lock was not named", err)
	}
	if strings.Contains(err.Error(), "Another installer") {
		t.Fatal("a held lifetime lock was blamed on another installer", err)
	}
}

// A refused quit leaves the app running and in charge, so it must not look
// incomplete to the updater or to phone access in the meantime.
func TestManagedRemovalRefusedQuitLeavesARunningAppComplete(t *testing.T) {
	a := runningAppFixture(t, true)
	i := a.installer
	quit := a.controller.prepare
	refuse := true
	a.controller.prepare = func(ctx context.Context, app string) ([]byte, error) {
		if refuse {
			return nil, errors.New("a running setup change cancelled the quit")
		}
		return quit(ctx, app)
	}
	managedRemovalTarget(i)
	a.calls = nil
	if err := i.execute(removalContext(t)); err == nil {
		t.Fatal("a refused quit reported success")
	}
	a.requireUntouched(t)
	if err := requireCompleteInstallation(i.root); err != nil {
		t.Fatal("a refused quit made the running app look incomplete", err)
	}
	refuse = false
	if err := i.execute(removalContext(t)); err != nil {
		t.Fatal("removal could not finish once the app could quit", err)
	}
}

// managedShortHome moves the fixture and its bundle under a short private home,
// because Darwin's Unix socket pathname budget is smaller than t.TempDir's path.
func managedShortHome(t *testing.T, i *installer) {
	t.Helper()
	base, err := os.MkdirTemp("/tmp", "aq-short-")
	if err != nil {
		t.Fatal(err)
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	bundle := i.app
	i.home = filepath.Join(base, "User")
	if err := os.Mkdir(i.home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", i.home)
	i.root = filepath.Join(i.home, ".local/share/agent-heavy")
	i.state = filepath.Join(i.home, ".local/state/agent-heavy")
	i.config = filepath.Join(i.home, ".config/agent-heavy")
	i.launch = filepath.Join(i.home, "Library/LaunchAgents")
	i.app = filepath.Join(i.home, "Applications/Agent Queue.app")
	if err := installCopyTree(bundle, i.app); err != nil {
		t.Fatal(err)
	}
}
