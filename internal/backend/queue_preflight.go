package backend

import (
	"errors"
)

// The daemon serves every request and its tick under d.mu, so nothing under that
// lock may run a command (ps, sysctl): a slow one stalls submission and launch.
// A request therefore gathers what it needs from the process table first
// (gather), outside the lock, and the locked code only consumes the result. While
// serving, a result that is missing refuses the request and nothing is decided on
// unverified ownership; serveControl then gathers again before each retry, so the
// caller's retry sees the row as it is now. Direct calls, as tests make, run the
// check inline, and the scheduling view uses the cached boot identity either way.

type groupVerdict struct {
	owned bool
	err   error
}

type verdictKey struct {
	id      int
	attempt string
	pgid    int
}

func verdictKeyOf(j queueJob) verdictKey {
	pgid, _ := integer(j.worker["pgid"])
	return verdictKey{j.id, j.attempt, pgid}
}

type leaseOwnerResult struct {
	pid   int
	owner Object
	err   error
}

type queueDaemonIdentityResult struct {
	identity queueProcessIdentity
	err      error
}

// queuePre is what one request gathered before it took d.mu.
type queuePre struct {
	verdicts map[verdictKey]groupVerdict
	owner    *leaseOwnerResult
	identity *queueDaemonIdentityResult
	// frozen is the job a kill request stopped; killed says the request sent its SIGKILL.
	frozen *queueJob
	killed bool
}

var errQueueNotGathered = errors.New("The queue could not verify process ownership for this request; try again")

// verifyOutside verifies a worker's group, resolving boot identity if needed. The
// caller must not hold d.mu.
func (d *queueDaemon) verifyOutside(marker Object) groupVerdict {
	owned, err := verifyGroupIdentityBoot(marker, d.resolveBoot)
	return groupVerdict{owned, err}
}

// gather runs the process-table work a request will need. It never holds d.mu.
func (d *queueDaemon) gather(op string, p Object) *queuePre {
	pre := &queuePre{}
	switch op {
	case "lease-acquire":
		if raw, present := p["ownerPid"]; present && raw != nil {
			if pid, valid := integer(raw); valid {
				owner, err := d.leaseOwnerOutside(pid)
				pre.owner = &leaseOwnerResult{pid, owner, err}
			}
		}
	case "cancel", "kill", "pause-job", "resume-job":
		if id, valid := integer(p["id"]); valid && id >= 0 {
			if j, err := d.store.job(id); err == nil && j.worker != nil {
				var verdict groupVerdict
				if op == "kill" && freezeApplies() && killableRow(j) {
					verdict = d.freeze(j.worker)
					pre.frozen = &j
				} else {
					verdict = d.verifyOutside(j.worker)
				}
				pre.verdicts = map[verdictKey]groupVerdict{verdictKeyOf(j): verdict}
			}
		}
	case "prepare-restart", "build":
		identity, err := d.daemonIdentity()
		pre.identity = &queueDaemonIdentityResult{identity, err}
	}
	return pre
}

// killableRow is a job a kill will signal and freezing helps: not a lease, not
// settled, with a process to stop, and not paused (already stopped, and a thaw
// would undo the user's pause).
func killableRow(j queueJob) bool {
	name, _, err := TaskStatus(j.task)
	return err == nil && !taskIsLease(j.task) && name != "Done" && name != "Paused" && (j.phase == "starting" || j.phase == "running")
}

// workerVerdict is VerifyGroupIdentity for a job's worker, under d.mu.
func (d *queueDaemon) workerVerdict(j queueJob) (bool, error) {
	if !d.serving {
		return VerifyGroupIdentity(j.worker)
	}
	if d.pre != nil {
		if v, ok := d.pre.verdicts[verdictKeyOf(j)]; ok {
			return v.owned, v.err
		}
	}
	// The row changed after the request gathered. Nothing is signalled; serveControl
	// gathers again against the row as it is now.
	return false, errQueueChanged
}

// lockedLeaseOwner is leaseOwner for acquireLease, under d.mu.
func (d *queueDaemon) lockedLeaseOwner(pid int) (Object, error) {
	if !d.serving {
		return d.leaseOwnerOutside(pid)
	}
	if d.pre != nil && d.pre.owner != nil && d.pre.owner.pid == pid {
		return d.pre.owner.owner, d.pre.owner.err
	}
	return nil, errQueueNotGathered
}

// lockedDaemonIdentity is the daemon's own identity for prepareRestart, under d.mu.
func (d *queueDaemon) lockedDaemonIdentity() (queueProcessIdentity, error) {
	if !d.serving {
		return queueDaemonIdentity()
	}
	if d.pre != nil && d.pre.identity != nil {
		return d.pre.identity.identity, d.pre.identity.err
	}
	return queueProcessIdentity{}, errQueueNotGathered
}

// daemonIdentity caches this process's identity: pid, group, birth and boot do not
// change while it runs. Only a success is cached. The caller must not hold d.mu.
func (d *queueDaemon) daemonIdentity() (queueProcessIdentity, error) {
	d.bootMu.Lock()
	known := d.identity
	d.bootMu.Unlock()
	if known.PID != 0 {
		return known, nil
	}
	boot, err := d.resolveBoot()
	if err != nil {
		return queueProcessIdentity{}, err
	}
	identity, err := queueDaemonIdentityBoot(boot)
	if err != nil {
		return identity, err
	}
	d.bootMu.Lock()
	d.identity = identity
	d.bootMu.Unlock()
	return identity, nil
}

// needsRowVerdict says tick must verify this row's worker: a running row the daemon
// has no child for, as after a restart.
func (d *queueDaemon) needsRowVerdict(j queueJob) bool {
	return j.phase == "running" && !taskIsLease(j.task) && d.children[j.id] == nil && (queueJobAgreement(j) == nil || j.worker != nil)
}

// thawRow is a row verifyRows found stopped by a daemon that died, with the verdict for it.
type thawRow struct {
	job     queueJob
	verdict groupVerdict
}

// verifyRows checks every such row outside d.mu, for the tick that follows. On the
// first call after startup it also returns the rows to continue: a daemon that died
// between freezing a group and killing it leaves the group stopped, and no running
// row is stopped on purpose except a paused one.
func (d *queueDaemon) verifyRows() (map[verdictKey]groupVerdict, []thawRow) {
	d.mu.Lock()
	jobs, err := d.store.unfinishedJobs()
	var pending []queueJob
	first := !d.startupChecked
	d.startupChecked = true
	if err == nil {
		for _, j := range jobs {
			if d.needsRowVerdict(j) {
				pending = append(pending, j)
			}
		}
	}
	d.mu.Unlock()
	verdicts := map[verdictKey]groupVerdict{}
	var thaws []thawRow
	for _, j := range pending {
		verdict := d.verifyOutside(j.worker)
		verdicts[verdictKeyOf(j)] = verdict
		if name, _, statusErr := TaskStatus(j.task); first && freezeApplies() && statusErr == nil && name != "Paused" && verdict.owned && verdict.err == nil {
			thaws = append(thaws, thawRow{j, verdict})
		}
	}
	return verdicts, thaws
}

// rowVerdict is the verdict tick uses for a row, under d.mu. ok is false while the
// row has none yet: the row stays occupied and nothing is settled or signalled.
func (d *queueDaemon) rowVerdict(j queueJob) (verdict groupVerdict, ok bool) {
	if !d.serving {
		owned, err := VerifyGroupIdentity(j.worker)
		return groupVerdict{owned, err}, true
	}
	verdict, ok = d.rowVerdicts[verdictKeyOf(j)]
	return verdict, ok
}

// thawFrozen verifies the group outside d.mu, then continues it under d.mu.
func (d *queueDaemon) thawFrozen(j queueJob) {
	verdict := d.verifyOutside(j.worker)
	if d.afterThawVerify != nil {
		d.afterThawVerify()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.thawRow(j, verdict)
}

// serveControl is how the socket serves a request. controlOnce reports
// errQueueChanged when a row moved under it; the retry gathers again before each
// relock, because what was gathered describes the row as it was then.
func (d *queueDaemon) serveControl(op string, p Object) (Object, error) {
	for range 8 {
		pre := d.gather(op, p)
		if d.afterGather != nil {
			d.afterGather()
		}
		d.mu.Lock()
		d.pre = pre
		result, e := d.controlOnce(op, p)
		d.pre = nil
		d.mu.Unlock()
		if pre.frozen != nil && !pre.killed {
			d.thawFrozen(*pre.frozen) // frozen for a kill that did not come: refused, settled or retried
		}
		if !errors.Is(e, errQueueChanged) {
			return result, e
		}
	}
	return nil, errQueueChanged
}
