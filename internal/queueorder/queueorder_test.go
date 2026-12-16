package queueorder

import "testing"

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
