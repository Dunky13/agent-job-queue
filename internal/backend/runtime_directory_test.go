//go:build unix

package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRuntimeParentChecksOwnerAndMode(t *testing.T) {
	root := t.TempDir()
	if err := requireRuntimeParent(filepath.Join(root, "1000")); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("a missing /run/user/<uid> must fail visibly: %v", err)
	}
	private := filepath.Join(root, "private")
	if err := os.Mkdir(private, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := requireRuntimeParent(private); err != nil {
		t.Fatalf("a private directory of the user was refused: %v", err)
	}
	open := filepath.Join(root, "open")
	if err := os.Mkdir(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(private, link); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"group and other access": open, "symlink": link} {
		if err := requireRuntimeParent(path); err == nil || !strings.Contains(err.Error(), "Unsafe") {
			t.Errorf("%s was accepted: %v", name, err)
		}
	}
}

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
