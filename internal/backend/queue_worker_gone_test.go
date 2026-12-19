package backend

import (
	"io"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// orphanedWorker is a worker record whose only recorded member, the group
// leader, has exited while a descendant it never recorded still holds the group.
func orphanedWorker(t *testing.T) (Object, int) {
	t.Helper()
	process := exec.Command(testShell, "-c", `sleep 60 & echo ready; read line; exit 0`)
	ownTestProcess(process)
	stdin, err := process.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := process.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = process.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := process.Process.Pid
	t.Cleanup(func() { _ = signalProcessGroup(pgid, syscall.SIGKILL) })
	if _, err = io.ReadFull(stdout, make([]byte, len("ready\n"))); err != nil {
		t.Fatal(err)
	}
	boot, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	table, err := identityCensus(processIdentityWording)
	if err != nil {
		t.Fatal(err)
	}
	leader := Object{"pid": pgid, "birth": table[pgid].Birth}
	_ = stdin.Close()
	if err = process.Wait(); err != nil {
		t.Fatal(err)
	}
	if err = signalProcessGroup(pgid, 0); err != nil {
		t.Fatalf("the descendant should hold the group: %v", err)
	}
	return Object{"pgid": pgid, "pid": pgid, "boot_uuid": boot, "members": []Object{leader}}, pgid
}

// A signalled sleep takes a moment to exit, so look after that. Waiting can only
// miss a signal, never invent one.
func requireGroupNotSignalled(t *testing.T, pgid int, by string) {
	t.Helper()
	time.Sleep(300 * time.Millisecond)
	if err := signalProcessGroup(pgid, 0); err != nil {
		t.Fatalf("%s signalled an unverified group: %v", by, err)
	}
}
