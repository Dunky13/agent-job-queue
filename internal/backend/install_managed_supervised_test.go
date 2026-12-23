//go:build unix

package backend

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The menu bar app supervises the queue, scheduler and phone helpers itself, so
// app-bundle setup migrates their old Service Management registrations away and
// registers only the login item.

// Real launchctl output for a registration pinned to an older ad hoc build:
// launchd killed each new daemon, so it never held a process.
func managedCrashLoopOutput(domain string) []byte {
	return []byte(domain + "/io.went.agent-heavy = {\n" +
		"\tactive count = 0\n" +
		"\tpath = (submitted by smd.24419)\n" +
		"\ttype = Submitted\n" +
		"\tmanaged_by = com.apple.xpc.ServiceManagement\n" +
		"\tstate = spawn scheduled\n" +
		"\tprogram identifier = Contents/MacOS/agent-heavy (mode: 2)\n" +
		"\tparent bundle identifier = io.went.agent-queue\n" +
		"\tparent bundle version = 166\n" +
		"\targuments = {\n\t\tagent-heavy\n\t\tdaemon\n\t}\n" +
		"\truns = 25\n" +
		"\tlast exit code = 78: EX_CONFIG\n" +
		"}\n")
}

func TestManagedLoadedBundleProgramAcceptsCrashLoopWithoutProcess(t *testing.T) {
	executable := "/Applications/Agent Queue.app/Contents/MacOS/agent-heavy"
	raw := managedCrashLoopOutput("gui/502")
	if !managedCustody(raw, executable, "agent-heavy", "daemon") {
		t.Fatal("a crash-looping registration with no process was not accepted for unregistration")
	}
	for _, test := range []struct {
		name, from, to string
	}{
		{"other bundle", "parent bundle identifier = io.went.agent-queue", "parent bundle identifier = io.example.other"},
		{"other helper", "program identifier = Contents/MacOS/agent-heavy", "program identifier = Contents/MacOS/agent-remote"},
		{"other command", "\t\tdaemon\n", "\t\tscheduler\n"},
		{"other submitter", "smd.24419", "smd.1"},
		{"running without a pid", "state = spawn scheduled", "state = running"},
		{"another program", "\tpath = (submitted by smd.24419)\n", "\tprogram = /another/helper\n\tpath = (submitted by smd.24419)\n"},
		{"no location at all", "\tpath = (submitted by smd.24419)\n", ""},
	} {
		if managedCustody([]byte(strings.Replace(string(raw), test.from, test.to, 1)), executable, "agent-heavy", "daemon") {
			t.Errorf("%s: custody accepted", test.name)
		}
	}
	withProcess := strings.Replace(string(raw), "\tstate = spawn scheduled\n", "\tstate = running\n\tpid = "+fmt.Sprint(os.Getpid())+"\n", 1)
	// A real mismatch, and a read the kernel refused, both refuse; they are told apart by the reason.
	loadedProcessAnswers(t, os.Getpid(), "/private/var/test-self/agent-heavy", nil)
	if ok, err := managedLoadedBundleProgram([]byte(withProcess), executable, "agent-heavy", "daemon"); ok || err != nil {
		t.Fatalf("a live process running another executable was not refused as a mismatch: %v %v", ok, err)
	}
	loadedProcessAnswers(t, os.Getpid(), "", syscall.EIO)
	if ok, err := managedLoadedBundleProgram([]byte(withProcess), executable, "agent-heavy", "daemon"); ok || !errors.Is(err, syscall.EIO) {
		t.Fatalf("a process the kernel would not read was not refused with the read error: %v %v", ok, err)
	}
}

func managedAppBundleFixture(t *testing.T) *managedFixture {
	t.Helper()
	return managedTestFixture(t)
}

func managedServiceCalls(m *managedFixture, action string) []string {
	services := []string{}
	for _, args := range m.calls {
		if len(args) == 4 && args[0] == "controller" && args[1] == action {
			services = append(services, args[2])
		}
	}
	return services
}

func managedSetupNotices(m *managedFixture) *[]string {
	notices := []string{}
	m.installer.notice = func(message string) { notices = append(notices, message) }
	return &notices
}

func TestManagedAppBundleRegistersOnlyTheLoginItem(t *testing.T) {
	m := managedAppBundleFixture(t)
	notices := managedSetupNotices(m)
	if err := m.run(t); err != nil {
		t.Fatal(err)
	}
	if got := managedServiceCalls(m, "register"); !slices.Equal(got, []string{"login"}) {
		t.Fatalf("registered %v, want only the login item", got)
	}
	if got := managedServiceCalls(m, "unregister"); len(got) != 0 {
		t.Fatalf("a fresh install unregistered %v", got)
	}
	for _, service := range []string{"queue", "resources", "remote"} {
		if m.statuses[service] != "notRegistered" {
			t.Fatalf("%s is %s after setup", service, m.statuses[service])
		}
	}
	if m.statuses["login"] != "enabled" {
		t.Fatalf("login is %s after setup", m.statuses["login"])
	}
	for _, args := range m.calls {
		if slices.Contains(args, "status") && slices.Contains(args, "--json") {
			t.Fatalf("setup waited on the daemon: %v", args)
		}
		if args[0] == "service" && args[1] != "print" {
			t.Fatalf("setup changed launchd directly: %v", args)
		}
	}
	if len(*notices) != 0 {
		t.Fatalf("an approved login item produced notices: %v", *notices)
	}
	for _, name := range []string{"install-in-progress.json"} {
		if _, err := os.Lstat(filepath.Join(m.installer.root, name)); !os.IsNotExist(err) {
			t.Fatalf("setup left %s: %v", name, err)
		}
	}
	if _, err := installReadInfo(filepath.Join(m.installer.root, "build-info.json")); err != nil {
		t.Fatal("setup did not publish its build identity", err)
	}
}

func TestManagedAppBundleLoginApprovalNeverBlocksSetup(t *testing.T) {
	m := managedAppBundleFixture(t)
	notices := managedSetupNotices(m)
	m.approval = "login"
	if err := m.run(t); err != nil {
		t.Fatal("a login item awaiting approval blocked setup", err)
	}
	if m.statuses["login"] != "requiresApproval" {
		t.Fatalf("login is %s", m.statuses["login"])
	}
	if len(*notices) != 1 || strings.Contains((*notices)[0], "AGENT_QUEUE_SETUP_STATE") || !strings.Contains((*notices)[0], "approval") {
		t.Fatalf("expected one informational line without a state marker: %q", *notices)
	}
	if _, err := os.Lstat(filepath.Join(m.installer.root, "install-in-progress.json")); !os.IsNotExist(err) {
		t.Fatal("setup stayed pending behind the login approval", err)
	}
	// Opening the app again must also complete, without re-registering anything
	// the user has not approved or removing the pending login item.
	m.calls, *notices = nil, nil
	if err := m.run(t); err != nil {
		t.Fatal("retry with a pending login item failed", err)
	}
	if got := managedServiceCalls(m, "unregister"); len(got) != 0 {
		t.Fatalf("retry removed %v", got)
	}
	// Consent that was not granted is never requested a second time.
	if got := managedServiceCalls(m, "register"); len(got) != 0 {
		t.Fatalf("retry registered %v", got)
	}
	if len(*notices) != 1 {
		t.Fatalf("retry notices: %q", *notices)
	}
}

// Turning "open at login" off in Settings writes the declined marker. Setup,
// repair and update runs then neither register the login item again nor
// refuse to finish because it is not registered.
func TestManagedAppBundleKeepsDeclinedLoginItemOff(t *testing.T) {
	m := managedAppBundleFixture(t)
	managedSetupNotices(m)
	if err := os.MkdirAll(m.installer.state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.installer.state, loginDeclinedMarker), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for run := 1; run <= 2; run++ {
		m.calls = nil
		if err := m.run(t); err != nil {
			t.Fatalf("setup run %d refused a declined login item: %v", run, err)
		}
		if got := managedServiceCalls(m, "register"); len(got) != 0 {
			t.Fatalf("setup run %d registered %v despite the declined marker", run, got)
		}
		if m.statuses["login"] != "notRegistered" {
			t.Fatalf("setup run %d left login %s", run, m.statuses["login"])
		}
	}
	// Turning it on again removes the marker, and the next setup registers it.
	if err := os.Remove(filepath.Join(m.installer.state, loginDeclinedMarker)); err != nil {
		t.Fatal(err)
	}
	if err := m.run(t); err != nil || m.statuses["login"] != "enabled" {
		t.Fatalf("setup without the marker left login %s: %v", m.statuses["login"], err)
	}
}

func TestManagedAppBundleRepairAndContinueCompletesWithPendingLogin(t *testing.T) {
	m := managedAppBundleFixture(t)
	managedSetupNotices(m)
	m.approval = "login"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if report := m.installer.preflight(ctx); len(report.Issues) != 0 {
		t.Fatalf("preflight blocked setup: %+v", report.Issues)
	}
	if err := m.installer.repairAndExecute(ctx); err != nil {
		t.Fatal("automatic setup waited for the login approval", err)
	}
	if m.statuses["login"] != "requiresApproval" {
		t.Fatalf("login is %s", m.statuses["login"])
	}
}

// An earlier version registered its helpers with Service Management. Upgrading
// retires every one of them, including a registration that never got approved.
func TestManagedAppBundleMigratesOldRegistrationsAwaitingApproval(t *testing.T) {
	m := managedTestFixture(t)
	if err := m.run(t); err != nil {
		t.Fatal(err)
	}
	i := m.installer
	for _, service := range []string{"queue", "resources", "remote"} {
		m.statuses[service] = "requiresApproval"
	}
	clear(m.loaded)
	m.calls = nil
	managedSetupNotices(m)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if report := i.preflight(ctx); len(report.Issues) != 0 {
		t.Fatalf("an old registration awaiting approval blocked setup: %+v", report.Issues)
	}
	if err := m.run(t); err != nil {
		t.Fatal("an old registration awaiting approval blocked the upgrade", err)
	}
	got := managedServiceCalls(m, "unregister")
	slices.Sort(got)
	// The login item is re-registered after the upgrade, so it is retired too.
	if !slices.Equal(got, []string{"login", "queue", "remote", "resources"}) {
		t.Fatalf("unregistered %v", got)
	}
	for _, service := range []string{"queue", "resources", "remote"} {
		if m.statuses[service] != "notRegistered" {
			t.Fatalf("%s is %s after upgrade", service, m.statuses[service])
		}
	}
	if got := managedServiceCalls(m, "register"); !slices.Equal(got, []string{"login"}) {
		t.Fatalf("registered %v, want only the login item", got)
	}
}

func TestManagedAppBundleUnregistersCrashLoopingRegistrationWithoutProcess(t *testing.T) {
	m := managedTestFixture(t)
	if err := m.run(t); err != nil {
		t.Fatal(err)
	}
	i := m.installer
	// Launchd keeps the registration but never runs it; nothing holds a lock.
	m.statuses["queue"] = "enabled"
	m.loaded["io.went.agent-heavy"] = true
	delete(m.loaded, "io.went.agent-resources")
	m.statuses["resources"] = "notRegistered"
	original := m.services.print
	m.services.print = func(label string) ([]byte, error) {
		if label == "io.went.agent-heavy" && m.loaded[label] {
			return managedCrashLoopOutput(i.domain()), nil
		}
		return original(label)
	}
	m.calls = nil
	managedSetupNotices(m)
	if err := m.run(t); err != nil {
		t.Fatal("a crash-looping registration blocked the retry", err)
	}
	// The login item is re-registered after the upgrade, so it is retired too.
	if got := managedServiceCalls(m, "unregister"); !slices.Equal(got, []string{"queue", "login"}) {
		t.Fatalf("unregistered %v", got)
	}
	if m.loaded["io.went.agent-heavy"] || m.statuses["queue"] != "notRegistered" {
		t.Fatal("the stale registration remained", m.statuses)
	}
	if got := managedServiceCalls(m, "register"); !slices.Equal(got, []string{"login"}) {
		t.Fatalf("registered %v, want only the login item", got)
	}
}

// managedRefusalForLiveProcess runs setup with the helper's registration loaded and a live process, whose executable the
// kernel reports as path or fails to report with err, and returns what it refuses with after checking that nothing changed.
func managedRefusalForLiveProcess(t *testing.T, path string, readErr error) error {
	t.Helper()
	m := managedTestFixture(t)
	if err := m.run(t); err != nil {
		t.Fatal(err)
	}
	i := m.installer
	m.statuses["queue"] = "enabled"
	m.loaded["io.went.agent-heavy"] = true
	loadedProcessAnswers(t, os.Getpid(), path, readErr)
	original := m.services.print
	m.services.print = func(label string) ([]byte, error) {
		if label == "io.went.agent-heavy" && m.loaded[label] {
			// A live process, whose executable is what the kernel is made to say.
			output := strings.Replace(string(managedCrashLoopOutput(i.domain())), "\tstate = spawn scheduled\n", fmt.Sprintf("\tstate = running\n\tpid = %d\n", os.Getpid()), 1)
			return []byte(output), nil
		}
		return original(label)
	}
	before := installTreeWitness(t, i.home)
	m.calls = nil
	err := m.run(t)
	if err == nil {
		t.Fatal("a live process outside this app's helper was unregistered")
	}
	if !reflect.DeepEqual(before, installTreeWitness(t, i.home)) {
		t.Fatal("refusal changed the installation")
	}
	managedRequireNoServiceMutation(t, m.calls)
	return err
}

func TestManagedAppBundleRefusesRegistrationWhoseProcessIsNotThisHelper(t *testing.T) {
	err := managedRefusalForLiveProcess(t, "/private/var/test-self/agent-heavy", nil)
	if !strings.Contains(err.Error(), "differs from the canonical managed helper") {
		t.Fatalf("a process running another executable was refused for another reason: %v", err)
	}
}

// A process the kernel will not read is refused too, and the user is told that, not that the service differs.
func TestManagedAppBundleRefusalNamesAReadFailure(t *testing.T) {
	err := managedRefusalForLiveProcess(t, "", syscall.EIO)
	if !strings.Contains(err.Error(), "cannot be verified") || !strings.Contains(err.Error(), "cannot be read") || !errors.Is(err, syscall.EIO) || strings.Contains(err.Error(), "differs") {
		t.Fatalf("the refusal does not say the process could not be read: %v", err)
	}
}

func TestManagedAppBundlePreflightIgnoresOldRegistrations(t *testing.T) {
	m := managedTestFixture(t)
	if err := m.run(t); err != nil {
		t.Fatal(err)
	}
	i := m.installer
	for _, status := range []string{"requiresApproval", "enabled", "notRegistered"} {
		for _, service := range []string{"queue", "resources", "remote", "login"} {
			m.statuses[service] = status
		}
		clear(m.loaded)
		report := i.preflight(context.Background())
		if len(report.Issues) != 0 {
			t.Fatalf("%s registrations blocked setup: %+v", status, report.Issues)
		}
	}
}

func TestManagedAppBundlePreflightAcceptsLoadedCrashLoopingRegistration(t *testing.T) {
	m := managedTestFixture(t)
	if err := m.run(t); err != nil {
		t.Fatal(err)
	}
	i := m.installer
	m.statuses["queue"] = "enabled"
	m.loaded["io.went.agent-heavy"] = true
	original := m.services.print
	m.services.print = func(label string) ([]byte, error) {
		if label == "io.went.agent-heavy" && m.loaded[label] {
			return managedCrashLoopOutput(i.domain()), nil
		}
		return original(label)
	}
	before := installTreeWitness(t, i.home)
	m.calls = nil
	if report := i.preflight(context.Background()); len(report.Issues) != 0 {
		t.Fatalf("a crash-looping registration blocked setup: %+v", report.Issues)
	}
	if !reflect.DeepEqual(before, installTreeWitness(t, i.home)) {
		t.Fatal("preflight changed the installation")
	}
	managedRequireNoServiceMutation(t, m.calls)
}

// The app stops the daemon when it quits, so an upgrade sees a stopped store
// that may still hold unfinished jobs. Nothing can drain it before the app
// restarts the daemon, whose dirty-restart recovery owns those rows.
func managedSeedUnfinishedQueue(t *testing.T, i *installer, phases ...string) string {
	t.Helper()
	if err := os.MkdirAll(i.state, 0700); err != nil {
		t.Fatal(err)
	}
	store, err := openQueueStore(i.state, true)
	if err != nil {
		t.Fatal(err)
	}
	for index, phase := range phases {
		if _, err := store.db.Exec("INSERT INTO queue_jobs(id,token,task,phase) VALUES(?,?,'{}',?)", 41+index, fmt.Sprintf("fixture-%d", index), phase); err != nil {
			t.Fatal(err)
		}
	}
	store.close()
	return QueueDatabasePath(i.state)
}

func managedQueueRows(t *testing.T, i *installer) string {
	t.Helper()
	store, err := openQueueStore(i.state, false)
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	rows, err := store.db.Query("SELECT id, token, task, phase FROM queue_jobs ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out strings.Builder
	for rows.Next() {
		var id int
		var token, task, phase string
		if err := rows.Scan(&id, &token, &task, &phase); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&out, "%d|%s|%s|%s\n", id, token, task, phase)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func managedRequireSetupComplete(t *testing.T, i *installer) {
	t.Helper()
	for _, name := range []string{"build-info.json"} {
		if _, err := installReadInfo(filepath.Join(i.root, name)); err != nil {
			t.Fatal("setup did not publish its build identity", err)
		}
	}
	if _, err := os.Lstat(filepath.Join(i.root, "installation.json")); err != nil {
		t.Fatal("setup did not record the installation", err)
	}
	if _, err := os.Lstat(filepath.Join(i.root, "install-in-progress.json")); !os.IsNotExist(err) {
		t.Fatalf("setup left its pending marker: %v", err)
	}
}

func TestManagedAppBundleStoppedDaemonWithUnfinishedJobsCompletes(t *testing.T) {
	for _, phase := range []string{"queued", "starting", "running", "outcome"} {
		t.Run(phase, func(t *testing.T) {
			m := managedAppBundleFixture(t)
			managedSetupNotices(m)
			i := m.installer
			managedSeedUnfinishedQueue(t, i, phase, "done")
			before := managedQueueRows(t, i)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if report := i.preflight(ctx); len(report.Issues) != 0 {
				t.Fatalf("a stopped daemon with unfinished jobs blocked setup: %+v", report.Issues)
			}
			if err := i.repairAndExecute(ctx); err != nil {
				t.Fatal("a stopped daemon with unfinished jobs blocked the upgrade", err)
			}
			managedRequireSetupComplete(t, i)
			if after := managedQueueRows(t, i); after != before {
				t.Fatalf("setup changed the queue rows:\nbefore %q\nafter  %q", before, after)
			}
			if got := managedServiceCalls(m, "register"); !slices.Equal(got, []string{"login"}) {
				t.Fatalf("registered %v, want only the login item", got)
			}
		})
	}
}

// An app that quits for an update stops its daemon mid-job and leaves that
// job's receipt and lease markers. Only the restarted daemon clears them.
func TestManagedAppBundleUpgradeAfterInterruptedJobCompletes(t *testing.T) {
	for _, phase := range []string{"running", "outcome"} {
		t.Run(phase, func(t *testing.T) {
			m := managedAppBundleFixture(t)
			managedSetupNotices(m)
			i := m.installer
			if err := m.run(t); err != nil {
				t.Fatal(err)
			}
			managedSeedUnfinishedQueue(t, i, phase)
			marker, retained := managedSeedJobMarkers(t, i)
			i.queueSnapshot = func(context.Context) (Object, error) { return nil, errors.New("queue daemon unavailable") }
			before := managedQueueRows(t, i)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if report := i.preflight(ctx); len(report.Issues) != 0 {
				t.Fatalf("an interrupted job's markers blocked setup: %+v", report.Issues)
			}
			if err := i.repairAndExecute(ctx); err != nil {
				t.Fatal("an interrupted job's markers blocked the upgrade", err)
			}
			managedRequireSetupComplete(t, i)
			if after := managedQueueRows(t, i); after != before {
				t.Fatalf("setup changed the queue rows:\nbefore %q\nafter  %q", before, after)
			}
			for _, filename := range retained {
				if !bytes.Equal(marker, integrationTestRead(t, filename)) {
					t.Fatalf("setup changed %s, which the restarted daemon owns", filename)
				}
			}
		})
	}
}

// managedSeedJobMarkers leaves the receipt and lease markers of job 41.
func managedSeedJobMarkers(t *testing.T, i *installer) ([]byte, []string) {
	t.Helper()
	marker := []byte(`{"task_id":41,"token":"fixture-0"}`)
	retained := []string{filepath.Join(i.state, "receipts/41.json"), filepath.Join(i.state, "execution.slot/agent-heavy-lease.json"), filepath.Join(i.state, "execution.slot/agent-heavy-jobs/41-fixture-0.json")}
	for _, filename := range retained {
		integrationTestWrite(t, filename, marker)
	}
	return marker, retained
}

// Removal retires the daemon for good, so nothing would clear retained markers.
func TestManagedAppBundleRemovalRequiresCompletedCleanup(t *testing.T) {
	m := managedAppBundleFixture(t)
	managedSetupNotices(m)
	if err := m.run(t); err != nil {
		t.Fatal(err)
	}
	i := m.installer
	managedSeedUnfinishedQueue(t, i)
	managedSeedJobMarkers(t, i)
	managedRemovalTarget(i)
	before := installTreeWitness(t, i.home)
	m.calls = nil
	if err := m.run(t); !errors.Is(err, errInstallPendingCleanup) {
		t.Fatalf("removal accepted retained cleanup markers: %v", err)
	}
	if !reflect.DeepEqual(before, installTreeWitness(t, i.home)) {
		t.Fatal("refused removal changed installation or queue custody")
	}
	managedRequireNoServiceMutation(t, m.calls)
}

func TestManagedAppBundleRemovalRequiresStoppedQueueDrained(t *testing.T) {
	for _, phase := range []string{"queued", "starting", "running", "outcome"} {
		t.Run(phase, func(t *testing.T) {
			m := managedAppBundleFixture(t)
			managedSetupNotices(m)
			if err := m.run(t); err != nil {
				t.Fatal(err)
			}
			i := m.installer
			managedSeedUnfinishedQueue(t, i, phase)
			managedRemovalTarget(i)
			before := installTreeWitness(t, i.home)
			m.calls = nil
			if err := m.run(t); err == nil || !strings.Contains(err.Error(), "drained queue") {
				t.Fatalf("removal accepted unfinished %s work: %v", phase, err)
			}
			if !reflect.DeepEqual(before, installTreeWitness(t, i.home)) {
				t.Fatal("refused removal changed installation or queue custody")
			}
			managedRequireNoServiceMutation(t, m.calls)
		})
	}
}

func TestManagedAppBundleCrashLoopingRegistrationWithUnfinishedJobsCompletes(t *testing.T) {
	m := managedTestFixture(t)
	if err := m.run(t); err != nil {
		t.Fatal(err)
	}
	managedSetupNotices(m)
	i := m.installer
	managedSeedUnfinishedQueue(t, i, "running")
	before := managedQueueRows(t, i)
	// Launchd keeps the registration but never runs it, so it answers nothing.
	m.statuses["queue"] = "enabled"
	m.loaded["io.went.agent-heavy"] = true
	original := m.services.print
	m.services.print = func(label string) ([]byte, error) {
		if label == "io.went.agent-heavy" && m.loaded[label] {
			return managedCrashLoopOutput(i.domain()), nil
		}
		return original(label)
	}
	i.queueSnapshot = func(context.Context) (Object, error) { return nil, errors.New("queue daemon unavailable") }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if report := i.preflight(ctx); len(report.Issues) != 0 {
		t.Fatalf("a crash-looping registration with unfinished jobs blocked setup: %+v", report.Issues)
	}
	if err := i.repairAndExecute(ctx); err != nil {
		t.Fatal("a crash-looping registration with unfinished jobs blocked the upgrade", err)
	}
	managedRequireSetupComplete(t, i)
	if after := managedQueueRows(t, i); after != before {
		t.Fatalf("setup changed the queue rows:\nbefore %q\nafter  %q", before, after)
	}
	if m.loaded["io.went.agent-heavy"] || m.statuses["queue"] != "notRegistered" {
		t.Fatal("the stale registration remained", m.statuses)
	}
}

func TestManagedAppBundleStoppedDaemonStillGuardsStoreAndLocks(t *testing.T) {
	t.Run("unsupported schema", func(t *testing.T) {
		m := managedAppBundleFixture(t)
		i := m.installer
		path := managedSeedUnfinishedQueue(t, i, "running")
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec("PRAGMA user_version = 9")
		db.Close()
		if err != nil {
			t.Fatal(err)
		}
		before := installTreeWitness(t, i.home)
		if err := m.run(t); err == nil || !strings.Contains(err.Error(), "Unsupported stopped queue schema") {
			t.Fatal("a downgrade past the stopped store schema was accepted", err)
		}
		if !reflect.DeepEqual(before, installTreeWitness(t, i.home)) {
			t.Fatal("refusal changed the installation")
		}
		managedRequireNoServiceMutation(t, m.calls)
	})
	t.Run("lifetime lock held", func(t *testing.T) {
		m := managedAppBundleFixture(t)
		i := m.installer
		managedSeedUnfinishedQueue(t, i, "running")
		held, err := installLock(i.state, "queue-daemon.lock")
		if err != nil {
			t.Fatal(err)
		}
		defer held.Close()
		if err := m.run(t); err == nil {
			t.Fatal("a daemon holding its lifetime lock was bypassed")
		}
		managedRequireNoServiceMutation(t, m.calls)
	})
}

func TestManagedAppBundleLiveAnsweringDaemonWithRunningJobsStillWaits(t *testing.T) {
	m := managedTestFixture(t)
	if err := m.run(t); err != nil {
		t.Fatal(err)
	}
	i := m.installer
	// A launchd daemon from an older version is registered, loaded and answering.
	m.statuses["queue"] = "enabled"
	m.loaded["io.went.agent-heavy"] = true
	m.tasks["41"] = Object{"id": 41, "status": Object{"Running": Object{}}}
	before := installTreeWitness(t, i.home)
	m.calls = nil
	var drain *installDrainPendingError
	if _, err := i.planManaged(context.Background()); !errors.As(err, &drain) {
		t.Fatal("an answering daemon with a running job did not produce the drain wait", err)
	}
	report := i.preflight(context.Background())
	waiting := false
	for _, issue := range report.Issues {
		if issue.ID == "managed-jobs" {
			waiting = true
		}
		if issue.ID == "managed-setup-blocked" {
			t.Fatalf("a running job blocked setup instead of waiting: %+v", issue)
		}
	}
	if !waiting {
		t.Fatalf("no managed-jobs wait: %+v", report.Issues)
	}
	if !reflect.DeepEqual(before, installTreeWitness(t, i.home)) {
		t.Fatal("waiting changed the installation")
	}
	managedRequireNoServiceMutation(t, m.calls)
}

// The app quit that installs an update leaves a live worker with no daemon. Setup
// must neither wait for it nor touch it: the restarted daemon re-adopts it.
func TestManagedAppBundleUpgradeWithLiveOrphanWorkerCompletes(t *testing.T) {
	m := managedAppBundleFixture(t)
	managedSetupNotices(m)
	i := m.installer
	if err := m.run(t); err != nil {
		t.Fatal(err)
	}
	managedSeedUnfinishedQueue(t, i, "running")
	worker := exec.Command("/bin/sleep", "60")
	ownProcessGroup(worker)
	if err := worker.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = signalProcessGroup(worker.Process.Pid, syscall.SIGKILL); _ = worker.Wait() })
	table, err := identityCensus(processIdentityWording)
	if err != nil {
		t.Fatal(err)
	}
	boot, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	pid := worker.Process.Pid
	record, err := queueJSON(Object{"pgid": pid, "pid": pid, "boot_uuid": boot, "members": []Object{{"pid": pid, "birth": table[pid].Birth}}})
	if err != nil {
		t.Fatal(err)
	}
	store, err := openQueueStore(i.state, true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.db.Exec("UPDATE queue_jobs SET worker=? WHERE id=41", record)
	store.close()
	if err != nil {
		t.Fatal(err)
	}
	managedSeedJobMarkers(t, i)
	i.queueSnapshot = func(context.Context) (Object, error) { return nil, errors.New("queue daemon unavailable") }
	before := managedQueueRows(t, i)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := i.repairAndExecute(ctx); err != nil {
		t.Fatal("a live orphan worker blocked the upgrade", err)
	}
	managedRequireSetupComplete(t, i)
	if after := managedQueueRows(t, i); after != before {
		t.Fatalf("setup changed the queue rows:\nbefore %q\nafter  %q", before, after)
	}
	if err := signalProcess(pid, 0); err != nil {
		t.Fatalf("setup touched the live worker: %v", err)
	}
}
