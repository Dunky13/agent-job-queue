package backend

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestRealDaemonReorderingPreservesTiesAndHandlesLimits(t *testing.T) {
	f := daemonAcceptance(t)
	first := f.launch(testShell, "-c", "touch ready; while [ ! -f release ]; do sleep .05; done")
	fixtureUntil(t, 8*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(f.root, "ready"))
		return err == nil
	})
	orderPath := filepath.Join(f.root, "order")
	queued := 1
	launch := func(label string) (*queueClient, int) {
		t.Helper()
		client := f.launch(testShell, "-c", `printf '%s\n' "$1" >> "$2"`, "fixture", label, orderPath)
		queued++
		f.waitJobs(queued)
		id := -1
		for _, candidate := range f.taskIDs() {
			id = max(id, candidate)
		}
		return client, id
	}
	a, aID := launch("A")
	b, bID := launch("B")
	c, cID := launch("C")
	d, _ := launch("D")
	priorityOf := func(id int) int {
		t.Helper()
		task, err := f.gate.Task(id)
		if err != nil {
			t.Fatal(err)
		}
		return mustInteger(task["priority"])
	}
	// Several jobs travel over the socket as one move; the moves below start from the original order again.
	if code, err := dispatchCommand(f.gate, []string{"next", strconv.Itoa(cID), strconv.Itoa(bID)}); code != 0 || err != nil {
		t.Fatal("next refused two waiting jobs", code, err)
	}
	if jobB, jobC := priorityOf(bID), priorityOf(cID); jobB < jobC || jobC <= 0 {
		t.Fatal("next did not move B and C ahead in their order", jobB, jobC)
	}
	for _, args := range [][]string{{"next", "1", "1"}, {"last", "1", "x"}, {"next", "1", "-2"}} {
		if _, err := dispatchCommand(f.gate, args); err == nil {
			t.Fatal("accepted", args)
		}
	}
	for _, id := range []int{bID, cID} {
		if _, err := Reorder(f.gate, id, "priority", 0); err != nil {
			t.Fatal(err)
		}
	}
	if priority, err := Reorder(f.gate, cID, "next", 0); err != nil || priority != 1 {
		t.Fatal("next did not move C ahead", priority, err)
	}
	if priority, err := Reorder(f.gate, bID, "last", 0); err != nil || priority != -1 {
		t.Fatal("last did not move B behind", priority, err)
	}
	if _, err := Reorder(f.gate, aID, "priority", math.MaxInt32); err != nil {
		t.Fatal(err)
	}
	// A sits at the ceiling: next shifts it down instead of overflowing.
	if priority, err := Reorder(f.gate, cID, "next", 0); err != nil || priority != math.MaxInt32 {
		t.Fatal("next did not move C ahead of a job at the ceiling", priority, err)
	}
	if _, err := Reorder(f.gate, aID, "priority", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := Reorder(f.gate, bID, "priority", math.MinInt32); err != nil {
		t.Fatal(err)
	}
	// B sits at the floor: last ties behind it (C has the higher job ID).
	if priority, err := Reorder(f.gate, cID, "last", 0); err != nil || priority != math.MinInt32 {
		t.Fatal("last did not move C behind a job at the floor", priority, err)
	}
	if _, err := Reorder(f.gate, bID, "priority", -1); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	first.wait(t, 0)
	for _, client := range []*queueClient{a, d, b, c} {
		client.wait(t, 0)
	}
	order, err := os.ReadFile(orderPath)
	if err != nil || string(order) != "A\nD\nB\nC\n" {
		t.Fatalf("priority, tie order or limit handling changed execution: %q %v", order, err)
	}
}
