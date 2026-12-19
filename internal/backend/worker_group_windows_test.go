//go:build windows

package backend

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/winproc"
)

// These are the Windows forms of the fail-closed process-group scenarios the Unix tests cover with real process groups,
// signals and `ps` (TestKillSignalsNothingWhenOwnershipDoesNotVerify, TestReusedGroupBootIsNeverSignalled,
// TestPauseRefusalSendsNoSignal, TestSignalFromAStaleRowAfterTheWorkerExited, TestServingSignalUsesTheGatheredVerdictOnly).
// The group is a worker's Job Object, joined by a fixture child the way a real worker joins it.

// windowsLiveWorker is a record of a live worker whose group is its Job Object, as the worker wrote it.
func windowsLiveWorker(t *testing.T) (Object, int) {
	t.Helper()
	clearHeldGroups(t)
	pid, _ := startFixtureWorker(t)
	boot, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	members, err := ProcessGroupMembers(pid)
	if err != nil || len(members) == 0 {
		t.Fatalf("the worker's group has no members: %v %v", members, err)
	}
	return Object{"pgid": pid, "pid": pid, "boot_uuid": boot, "members": members}, pid
}

// startFixtureLeader starts a worker group's leader with one descendant and returns their PIDs and a way to end the leader.
func startFixtureLeader(t *testing.T) (leaderPID, descendantPID int, endLeader func()) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	leader := exec.Command(exe, "fixture-leader")
	stdin, err := leader.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := leader.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = leader.Start(); err != nil {
		t.Fatal(err)
	}
	var line [64]byte
	n, err := out.Read(line[:])
	if _, scanErr := fmt.Sscanf(string(line[:n]), "leader %d %d", &leaderPID, &descendantPID); err != nil || scanErr != nil {
		_ = leader.Process.Kill()
		t.Fatalf("the leader said %q", line[:n])
	}
	t.Cleanup(func() { killPid(descendantPID) })
	ended := false
	endLeader = func() {
		if !ended {
			ended = true
			_ = stdin.Close()
			_ = leader.Wait()
		}
	}
	t.Cleanup(endLeader)
	return leaderPID, descendantPID, endLeader
}

// A kill never signals a group its record does not name, as when the recorded members are gone and the id now belongs to
// another group.
func TestWindowsKillSignalsNothingWhenOwnershipDoesNotVerify(t *testing.T) {
	d, _, _, _ := corruptedDaemon(t)
	worker, pgid := windowsLiveWorker(t)
	recorded := Object{"pgid": pgid, "pid": pgid, "boot_uuid": worker["boot_uuid"], "members": []Object{{"pid": pgid + 1000000, "birth": fixtureBirth}}}
	if err := d.signal(queueJob{worker: recorded}, syscall.SIGKILL); !errors.Is(err, errGroupOwnershipUnverified) {
		t.Fatalf("an unrelated group was not refused: %v", err)
	}
	states, err := processGroupStates(pgid)
	if err != nil || len(states) == 0 {
		t.Fatalf("the unrelated group was killed: %v %v", states, err)
	}
}

// A record from before a reboot names no process that can still be alive, so its group is never signalled.
func TestWindowsReusedBootIsNeverSignalled(t *testing.T) {
	worker, pgid := windowsLiveWorker(t)
	worker["boot_uuid"] = "wrong-boot"
	if ok, err := VerifyGroupIdentity(worker); ok || err == nil || !strings.Contains(err.Error(), "boot identity changed") {
		t.Fatalf("accepted a reused boot: %v %v", ok, err)
	}
	if states, err := processGroupStates(pgid); err != nil || len(states) == 0 {
		t.Fatalf("an unrelated group was signalled: %v %v", states, err)
	}
}

// Windows has no stop and continue, so a pause is refused before any signal or row change, and the worker keeps running.
func TestWindowsPauseOfARunningJobIsRefusedBeforeAnythingIsSentOrSaved(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	worker, pgid := windowsLiveWorker(t)
	runningWithWorker(t, s, 0, worker)
	before := transitionRow(t, s, 0)
	if _, err := d.control("pause-job", Object{"id": 0}); err == nil || !strings.Contains(err.Error(), "not supported on Windows") {
		t.Fatalf("pause: %v", err)
	}
	requireRowUnchanged(t, s, before)
	if states, err := processGroupStates(pgid); err != nil || len(states) == 0 {
		t.Fatalf("a refused pause disturbed the worker: %v %v", states, err)
	}
}

// A row that is stale after its leader exited, with a descendant its record does not name, is never signalled: the group
// cannot be reopened, but the descendant that still runs keeps the slot rather than being treated as an empty group.
func TestWindowsSignalFromAStaleRowAfterTheLeaderExitedSignalsNothing(t *testing.T) {
	d, _, _, _ := corruptedDaemon(t)
	clearHeldGroups(t)
	leaderPID, descendantPID, endLeader := startFixtureLeader(t)
	birth, err := winproc.Birth(leaderPID)
	if err != nil {
		t.Fatal(err)
	}
	boot, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	// The record names only the leader, as a row read before the descendant started would.
	record := Object{"pgid": leaderPID, "pid": leaderPID, "boot_uuid": boot, "members": []Object{{"pid": leaderPID, "birth": birth}}}
	noteGroupLeader(leaderPID, record["members"])
	t.Cleanup(func() { leaderBirths.Delete(leaderPID) })
	endLeader()
	if err := d.signal(queueJob{worker: record}, syscall.SIGINT); err == nil {
		t.Fatal("a stale row with a surviving descendant was signalled")
	}
	if !pidRunning(descendantPID) {
		t.Fatal("the descendant was signalled")
	}
}

// A restart is adoptable only with a known installed build; without an installer, Windows reads it from the data directory
// and refuses a file another user could write.
func TestWindowsInstalledBuildComesFromAPrivateBuildInfo(t *testing.T) {
	home := t.TempDir()
	restartBuildInfo(t, home, 390)
	data := filepath.Join(home, ".local/share/agent-heavy")
	if got := installedBuild(&Gate{Data: data}); got != 390 {
		t.Fatalf("the installed build was %d, want 390", got)
	}
	testChmod(t, filepath.Join(data, "build-info.json"), 0o666)
	if got := installedBuild(&Gate{Data: data}); got != 0 {
		t.Fatalf("a build-info file others can write was trusted: %d", got)
	}
}

// While serving, the verdict comes from the request's gather, made outside the lock. A row that changed since then, or an
// ungathered request, signals nothing: the Windows form of TestServingSignalUsesTheGatheredVerdictOnly.
func TestWindowsServingSignalUsesTheGatheredVerdictOnly(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	worker, pgid := windowsLiveWorker(t)
	// A record that names a member the group does not have, so verification refuses it.
	recorded := Object{"pgid": pgid, "pid": pgid, "boot_uuid": worker["boot_uuid"], "members": []Object{{"pid": pgid + 1000000, "birth": fixtureBirth}}}
	stale := runningWithWorker(t, s, 0, recorded)
	d.serving = true
	alive := func(what string) {
		t.Helper()
		if states, err := processGroupStates(pgid); err != nil || len(states) == 0 {
			t.Fatalf("%s signalled the group: %v %v", what, states, err)
		}
	}

	if err := d.signal(stale, syscall.SIGTERM); !errors.Is(err, errQueueChanged) {
		t.Fatalf("an ungathered signal must refuse: %v", err)
	}
	alive("an ungathered request")

	d.pre = &queuePre{verdicts: map[verdictKey]groupVerdict{verdictKeyOf(stale): d.verifyOutside(stale.worker)}}
	if err := d.signal(stale, syscall.SIGTERM); !errors.Is(err, errGroupOwnershipUnverified) {
		t.Fatalf("the gathered verdict must give the same refusal as an inline check: %v", err)
	}
	alive("the gathered refusal")

	if err := s.recordOutcome(stale, 130); err != nil {
		t.Fatal(err)
	}
	if err := d.signal(stale, syscall.SIGTERM); err != nil {
		t.Fatalf("a settled row has nothing to signal: %v", err)
	}
	alive("a settled row")
}
