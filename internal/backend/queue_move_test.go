package backend

import (
	"errors"
	"math"
	"strings"
	"testing"
)

func moveFixture(t *testing.T) (*queueDaemon, []Object, Object) {
	t.Helper()
	d, _ := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`, `{"name":"other","concurrency":1}`)})
	leases := []Object{}
	for range 5 { // leases[0] is held, leases[1:] wait in qa
		leases = append(leases, acquireTestLease(t, d, "qa", nil))
	}
	acquireTestLease(t, d, "other", nil) // holds the other lane
	return d, leases, acquireTestLease(t, d, "other", nil)
}

func moveOp(t *testing.T, d *queueDaemon, id, target Object, position string) error {
	t.Helper()
	a, _ := integer(id["id"])
	b, _ := integer(target["id"])
	_, err := d.control("move", Object{"id": a, "target": b, "position": position})
	return err
}

func waitingOrder(t *testing.T, d *queueDaemon, leases []Object) []int {
	t.Helper()
	order := make([]int, len(leases))
	for _, lease := range leases {
		view := leaseState(t, d, lease)
		position, _ := integer(view["position"])
		id, _ := integer(lease["id"])
		if position > 0 {
			order[position-1] = id
		}
	}
	return order
}

func TestMoveBeforeAndAfterKeepsOtherOrder(t *testing.T) {
	d, l, _ := moveFixture(t)
	w := l[1:] // waiting: w0 w1 w2 w3
	id := func(o Object) int { v, _ := integer(o["id"]); return v }
	if err := moveOp(t, d, w[3], w[1], "before"); err != nil {
		t.Fatal(err)
	}
	if got := waitingOrder(t, d, w); got[0] != id(w[0]) || got[1] != id(w[3]) || got[2] != id(w[1]) || got[3] != id(w[2]) {
		t.Fatalf("before: %v", got)
	}
	if err := moveOp(t, d, w[0], w[2], "after"); err != nil {
		t.Fatal(err)
	}
	if got := waitingOrder(t, d, w); got[0] != id(w[3]) || got[1] != id(w[1]) || got[2] != id(w[2]) || got[3] != id(w[0]) {
		t.Fatalf("after: %v", got)
	}
	if err := moveOp(t, d, w[1], w[3], "before"); err != nil {
		t.Fatal(err)
	}
	if got := waitingOrder(t, d, w); got[0] != id(w[1]) || got[1] != id(w[3]) || got[2] != id(w[2]) || got[3] != id(w[0]) {
		t.Fatalf("to front: %v", got)
	}
	requireLeaseState(t, d, l[0], "held")
}

func TestMoveRefusals(t *testing.T) {
	d, l, other := moveFixture(t)
	held, waiting := l[0], l[1]
	for name, c := range map[string]struct {
		id, target Object
		want       string
	}{
		"self":         {waiting, waiting, "itself"},
		"cross lane":   {waiting, other, "different lane"},
		"held target":  {waiting, held, "move target"},
		"held subject": {held, waiting, "reordered"},
	} {
		if err := moveOp(t, d, c.id, c.target, "before"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	id, _ := integer(waiting["id"])
	if _, err := d.control("move", Object{"id": id, "target": 99999, "position": "after"}); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("unknown target: %v", err)
	}
	if _, err := d.control("move", Object{"id": 99999, "target": id, "position": "after"}); err == nil {
		t.Error("unknown id accepted")
	}
	if _, err := d.control("move", Object{"id": id, "target": id + 1, "position": "beside"}); err == nil {
		t.Error("bad position accepted")
	}
	if got := waitingOrder(t, d, l[1:]); got[0] != id {
		t.Fatalf("refusals changed the order: %v", got)
	}
}

func TestMoveAtPriorityLimits(t *testing.T) {
	d, l, _ := moveFixture(t)
	w := l[1:]
	prio := func(o Object, p int) {
		id, _ := integer(o["id"])
		if _, err := d.control("priority", Object{"id": id, "priority": p}); err != nil {
			t.Fatal(err)
		}
	}
	prio(w[0], math.MaxInt32)
	prio(w[1], math.MaxInt32)
	prio(w[2], math.MinInt32)
	prio(w[3], math.MinInt32)
	// No gap above the front pair, so the lane is renumbered within bounds.
	if err := moveOp(t, d, w[3], w[0], "before"); err != nil {
		t.Fatal(err)
	}
	id := func(o Object) int { v, _ := integer(o["id"]); return v }
	if got := waitingOrder(t, d, w); got[0] != id(w[3]) || got[1] != id(w[0]) || got[2] != id(w[1]) || got[3] != id(w[2]) {
		t.Fatalf("limit move: %v", got)
	}
	if err := moveOp(t, d, w[3], w[2], "after"); err != nil {
		t.Fatal(err)
	}
	if got := waitingOrder(t, d, w); got[0] != id(w[0]) || got[3] != id(w[3]) {
		t.Fatalf("move to back: %v", got)
	}
	jobs, _ := d.store.jobs()
	for _, j := range jobs {
		if p, _ := integer(j.task["priority"]); ValidatePriority(p) != nil {
			t.Fatalf("invalid priority %d", p)
		}
	}
}

func TestMoveDoesNotTouchOtherLane(t *testing.T) {
	d, l, other := moveFixture(t)
	otherID, _ := integer(other["id"])
	before, _ := d.store.job(otherID)
	if err := moveOp(t, d, l[4], l[1], "before"); err != nil {
		t.Fatal(err)
	}
	after, _ := d.store.job(otherID)
	if before.task["priority"] != after.task["priority"] {
		t.Fatal("move changed another lane")
	}
}

func TestMoveCommandLineValidation(t *testing.T) {
	g := &Gate{}
	for _, args := range [][]string{{"move", "1"}, {"move", "1", "--near", "2"}, {"move", "x", "--before", "2"}, {"move", "1", "--before", "-2"}} {
		code, err := dispatch(g, args)
		var usage usageError
		if err == nil || code != 125 || !errorsAsUsage(err, &usage) {
			t.Errorf("%v: %d %v", args, code, err)
		}
	}
}

func errorsAsUsage(err error, target *usageError) bool { return errors.As(err, target) }
