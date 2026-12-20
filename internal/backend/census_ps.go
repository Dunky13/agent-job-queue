//go:build !linux && !windows

package backend

import (
	"fmt"

	"github.com/Dunky13/agent-job-queue/internal/census"
)

// platformCensus lists every process with BSD ps. A rejected listing is
// returned as census's own errors, which the caller words; a failed run keeps
// its own message.
func platformCensus(observer census.Observer) (census.Table, error) {
	output, err := identityCommand("/bin/ps", "-axo", census.Columns)
	if err != nil {
		return nil, err
	}
	return census.Parse(output, observer)
}

// resourceProcessListing deliberately reads no arguments, environment or paths.
// The observer and duplicate checks reject a truncated or inconsistent census.
func resourceProcessListing(pgid int) ([]Object, error) {
	output, e := psOutput("-axo", census.Columns)
	if e != nil {
		return nil, fmt.Errorf("Process resource identities are unavailable")
	}
	members, err := parseResourceProcessListing(output, pgid, census.Self())
	if err != nil {
		reportRejectedListing(err)
	}
	return members, err
}

func readApps() ([]census.AppProcess, error) { return listApps(psOutput) }
