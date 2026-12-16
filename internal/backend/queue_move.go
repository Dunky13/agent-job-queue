package backend

import (
	"errors"
	"math"
	"sort"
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

// moveWaiting places job j directly before or after target in their shared
// lane. Order is priority descending, then job ID. j takes a priority that
// sorts between its new neighbours, strictly between them when a gap exists
// (under a tie the lower job ID runs first, as everywhere in the queue). With
// no such priority it shifts only the neighbours that must change, in whichever
// direction changes fewer. All writes are one transaction. Other lanes, running
// jobs and held leases are never written.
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
	priority := map[int]int64{}
	for _, candidate := range waiting {
		v, e := taskPriority(candidate.task)
		if e != nil {
			return nil, e
		}
		priority[candidate.id] = int64(v)
	}
	sort.Slice(waiting, func(a, b int) bool {
		if pa, pb := priority[waiting[a].id], priority[waiting[b].id]; pa != pb {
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
	changes, e := planMove(order, at, priority)
	if e != nil {
		return nil, e
	}
	changed := []queueJob{}
	for _, candidate := range order {
		if value, ok := changes[candidate.id]; ok && value != priority[candidate.id] {
			if e = ValidatePriority(int(value)); e != nil {
				return nil, e
			}
			candidate.task["priority"] = int(value)
			changed = append(changed, candidate)
		}
	}
	if len(changed) > 0 {
		if e = d.store.saveTasks(changed); e != nil {
			return nil, e
		}
	}
	return Object{"priority": int(changes[j.id])}, nil
}

// planMove returns the new priorities for order, where order[at] is the moved
// job and priority holds the current values. Items keep their value unless the
// order needs a change.
func planMove(order []queueJob, at int, priority map[int]int64) (map[int]int64, error) {
	j := order[at]
	lo, hi := int64(math.MinInt32), int64(math.MaxInt32)
	strictLo, strictHi := lo, hi
	if at+1 < len(order) {
		n := order[at+1]
		strictLo = priority[n.id] + 1
		lo = strictLo
		if j.id < n.id {
			lo--
		}
	}
	if at > 0 {
		p := order[at-1]
		strictHi = priority[p.id] - 1
		hi = strictHi
		if p.id < j.id {
			hi++
		}
	}
	clamp := func(v, a, b int64) int64 { return min(max(v, a), b) }
	if lo <= hi {
		if strictLo <= strictHi {
			return map[int]int64{j.id: clamp(priority[j.id], strictLo, strictHi)}, nil
		}
		return map[int]int64{j.id: clamp(priority[j.id], lo, hi)}, nil
	}
	// No gap: shift followers down from hi, or predecessors up from lo.
	var best map[int]int64
	if hi >= math.MinInt32 {
		plan := map[int]int64{j.id: hi}
		bound, previous := hi, j
		for i := at + 1; i < len(order); i++ {
			next := order[i]
			limit := bound
			if next.id < previous.id {
				limit--
			}
			if priority[next.id] <= limit {
				break
			}
			if limit < math.MinInt32 {
				plan = nil
				break
			}
			plan[next.id], bound, previous = limit, limit, next
		}
		best = plan
	}
	if lo <= math.MaxInt32 {
		plan := map[int]int64{j.id: lo}
		bound, following := lo, j
		for i := at - 1; i >= 0 && plan != nil; i-- {
			prev := order[i]
			need := bound
			if prev.id > following.id {
				need++
			}
			if priority[prev.id] >= need {
				break
			}
			if need > math.MaxInt32 {
				plan = nil
				break
			}
			plan[prev.id], bound, following = need, need, prev
		}
		if plan != nil && (best == nil || len(plan) < len(best)) {
			best = plan
		}
	}
	if best == nil {
		return nil, errors.New("No priority room to move the job within its lane")
	}
	return best, nil
}
