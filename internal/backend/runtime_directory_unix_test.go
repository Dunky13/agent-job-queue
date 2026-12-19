//go:build unix

package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
