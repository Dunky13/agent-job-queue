//go:build unix && !linux

package backend

import (
	"bufio"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const fixtureListingsUnderSIGINT = "fixture-listings-under-sigint"
const listingsUnderSIGINT = 300

// The test binary doubles as the helper, as the queue fixtures do.
func init() {
	if len(os.Args) > 1 && os.Args[1] == fixtureListingsUnderSIGINT {
		os.Exit(fixtureListUnderSIGINT())
	}
}

// fixtureListUnderSIGINT behaves like a queue worker after its job: it caught
// SIGINT while waiting, then ignores it and takes identity listings while its
// group is signalled. It exits 0 only when every listing succeeds.
func fixtureListUnderSIGINT() int {
	signal.Notify(make(chan os.Signal, 1), syscall.SIGINT)
	ignoreInterruptsAfterCommand()
	os.Stdout.WriteString("ready\n")
	failed := 0
	for i := 0; i < listingsUnderSIGINT; i++ {
		if _, err := identityCommand("/bin/ps", "-axo", "pid="); err != nil {
			failed++
		}
	}
	if failed > 0 {
		os.Stderr.WriteString(strconv.Itoa(failed) + " listings failed\n")
		return 1
	}
	return 0
}

// A cancel resends SIGINT to the worker's group. Setpgid moves a listing child
// out of that group only after fork, so the worker must also ignore SIGINT or
// the listing dies and the job ends with "Cannot establish process identity".
func TestProcessListingsSurviveGroupSIGINTAfterTheCommand(t *testing.T) {
	helper := exec.Command(os.Args[0], fixtureListingsUnderSIGINT)
	ownProcessGroup(helper)
	stdout, err := helper.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	helper.Stderr = &stderr
	if err = helper.Start(); err != nil {
		t.Fatal(err)
	}
	if line, _ := bufio.NewReader(stdout).ReadString('\n'); line != "ready\n" {
		t.Fatal("helper did not become ready:", line, stderr.String())
	}
	done := make(chan error, 1)
	go func() { done <- helper.Wait() }()
	for {
		select {
		case err = <-done:
			if err != nil {
				t.Fatal("a listing failed under group SIGINT:", err, stderr.String())
			}
			return
		case <-time.After(2 * time.Millisecond):
			_ = syscall.Kill(-helper.Process.Pid, syscall.SIGINT)
		}
	}
}

func TestProcessListingsRunOutsideTheCallersProcessGroup(t *testing.T) {
	const columns = "pid=,ppid=,pgid=,comm="
	for name, list := range map[string]func() (string, error){
		"identityCommand": func() (string, error) { return identityCommand("/bin/ps", "-axo", columns) },
		"psOutput":        func() (string, error) { return psOutput("-axo", columns) },
	} {
		t.Run(name, func(t *testing.T) {
			out, err := list()
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, line := range strings.Split(out, "\n") {
				fields := strings.Fields(line)
				if len(fields) < 4 || fields[1] != strconv.Itoa(os.Getpid()) || filepath.Base(fields[3]) != "ps" {
					continue
				}
				found = true
				if fields[2] == strconv.Itoa(syscall.Getpgrp()) {
					t.Errorf("listing process %s shares the caller's process group", fields[0])
				}
			}
			if !found {
				t.Error("no ps child of the caller was listed")
			}
		})
	}
}
