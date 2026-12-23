package backend

import (
	"strings"
	"testing"
	"time"
)

// Another connection's write lock that outlasts the busy timeout reaches a worker as SQLITE_BUSY, saying which statement it
// was, and only that: the lock's holder is not touched, and once it lets go the same claim succeeds.
func TestAWorkerBlockedPastTheBusyTimeoutSaysWhatItWasDoing(t *testing.T) {
	old := queueBusyTimeout
	queueBusyTimeout = 100 * time.Millisecond
	t.Cleanup(func() { queueBusyTimeout = old })
	g, s := edgeQueueStore(t)
	value := token()
	if err := s.enqueue(0, value, Object{"token": value, "priority": 0, "status": Object{"Queued": Object{}}}, nil); err != nil {
		t.Fatal(err)
	}
	claimed, err := s.claimAttempt(transitionRow(t, s, 0))
	if err != nil {
		t.Fatal(err)
	}
	// The daemon, or any writer, holds the database's write lock.
	holder, err := openQueueStore(g.State, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(holder.close)
	tx, err := holder.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec("UPDATE queue_settings SET dirty=dirty WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	err = s.claimWorker(0, value, claimed.attempt, Object{"pgid": 1})
	if err == nil || !strings.Contains(err.Error(), "SQLITE_BUSY") || !strings.Contains(err.Error(), "Cannot record the worker of job 0") {
		t.Fatalf("a claim blocked past the busy timeout: %v", err)
	}
	if j := transitionRow(t, s, 0); j.phase != "starting" {
		t.Fatalf("a refused claim changed the row: %+v", j)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err = s.claimWorker(0, value, claimed.attempt, Object{"pgid": 1}); err != nil {
		t.Fatalf("the claim did not succeed once the lock was released: %v", err)
	}
}

// Writing a job's private files can stall (a scanner on Windows makes the writes retry for seconds), and must not do it
// holding the database's write lock: every other connection would time out on it. A write from another connection
// goes through while the files are still being published.
func TestEnqueueDoesNotHoldTheWriteLockWhilePublishing(t *testing.T) {
	old := queueBusyTimeout
	queueBusyTimeout = 200 * time.Millisecond
	t.Cleanup(func() { queueBusyTimeout = old })
	g, s := edgeQueueStore(t)
	other, err := openQueueStore(g.State, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.close)
	publishing, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	value := token()
	go func() {
		done <- s.enqueue(0, value, Object{"token": value, "priority": 0, "status": Object{"Queued": Object{}}}, func() error {
			close(publishing)
			<-release // the files are still being written
			return nil
		})
	}()
	<-publishing
	if _, err = other.db.Exec("UPDATE queue_settings SET dirty=1-dirty WHERE id=1"); err != nil {
		t.Fatalf("a write from another connection was blocked while the files were published: %v", err)
	}
	close(release)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if j := transitionRow(t, s, 0); j.phase != "queued" {
		t.Fatalf("the job was not queued: %+v", j)
	}
	// An ID that has a row is refused before anything is published.
	published := false
	if err = s.enqueue(0, token(), Object{"priority": 0, "status": Object{"Queued": Object{}}}, func() error { published = true; return nil }); err == nil || published {
		t.Fatalf("an ID that has a row was published for: %v (published %v)", err, published)
	}
}
