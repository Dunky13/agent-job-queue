//go:build unix

package backend

import "testing"

func TestRealSchedulerEndsWhenItsLifelineCloses(t *testing.T) {
	var state string
	_, write, done, _ := lifelineHelper(t, "scheduler", func(g *Gate) bool {
		state = g.State
		busy, err := installInspectLock(g.State, "resource-controller.lock")
		return err == nil && busy
	})
	requireLifelineExit(t, write, done)
	if busy, err := installInspectLock(state, "resource-controller.lock"); err != nil || busy {
		t.Fatal("the scheduler kept its lifetime lock after exiting", err)
	}
}
