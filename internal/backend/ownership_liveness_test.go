//go:build unix

package backend

import (
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/census"
)

type groupProbeFixture struct {
	probes                    []error
	snapshots                 [][]groupState
	snapshotErrors            []error
	probesRead, snapshotsRead int
}

func (f *groupProbeFixture) run(t *testing.T) (bool, error) {
	t.Helper()
	return groupExistsWith(42, func(pgid int, signal syscall.Signal) error {
		t.Helper()
		if pgid != -42 || signal != 0 {
			t.Fatal("liveness check attempted a signal or wrong process group")
		}
		if f.probesRead >= len(f.probes) {
			t.Fatal("unexpected additional kernel probe")
		}
		e := f.probes[f.probesRead]
		f.probesRead++
		return e
	}, func(pgid int) ([]groupState, error) {
		t.Helper()
		if pgid != 42 || f.snapshotsRead >= len(f.snapshots) {
			t.Fatal("unexpected process snapshot")
		}
		i := f.snapshotsRead
		f.snapshotsRead++
		var e error
		if i < len(f.snapshotErrors) {
			e = f.snapshotErrors[i]
		}
		return f.snapshots[i], e
	})
}
func TestGroupLivenessPreservesUncertainOwnership(t *testing.T) {
	zombie := groupState{101, "same birth", "Z"}
	for _, test := range []struct {
		name    string
		fixture groupProbeFixture
	}{
		{"empty-first-snapshot-still-eperm", groupProbeFixture{probes: []error{syscall.EPERM, syscall.EPERM}, snapshots: [][]groupState{{}}}},
		{"permission-error-with-live-member", groupProbeFixture{probes: []error{syscall.EPERM}, snapshots: [][]groupState{{{101, "same birth", "S"}}}}},
		{"new-pid", groupProbeFixture{probes: []error{syscall.EPERM, syscall.EPERM, syscall.EPERM}, snapshots: [][]groupState{{zombie}, {{102, "other birth", "Z"}}}}},
		{"changed-birth", groupProbeFixture{probes: []error{syscall.EPERM, syscall.EPERM, syscall.EPERM}, snapshots: [][]groupState{{zombie}, {{101, "new birth", "Z"}}}}},
		{"live-second-snapshot", groupProbeFixture{probes: []error{syscall.EPERM, syscall.EPERM, syscall.EPERM}, snapshots: [][]groupState{{zombie}, {{101, "same birth", "S"}}}}},
		{"empty-second-snapshot-still-eperm", groupProbeFixture{probes: []error{syscall.EPERM, syscall.EPERM, syscall.EPERM}, snapshots: [][]groupState{{zombie}, {}}}},
		{"incomplete-first-snapshot", groupProbeFixture{probes: []error{syscall.EPERM}, snapshots: [][]groupState{{}}, snapshotErrors: []error{errors.New("incomplete snapshot")}}},
		{"incomplete-second-snapshot", groupProbeFixture{probes: []error{syscall.EPERM, syscall.EPERM}, snapshots: [][]groupState{{zombie}, {}}, snapshotErrors: []error{nil, errors.New("incomplete snapshot")}}},
		{"missing-birth", groupProbeFixture{probes: []error{syscall.EPERM, syscall.EPERM, syscall.EPERM}, snapshots: [][]groupState{{zombie}, {{101, "", "Z"}}}}},
		{"invalid-pid", groupProbeFixture{probes: []error{syscall.EPERM, syscall.EPERM, syscall.EPERM}, snapshots: [][]groupState{{zombie}, {{1, "same birth", "Z"}}}}},
		{"duplicate-identity", groupProbeFixture{probes: []error{syscall.EPERM, syscall.EPERM, syscall.EPERM}, snapshots: [][]groupState{{zombie, {102, "other birth", "Z"}}, {zombie, zombie}}}},
		{"unexpected-kernel-error", groupProbeFixture{probes: []error{syscall.EIO}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			exists, e := test.fixture.run(t)
			if e == nil || exists {
				t.Fatalf("uncertain ownership was accepted: exists=%v error=%v", exists, e)
			}
		})
	}
}

// Reap the sole owned zombie exactly between the real kernel's EPERM and a
// complete process listing. This reproduces disappearance across observations
// without a scheduler race or a probability-dependent process farm.
func TestGroupLivenessReapedAfterDeniedProbe(t *testing.T) {
	if runtime.GOOS != "darwin" {
		// Linux signals a zombie-only group without EPERM, so the denied-probe path is Darwin-only; the slot stays held.
		cmd := killedChild(t, 0)
		defer cmd.Wait()
		if e := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); e != nil {
			t.Fatal(e)
		}
		zombie := false
		for deadline := time.Now().Add(time.Second); !zombie && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			states, e := processGroupStates(cmd.Process.Pid)
			zombie = e == nil && len(states) == 1 && census.IsZombie(states[0].State)
		}
		if !zombie {
			t.Fatal("owned killed child did not become a zombie")
		}
		if exists, e := GroupExists(cmd.Process.Pid); !exists || e != nil {
			t.Fatalf("a zombie-only group must keep its slot: %v %v", exists, e)
		}
		return
	}
	t.Run("empty-first-snapshot", reapedBeforeFirstSnapshot)
	t.Run("shrinking-second-snapshot", reapedBetweenSnapshots)
}
func killedChild(t *testing.T, pgid int) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("/bin/sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: pgid}
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	return cmd
}
func awaitZombieGroup(t *testing.T, pgid int) {
	t.Helper()
	if e := signalProcessGroup(pgid, syscall.SIGKILL); e != nil {
		t.Fatal(e)
	}
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		e := signalProcessGroup(pgid, 0)
		if errors.Is(e, syscall.EPERM) {
			return
		}
		if e != nil {
			t.Fatalf("unexpected owned group errno before reaping: %v", e)
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("owned killed child did not become a zombie")
}
func reapedBeforeFirstSnapshot(t *testing.T) {
	cmd := killedChild(t, 0)
	pgid := cmd.Process.Pid
	reaped := false
	defer func() {
		if !reaped {
			_ = signalProcessGroup(pgid, syscall.SIGKILL)
			_ = cmd.Wait()
		}
	}()
	awaitZombieGroup(t, pgid)
	probes := []error{}
	var observed []groupState
	exists, e := groupExistsWith(pgid, func(group int, sig syscall.Signal) error {
		e := signalProcess(group, sig)
		probes = append(probes, e)
		return e
	}, func(group int) ([]groupState, error) {
		reaped = true
		_ = cmd.Wait()
		members, e := processGroupStates(group)
		observed = members
		return members, e
	})
	if e != nil || exists {
		t.Fatalf("reaped owned group was not reconciled: exists=%v error=%v kernelProbes=%v completeSnapshot=%+v", exists, e, probes, observed)
	}
	if len(probes) != 2 || !errors.Is(probes[0], syscall.EPERM) || !errors.Is(probes[1], syscall.ESRCH) || len(observed) != 0 {
		t.Fatalf("test did not exercise EPERM -> complete empty snapshot -> ESRCH: probes=%v snapshot=%v", probes, observed)
	}
}
func reapedBetweenSnapshots(t *testing.T) {
	leader := killedChild(t, 0)
	pgid := leader.Process.Pid
	defer func() { _ = signalProcessGroup(pgid, syscall.SIGKILL); _ = leader.Wait() }()
	child := killedChild(t, pgid)
	childReaped := false
	defer func() {
		if !childReaped {
			_ = child.Process.Kill()
			_ = child.Wait()
		}
	}()
	awaitZombieGroup(t, pgid)
	probes := []error{}
	snapshots := [][]groupState{}
	exists, e := groupExistsWith(pgid, func(group int, sig syscall.Signal) error {
		e := signalProcess(group, sig)
		probes = append(probes, e)
		return e
	}, func(group int) ([]groupState, error) {
		members, e := processGroupStates(group)
		snapshots = append(snapshots, members)
		if len(snapshots) == 1 {
			childReaped = true
			_ = child.Wait()
		}
		return members, e
	})
	if e != nil || exists {
		t.Fatalf("shrinking owned zombie group was not reconciled: exists=%v error=%v kernelProbes=%v completeSnapshots=%+v", exists, e, probes, snapshots)
	}
	if len(snapshots) != 2 || len(snapshots[0]) != 2 || len(snapshots[1]) != 1 || snapshots[1][0].PID != pgid || len(probes) < 2 || !errors.Is(probes[0], syscall.EPERM) || !errors.Is(probes[1], syscall.EPERM) {
		t.Fatalf("test did not exercise a strict owned zombie subset: probes=%v snapshots=%+v", probes, snapshots)
	}
}

func TestGroupLivenessAuthoritativeKernelResults(t *testing.T) {
	zombie := groupState{101, "same birth", "Z"}
	for _, test := range []struct {
		name    string
		fixture groupProbeFixture
		exists  bool
	}{
		{"live", groupProbeFixture{probes: []error{nil}}, true},
		{"absent", groupProbeFixture{probes: []error{syscall.ESRCH}}, false},
		{"gone-after-zombie-snapshot", groupProbeFixture{probes: []error{syscall.EPERM, syscall.ESRCH}, snapshots: [][]groupState{{zombie}}}, false},
		{"live-after-zombie-snapshot", groupProbeFixture{probes: []error{syscall.EPERM, nil}, snapshots: [][]groupState{{zombie}}}, true},
		{"stable-zombies", groupProbeFixture{probes: []error{syscall.EPERM, syscall.EPERM}, snapshots: [][]groupState{{zombie}, {zombie}}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			exists, e := test.fixture.run(t)
			if e != nil || exists != test.exists {
				t.Fatalf("kernel liveness result lost: exists=%v error=%v", exists, e)
			}
		})
	}
}

func TestLinuxBootIdentityWording(t *testing.T) {
	readFailure := errors.New("open /proc: denied")
	for name, test := range map[string]struct {
		err  error
		want string
	}{
		"invalid": {census.ErrInvalidBootID, "Invalid boot identity; shared slot retained"},
		"read":    {readFailure, readFailure.Error()},
	} {
		_, err := linuxBootIdentity(func() (string, error) { return "", test.err })
		if err == nil || err.Error() != test.want {
			t.Errorf("%s: %v, want %q", name, err, test.want)
		}
	}
}

// Right after a SIGKILL Darwin denies the probe while members are still leaving:
// some are reaped-pending zombies, others are exiting and not yet listed as Z. The
// verdict says "undecided", never "gone" and never "ours to signal".
func TestGroupLivenessLeavingMembersAreUndecided(t *testing.T) {
	fixture := groupProbeFixture{
		probes:    []error{syscall.EPERM},
		snapshots: [][]groupState{{{101, "same birth", "Z"}, {102, "same birth", "S"}}},
	}
	exists, e := fixture.run(t)
	if exists || !errors.Is(e, errGroupLivenessUndecided) {
		t.Fatalf("a group still leaving was not reported undecided: exists=%v error=%v", exists, e)
	}
}

// Cleanup has just killed the group, so a verdict that is undecided only means it
// is still leaving: the wait goes on and the group is then seen gone.
func TestWaitGroupDepartureOutlastsUndecidedVerdicts(t *testing.T) {
	verdicts := []error{errGroupLivenessUndecided, errGroupLivenessUndecided, nil}
	calls := 0
	e := waitGroupDeparture(42, 5*time.Second, func(pgid int) (bool, error) {
		defer func() { calls++ }()
		if pgid != 42 || calls >= len(verdicts) {
			t.Fatalf("unexpected check %d of group %d", calls, pgid)
		}
		return false, verdicts[calls]
	})
	if e != nil || calls != len(verdicts) {
		t.Fatalf("a departing group was not waited for: error=%v checks=%d", e, calls)
	}
}

// A group that never settles keeps its lock, and any other failure ends the wait.
func TestWaitGroupDepartureFailsClosed(t *testing.T) {
	e := waitGroupDeparture(42, 250*time.Millisecond, func(int) (bool, error) { return false, errGroupLivenessUndecided })
	if !errors.Is(e, errGroupLivenessUndecided) {
		t.Fatalf("a group that stayed undecided was released: %v", e)
	}
	e = waitGroupDeparture(42, 250*time.Millisecond, func(int) (bool, error) { return true, nil })
	if e != nil {
		t.Fatalf("a group still present at the deadline is the release check's to refuse, not the wait's: %v", e)
	}
	failure := errors.New("listing failed")
	calls := 0
	e = waitGroupDeparture(42, 5*time.Second, func(int) (bool, error) { calls++; return false, failure })
	if !errors.Is(e, failure) || calls != 1 {
		t.Fatalf("another failure did not end the wait: error=%v checks=%d", e, calls)
	}
}

// A group that is undecided and then present to the deadline is not released: the
// wait ends cleanly and the release check refuses it, with the lease still held.
func TestWaitGroupDepartureLeavesAPresentGroupToTheReleaseCheck(t *testing.T) {
	g := testGate(t)
	worker, pgid, _ := liveWorkerRunning(t, `while :; do sleep 1; done`)
	m := marker(1)
	for _, key := range []string{"pgid", "pid", "boot_uuid", "members"} {
		m[key] = worker[key]
	}
	m["initial_members"] = worker["members"]
	if ok, err := AcquireLease(g, m, 1); err != nil || !ok {
		t.Fatalf("acquire %v %v", ok, err)
	}
	calls := 0
	e := waitGroupDeparture(pgid, 250*time.Millisecond, func(int) (bool, error) {
		defer func() { calls++ }()
		if calls == 0 {
			return false, errGroupLivenessUndecided
		}
		return true, nil
	})
	if e != nil || calls < 2 {
		t.Fatalf("a present group ended the wait with an error, or the verdicts were not both seen: error=%v checks=%d", e, calls)
	}
	e = releaseCompletedLease(g, 1, m)
	if e == nil || !strings.Contains(e.Error(), "remains; shared slot retained") {
		t.Fatalf("a live group's lease was not retained: %v", e)
	}
	if held, err := ValidateMarker(g, 1); err != nil || held == nil {
		t.Fatalf("the lease was released while its group lives: %v %v", held, err)
	}
}
