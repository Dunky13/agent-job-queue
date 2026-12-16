package queueorder

import (
	"maps"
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
