//go:build linux

package remote

import (
	"context"
	"os"
	"strconv"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/census"
)

func TestProcessBirthIsTheProcStartTime(t *testing.T) {
	c := &controller{ctx: context.Background()}
	birth, err := c.processBirth(os.Getpid())
	stat, statErr := census.ReadStat(census.ProcRoot, os.Getpid())
	if err != nil || statErr != nil || birth != strconv.FormatUint(stat.StartTicks, 10) {
		t.Fatalf("birth %q, %v; stat %v, %v", birth, err, stat, statErr)
	}
	// A PID beyond pid_max is never assigned, so it reads as exited.
	if birth, err := c.processBirth(1 << 30); err != nil || birth != "" {
		t.Fatalf("absent birth = %q, %v", birth, err)
	}
}
