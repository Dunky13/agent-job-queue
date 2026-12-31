// Package queueorder plans priority changes that place one waiting job at a
// position in its lane, shared by the queue daemon and the dashboard preview.
package queueorder

import (
	"errors"
	"maps"
	"math"
	"slices"
)

// Plan returns the new priorities for order, the lane's waiting job IDs in the
// wanted order, where order[at] is the moved job and priority holds the current
// values. Dispatch order is priority descending, then job ID. Items keep their
// value unless the order needs a change.
func Plan(order []int, at int, priority map[int]int64) (map[int]int64, error) {
	j := order[at]
	lo, hi := int64(math.MinInt32), int64(math.MaxInt32)
	strictLo, strictHi := lo, hi
	if at+1 < len(order) {
		n := order[at+1]
		strictLo = priority[n] + 1
		lo = strictLo
		if j < n {
			lo--
		}
	}
	if at > 0 {
		p := order[at-1]
		strictHi = priority[p] - 1
		hi = strictHi
		if p < j {
			hi++
		}
	}
	clamp := func(v, a, b int64) int64 { return min(max(v, a), b) }
	if lo <= hi {
		if priority[j] >= lo && priority[j] <= hi {
			return map[int]int64{j: priority[j]}, nil
		}
		if strictLo <= strictHi {
			return map[int]int64{j: clamp(priority[j], strictLo, strictHi)}, nil
		}
		return map[int]int64{j: clamp(priority[j], lo, hi)}, nil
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
		plan := map[int]int64{j: hi}
		bound, previous := hi, j
		for i := at + 1; i < len(order); i++ {
			next := order[i]
			limit := bound
			if next < previous {
				limit--
			}
			if priority[next] <= limit {
				break
			}
			if limit < math.MinInt32 {
				plan = nil
				break
			}
			plan[next], bound, previous = limit, limit, next
		}
		best = plan
	}
	if lo <= math.MaxInt32 {
		plan := map[int]int64{j: lo}
		bound, following := lo, j
		for i := at - 1; i >= 0 && plan != nil; i-- {
			prev := order[i]
			need := bound
			if prev > following {
				need++
			}
			if priority[prev] >= need {
				break
			}
			if need > math.MaxInt32 {
				plan = nil
				break
			}
			plan[prev], bound, following = need, need, prev
		}
		if plan != nil && (best == nil || writes(plan) < writes(best) || writes(plan) == writes(best) && plan[j] == priority[j]) {
			best = plan
		}
	}
	if best == nil {
		return nil, errors.New("No priority room to move the job within its lane")
	}
	return best, nil
}

// PlanEnd is Plan for next (front) and last: id moves before the head or after
// the tail of waiting, the lane's job IDs in dispatch order. It changes nothing
// when id is already there.
func PlanEnd(waiting []int, id int, front bool, priority map[int]int64) (map[int]int64, error) {
	if !slices.Contains(waiting, id) {
		return nil, errors.New("The job is not waiting in its lane")
	}
	end := waiting[len(waiting)-1]
	if front {
		end = waiting[0]
	}
	if end == id {
		return map[int]int64{id: priority[id]}, nil
	}
	order := make([]int, 0, len(waiting))
	for _, candidate := range waiting {
		if candidate != id {
			order = append(order, candidate)
		}
	}
	if front {
		return Plan(append([]int{id}, order...), 0, priority)
	}
	return Plan(append(order, id), len(order), priority)
}

// PlanEnds is PlanEnd for several jobs at once: ids move to that end of waiting
// as a block and keep their dispatch order. Jobs already in place keep their value.
func PlanEnds(waiting, ids []int, front bool, priority map[int]int64) (map[int]int64, error) {
	var block []int
	for _, id := range waiting {
		if slices.Contains(ids, id) {
			block = append(block, id)
		}
	}
	for _, id := range ids {
		if !slices.Contains(block, id) {
			return nil, errors.New("The job is not waiting in its lane")
		}
	}
	planned, order := maps.Clone(priority), slices.Clone(waiting)
	for index := range block {
		id, at := block[index], index
		if !front { // from the tail inward
			id, at = block[len(block)-1-index], len(waiting)-1-index
		}
		if order[at] == id {
			continue
		}
		order = slices.DeleteFunc(order, func(other int) bool { return other == id })
		order = slices.Insert(order, at, id)
		changes, err := Plan(order, at, planned)
		if err != nil {
			return nil, err
		}
		maps.Copy(planned, changes)
	}
	return planned, nil
}
