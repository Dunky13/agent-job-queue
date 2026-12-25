//go:build linux

package backend

import "github.com/Dunky13/agent-job-queue/internal/census"

// platformCensus lists every process from /proc, with exact start times. It
// runs no command, so it is safe to call before taking the daemon lock and
// cannot be fooled by a ps in PATH. A /proc that cannot be read is an error the
// caller words, never an empty table.
func platformCensus(observer census.Observer) (census.Table, error) {
	return census.ReadTable(census.ProcRoot, observer)
}

func resourceProcessTable() (func(pgid int) []Object, error) {
	table, err := platformCensus(census.Self())
	if err != nil {
		reportRejectedListing(err)
		return nil, resourceCensusWording.Of(err)
	}
	return func(pgid int) []Object { return groupMemberObjects(table, pgid) }, nil
}

func resourceProcessListing(pgid int) ([]Object, error) {
	members, err := resourceProcessTable()
	if err != nil {
		return nil, err
	}
	return members(pgid), nil
}

func readApps() ([]census.AppProcess, error) { return census.LinuxApps(census.ProcRoot) }
