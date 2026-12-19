//go:build unix

package backend

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkloadIdentityLinkedCheckoutPathsAndToolReplacement(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	common := filepath.Join(root, "common")
	first := filepath.Join(root, "first")
	second := filepath.Join(root, "second")
	for _, p := range []string{bin, common, first, second} {
		os.Mkdir(p, 0700)
	}
	git := `#!/bin/sh
case "$4" in
 --path-format=absolute) printf '%s\n%s\n' "$2" "` + common + `" ;;
 HEAD) printf '%s\n' revision-fixture ;;
 *) exit 1 ;;
esac
`
	if e := os.WriteFile(filepath.Join(bin, "git"), []byte(git), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", bin)
	for _, p := range []string{first, second} {
		os.WriteFile(filepath.Join(p, "package.json"), []byte(`{"scripts":{"test":"fixture"}}`), 0600)
	}
	a := identityForTest(t, []string{"npm", "test", "--prefix=" + first}, first, map[string]string{"PATH": "/nonexistent", "CUSTOM": first + "/file"})
	b := identityForTest(t, []string{"npm", "test", "--prefix=" + second}, second, map[string]string{"PATH": "/nonexistent", "CUSTOM": second + "/file"})
	if profileDirectoryScope(first) != profileDirectoryScope(second) {
		t.Fatal("Linked worktrees do not share a learning scope")
	}
	if a["family"] != b["family"] || a["variant"] != b["variant"] {
		t.Fatalf("Linked checkout names leaked into identity: %v %v", a, b)
	}
	os.WriteFile(filepath.Join(second, "package.json"), []byte(`{"scripts":{"test":"changed"}}`), 0600)
	changed := identityForTest(t, []string{"npm", "test", "--prefix=" + second}, second, map[string]string{"PATH": "/nonexistent", "CUSTOM": second + "/file"})
	if changed["family"] != a["family"] || changed["variant"] == a["variant"] {
		t.Fatal("Definition change did not keep family/separate variant")
	}
	executable := filepath.Join(bin, "tool")
	os.WriteFile(executable, []byte("#!/bin/sh\nexit 0\n"), 0700)
	a = identityForTest(t, []string{executable, "test"}, first, map[string]string{"PATH": bin})
	os.WriteFile(executable, []byte("#!/bin/sh\nexit 100\n"), 0700)
	b = identityForTest(t, []string{executable, "test"}, first, map[string]string{"PATH": bin})
	if a["family"] != b["family"] || a["variant"] == b["variant"] {
		t.Fatal("Toolchain replacement not detected")
	}
}
