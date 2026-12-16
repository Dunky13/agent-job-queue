package backend

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

// moveWaiting places job j directly before or after target in their shared
// lane. Order is priority descending, then job ID, so j takes a priority that
// sorts between its new neighbours and only renumbers the lane's waiting items
// when no such priority exists. Other lanes, running jobs and held leases are
// never read for ordering or written.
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
	jobs, e := d.store.jobs()
	if e != nil {
		return nil, e
	}
	lane := taskLane(j.task)
	var waiting []queueJob
	targetFound := false
	for _, candidate := range jobs {
		state, _, e := TaskStatus(candidate.task)
		if e != nil {
			return nil, e
		}
		if candidate.id == targetID {
			targetFound = true
			if state != "Queued" && state != "Stashed" {
				return nil, errors.New("Only queued jobs can be a move target")
			}
			if taskLane(candidate.task) != lane {
				return nil, errors.New("The move target is in a different lane")
			}
		}
		if (state == "Queued" || state == "Stashed") && taskLane(candidate.task) == lane {
			waiting = append(waiting, candidate)
		}
	}
	if !targetFound {
		return nil, errors.New("Queue target does not exist")
	}
	priorityOf := func(job queueJob) int { v, _ := integer(job.task["priority"]); return v }
	sort.SliceStable(waiting, func(a, b int) bool {
		if pa, pb := priorityOf(waiting[a]), priorityOf(waiting[b]); pa != pb {
			return pa > pb
		}
		return waiting[a].id < waiting[b].id
	})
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
	at := 0
	for order[at].id != j.id {
		at++
	}
	// lo and hi bound the priorities that sort j between its neighbours.
	lo, hi := int64(math.MinInt32), int64(math.MaxInt32)
	if at+1 < len(order) {
		lo = int64(priorityOf(order[at+1]))
		if j.id > order[at+1].id {
			lo++
		}
	}
	if at > 0 {
		hi = int64(priorityOf(order[at-1]))
		if order[at-1].id > j.id {
			hi--
		}
	}
	assigned := map[int]int{}
	if lo <= hi {
		assigned[j.id] = int(min(max(int64(priorityOf(j)), lo), hi))
	} else {
		// No gap: renumber the lane's waiting items in the new order, from the
		// lane's current highest priority down.
		top := int64(priorityOf(order[0]))
		for _, candidate := range order {
			top = max(top, int64(priorityOf(candidate)))
		}
		top = max(min(top, math.MaxInt32), math.MinInt32+int64(len(order))-1)
		for index, candidate := range order {
			assigned[candidate.id] = int(top - int64(index))
		}
	}
	for _, candidate := range order {
		value, changed := assigned[candidate.id]
		if !changed || value == priorityOf(candidate) {
			continue
		}
		if e = ValidatePriority(value); e != nil {
			return nil, e
		}
		candidate.task["priority"] = value
		if e = d.store.saveTask(candidate); e != nil {
			return nil, fmt.Errorf("Could not save the new order: %w", e)
		}
	}
	return Object{"priority": assigned[j.id]}, nil
}
