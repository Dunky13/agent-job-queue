//go:build unix

package backend

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestReusedGroupBootIsNeverSignalled(t *testing.T) {
	cmd := exec.Command(testSleep, "10")
	ownTestProcess(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	members, err := ProcessGroupMembers(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	m := Object{"pgid": cmd.Process.Pid, "boot_uuid": "wrong-boot", "members": members}
	if ok, err := VerifyGroupIdentity(m); ok || err == nil || !strings.Contains(err.Error(), "boot identity changed") {
		t.Fatalf("accepted reused boot %v %v", ok, err)
	}
	if err = cmd.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatal("signalled unrelated group", err)
	}
}
func TestPrivateFilesRejectUnsafeInputs(t *testing.T) {
	g := testGate(t)
	path := filepath.Join(g.State, "private.json")
	mustWrite(t, path, Object{"large": json.Number("9007199254740993")})
	value, err := ReadPrivate(path)
	if err != nil || value["large"] != json.Number("9007199254740993") {
		t.Fatalf("numeric precision: %v %v", value, err)
	}
	if err = os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = ReadPrivate(path); err == nil {
		t.Fatal("read public file")
	}
	if err = WritePrivate(path, Object{}); err == nil {
		t.Fatal("replaced unsafe file")
	}
	if err = os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(g.State, "symlink")
	if err = os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err = ReadPrivate(link); err == nil {
		t.Fatal("followed symlink")
	}
	if err = WritePrivate(link, Object{}); err == nil {
		t.Fatal("replaced symlink")
	}
	for _, body := range []string{"null", "[]", "true", "{bad}", "{} {}"} {
		if err = os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err = ReadPrivate(path); err == nil {
			t.Errorf("accepted %q", body)
		}
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err = ReadPrivate(link); err == nil {
		t.Fatal("accepted dangling symlink")
	}
}
