//go:build unix

package backend

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProfileStorageRejectsUnsafeFilesAndSidecars(t *testing.T) {
	source := fixtureProfileStore(t)
	for _, kind := range []string{"symlink", "hardlink", "permissions", "corrupt", "journal-symlink"} {
		t.Run(kind, func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "state")
			if e := os.Mkdir(state, 0700); e != nil {
				t.Fatal(e)
			}
			path := filepath.Join(state, "resource-history.sqlite3")
			var e error
			switch kind {
			case "symlink":
				e = os.Symlink(source.path, path)
			case "hardlink":
				e = os.Link(source.path, path)
			case "permissions":
				e = os.WriteFile(path, []byte("fixture"), 0644)
			case "corrupt":
				e = os.WriteFile(path, []byte("corrupt history"), 0600)
			case "journal-symlink":
				e = os.Symlink(filepath.Join(state, "missing"), path+"-journal")
			}
			if e != nil {
				t.Fatal(e)
			}
			if _, e = NewProfileStore(state, false); e == nil {
				t.Fatalf("Unsafe %s accepted", kind)
			}
		})
	}
	state := filepath.Join(t.TempDir(), "public")
	os.Mkdir(state, 0755)
	os.Chmod(state, 0755)
	if _, e := NewProfileStore(state, false); e == nil {
		t.Fatal("Public history directory accepted")
	}
}
