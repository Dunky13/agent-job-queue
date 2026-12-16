package backend

import (
	"database/sql"
	"errors"
	"math"
	"slices"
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

// placeWaiting puts j at index at of order, which holds j and its lane's other
// waiting items in the wanted order, and commits every changed priority in one
// transaction. It returns j's resulting priority.
func (d *queueDaemon) placeWaiting(order []queueJob, at int, priority map[int]int64) (Object, error) {
	j := order[at]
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

// reorderEnd implements next and last: j goes before the lane's head or after
// its tail, and nothing changes when it is already there.
func (d *queueDaemon) reorderEnd(j queueJob, front bool) (Object, error) {
	waiting, priority, e := d.laneWaiting(taskLane(j.task))
	if e != nil {
		return nil, e
	}
	end := waiting[len(waiting)-1]
	if front {
		end = waiting[0]
	}
	if end.id == j.id {
		return Object{"priority": int(priority[j.id])}, nil
	}
	rest := make([]queueJob, 0, len(waiting))
	for _, candidate := range waiting {
		if candidate.id != j.id {
			rest = append(rest, candidate)
		}
	}
	if front {
		return d.placeWaiting(append([]queueJob{j}, rest...), 0, priority)
	}
	return d.placeWaiting(append(rest, j), len(rest), priority)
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
	at := slices.IndexFunc(order, func(candidate queueJob) bool { return candidate.id == j.id })
	return d.placeWaiting(order, at, priority)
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
		if priority[j.id] >= lo && priority[j.id] <= hi {
			return map[int]int64{j.id: priority[j.id]}, nil
		}
		if strictLo <= strictHi {
			return map[int]int64{j.id: clamp(priority[j.id], strictLo, strictHi)}, nil
		}
		return map[int]int64{j.id: clamp(priority[j.id], lo, hi)}, nil
	}
	writes := func(plan map[int]int64) int {
		n := 0
		for id, value := range plan {
			if value != priority[id] {
				n++
			}
		}
		return n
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
		if plan != nil && (best == nil || writes(plan) < writes(best) || writes(plan) == writes(best) && plan[j.id] == priority[j.id]) {
			best = plan
		}
	}
	if best == nil {
		return nil, errors.New("No priority room to move the job within its lane")
	}
	return best, nil
}
