//go:build linux

package census

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
)

// HidepidRemedy is what to tell the operator when /proc hides processes.
const HidepidRemedy = "mount /proc without hidepid, or with gid= naming a group this user belongs to"

// ErrHidepid is a /proc mount that hides processes from this user. hidepid=2 and
// 4 omit processes the user's own jobs may own (non-dumpable ones, other users'
// members) without any error, so a census could read a live process as exited.
// Failing closed is the only safe answer.
var ErrHidepid = fmt.Errorf("%w: /proc is mounted with hidepid and hides processes from this user", ErrUnreadable)

// CheckProcMount reads mountinfo text for the /proc mount and fails closed when
// it sets hidepid to anything but 0 and its gid= exemption does not include one
// of groups. No /proc mount line (a container's masked view) is not an error.
func CheckProcMount(mountinfo string, groups []int) error {
	var options string
	for _, line := range strings.Split(mountinfo, "\n") {
		before, after, found := strings.Cut(line, " - ")
		fields := strings.Fields(before)
		rest := strings.Fields(after)
		if !found || len(fields) < 5 || fields[4] != "/proc" || len(rest) < 3 || rest[0] != "proc" {
			continue
		}
		options = rest[2] // the last mount at /proc is the visible one
	}
	hidden, exempt := false, -1
	for _, option := range strings.Split(options, ",") {
		name, value, _ := strings.Cut(option, "=")
		switch name {
		case "hidepid":
			hidden = !slices.Contains([]string{"0", "off"}, value)
		case "gid":
			if gid, err := strconv.Atoi(value); err == nil {
				exempt = gid
			}
		}
	}
	if hidden && !slices.Contains(groups, exempt) {
		return fmt.Errorf("%w; %s", ErrHidepid, HidepidRemedy)
	}
	return nil
}

// RequireVisibleProc is requireVisibleProc for callers that list processes themselves.
func RequireVisibleProc() error { return requireVisibleProc() }

// requireVisibleProc applies CheckProcMount to this process's own mount table.
// Root sees every process, so it is exempt. Inside a user namespace the exempt
// gid may be missed because the groups here are the namespace's; that fails closed.
func requireVisibleProc() error {
	if os.Geteuid() == 0 {
		return nil
	}
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return errors.Join(ErrUnreadable, err)
	}
	groups, err := os.Getgroups()
	if err != nil {
		return errors.Join(ErrUnreadable, err)
	}
	return CheckProcMount(string(data), append(groups, os.Getgid()))
}
