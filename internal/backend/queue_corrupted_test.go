package backend

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Rows here are corrupted with raw SQL on purpose: no strict store method can
// write them. The daemon settles such a row and logs it once.

func corruptStatus(t *testing.T, s *queueStore, id int, status Object) queueJob {
	t.Helper()
	j := transitionRow(t, s, id)
	j.task["status"] = status
	data, err := queueJSON(j.task)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE queue_jobs SET task=? WHERE id=?", data, id); err != nil {
		t.Fatal(err)
	}
	return transitionRow(t, s, id)
}

func corruptTask(t *testing.T, s *queueStore, id int, task string) queueJob {
	t.Helper()
	if _, err := s.db.Exec("UPDATE queue_jobs SET task=? WHERE id=?", task, id); err != nil {
		t.Fatal(err)
	}
	return transitionRow(t, s, id)
}

// exitedWorker is the marker of a process group that has already gone.
func exitedWorker(t *testing.T) Object {
	t.Helper()
	command := exec.Command(testTrue)
	ownTestProcess(command)
	if err := command.Run(); err != nil {
		t.Fatal(err)
	}
	boot, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return Object{"pgid": command.Process.Pid, "pid": command.Process.Pid, "boot_uuid": boot, "members": []Object{}}
}

// liveWorker runs a verified process group that ignores SIGINT, so only SIGKILL
// ends it.
func liveWorker(t *testing.T) (Object, int, <-chan struct{}) {
	t.Helper()
	ready := filepath.Join(t.TempDir(), "ready")
	process := exec.Command(testShell, "-c", `trap '' INT; touch "$1"; while :; do sleep 1; done`, "fixture", ready)
	ownTestProcess(process)
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := process.Process.Pid
	t.Cleanup(func() { _ = signalProcessGroup(pgid, syscall.SIGKILL) })
	exited := make(chan struct{})
	go func() { _ = process.Wait(); close(exited) }()
	fixtureUntil(t, 8*time.Second, func() bool { _, err := os.Stat(ready); return err == nil })
	boot, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	members, err := ProcessGroupMembers(pgid)
	if err != nil {
		t.Fatal(err)
	}
	return Object{"pgid": pgid, "pid": pgid, "boot_uuid": boot, "members": members}, pgid, exited
}

func runningWithWorker(t *testing.T, s *queueStore, id int, worker Object) queueJob {
	t.Helper()
	j := transitionCommand(t, s, id, "starting")
	if err := s.claimWorker(j.id, j.token, j.attempt, worker); err != nil {
		t.Fatal(err)
	}
	return transitionRow(t, s, id)
}

func corruptedTick(t *testing.T, d *queueDaemon) {
	t.Helper()
	d.mu.Lock()
	err := d.tick()
	d.mu.Unlock()
	if err != nil {
		t.Fatalf("a corrupted row stopped the tick: %v", err)
	}
	d.cleanup.Wait()
}

// tickingForClient keeps the daemon working while Cancel() polls it from outside.
func tickingForClient(t *testing.T, d *queueDaemon) func() {
	t.Helper()
	start := make(chan struct{})
	close(start)
	return ticksFrom(d, start)
}

// tickingAfter holds ticks until the daemon has replied to op, or to anything when
// op is empty. A tick that came first would settle a row whose worker has exited
// with 125, before Cancel has read it or sent a cancel.
func tickingAfter(op string) func(*testing.T, *queueDaemon) func() {
	return func(t *testing.T, d *queueDaemon) func() {
		t.Helper()
		replied := make(chan struct{})
		var once sync.Once
		control := d.g.queueControl
		d.g.queueControl = func(name string, payload Object) (Object, error) {
			reply, err := control(name, payload)
			if op == "" || name == op {
				once.Do(func() { close(replied) })
			}
			return reply, err
		}
		return ticksFrom(d, replied)
	}
}

func ticksFrom(d *queueDaemon, start <-chan struct{}) func() {
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-stop:
			return
		case <-start:
		}
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				d.mu.Lock()
				_ = d.tick()
				d.mu.Unlock()
			}
		}
	}()
	return func() {
		close(stop)
		<-stopped
		d.cleanup.Wait()
	}
}

func cancelledExit(t *testing.T, d *queueDaemon, id int) int {
	t.Helper()
	raw, err := ReadPrivate(filepath.Join(d.g.Cancelled, fmt.Sprintf("%d.json", id)))
	if err != nil {
		t.Fatal(err)
	}
	code, _ := integer(raw["exit_code"])
	return code
}

// The settling methods cannot become a way around the strict ones.
func TestQueueStoreOverwriteRefusesHealthyRowsAndKeepsGuards(t *testing.T) {
	_, s := edgeQueueStore(t)
	const at = "2026-11-02T00:00:00Z"
	command := transitionCommand(t, s, 0, "running")
	lease := transitionLease(t, s, 1, "running")
	published := transitionCommand(t, s, 2, "outcome")
	finished := transitionCommand(t, s, 3, "done")
	for name, attempt := range map[string]error{
		"outcome on a healthy command":  s.overwriteOutcome(command, 1),
		"outcome on a healthy lease":    s.overwriteOutcome(lease, 1),
		"outcome on a published result": s.overwriteOutcome(published, 1),
		"outcome on a finished row":     s.overwriteOutcome(finished, 1),
		"lease end on a healthy lease":  s.overwriteLeaseEnd(lease, at),
		"lease end on a command":        s.overwriteLeaseEnd(command, at),
		"cancel on a healthy command":   s.overwriteCancelled(command),
		"cancel on a finished row":      s.overwriteCancelled(finished),
	} {
		if !errors.Is(attempt, errQueueIllegalTransition) {
			t.Fatalf("%s: %v", name, attempt)
		}
	}
	for _, row := range []queueJob{command, lease, published, finished} {
		requireRowUnchanged(t, s, row)
	}
}

func TestQueueStoreOverwriteKeepsStaleGuards(t *testing.T) {
	_, s := edgeQueueStore(t)
	transitionCommand(t, s, 0, "starting")
	view := corruptStatus(t, s, 0, Object{"Queued": Object{}})
	if err := s.overwriteOutcome(view, 125); err != nil {
		t.Fatal(err)
	}
	settled := transitionRow(t, s, 0)
	if err := s.overwriteOutcome(view, 130); !errors.Is(err, errQueueChanged) {
		t.Fatalf("stale overwrite: %v", err)
	}
	if err := s.overwriteCancelled(view); !errors.Is(err, errQueueChanged) {
		t.Fatalf("stale cancel: %v", err)
	}
	requireRowUnchanged(t, s, settled)
	transitionLease(t, s, 1, "running")
	lease := corruptStatus(t, s, 1, Object{"Queued": Object{}})
	if err := s.overwriteLeaseEnd(lease, "2026-11-02T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if err := s.overwriteLeaseEnd(lease, "2026-11-02T01:00:00Z"); !errors.Is(err, errQueueChanged) {
		t.Fatalf("stale lease end: %v", err)
	}
}

func TestQueueStoreStatusMethodsRefuseOutsideTheirPhases(t *testing.T) {
	_, s := edgeQueueStore(t)
	lease := transitionLease(t, s, 0, "queued")
	if err := s.setWaiting(lease, true); !errors.Is(err, errQueueIllegalTransition) {
		t.Fatalf("a lease was stashed: %v", err)
	}
	if err := s.setPaused(lease, true); !errors.Is(err, errQueueIllegalTransition) {
		t.Fatalf("a lease was paused: %v", err)
	}
	starting := transitionCommand(t, s, 1, "starting")
	if err := s.setWaiting(starting, true); !errors.Is(err, errQueueIllegalTransition) {
		t.Fatalf("a claimed job was stashed: %v", err)
	}
	queued := transitionCommand(t, s, 2, "queued")
	if err := s.setPaused(queued, true); !errors.Is(err, errQueueIllegalTransition) {
		t.Fatalf("a queued job was paused: %v", err)
	}
	done := transitionCommand(t, s, 3, "done")
	if err := s.markCancelled(done); !errors.Is(err, errQueueIllegalTransition) {
		t.Fatalf("a done job was cancelled: %v", err)
	}
	for _, row := range []queueJob{lease, starting, queued, done} {
		requireRowUnchanged(t, s, row)
	}
	stale := transitionRow(t, s, 2)
	if err := s.recordOutcome(transitionRow(t, s, 2), 130); err != nil {
		t.Fatal(err)
	}
	if err := s.markCancelled(stale); !errors.Is(err, errQueueChanged) {
		t.Fatalf("a stale cancel request: %v", err)
	}
}

// Captured from main at 7b4b27c on this same fixture, so a healthy snapshot stays
// byte-identical.
const healthySnapshotOnMain = `{"groups":{"default":{"dirty":0,"imported":0,"next_id":5,"parallel_tasks":8,"status":"Running"}},"lanes":{"default":{"concurrency":8,"held":0,"label":"Default","name":"default","plugin":null,"priority":0,"removed":false,"reservation":{"cpuPercent":0,"memoryMiB":0},"running":1,"sharesLimit":true,"ttlSeconds":0,"waiting":1},"qa":{"concurrency":4,"held":0,"label":"qa","name":"qa","plugin":"qa","priority":0,"removed":false,"reservation":{"cpuPercent":0,"memoryMiB":0},"running":0,"sharesLimit":true,"ttlSeconds":0,"waiting":1}},"plugins":[{"error":null,"lanes":["qa"],"loaded":true,"name":"qa","warning":null}],"tasks":{"1":{"priority":0,"status":{"Queued":{}},"token":"00000000000000000000000000000001"},"2":{"priority":0,"status":{"Running":{"start":"2026-11-02T00:00:00Z"}},"token":"00000000000000000000000000000002"},"3":{"priority":0,"status":{"Done":{"result":"Success"}}},"4":{"kind":"lease","lane":"qa","lease":{"state":"queued"},"priority":0,"status":{"Queued":{}}}}}`

// Counting a row raises the ceiling, so an unreadable one stays uncounted. A live
// worker still counts against the ceiling through its slot member.
func TestLeaseCapacityWithUnreadableRows(t *testing.T) {
	group := func(limit int) Object {
		return Object{"default": Object{"parallel_tasks": limit, "status": "Running"}}
	}
	running := Object{"priority": 0, "status": Object{"Running": Object{}}}
	for _, test := range []struct {
		name  string
		limit int
		tasks Object
		want  int
	}{
		{"unreadable rows leave the limit", 1, Object{"1": Object{"priority": 0}, "2": Object{"group": "default"}}, 1},
		{"unreadable rows add nothing to what is admitted", 1, Object{"1": running, "2": running, "3": Object{"priority": 0}}, 2},
		{"readable rows still count as on main", 1, Object{"1": running, "2": running}, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			g := testGate(t)
			fakeQueue(t, g, Object{"tasks": test.tasks, "groups": group(test.limit)})
			capacity, err := LeaseCapacity(g)
			if err != nil {
				t.Fatalf("an unreadable row failed the worker: %v", err)
			}
			if capacity != test.want {
				t.Fatalf("capacity %d, want %d", capacity, test.want)
			}
		})
	}
	t.Run("a live member with an unreadable row still fills the ceiling", func(t *testing.T) {
		g := testGate(t)
		fakeQueue(t, g, Object{"tasks": Object{"1": Object{"priority": 0}, "2": running}, "groups": group(1)})
		boot, err := BootIdentity()
		if err != nil {
			t.Fatal(err)
		}
		member := marker(1)
		member["boot_uuid"] = boot
		if acquired, err := AcquireLease(g, member, 1); err != nil || !acquired {
			t.Fatalf("first member: %v %v", acquired, err)
		}
		capacity, err := LeaseCapacity(g)
		if err != nil {
			t.Fatal(err)
		}
		next := marker(2)
		next["boot_uuid"] = boot
		if acquired, err := AcquireLease(g, next, capacity); err != nil || acquired {
			t.Fatalf("a job joined a full slot at capacity %d: %v %v", capacity, acquired, err)
		}
	})
}

func processStopped(t *testing.T, pid int) bool {
	t.Helper()
	return strings.HasPrefix(testProcessState(pid), "T")
}
