//go:build !linux && !windows

package remote

import (
	"errors"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/census"
)

// platformBirth is the build-selected birth: ps's text where there is no /proc.
func (c *controller) platformBirth(pid int) (string, error) { return c.psBirth(pid) }

// platformBoot is the build-selected boot identity: the kernel's boot session UUID from sysctl.
func (c *controller) platformBoot() (string, error) {
	output, err := c.command([]string{"/usr/sbin/sysctl", "-n", "kern.bootsessionuuid"}, nil, 5*time.Second, true)
	if err != nil {
		return "", err
	}
	value, valid := census.ParseBootIdentity(string(output))
	if !valid {
		return "", errors.New("Could not establish boot identity")
	}
	return value, nil
}
