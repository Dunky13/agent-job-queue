package backend

import (
	"errors"
	"fmt"
	"runtime"
	"sort"
	"strings"
	"syscall"

	"github.com/Dunky13/agent-job-queue/internal/census"
)

// freezeApplies says a group needs stopping before its SIGKILL. Linux makes a group
// kill atomic against fork, and Windows terminates a Job Object atomically. Elsewhere
// a leader that has not yet died can fork one more child as the kill walks the group;
// it outlives the leader, and a later verification, which needs a recorded member,
// would refuse to touch it.
func freezeApplies() bool { return runtime.GOOS != "linux" && runtime.GOOS != "windows" }

// freezePasses bounds freezeGroup; a group not stopped by then is killed as verified.
const freezePasses = 16

// freezeGroup stops every member of a verified group so none can fork before the
// SIGKILL that follows. Each pass verifies ownership, sends SIGSTOP and lists the
// group; the stopped leader keeps the group id alive, so the kill that follows
// lands inside a verified window. It returns after two consecutive passes in which
// every member is stopped and the member set is the same, because one stopped state
// does not prove that a thread inside fork or spawn has finished. A failed
// verification is returned as it is and nothing further is signalled.
// shortcut: a group not stopped after freezePasses passes is killed anyway, as the
// last verification allows; a fail-closed refusal would leave the job uncancellable.
func freezeGroup(pgid int, verify func() groupVerdict) groupVerdict {
	verdict := verify()
	if !freezeApplies() {
		return verdict
	}
	previous := ""
	for range freezePasses {
		if verdict.err != nil || !verdict.owned {
			return verdict
		}
		if err := signalProcessGroup(pgid, sigStop); err != nil {
			if errors.Is(err, syscall.ESRCH) {
				return groupVerdict{}
			}
			return groupVerdict{false, err}
		}
		states, err := processGroupStates(pgid)
		if err != nil {
			// Listing failed after the stop. The group verified just before it and is
			// stopped, so it is killed as last verified, as after the passes run out;
			// returning an error would leave it stopped and unkilled.
			return verdict
		}
		set, stopped := membersStopped(states)
		verdict = verify()
		if stopped && set == previous {
			return verdict
		}
		previous = ""
		if stopped {
			previous = set
		}
	}
	return verdict
}

// membersStopped names the members (pid and birth, sorted) and says every one is
// stopped or a zombie.
func membersStopped(states []groupState) (string, bool) {
	identities, stopped := []string{}, true
	for _, member := range states {
		stopped = stopped && (census.IsZombie(member.State) || strings.HasPrefix(member.State, "T"))
		identities = append(identities, fmt.Sprintf("%d@%s", member.PID, member.Birth))
	}
	sort.Strings(identities)
	return strings.Join(identities, ","), stopped
}

// thawGroup continues a group that freezeGroup stopped, only on a verdict that
// verified it; a group that did not is not ours to signal. The caller has checked
// that the user did not pause the job.
func thawGroup(pgid int, verdict groupVerdict) {
	if verdict.owned && verdict.err == nil {
		_ = signalProcessGroup(pgid, sigCont)
	}
}
