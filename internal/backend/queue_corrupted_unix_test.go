//go:build unix

package backend

import (
	"strings"
	"testing"
	"time"
)

// Tick and the client's Cancel both leave a verified live process alone until it
// has really gone, and neither reports cancelled before then.
func TestCorruptedRowWithLiveProcessIsNotSettledAway(t *testing.T) {
	t.Run("tick", func(t *testing.T) {
		d, s, _, _ := corruptedDaemon(t)
		worker, pgid, _ := liveWorker(t)
		runningWithWorker(t, s, 0, worker)
		before := corruptStatus(t, s, 0, Object{"Queued": Object{}})
		for range 3 {
			corruptedTick(t, d)
		}
		requireRowUnchanged(t, s, before)
		if err := signalProcessGroup(pgid, 0); err != nil {
			t.Fatalf("tick touched a live process: %v", err)
		}
	})
	t.Run("Cancel escalates and settles after exit", func(t *testing.T) {
		d, s, _, _ := corruptedDaemon(t)
		worker, pgid, exited := liveWorker(t)
		j := runningWithWorker(t, s, 0, worker)
		corruptStatus(t, s, 0, Object{"Queued": Object{}})
		mustWrite(t, d.g.ReceiptPath(0), Object{"task_id": 0, "token": j.token})
		stop := tickingForClient(t, d)
		defer stop()
		result := make(chan error, 1)
		go func() { result <- Cancel(d.g, 0) }()
		// SIGINT is ignored, so the row must still be running before the escalation.
		time.Sleep(time.Second)
		if current := transitionRow(t, s, 0); current.phase != "running" || !boolean(current.task["cancelled"]) {
			t.Fatalf("settled while its process lived, or lost the request: %+v", current)
		}
		if err := signalProcessGroup(pgid, 0); err != nil {
			t.Fatalf("process should ignore SIGINT: %v", err)
		}
		if err := <-result; err != nil {
			t.Fatalf("Cancel: %v", err)
		}
		<-exited
		current := transitionRow(t, s, 0)
		if current.phase != "done" || current.outcome.Int64 != 130 || cancelledExit(t, d, 0) != 130 {
			t.Fatalf("settled row: %+v", current)
		}
	})
	t.Run("Cancel on a Done reading row reports no false cancel", func(t *testing.T) {
		// The refusal arrives when the cleanup window ends, so end it early. The
		// daemon's lane clock is frozen and the Done branch never signals, so a
		// shorter window observes the same unsignalled worker and unchanged row.
		oldWindow := queueCleanupWindow
		queueCleanupWindow = 3 * time.Second
		t.Cleanup(func() { queueCleanupWindow = oldWindow })
		d, s, _, _ := corruptedDaemon(t)
		worker, pgid, _ := liveWorker(t)
		j := runningWithWorker(t, s, 0, worker)
		before := corruptStatus(t, s, 0, Object{"Done": Object{"result": "Success"}})
		mustWrite(t, d.g.ReceiptPath(0), Object{"task_id": 0, "token": j.token})
		stop := tickingForClient(t, d)
		defer stop()
		if err := Cancel(d.g, 0); err == nil || !strings.Contains(err.Error(), "cleanup is not confirmed") {
			t.Fatalf("a live process was reported cancelled: %v", err)
		}
		requireRowUnchanged(t, s, before)
		if err := signalProcessGroup(pgid, 0); err != nil {
			t.Fatalf("process was signalled: %v", err)
		}
	})
}
