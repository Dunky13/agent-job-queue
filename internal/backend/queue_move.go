package backend

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/Dunky13/agent-job-queue/internal/queueorder"
)

// taskPriority reads a task's priority: absent is 0, as in the status snapshot,
// and a present but unreadable value is an error rather than a silent 0.
func taskPriority(task Object) (int, error) {
	raw, present := task["priority"]
	if !present {
		return 0, nil
	}
	v, ok := integer(raw)
	if !ok {
		return 0, errors.New("Queue holds an invalid priority")
	}
	return v, nil
}

// laneWaiting returns the waiting (Queued or Stashed) items of lane in dispatch
// order, priority descending then job ID, with their priorities. It fails on
// an unreadable priority rather than treating it as 0.
func (d *queueDaemon) laneWaiting(lane string) ([]queueJob, map[int]int64, error) {
	jobs, e := d.store.jobs()
	if e != nil {
		return nil, nil, e
	}
	var waiting []queueJob
	priority := map[int]int64{}
	for _, candidate := range jobs {
		state, _, e := TaskStatus(candidate.task)
		if e != nil {
			return nil, nil, e
		}
		if (state != "Queued" && state != "Stashed") || taskLane(candidate.task) != lane {
			continue
		}
		v, e := taskPriority(candidate.task)
		if e != nil {
			return nil, nil, e
		}
		priority[candidate.id] = int64(v)
		waiting = append(waiting, candidate)
	}
	sort.Slice(waiting, func(a, b int) bool {
		if pa, pb := priority[waiting[a].id], priority[waiting[b].id]; pa != pb {
			return pa > pb
		}
		return waiting[a].id < waiting[b].id
	})
	return waiting, priority, nil
}

// planned sets the planned priorities on the lane's waiting items and returns
// the items that changed, unsaved.
func planned(waiting []queueJob, changes, priority map[int]int64) ([]queueJob, error) {
	changed := []queueJob{}
	for _, candidate := range waiting {
		if value, ok := changes[candidate.id]; ok && value != priority[candidate.id] {
			if e := ValidatePriority(int(value)); e != nil {
				return nil, e
			}
			candidate.task["priority"] = int(value)
			changed = append(changed, candidate)
		}
	}
	return changed, nil
}

// applyPlan commits the planned priority changes of the lane's waiting items in
// one transaction and returns job id's resulting priority.
func (d *queueDaemon) applyPlan(waiting []queueJob, changes, priority map[int]int64, id int) (Object, error) {
	changed, e := planned(waiting, changes, priority)
	if e != nil {
		return nil, e
	}
	if len(changed) > 0 {
		if e := d.store.saveTasks(changed); e != nil {
			return nil, e
		}
	}
	return Object{"priority": int(changes[id])}, nil
}

// reorderEnd implements next and last: j goes before the lane's head or after
// its tail, and nothing changes when it is already there.
func (d *queueDaemon) reorderEnd(j queueJob, front bool) (Object, error) {
	waiting, priority, e := d.laneWaiting(taskLane(j.task))
	if e != nil {
		return nil, e
	}
	ids := make([]int, len(waiting))
	for index, candidate := range waiting {
		ids[index] = candidate.id
	}
	changes, e := queueorder.PlanEnd(ids, j.id, front, priority)
	if e != nil {
		return nil, e
	}
	return d.applyPlan(waiting, changes, priority, j.id)
}

// reorderEnds is reorderEnd for several jobs: each lane's jobs move to its front
// or end as a block, in the order they already had. All writes are one
// transaction, and one job that no longer waits refuses the whole move.
func (d *queueDaemon) reorderEnds(raw any, front bool) (Object, error) {
	values, ok := raw.([]any)
	if !ok || len(values) == 0 {
		return nil, errors.New("Invalid queue job IDs")
	}
	lanes := map[string][]int{}
	for _, value := range values {
		id, ok := integer(value)
		if !ok || id < 0 {
			return nil, errors.New("Invalid queue job IDs")
		}
		j, e := d.store.job(id)
		if errors.Is(e, sql.ErrNoRows) {
			return nil, fmt.Errorf("Queue job %d does not exist; no job was moved", id)
		}
		if e != nil {
			return nil, e
		}
		state, _, e := TaskStatus(j.task)
		if e != nil {
			return nil, e
		}
		if state != "Queued" && state != "Stashed" {
			return nil, fmt.Errorf("Job %d is no longer waiting; no job was moved", id)
		}
		lanes[taskLane(j.task)] = append(lanes[taskLane(j.task)], id)
	}
	changed := []queueJob{}
	for lane, ids := range lanes {
		waiting, priority, e := d.laneWaiting(lane)
		if e != nil {
			return nil, e
		}
		order := make([]int, len(waiting))
		for index, candidate := range waiting {
			order[index] = candidate.id
		}
		changes, e := queueorder.PlanEnds(order, ids, front, priority)
		if e != nil {
			return nil, e
		}
		moved, e := planned(waiting, changes, priority)
		if e != nil {
			return nil, e
		}
		changed = append(changed, moved...)
	}
	return Object{}, d.store.saveTasks(changed)
}

// moveWaiting places job j directly before or after target in their shared
// lane. j takes a priority that sorts between its new neighbours, strictly
// between them when a gap exists (under a tie the lower job ID runs first, as
// everywhere in the queue). With no such priority it shifts only the
// neighbours that must change, in whichever direction writes fewer rows. All
// writes are one transaction. Other lanes, running jobs and held leases are
// never written.
func (d *queueDaemon) moveWaiting(j queueJob, p Object) (Object, error) {
	targetID, ok := integer(p["target"])
	if !ok || targetID < 0 {
		return nil, errors.New("Invalid queue target ID")
	}
	after := false
	switch p["position"] {
	case "before":
	case "after":
		after = true
	default:
		return nil, errors.New("Invalid move position")
	}
	if targetID == j.id {
		return nil, errors.New("A job cannot be moved relative to itself")
	}
	target, e := d.store.job(targetID)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, errors.New("Queue target does not exist")
	}
	if e != nil {
		return nil, e
	}
	state, _, e := TaskStatus(target.task)
	if e != nil {
		return nil, e
	}
	if state != "Queued" && state != "Stashed" {
		return nil, errors.New("Only queued jobs can be a move target")
	}
	lane := taskLane(j.task)
	if taskLane(target.task) != lane {
		return nil, errors.New("The move target is in a different lane")
	}
	waiting, priority, e := d.laneWaiting(lane)
	if e != nil {
		return nil, e
	}
	order := make([]queueJob, 0, len(waiting))
	for _, candidate := range waiting {
		if candidate.id == j.id {
			continue
		}
		if candidate.id == targetID && !after {
			order = append(order, j)
		}
		order = append(order, candidate)
		if candidate.id == targetID && after {
			order = append(order, j)
		}
	}
	ids := make([]int, len(order))
	for index, candidate := range order {
		ids[index] = candidate.id
	}
	changes, e := queueorder.Plan(ids, slices.Index(ids, j.id), priority)
	if e != nil {
		return nil, e
	}
	return d.applyPlan(order, changes, priority, j.id)
}
