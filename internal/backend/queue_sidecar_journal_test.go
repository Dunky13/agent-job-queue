package backend

import (
	"runtime"
	"testing"
)

func TestQueuePrivateFilesDuringJournalRetirement(t *testing.T) {
	_, store := edgeQueueStore(t)
	done := make(chan error, 1)
	go func() {
		for range 1000 {
			if _, err := store.db.Exec("UPDATE queue_settings SET dirty=1-dirty WHERE id=1"); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	var observed error
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			if observed != nil {
				t.Fatal(observed)
			}
			return
		default:
			if err := queuePrivateFiles(store.path); err != nil && observed == nil {
				observed = err
				diagnose(t, store.path+"-journal")
			}
			runtime.Gosched()
		}
	}
}
