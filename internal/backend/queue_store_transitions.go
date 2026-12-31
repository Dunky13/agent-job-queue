package backend

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
)

// Job state lives twice: the phase column the daemon schedules on, and the
// Pueue-shaped task["status"] callers read. Every write to a live job row goes
// through this file, so legal edges, matching writes and compare-and-swap guards
// have one owner. Reads never validate: snapshots must still show a corrupt row.
//
// The overwrite methods at the end of this file are the deliberate exception: the
// daemon uses them to settle a corrupted row and log it. Nothing else may call
// them, and every other write refuses an illegal edge or a disagreeing row.

var (
	errQueueChanged           = errors.New("Queue job changed concurrently")
	errQueueIllegalTransition = errors.New("Illegal queue job transition")
	errQueueStateDisagreement = errors.New("Queue job phase and status disagree")
	// Callers branch on errQueueChanged to retry or skip a job, so these two
	// stale results stay distinct: neither is retried.
	errQueueLaunchChanged  = errors.New("Job changed before launch")
	errQueueAttemptRevoked = errors.New("Execution attempt is no longer authorized")
)

var (
	queueCommandEdges = map[string][]string{
		"queued":   {"starting", "outcome"},
		"starting": {"running", "outcome"},
		"running":  {"outcome"},
		"outcome":  {"done"},
	}
	// A lease has no process, so it skips claiming and cleanup.
	queueLeaseEdges = map[string][]string{
		"queued":  {"running", "done"},
		"running": {"done"},
	}
)

// queueJobAgreement reports whether a row's phase and status describe one state.
// It covers only that pair: a held lease legitimately has no attempt or worker.
func queueJobAgreement(j queueJob) error {
	name, details, e := TaskStatus(j.task)
	if e != nil {
		return fmt.Errorf("%w: job %d is %s: %w", errQueueStateDisagreement, j.id, j.phase, e)
	}
	agrees := false
	switch j.phase {
	case "queued":
		agrees = name == "Queued" || name == "Stashed"
	case "starting", "running":
		// Pausing a job before its worker claims it leaves starting and Paused.
		agrees = name == "Running" || name == "Paused"
	case "outcome", "done":
		code, resultErr := ResultCode(details["result"])
		agrees = name == "Done" && resultErr == nil && j.outcome.Valid && int64(code) == j.outcome.Int64
	}
	if !agrees {
		return fmt.Errorf("%w: job %d is %s with status %s", errQueueStateDisagreement, j.id, j.phase, name)
	}
	return nil
}

// checkQueueEdge takes the kind from the method, not the row: the two lifecycles
// share edges, and a command at outcome must not pass as a lease ending.
func checkQueueEdge(j queueJob, lease bool, to string) error {
	edges := queueCommandEdges
	if lease {
		edges = queueLeaseEdges
	}
	if taskIsLease(j.task) != lease || !slices.Contains(edges[j.phase], to) {
		return fmt.Errorf("%w: %s %d cannot move from %s to %s", errQueueIllegalTransition, taskKind(j.task), j.id, j.phase, to)
	}
	return queueJobAgreement(j)
}

// swapJob commits one guarded UPDATE that leaves the row as after describes. The
// query keeps its guards in place, as they differ by edge; stale reports a miss.
func (s *queueStore) swapJob(after queueJob, stale error, query string, args ...any) error {
	if e := queueJobAgreement(after); e != nil {
		return e
	}
	return s.swapRow(stale, query, args...)
}

func (s *queueStore) swapRow(stale error, query string, args ...any) error {
	result, e := s.db.Exec(query, args...)
	if e != nil {
		return e
	}
	n, e := result.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return stale
	}
	return nil
}

func (s *queueStore) jobIDByToken(value string) (int, error) {
	var id int
	e := s.db.QueryRow("SELECT id FROM queue_jobs WHERE token=?", value).Scan(&id)
	return id, e
}

// queueCommandsKept is how many job IDs back a finished job keeps its command line.
const queueCommandsKept = 200

// enqueue creates a queued job and reserves the next ID in one transaction. publish makes the job's private files and
// runs first, before the write lock is taken: a failed side effect leaves no job behind, and the lock is never held while
// the files are written. That matters on Windows, where a scanner holding a new file makes each private write retry (up
// to about four seconds a file: winsec.Replace retries both its open and its rename), and every other connection (a
// starting worker's claim, the status readers) gives up on a lock held longer than the busy timeout. Only the daemon
// enqueues, one job at a time, so the ID is its own; a row that already has it refuses before anything is published. A
// failure after publish (the lock stayed busy, the insert or the commit failed) leaves the files and no row, which the
// next submission for the ID rewrites; the caller removes the receipt (discardUnqueuedReceipt), the one file that idle and
// drain count.
func (s *queueStore) enqueue(id int, value string, task Object, publish func() error) error {
	if e := queueJobAgreement(queueJob{id: id, phase: "queued", task: task}); e != nil {
		return e
	}
	data, e := queueJSON(task)
	if e != nil {
		return e
	}
	if publish != nil {
		var taken int
		if e = s.db.QueryRow("SELECT COUNT(*) FROM queue_jobs WHERE id=?", id).Scan(&taken); e != nil {
			return e
		}
		if taken != 0 {
			return fmt.Errorf("Queue job %d already exists", id)
		}
		if e = publish(); e != nil {
			return e
		}
	}
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.Exec("INSERT INTO queue_jobs(id,token,task,phase) VALUES(?,?,?,'queued')", id, value, data); e != nil {
		return e
	}
	if _, e = tx.Exec("UPDATE queue_settings SET next_id=? WHERE id=1", id+1); e != nil {
		return e
	}
	// Job rows are never deleted, so a finished job gives up its command once it is long out of the status. The window
	// is wider than one job so that one still active at its turn is reached by a later submission.
	if _, e = tx.Exec("UPDATE queue_jobs SET task=json_remove(task,'$.command_line') WHERE phase='done' AND id BETWEEN ? AND ?", id-2*queueCommandsKept, id-queueCommandsKept); e != nil {
		return e
	}
	return tx.Commit()
}

// saveTask writes task fields other than status, such as priority. Status has its
// own methods; the agreement check here catches a caller that composes one.
func (s *queueStore) saveTask(j queueJob) error {
	data, e := queueJSON(j.task)
	if e != nil {
		return e
	}
	return s.swapJob(j, errQueueChanged, "UPDATE queue_jobs SET task=? WHERE id=? AND token=? AND attempt=? AND phase=?", data, j.id, j.token, j.attempt, j.phase)
}

// saveTasks writes several rows' task fields in one transaction, with saveTask's
// guards for each. Any failure rolls every row back, so a reader and a retried
// operation never see half of a reorder.
func (s *queueStore) saveTasks(jobs []queueJob) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	for _, j := range jobs {
		if e = queueJobAgreement(j); e != nil {
			return e
		}
		data, e := queueJSON(j.task)
		if e != nil {
			return e
		}
		result, e := tx.Exec("UPDATE queue_jobs SET task=? WHERE id=? AND token=? AND attempt=? AND phase=?", data, j.id, j.token, j.attempt, j.phase)
		if e != nil {
			return e
		}
		n, e := result.RowsAffected()
		if e != nil {
			return e
		}
		if n != 1 {
			return errQueueChanged
		}
	}
	return tx.Commit()
}

// setWaiting moves a queued command between Queued and Stashed. A lease cannot
// be stashed: it has no resource admission to wait for.
func (s *queueStore) setWaiting(j queueJob, stashed bool) error {
	if taskIsLease(j.task) || j.phase != "queued" {
		return fmt.Errorf("%w: %s %d in phase %s cannot be held or enqueued", errQueueIllegalTransition, taskKind(j.task), j.id, j.phase)
	}
	if e := queueJobAgreement(j); e != nil {
		return e
	}
	state := "Queued"
	if stashed {
		state = "Stashed"
	}
	j.task["status"] = Object{state: Object{}}
	return s.saveTask(j)
}

// checkQueuePausable is setPaused's refusal, for a caller to ask before it signals.
// A lease has no process to pause.
func checkQueuePausable(j queueJob) error {
	if taskIsLease(j.task) || j.phase != "starting" && j.phase != "running" {
		return fmt.Errorf("%w: %s %d in phase %s cannot be paused or resumed", errQueueIllegalTransition, taskKind(j.task), j.id, j.phase)
	}
	return queueJobAgreement(j)
}

// setPaused records a signal the caller already delivered, so it keeps the
// attempt's details.
func (s *queueStore) setPaused(j queueJob, paused bool) error {
	if e := checkQueuePausable(j); e != nil {
		return e
	}
	_, details, e := TaskStatus(j.task)
	if e != nil {
		return e
	}
	state := "Running"
	if paused {
		state = "Paused"
	}
	j.task["status"] = Object{state: details}
	return s.saveTask(j)
}

// markCancelled records an operator's request and leaves status alone.
func (s *queueStore) markCancelled(j queueJob) error {
	if j.phase == "done" {
		return fmt.Errorf("%w: %s %d is done and cannot be cancelled", errQueueIllegalTransition, taskKind(j.task), j.id)
	}
	if e := queueJobAgreement(j); e != nil {
		return e
	}
	return s.writeCancelled(j)
}

func (s *queueStore) writeCancelled(j queueJob) error {
	j.task["cancelled"] = true
	data, e := queueJSON(j.task)
	if e != nil {
		return e
	}
	return s.swapRow(errQueueChanged, "UPDATE queue_jobs SET task=? WHERE id=? AND token=? AND attempt=? AND phase=?", data, j.id, j.token, j.attempt, j.phase)
}

// claimAttempt durably records a new attempt before any process exists, and
// returns the job as the caller must continue to use it.
func (s *queueStore) claimAttempt(j queueJob) (queueJob, error) {
	if e := checkQueueEdge(j, false, "starting"); e != nil {
		return j, e
	}
	j.attempt = token()
	j.phase = "starting"
	j.task["status"] = Object{"Running": Object{"start": queueNow()}}
	data, e := queueJSON(j.task)
	if e != nil {
		return j, e
	}
	return j, s.swapJob(j, errQueueLaunchChanged, "UPDATE queue_jobs SET attempt=?,phase='starting',task=? WHERE id=? AND phase='queued'", j.attempt, data, j.id)
}

// claimWorker fences a worker to its attempt before any command side effect. It
// writes only phase and worker, so a concurrent cancellation flag on the task
// survives; the worker holds no task of its own, so the row is read here.
func (s *queueStore) claimWorker(id int, value, attempt string, worker Object) error {
	j, e := scanQueueJob(s.db.QueryRow("SELECT "+queueColumns+" FROM queue_jobs WHERE id=?", id))
	if errors.Is(e, sql.ErrNoRows) {
		return errQueueAttemptRevoked
	}
	if e != nil {
		return fmt.Errorf("Cannot read job %d to claim its worker: %w", id, e)
	}
	if j.token != value || j.attempt != attempt || j.phase != "starting" {
		return errQueueAttemptRevoked
	}
	if e = checkQueueEdge(j, false, "running"); e != nil {
		return e
	}
	data, e := queueJSON(worker)
	if e != nil {
		return e
	}
	j.phase, j.worker = "running", worker
	e = s.swapJob(j, errQueueAttemptRevoked, "UPDATE queue_jobs SET phase='running',worker=? WHERE id=? AND token=? AND attempt=? AND phase='starting'", data, id, value, attempt)
	if e != nil && !errors.Is(e, errQueueAttemptRevoked) && !errors.Is(e, errQueueChanged) {
		// A statement that failed, as when the database stays locked past the busy timeout, says which one.
		return fmt.Errorf("Cannot record the worker of job %d: %w", id, e)
	}
	return e
}

// recordOutcome publishes a command's result. A queued job gets here through
// cancellation, with no attempt.
func (s *queueStore) recordOutcome(j queueJob, code int) error {
	if e := checkQueueEdge(j, false, "outcome"); e != nil {
		return e
	}
	return s.writeOutcome(j, code)
}

func (s *queueStore) writeOutcome(j queueJob, code int) error {
	_, details, e := TaskStatus(j.task)
	if e != nil {
		details = Object{} // Only an overwrite gets here with no readable status.
	}
	details["end"] = queueNow()
	details["result"] = queueResult(code)
	j.task["status"] = Object{"Done": details}
	data, e := queueJSON(j.task)
	if e != nil {
		return e
	}
	from := j.phase
	j.phase, j.outcome = "outcome", sql.NullInt64{Int64: int64(code), Valid: true}
	return s.swapJob(j, errQueueChanged, "UPDATE queue_jobs SET phase='outcome',task=?,outcome=? WHERE id=? AND token=? AND attempt=? AND phase=?", data, code, j.id, j.token, j.attempt, from)
}

// retire ends a command after ownership-checked cleanup. Its task already holds
// the published result, so only the phase moves.
func (s *queueStore) retire(j queueJob) error {
	if e := checkQueueEdge(j, false, "done"); e != nil {
		return e
	}
	j.phase = "done"
	return s.swapJob(j, errQueueChanged, "UPDATE queue_jobs SET phase='done' WHERE id=? AND token=? AND attempt=? AND phase='outcome'", j.id, j.token, j.attempt)
}

// grantLease and endLease take their time from the daemon's injectable clock.
// The caller shapes task["lease"]; the store owns phase, status and outcome.
func (s *queueStore) grantLease(j queueJob, at string) error {
	if e := checkQueueEdge(j, true, "running"); e != nil {
		return e
	}
	j.task["status"] = Object{"Running": Object{"start": at}}
	data, e := queueJSON(j.task)
	if e != nil {
		return e
	}
	j.phase = "running"
	return s.swapJob(j, errQueueChanged, "UPDATE queue_jobs SET phase='running',task=? WHERE id=? AND token=? AND phase='queued'", data, j.id, j.token)
}

func (s *queueStore) endLease(j queueJob, at string) error {
	if e := checkQueueEdge(j, true, "done"); e != nil {
		return e
	}
	return s.writeLeaseEnd(j, at)
}

func (s *queueStore) writeLeaseEnd(j queueJob, at string) error {
	_, details, e := TaskStatus(j.task)
	if e != nil {
		details = Object{} // Only an overwrite gets here with no readable status.
	}
	details["end"] = at
	details["result"] = "Success"
	j.task["status"] = Object{"Done": details}
	data, e := queueJSON(j.task)
	if e != nil {
		return e
	}
	from := j.phase
	j.phase, j.outcome = "done", sql.NullInt64{Int64: 0, Valid: true}
	return s.swapJob(j, errQueueChanged, "UPDATE queue_jobs SET phase='done',task=?,outcome=0 WHERE id=? AND token=? AND phase=?", data, j.id, j.token, from)
}

// The overwrite methods are the deliberate exception described above. Each keeps
// the guards of the write it stands in for, and refuses a row its strict method
// would accept, so it cannot become a way around the checks.

// overwriteOutcome settles a corrupted row, or a lease stranded at starting, which
// no lifecycle edge covers. A healthy row and a published result are left alone.
func (s *queueStore) overwriteOutcome(j queueJob, code int) error {
	if j.phase == "done" || queueJobAgreement(j) == nil && !(taskIsLease(j.task) && j.phase == "starting") {
		return fmt.Errorf("%w: %s %d in phase %s has no result to overwrite", errQueueIllegalTransition, taskKind(j.task), j.id, j.phase)
	}
	return s.writeOutcome(j, code)
}

func (s *queueStore) overwriteLeaseEnd(j queueJob, at string) error {
	if j.phase == "done" || !taskIsLease(j.task) || checkQueueEdge(j, true, "done") == nil {
		return fmt.Errorf("%w: %s %d in phase %s has no lease end to overwrite", errQueueIllegalTransition, taskKind(j.task), j.id, j.phase)
	}
	return s.writeLeaseEnd(j, at)
}

// overwriteCancelled keeps an operator's request on a corrupted row, so the result
// the daemon records once its process has gone still reads as cancelled.
func (s *queueStore) overwriteCancelled(j queueJob) error {
	if j.phase == "done" || queueJobAgreement(j) == nil {
		return fmt.Errorf("%w: %s %d in phase %s has no cancel request to overwrite", errQueueIllegalTransition, taskKind(j.task), j.id, j.phase)
	}
	return s.writeCancelled(j)
}
