//go:build unix

package backend

import (
	"os"
	"testing"
)

func TestProfileCollectionRejectsReplacedFilesAndUnsafeSidecars(t *testing.T) {
	for _, kind := range []string{"replacement", "symlink", "permissions", "sidecar", "directory"} {
		t.Run(kind, func(t *testing.T) {
			store := fixtureProfileStore(t)
			c := mustProfileCollection(t, store, collectionRequests(fixtureIdentity()))
			var e error
			switch kind {
			case "replacement", "symlink":
				moved := store.path + ".old"
				if e = os.Rename(store.path, moved); e != nil {
					t.Fatal(e)
				}
				if kind == "symlink" {
					e = os.Symlink(moved, store.path)
				} else {
					var contents []byte
					contents, e = os.ReadFile(moved)
					if e == nil {
						e = os.WriteFile(store.path, contents, 0600)
					}
				}
			case "permissions":
				e = os.Chmod(store.path, 0644)
			case "sidecar":
				e = os.Symlink(store.path, store.path+"-journal")
			case "directory":
				e = os.Chmod(store.state, 0755)
			}
			if e != nil {
				t.Fatal(e)
			}
			if valid, release, e := c.Validate(); e == nil {
				release()
				t.Fatalf("Unsafe %s validated: %v", kind, valid)
			}
		})
	}
}
