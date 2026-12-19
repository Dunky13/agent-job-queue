package backend

import (
	"path/filepath"
	"testing"
	"time"
)

// WritePrivate replaces by rename, so ReadPrivate must never refuse a file just
// because it was replaced while being read.
func TestReadPrivateSurvivesAConcurrentWritePrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := WritePrivate(path, Object{"n": 1}); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		for n := 2; ; n++ {
			select {
			case <-stop:
				done <- nil
				return
			default:
				if err := WritePrivate(path, Object{"n": n}); err != nil {
					done <- err
					return
				}
			}
		}
	}()
	var readErr error
	for end := time.Now().Add(300 * time.Millisecond); readErr == nil && time.Now().Before(end); {
		_, readErr = ReadPrivate(path)
	}
	close(stop)
	if err := <-done; err != nil {
		t.Fatalf("the writer failed: %v", err)
	}
	if readErr != nil {
		t.Fatalf("a concurrent replacement made a read fail: %v", readErr)
	}
}
