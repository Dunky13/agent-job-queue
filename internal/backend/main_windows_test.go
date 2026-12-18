//go:build windows

package backend

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"github.com/Dunky13/agent-job-queue/internal/wintest"
)

// TestMain turns the test binary into the helper processes the Windows tests start.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "fixture-monitor":
			os.Exit(fixtureMonitor(len(os.Args) > 2 && os.Args[2] == "standard"))
		case "fixture-leader":
			os.Exit(fixtureLeader())
		case "fixture-idle":
			time.Sleep(90 * time.Second)
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

// fixtureMonitor joins its own worker Job Object, as a worker does, and samples its resource group.
func fixtureMonitor(standard bool) int {
	job, identity, err := winproc.CreateWorkerJob()
	if err == nil {
		err = job.AssignSelf()
	}
	if err != nil {
		fmt.Println("error", err)
		return 1
	}
	if standard {
		// Joined as the worker is, then sampled as a standard user: the sampler's own calls need no administrator rights.
		restore, err := wintest.Impersonate()
		if err != nil {
			fmt.Println("error", err)
			return 1
		}
		defer restore()
	}
	sampler := NewResourceSampler(os.TempDir(), nil)
	fakeClocks(sampler)
	expected := []Object{{"pid": identity.PID, "birth": identity.Birth}}
	if _, err = sampler.Group(identity.PID, expected); err != nil {
		fmt.Println("error", err)
		return 1
	}
	group, err := sampler.Group(identity.PID, expected)
	if err != nil {
		fmt.Println("error", err)
		return 1
	}
	if group["processCount"] != 1 || metric(group["memoryBytes"]) == 0 || group["complete"] != true {
		fmt.Println("error", group)
		return 1
	}
	if _, err = sampler.Group(identity.PID, []Object{{"pid": identity.PID, "birth": "Mon Jan 2 15:04:05.0000000 2006"}}); err == nil {
		fmt.Println("error a group whose recorded creation time is not any member's was sampled")
		return 1
	}
	// A running process outside the Job Object is not a member, even if a stale listing named its PID.
	if _, listed, err := jobMember(job, os.Getppid()); err != nil || listed {
		fmt.Println("error a process outside the Job Object counted as a member", listed, err)
		return 1
	}
	if _, listed, err := jobMember(job, identity.PID); err != nil || !listed {
		fmt.Println("error the worker itself is not a member", listed, err)
		return 1
	}
	fmt.Println("ok")
	return 0
}

// fixtureLeader is a worker group's leader that starts a descendant, tells its PIDs, and exits when its stdin closes,
// leaving the descendant in the group.
func fixtureLeader() int {
	job, _, err := winproc.CreateWorkerJob()
	if err == nil {
		err = job.AssignSelf()
	}
	if err != nil {
		fmt.Println("error", err)
		return 1
	}
	exe, _ := os.Executable()
	descendant := exec.Command(exe, "fixture-idle")
	if err = descendant.Start(); err != nil {
		fmt.Println("error", err)
		return 1
	}
	fmt.Printf("leader %d %d\n", os.Getpid(), descendant.Process.Pid)
	_, _ = io.Copy(io.Discard, os.Stdin)
	return 0
}
