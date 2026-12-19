//go:build unix

package backend

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestQueueEdgeRejectUnsafeDatabaseAndSidecars(t *testing.T) {
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		for _, kind := range []string{"symlink", "hardlink", "public"} {
			t.Run(fmt.Sprintf("%s/%s", suffix, kind), func(t *testing.T) {
				g := testGate(t)
				s, err := openQueueStore(g.State, true)
				if err != nil {
					t.Fatal(err)
				}
				s.close()
				path := QueueDatabasePath(g.State) + suffix
				if suffix == "" {
					if err = os.Remove(path); err != nil {
						t.Fatal(err)
					}
				}
				target := filepath.Join(g.State, "harmless-target")
				if err = os.WriteFile(target, []byte("sentinel"), 0600); err != nil {
					t.Fatal(err)
				}
				switch kind {
				case "symlink":
					err = os.Symlink(target, path)
				case "hardlink":
					err = os.Link(target, path)
				case "public":
					err = os.WriteFile(path, []byte("sentinel"), 0644)
					if err == nil {
						err = os.Chmod(path, 0644)
					}
				}
				if err != nil {
					t.Fatal(err)
				}
				got, err := openQueueStore(g.State, false)
				if got != nil {
					got.close()
				}
				if err == nil {
					t.Fatal("accepted unsafe database or sidecar")
				}
				data, err := os.ReadFile(target)
				if err != nil || string(data) != "sentinel" {
					t.Fatalf("unsafe target changed: %q %v", data, err)
				}
			})
		}
	}
}
