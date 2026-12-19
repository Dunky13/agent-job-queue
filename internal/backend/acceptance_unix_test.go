//go:build unix

package backend

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestRealDaemonLegacyOwnerAndWaitingCancellation(t *testing.T) {
	f := daemonAcceptance(t)
	if err := os.Mkdir(f.gate.Slot, 0o700); err != nil {
		t.Fatal(err)
	}
	owner := filepath.Join(f.gate.Slot, "owner")
	if err := os.WriteFile(owner, []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := f.launch(testShell, "-c", "echo ran > first-ran")
	second := f.launch(testShell, "-c", "echo forbidden > second-ran")
	f.waitJobs(2)
	if err := second.command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	second.wait(t, 143)
	if _, err := os.Stat(filepath.Join(f.root, "first-ran")); !os.IsNotExist(err) {
		t.Fatal("ran before external owner released")
	}
	if _, err := os.Stat(filepath.Join(f.root, "second-ran")); !os.IsNotExist(err) {
		t.Fatal("cancelled waiter executed")
	}
	body, _ := os.ReadFile(owner)
	if string(body) != "external" {
		t.Fatal("changed external owner")
	}
	os.Remove(owner)
	os.Remove(f.gate.Slot)
	first.wait(t, 0)
}
