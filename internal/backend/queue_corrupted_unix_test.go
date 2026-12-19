//go:build unix

package backend

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A real daemon starts with corrupted rows, runs another job and keeps serving.
func TestRealDaemonStartsWithCorruptedStartingRows(t *testing.T) {
	f := daemonAcceptance(t)
	if err := f.daemon.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := f.daemon.Wait(); err != nil {
		t.Fatal(err)
	}
	s, err := openQueueStore(f.gate.State, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	for id, task := range map[int]string{
		40: `{"priority":0,"status":{"Queued":{}}}`,
		41: `{"priority":0,"status":{"Done":{"result":"Success"}}}`,
		42: `{"kind":"lease","lane":"gone","status":{"Running":{}},"lease":{"state":"held"}}`,
		43: `{"priority":0}`,
	} {
		if _, err = s.db.Exec("INSERT INTO queue_jobs(id,token,task,attempt,phase) VALUES(?,?,?,?,'starting')", id, strings.Repeat("c", 30)+fmt.Sprint(id), task, strings.Repeat("d", 32)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.db.Exec("UPDATE queue_settings SET next_id=44 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	queueRestartFixture(t, f)
	if output := f.launch(testShell, "-c", "printf ran").wait(t, 0); output != "ran" {
		t.Fatalf("another job did not run: %q", output)
	}
	for _, id := range []int{40, 41, 43} {
		id := id
		fixtureUntil(t, 8*time.Second, func() bool { return transitionRow(t, s, id).phase == "done" })
		if j := transitionRow(t, s, id); j.outcome.Int64 != 125 {
			t.Fatalf("row %d: %+v", id, j)
		}
	}
	if j := transitionRow(t, s, 42); j.phase != "outcome" || j.outcome.Int64 != 125 {
		t.Fatalf("lease row: %+v", j)
	}
}

// A real daemon at limit 1 starts through recover() with one unreadable row, and a
// job submitted afterwards must still run: on main, LeaseCapacity failed it with 125.
func TestRealDaemonJobRunsPastUnreadableRowAtLimitOne(t *testing.T) {
	stoppedAtLimitOne := func(t *testing.T) (*daemonFixture, *queueStore) {
		t.Helper()
		f := daemonAcceptance(t)
		if _, err := f.gate.QueueControl("limit", Object{"limit": 1}); err != nil {
			t.Fatal(err)
		}
		if err := f.daemon.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		if err := f.daemon.Wait(); err != nil {
			t.Fatal(err)
		}
		s, err := openQueueStore(f.gate.State, false)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.close)
		return f, s
	}
	insert := func(t *testing.T, s *queueStore, phase, task string, worker, outcome any) {
		t.Helper()
		if _, err := s.db.Exec("INSERT INTO queue_jobs(id,token,task,attempt,phase,worker,outcome) VALUES(40,?,?,?,?,?,?)", strings.Repeat("c", 32), task, strings.Repeat("d", 32), phase, worker, outcome); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec("UPDATE queue_settings SET next_id=41 WHERE id=1"); err != nil {
			t.Fatal(err)
		}
	}
	const command, lease = `{"priority":0}`, `{"kind":"lease","lane":"gone","priority":0,"lease":{"state":"held"}}`
	for _, test := range []struct {
		name, phase, task string
		exited            bool
		outcome           any
	}{
		{"queued", "queued", command, false, nil},
		{"starting", "starting", command, false, nil},
		{"running with an exited worker", "running", command, true, nil},
		{"outcome", "outcome", command, false, 7},
		{"done", "done", command, false, 7},
		{"queued lease", "queued", lease, false, nil},
		{"granted lease", "running", lease, false, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			f, s := stoppedAtLimitOne(t)
			var worker any
			if test.exited {
				data, err := queueJSON(exitedWorker(t))
				if err != nil {
					t.Fatal(err)
				}
				worker = data
			}
			insert(t, s, test.phase, test.task, worker, test.outcome)
			queueRestartFixture(t, f)
			if output := f.launch(testShell, "-c", "printf ran").wait(t, 0); output != "ran" {
				t.Fatalf("a job after the row did not run: %q", output)
			}
			fixtureUntil(t, 8*time.Second, func() bool { return transitionRow(t, s, 40).phase == "done" })
		})
	}
	t.Run("running with a verified live worker keeps its slot", func(t *testing.T) {
		f, s := stoppedAtLimitOne(t)
		worker, pgid, exited := liveWorker(t)
		data, err := queueJSON(worker)
		if err != nil {
			t.Fatal(err)
		}
		insert(t, s, "running", command, data, nil)
		before := transitionRow(t, s, 40)
		queueRestartFixture(t, f)
		started := filepath.Join(f.root, "started")
		client := f.launch(testShell, "-c", `touch "$1"; printf ran`, "fixture", started)
		time.Sleep(time.Second)
		requireRowUnchanged(t, s, before)
		if _, err = os.Stat(started); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a job took the slot of a live worker: %v", err)
		}
		if err = signalProcessGroup(pgid, 0); err != nil {
			t.Fatalf("the live worker was signalled: %v", err)
		}
		if err = signalProcessGroup(pgid, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		<-exited
		if output := client.wait(t, 0); output != "ran" {
			t.Fatalf("the waiting job did not run: %q", output)
		}
	})
}
