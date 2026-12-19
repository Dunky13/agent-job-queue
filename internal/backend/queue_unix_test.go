//go:build unix

package backend

import (
	"os/exec"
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
