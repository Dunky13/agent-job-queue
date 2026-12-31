package queueorder

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"testing"
)

func TestPlanPrefersFewerWritesThenUnchangedJob(t *testing.T) {
	// Down would shift three followers, up shifts one predecessor and the job: up wins.
	plan, err := Plan([]int{1, 5, 2, 3, 4}, 1, map[int]int64{1: 0, 5: 0, 2: 0, 3: 0, 4: 0})
	if err != nil || len(plan) != 2 || plan[5] != 1 || plan[1] != 1 {
		t.Fatalf("fewer writes: %v %v", plan, err)
	}
	// Down shifts one follower and leaves the moved job alone: it beats up.
	plan, err = Plan([]int{1, 3, 2}, 1, map[int]int64{1: 0, 3: 0, 2: 0})
	if err != nil || plan[3] != 0 || plan[2] != -1 {
		t.Fatalf("unchanged job: %v %v", plan, err)
	}
}

func TestPlanEnd(t *testing.T) {
	priority := map[int]int64{1: 2, 2: 1, 3: 0}
	cases := []struct {
		name  string
		id    int
		front bool
		want  map[int]int64
		err   bool
	}{
		{"front", 3, true, map[int]int64{3: 3}, false},
		{"back", 1, false, map[int]int64{1: -1}, false},
		{"already first", 1, true, map[int]int64{1: 2}, false},
		{"already last", 3, false, map[int]int64{3: 0}, false},
		{"missing id", 9, true, nil, true},
	}
	for _, c := range cases {
		got, err := PlanEnd([]int{1, 2, 3}, c.id, c.front, priority)
		if c.err {
			if err == nil {
				t.Errorf("%s: want an error, got %v", c.name, got)
			}
			continue
		}
		if err != nil || !maps.Equal(got, c.want) {
			t.Errorf("%s: got %v, %v; want %v", c.name, got, err, c.want)
		}
	}
	if _, err := PlanEnd(nil, 1, true, priority); err == nil {
		t.Error("empty lane: want an error")
	}
}

func TestPlanEndsMovesABlockInDispatchOrder(t *testing.T) {
	waiting := []int{1, 2, 3, 4, 5}
	for _, c := range []struct {
		name     string
		ids      []int
		front    bool
		priority map[int]int64
		want     []int
	}{
		{"front, ids in any order", []int{5, 3}, true, map[int]int64{1: 0, 2: 0, 3: 0, 4: 0, 5: 0}, []int{3, 5, 1, 2, 4}},
		{"end", []int{1, 3}, false, map[int]int64{1: 0, 2: 0, 3: 0, 4: 0, 5: 0}, []int{2, 4, 5, 1, 3}},
		{"partly there", []int{1, 4}, true, map[int]int64{1: 9, 2: 3, 3: 3, 4: 1, 5: 0}, []int{1, 4, 2, 3, 5}},
		{"ceiling", []int{4, 5}, true, map[int]int64{1: math.MaxInt32, 2: math.MaxInt32, 3: math.MaxInt32, 4: 0, 5: 0}, []int{4, 5, 1, 2, 3}},
		{"floor", []int{1, 2}, false, map[int]int64{1: math.MinInt32, 2: math.MinInt32, 3: math.MinInt32, 4: math.MinInt32, 5: math.MinInt32}, []int{3, 4, 5, 1, 2}},
	} {
		plan, err := PlanEnds(waiting, c.ids, c.front, c.priority)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got := slices.Clone(waiting)
		slices.SortFunc(got, func(a, b int) int { return cmp.Or(cmp.Compare(plan[b], plan[a]), cmp.Compare(a, b)) })
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v from %v, want %v", c.name, got, plan, c.want)
		}
		for id, value := range plan {
			if value < math.MinInt32 || value > math.MaxInt32 {
				t.Errorf("%s: job %d has priority %d", c.name, id, value)
			}
		}
	}
	priority := map[int]int64{1: 0, 2: 0, 3: 0, 4: 0, 5: 0}
	if plan, err := PlanEnds(waiting, []int{2, 1}, true, priority); err != nil || !maps.Equal(plan, priority) {
		t.Errorf("a block already in front changed: %v %v", plan, err)
	}
	// Job 1 is first already, so only job 4 changes.
	priority = map[int]int64{1: 9, 2: 3, 3: 3, 4: 1, 5: 0}
	if plan, err := PlanEnds(waiting, []int{1, 4}, true, priority); err != nil || !maps.Equal(plan, map[int]int64{1: 9, 2: 3, 3: 3, 4: 4, 5: 0}) {
		t.Errorf("partly in place: %v %v", plan, err)
	}
	if _, err := PlanEnds(waiting, []int{1, 9}, true, priority); err == nil {
		t.Error("missing id: want an error")
	}
}
