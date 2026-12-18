//go:build unix && !linux

package backend

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// A cancel signals the worker's process group. A listing launched from the
// worker must not share that group, or the cancel kills it mid-listing and the
// job ends with "Cannot establish process identity; shared slot retained".
func TestProcessListingsRunOutsideTheCallersProcessGroup(t *testing.T) {
	for name, list := range map[string]func() (string, error){
		"identityCommand": func() (string, error) { return identityCommand("/bin/ps", "-axo", "pid=,ppid=,pgid=") },
		"psOutput":        func() (string, error) { return psOutput("-axo", "pid=,ppid=,pgid=") },
	} {
		out, err := list()
		if err != nil {
			t.Fatal(name, err)
		}
		found := false
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) != 3 || fields[1] != strconv.Itoa(os.Getpid()) {
				continue
			}
			found = true
			if fields[2] == strconv.Itoa(syscall.Getpgrp()) {
				t.Errorf("%s: the listing process %s shares the caller's process group", name, fields[0])
			}
		}
		if !found {
			t.Errorf("%s: no listing process is a child of the caller", name)
		}
	}
}
