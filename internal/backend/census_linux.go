//go:build linux

package backend

import (
	"fmt"

	"github.com/Dunky13/agent-job-queue/internal/census"
)

// platformCensus lists every process from /proc, with exact start times. It
// runs no command, so it is safe to call before taking the daemon lock and
// cannot be fooled by a ps in PATH. A /proc that cannot be read is an error of
// the caller's kind, never an empty table.
func platformCensus(observer census.Observer) (census.Table, error) {
	table, err := census.ReadTable(census.ProcRoot, observer)
	if err != nil {
		if _, rejected := rejectedListing[err]; rejected {
			return nil, err
		}
		return nil, fmt.Errorf("Cannot establish process identity; shared slot retained")
	}
	return table, nil
}

var rejectedListing = map[error]struct{}{census.ErrTruncated: {}, census.ErrInvalid: {}, census.ErrAmbiguous: {}, census.ErrIncomplete: {}}

func resourceProcessListing(pgid int) ([]Object, error) {
	table, err := platformCensus(census.Self())
	if err != nil {
		return nil, resourceCensusWording.Of(err)
	}
	return groupMemberObjects(table, pgid), nil
}

func readApps() ([]census.AppProcess, error) { return census.LinuxApps(census.ProcRoot) }
