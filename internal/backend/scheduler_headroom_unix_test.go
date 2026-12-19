//go:build unix

package backend

import (
	"errors"
	"path/filepath"
	"testing"
)

// The daemon may grant a floor lease with a reservation after the controller
// counted the held ones. The controller's start of a lease from a lane outside
// the limit is rechecked against the leases held now.
func TestDaemonRechecksAControllerStartedLeaseAgainstTheLeasesHeldNow(t *testing.T) {
	d, _ := laneDaemon(t, 2, map[string]string{"devices": `{"schemaVersion":1,"name":"devices","lanes":[
  {"name":"inside","concurrency":1,"reservation":{"memoryMiB":6144}},
  {"name":"outside","concurrency":1,"sharesLimit":false,"reservation":{"memoryMiB":4096}}]}`})
	if e := WritePrivate(filepath.Join(d.g.State, "scheduling.json"), Object{"mode": "adaptive", "generation": "fixture-generation"}); e != nil {
		t.Fatal(e)
	}
	// 16 GiB with 8 GiB available, and a 1.6 GiB reserve.
	publishSchedulerFixture(t, d.g, fixtureResourceHost(), 0)
	outside := acquireTestLease(t, d, "outside", nil)
	// The adaptive daemon leaves a lease outside the limit to the controller.
	if state := text(leaseState(t, d, outside)["state"]); state != "queued" {
		t.Fatalf("the daemon granted a controller lease: %s", state)
	}
	// The controller counted no held lease, then the daemon granted a floor lease.
	inside := acquireTestLease(t, d, "inside", nil)
	if state := text(leaseState(t, d, inside)["state"]); state != "held" {
		t.Fatalf("a floor lease was not granted: %s", state)
	}
	id, _ := integer(outside["id"])
	if _, e := d.control("start", Object{"id": id, "recheck": true}); !errors.Is(e, errQueueNoHeadroom) {
		t.Fatalf("a lease that no longer fits was started: %v", e)
	}
	if state := text(leaseState(t, d, outside)["state"]); state != "queued" {
		t.Fatalf("the refused lease changed state: %s", state)
	}
	// Once the floor lease is released the same start fits.
	insideID, _ := integer(inside["id"])
	if _, e := d.control("lease-release", Object{"id": insideID, "force": true}); e != nil {
		t.Fatal(e)
	}
	if _, e := d.control("start", Object{"id": id, "recheck": true}); e != nil {
		t.Fatalf("a fitting lease was refused: %v", e)
	}
}
