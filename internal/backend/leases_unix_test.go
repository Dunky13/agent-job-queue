//go:build unix

package backend

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestLeaseKeepsDrainPending(t *testing.T) {
	d, _ := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`)})
	acquireTestLease(t, d, "qa", nil)
	snapshot, err := d.store.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	var drain *installDrainPendingError
	if err = installRequireDrained(obj(snapshot["tasks"])); !errors.As(err, &drain) {
		t.Fatalf("drain did not wait for the held lease: %v", err)
	}
}

// Removal holds scheduling.lock through its last drain check and the app's quit.
// A lease that skipped it could start after that check and strand the removal.
func TestLaneAcquireWaitsForSchedulingLock(t *testing.T) {
	d, _ := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`)})
	g := d.g
	held, err := installLock(g.State, "scheduling.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	acquired := make(chan bool, 1)
	g.queueControl = func(operation string, payload Object) (Object, error) {
		if operation == "lease-acquire" {
			acquired <- schedulingLockBusy(t, g)
		}
		return d.control(operation, payload)
	}
	done := make(chan int, 1)
	go func() {
		var stdout, stderr bytes.Buffer
		done <- LaneMain(g, []string{"acquire", "qa", "--owner-pid", strconv.Itoa(os.Getpid()), "--no-wait", "--json"}, &stdout, &stderr)
	}()
	select {
	case <-acquired:
		t.Fatal("a lease was requested while removal held the lock")
	case code := <-done:
		t.Fatal("lane acquire did not wait for the lock", code)
	case <-time.After(300 * time.Millisecond):
	}
	held.Close()
	select {
	case busy := <-acquired:
		if !busy {
			t.Fatal("the lease request did not hold scheduling.lock")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("lane acquire never requested the lease")
	}
	if code := <-done; code != 0 {
		t.Fatal("lane acquire", code)
	}
	if schedulingLockBusy(t, g) {
		t.Fatal("lane acquire kept scheduling.lock")
	}
}

func schedulingLockBusy(t *testing.T, g *Gate) bool {
	t.Helper()
	probe, err := installLock(g.State, "scheduling.lock")
	if err == nil {
		probe.Close()
		return false
	}
	return errors.Is(err, unix.EWOULDBLOCK)
}

// The drain check removal relies on has to see a held lease.
func TestHeldLeaseFailsTheRemovalDrainCheck(t *testing.T) {
	d, _ := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`)})
	acquireTestLease(t, d, "qa", nil)
	snapshot, err := d.control("snapshot", nil)
	if err != nil {
		t.Fatal(err)
	}
	var drain *installDrainPendingError
	if err := installRequireDrained(obj(snapshot["tasks"])); !errors.As(err, &drain) {
		t.Fatal("a held lease looked drained", err)
	}
}

// laneDaemon drives the real daemon control and dispatch code in-process on a
// private store, with an injectable clock for TTL expiry.
func laneDaemon(t *testing.T, limit int, manifests map[string]string) (*queueDaemon, *laneClock) {
	t.Helper()
	return laneDaemonWith(t, limit, func(g *Gate) {
		for name, manifest := range manifests {
			pluginFixture(t, g, name, manifest, nil)
		}
	})
}

func TestLeaseLaneConcurrencyAndQueueOrder(t *testing.T) {
	d, _ := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`)})
	leases := []Object{}
	for range 4 {
		leases = append(leases, acquireTestLease(t, d, "qa", nil))
		if held := heldInLane(t, d, "qa"); held != 1 {
			t.Fatalf("lane concurrency exceeded: %d held", held)
		}
	}
	requireLeaseState(t, d, leases[0], "held")
	for index, lease := range leases[1:] {
		if view := requireLeaseState(t, d, lease, "queued"); view["position"] != index+1 {
			t.Fatalf("queue position %v, want %d", view["position"], index+1)
		}
	}
	// Start now never exceeds a lane's concurrency.
	id, _ := integer(leases[1]["id"])
	if _, err := d.control("start", Object{"id": id}); !errors.Is(err, errQueueLaneFull) {
		t.Fatalf("start now exceeded the lane: %v", err)
	}
	// next and last reorder within the lane only.
	other, err := d.control("lease-acquire", Object{"token": token(), "lane": "qa", "ownerPid": os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	last, _ := integer(leases[3]["id"])
	if _, err = d.control("next", Object{"id": last}); err != nil {
		t.Fatal(err)
	}
	if view := requireLeaseState(t, d, leases[3], "queued"); view["position"] != 1 {
		t.Fatalf("next did not move the lease to the front of its lane: %v", view)
	}
	first, _ := integer(leases[1]["id"])
	if _, err = d.control("last", Object{"id": first}); err != nil {
		t.Fatal(err)
	}
	if view := requireLeaseState(t, d, leases[1], "queued"); view["position"] != 4 {
		t.Fatalf("last did not move the lease to the back of its lane: %v", view)
	}
	held, _ := integer(leases[0]["id"])
	if _, err = d.control("lease-release", Object{"id": held, "ownerPid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	if err = d.tick(); err != nil {
		t.Fatal(err)
	}
	requireLeaseState(t, d, leases[3], "held")
	requireLeaseState(t, d, other, "queued")
	if held := heldInLane(t, d, "qa"); held != 1 {
		t.Fatalf("lane concurrency exceeded after release: %d held", held)
	}
}

func TestLeaseReorderIgnoresOtherLanes(t *testing.T) {
	d, _ := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`, `{"name":"build","concurrency":1}`)})
	acquireTestLease(t, d, "qa", nil)
	acquireTestLease(t, d, "build", nil)
	queued := acquireTestLease(t, d, "qa", nil)
	busy := acquireTestLease(t, d, "build", nil)
	busyID, _ := integer(busy["id"])
	if _, err := d.control("priority", Object{"id": busyID, "priority": 500}); err != nil {
		t.Fatal(err)
	}
	id, _ := integer(queued["id"])
	result, err := d.control("next", Object{"id": id})
	if err != nil {
		t.Fatal(err)
	}
	// The lease already heads its lane, so next changes nothing, whatever the other lane holds.
	if priority, _ := integer(result["priority"]); priority != 0 {
		t.Fatalf("next used another lane's priority: %v", result)
	}
}

func TestLeasePriorityOrderingAcrossLanes(t *testing.T) {
	d, _ := laneDaemon(t, 1, map[string]string{"lanes": laneManifest("lanes", `{"name":"blocker","concurrency":1}`, `{"name":"high","concurrency":1,"priority":50}`, `{"name":"low","concurrency":1,"priority":-10}`)})
	blocker := acquireTestLease(t, d, "blocker", nil)
	low := acquireTestLease(t, d, "low", nil)
	high := acquireTestLease(t, d, "high", nil)
	requireLeaseState(t, d, blocker, "held")
	requireLeaseState(t, d, low, "queued")
	requireLeaseState(t, d, high, "queued")
	id, _ := integer(blocker["id"])
	if _, err := d.control("cancel", Object{"id": id}); err != nil {
		t.Fatal(err)
	}
	if view := requireLeaseState(t, d, blocker, "released"); view["reason"] != "cancelled" {
		t.Fatalf("cancel did not release the held lease: %v", view)
	}
	if err := d.tick(); err != nil {
		t.Fatal(err)
	}
	requireLeaseState(t, d, high, "held")
	requireLeaseState(t, d, low, "queued")
}

func TestLeaseSharesLimit(t *testing.T) {
	d, _ := laneDaemon(t, 1, map[string]string{"lanes": laneManifest("lanes", `{"name":"shared","concurrency":2}`, `{"name":"also-shared","concurrency":2}`, `{"name":"device","concurrency":1,"sharesLimit":false}`)})
	shared := acquireTestLease(t, d, "shared", nil)
	requireLeaseState(t, d, shared, "held")
	// The shared lane has room, but the global limit of 1 is used.
	requireLeaseState(t, d, acquireTestLease(t, d, "shared", nil), "queued")
	requireLeaseState(t, d, acquireTestLease(t, d, "also-shared", nil), "queued")
	device := acquireTestLease(t, d, "device", nil)
	requireLeaseState(t, d, device, "held")
	requireLeaseState(t, d, acquireTestLease(t, d, "device", nil), "queued")
	snapshot, err := d.control("snapshot", nil)
	if err != nil {
		t.Fatal(err)
	}
	lanes := obj(snapshot["lanes"])
	if obj(lanes["device"])["held"] != 1 || obj(lanes["shared"])["held"] != 1 || obj(lanes["shared"])["waiting"] != 1 || obj(lanes[defaultLaneName])["concurrency"] != 1 {
		t.Fatalf("lane usage: %v", lanes)
	}
}

func TestLeaseOwnerDeathReleasesHeldAndDropsQueued(t *testing.T) {
	d, _ := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`)})
	owner := exec.Command(testSleep, "60")
	if err := owner.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Process.Kill(); _ = owner.Wait() })
	held := acquireTestLease(t, d, "qa", Object{"ownerPid": owner.Process.Pid})
	queued := acquireTestLease(t, d, "qa", Object{"ownerPid": owner.Process.Pid})
	survivor := acquireTestLease(t, d, "qa", nil)
	if err := d.checkLeaseOwners(); err != nil {
		t.Fatal(err)
	}
	if view := requireLeaseState(t, d, held, "held"); view["ownerAlive"] != true || !jsonEqual(view["ownerPid"], owner.Process.Pid) {
		t.Fatalf("live owner not reported: %v", view)
	}
	if err := owner.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = owner.Wait()
	if err := d.checkLeaseOwners(); err != nil {
		t.Fatal(err)
	}
	if view := requireLeaseState(t, d, held, "expired"); view["reason"] != "owner-exited" || view["ownerAlive"] != false {
		t.Fatalf("held lease of a dead owner: %v", view)
	}
	if view := requireLeaseState(t, d, queued, "dropped"); view["reason"] != "owner-exited" {
		t.Fatalf("queued lease of a dead owner: %v", view)
	}
	if err := d.tick(); err != nil {
		t.Fatal(err)
	}
	requireLeaseState(t, d, survivor, "held")
}

func TestLeaseTTLExpiryAndRenew(t *testing.T) {
	d, clock := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1,"lease":{"ttlSeconds":120}}`)})
	held := acquireTestLease(t, d, "qa", Object{"ttlSeconds": 60})
	queued := acquireTestLease(t, d, "qa", Object{"ttlSeconds": 60})
	defaulted := acquireTestLease(t, d, "qa", Object{"ownerPid": os.Getpid()})
	if view := requireLeaseState(t, d, defaulted, "queued"); view["expiresAt"] == nil {
		t.Fatal("lane default TTL was not applied")
	}
	clock.advance(40 * time.Second)
	id, _ := integer(held["id"])
	renewed, err := d.control("lease-renew", Object{"id": id})
	if err != nil || renewed["renewedAt"] == nil {
		t.Fatalf("renew: %v %v", renewed, err)
	}
	clock.advance(30 * time.Second)
	if err = d.tick(); err != nil {
		t.Fatal(err)
	}
	requireLeaseState(t, d, held, "held")
	if view := requireLeaseState(t, d, queued, "expired"); view["reason"] != "ttl" {
		t.Fatalf("queued lease without renewal: %v", view)
	}
	clock.advance(31 * time.Second)
	if err = d.tick(); err != nil {
		t.Fatal(err)
	}
	if view := requireLeaseState(t, d, held, "expired"); view["reason"] != "ttl" {
		t.Fatalf("held lease after its TTL: %v", view)
	}
	if _, err = d.control("lease-renew", Object{"id": id}); !errors.Is(err, errQueueLeaseGone) {
		t.Fatalf("renewed an expired lease: %v", err)
	}
	requireLeaseState(t, d, defaulted, "held")
}

func TestLeaseReleaseRequiresOwnerOrForce(t *testing.T) {
	d, _ := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":2}`)})
	owned := acquireTestLease(t, d, "qa", nil)
	id, _ := integer(owned["id"])
	for _, payload := range []Object{{"id": id}, {"id": id, "ownerPid": os.Getpid() + 1}, {"id": id, "force": false}} {
		if _, err := d.control("lease-release", payload); !errors.Is(err, errQueueLeaseOwner) {
			t.Fatalf("released without the owner or force: %v %v", payload, err)
		}
	}
	if _, err := d.control("lease-release", Object{"id": id, "ownerPid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	requireLeaseState(t, d, owned, "released")
	if _, err := d.control("lease-release", Object{"id": id, "ownerPid": os.Getpid()}); !errors.Is(err, errQueueLeaseGone) {
		t.Fatalf("released twice: %v", err)
	}
	forced := acquireTestLease(t, d, "qa", nil)
	forcedID, _ := integer(forced["id"])
	if _, err := d.control("lease-release", Object{"id": forcedID, "force": true}); err != nil {
		t.Fatal(err)
	}
	requireLeaseState(t, d, forced, "released")
	unowned := acquireTestLease(t, d, "qa", Object{"ttlSeconds": 600})
	unownedID, _ := integer(unowned["id"])
	if _, err := d.control("lease-release", Object{"id": unownedID}); err != nil {
		t.Fatalf("a TTL-only lease needed force: %v", err)
	}
}

func TestLeaseAcquireValidation(t *testing.T) {
	d, _ := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`)})
	for name, payload := range map[string]Object{
		"default lane":    {"lane": defaultLaneName, "ownerPid": os.Getpid()},
		"unknown lane":    {"lane": "missing", "ownerPid": os.Getpid()},
		"no owner or ttl": {"lane": "qa"},
		"short ttl":       {"lane": "qa", "ttlSeconds": 59},
		"dead owner":      {"lane": "qa", "ownerPid": 1 << 30},
		"long label":      {"lane": "qa", "ownerPid": os.Getpid(), "label": strings.Repeat("x", 121)},
		"too much meta":   {"lane": "qa", "ownerPid": os.Getpid(), "meta": Object{"a": "1", "b": "2", "c": "3", "d": "4", "e": "5", "f": "6", "g": "7", "h": "8", "i": "9"}},
		"newline in meta": {"lane": "qa", "ownerPid": os.Getpid(), "meta": Object{"thread": "a\nb"}},
		"bad meta key":    {"lane": "qa", "ownerPid": os.Getpid(), "meta": Object{"Thread": "a"}},
		"long meta value": {"lane": "qa", "ownerPid": os.Getpid(), "meta": Object{"thread": strings.Repeat("x", 513)}},
	} {
		payload["token"] = token()
		if _, err := d.control("lease-acquire", payload); err == nil {
			t.Errorf("%s: accepted %v", name, payload)
		}
	}
	lease := acquireTestLease(t, d, "qa", Object{"label": "QA session", "meta": Object{"worktree": "/tmp/example", "ticket": "WM-123"}})
	again, err := d.control("lease-acquire", Object{"token": "", "lane": "qa"})
	if err == nil {
		t.Fatalf("accepted an invalid token: %v", again)
	}
	view := requireLeaseState(t, d, lease, "held")
	if view["label"] != "QA session" || obj(view["meta"])["ticket"] != "WM-123" || view["queuedAt"] == nil || view["grantedAt"] == nil {
		t.Fatalf("lease fields: %v", view)
	}
	// Retrying with the same token returns the original lease.
	payload := Object{"token": token(), "lane": "qa", "ownerPid": os.Getpid()}
	first, err := d.control("lease-acquire", payload)
	if err != nil {
		t.Fatal(err)
	}
	second, err := d.control("lease-acquire", payload)
	if err != nil || second["id"] != first["id"] {
		t.Fatalf("token retry created a second lease: %v %v %v", first, second, err)
	}
}

func TestLeaseRemovedLaneKeepsWorkUntilReleased(t *testing.T) {
	d, _ := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`)})
	held := acquireTestLease(t, d, "qa", nil)
	queued := acquireTestLease(t, d, "qa", nil)
	if err := os.RemoveAll(pluginRoot(d.g)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.control("plugins-reload", Object{}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.control("lease-acquire", Object{"token": token(), "lane": "qa", "ownerPid": os.Getpid()}); !errors.Is(err, errQueueUnknownLane) {
		t.Fatalf("accepted work into a removed lane: %v", err)
	}
	snapshot, err := d.control("snapshot", nil)
	if err != nil {
		t.Fatal(err)
	}
	if lane := obj(obj(snapshot["lanes"])["qa"]); lane["removed"] != true || lane["held"] != 1 || lane["concurrency"] != 1 {
		t.Fatalf("removed lane not retained: %v", lane)
	}
	id, _ := integer(held["id"])
	if _, err = d.control("lease-release", Object{"id": id, "ownerPid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	if err = d.tick(); err != nil {
		t.Fatal(err)
	}
	requireLeaseState(t, d, queued, "held")
	queuedID, _ := integer(queued["id"])
	if _, err = d.control("lease-release", Object{"id": queuedID, "ownerPid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	if _, err = d.control("plugins-reload", Object{}); err != nil {
		t.Fatal(err)
	}
	if snapshot, err = d.control("snapshot", nil); err != nil || obj(snapshot["lanes"])["qa"] != nil {
		t.Fatalf("finished removed lane still listed: %v %v", snapshot["lanes"], err)
	}
}

func TestPluginReloadRejectsConcurrencyBelowOccupancy(t *testing.T) {
	d, _ := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":2}`)})
	first := acquireTestLease(t, d, "qa", nil)
	second := acquireTestLease(t, d, "qa", nil)
	pluginFixture(t, d.g, "qa", laneManifest("qa", `{"name":"qa","concurrency":1}`), nil)
	if _, err := d.control("plugins-reload", Object{}); err == nil {
		t.Error("reload lowered concurrency below occupied slots")
	}
	if lane, _ := d.lane("qa", 8); lane.Concurrency != 2 {
		t.Fatalf("refused reload changed the active definition: %+v", lane)
	}
	requireLeaseState(t, d, first, "held")
	requireLeaseState(t, d, second, "held")
	if _, err := d.control("lease-release", Object{"id": first["id"], "force": true}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.control("plugins-reload", Object{}); err != nil {
		t.Fatal("safe concurrency change was refused", err)
	}
	if lane, _ := d.lane("qa", 8); lane.Concurrency != 1 {
		t.Fatalf("safe reload did not apply: %+v", lane)
	}
}

func TestPluginReloadRejectsLaneReuseUntilDrained(t *testing.T) {
	for _, test := range []struct {
		retired bool
		plugin  string
	}{{false, "replacement"}, {true, "replacement"}, {true, "original"}} {
		t.Run(fmt.Sprintf("retired-%t-%s", test.retired, test.plugin), func(t *testing.T) {
			d, _ := laneDaemon(t, 8, map[string]string{"original": laneManifest("original", `{"name":"qa","concurrency":1,"sharesLimit":false,"reservation":{"memoryMiB":2048}}`)})
			held := acquireTestLease(t, d, "qa", nil)
			queued := acquireTestLease(t, d, "qa", nil)
			if err := os.RemoveAll(pluginRoot(d.g)); err != nil {
				t.Fatal(err)
			}
			if test.retired {
				if _, err := d.control("plugins-reload", Object{}); err != nil {
					t.Fatal(err)
				}
			}
			pluginFixture(t, d.g, test.plugin, laneManifest(test.plugin, `{"name":"qa","concurrency":2}`), nil)
			if _, err := d.control("plugins-reload", Object{}); err == nil {
				t.Error("reload reused an occupied lane name")
			}
			lane, _ := d.lane("qa", 8)
			if lane.Plugin != "original" || lane.Concurrency != 1 || lane.SharesLimit || lane.MemoryMiB != 2048 || lane.Removed != test.retired {
				t.Fatalf("refused reuse changed the retained definition: %+v", lane)
			}
			for _, lease := range []Object{held, queued} {
				if _, err := d.control("lease-release", Object{"id": lease["id"], "force": true}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := d.control("plugins-reload", Object{}); err != nil {
				t.Fatal("drained lane name could not be reused", err)
			}
			if lane, _ := d.lane("qa", 8); lane.Plugin != test.plugin || lane.Concurrency != 2 {
				t.Fatalf("drained replacement not applied: %+v", lane)
			}
		})
	}
}

// A slow sysctl must never hold the dispatch lock: the daemon's requests and tick
// need it, so a cold first sysctl once stalled every submission.
func TestSlowBootIdentityDoesNotBlockRequests(t *testing.T) {
	d, _ := laneDaemon(t, 1, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`)})
	owner := exec.Command(testSleep, "60")
	if err := owner.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Process.Kill(); _ = owner.Wait() })
	held := acquireTestLease(t, d, "qa", Object{"ownerPid": owner.Process.Pid})
	requireLeaseState(t, d, held, "held")

	d.bootMu.Lock()
	d.boot = ""
	d.bootMu.Unlock()
	release, started := make(chan struct{}), make(chan struct{})
	var once sync.Once
	d.bootFn = func() (string, error) {
		once.Do(func() { close(started) })
		<-release
		return BootIdentity()
	}
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	checked := make(chan error, 1)
	go func() { checked <- d.ownerCheck() }()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the owner check never resolved the boot identity")
	}
	served := make(chan error, 1)
	go func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		_, err := d.control("snapshot", nil)
		served <- err
	}()
	select {
	case err := <-served:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a request waited for the boot identity command")
	}
	unblock()
	if err := <-checked; err != nil {
		t.Fatal(err)
	}
	requireLeaseState(t, d, held, "held")
}

// Without a known boot identity no lease decision is made, and the refusal says why.
func TestUnknownBootIdentityRefusesLeaseOwners(t *testing.T) {
	d, _ := laneDaemon(t, 1, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`)})
	d.bootMu.Lock()
	d.boot = ""
	d.bootMu.Unlock()
	d.bootFn = func() (string, error) { return "", errors.New("sysctl timed out") }
	d.serving = true
	payload := Object{"token": token(), "lane": "qa", "ownerPid": os.Getpid()}
	d.pre = d.gather("lease-acquire", payload)
	if _, err := d.control("lease-acquire", payload); err == nil || !strings.Contains(err.Error(), "sysctl timed out") {
		t.Fatalf("an acquire needing an unknown boot identity must refuse with its cause: %v", err)
	}
	if err := d.checkLeaseOwners(); err != nil {
		t.Fatalf("no lease holds an owner, so there is nothing to verify: %v", err)
	}
	d.bootFn = nil
	if _, err := d.knownBoot(); err == nil {
		t.Fatal("a failure was cached")
	}
	if _, err := d.resolveBoot(); err != nil {
		t.Fatal(err)
	}
	d.pre = d.gather("lease-acquire", payload)
	if _, err := d.control("lease-acquire", payload); err != nil {
		t.Fatal(err)
	}
}

// While serving, a request that was not gathered refuses instead of running ps.
func TestServingLeaseAcquireNeedsItsGatheredOwner(t *testing.T) {
	d, _ := laneDaemon(t, 1, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`)})
	d.serving = true
	payload := Object{"token": token(), "lane": "qa", "ownerPid": os.Getpid()}
	if _, err := d.control("lease-acquire", payload); !errors.Is(err, errQueueNotGathered) {
		t.Fatalf("an ungathered owner must refuse: %v", err)
	}
	d.pre = d.gather("lease-acquire", payload)
	if _, err := d.control("lease-acquire", payload); err != nil {
		t.Fatal(err)
	}
}

// The owner check never runs a command itself: with the boot identity unknown it
// refuses, names why, keeps every lease held and never calls the resolver.
func TestOwnerCheckWithUnknownBootRefusesAndKeepsLeasesHeld(t *testing.T) {
	d, _ := laneDaemon(t, 1, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`)})
	owner := exec.Command(testSleep, "60")
	if err := owner.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Process.Kill(); _ = owner.Wait() })
	held := acquireTestLease(t, d, "qa", Object{"ownerPid": owner.Process.Pid})
	d.bootMu.Lock()
	d.boot = ""
	d.bootMu.Unlock()
	d.bootFn = func() (string, error) {
		t.Error("checkLeaseOwners ran the boot identity command")
		return "", errors.New("must not run")
	}
	err := d.checkLeaseOwners()
	if err == nil || !strings.Contains(err.Error(), "Boot identity is not known yet") {
		t.Fatalf("an unknown boot identity must refuse and say why: %v", err)
	}
	requireLeaseState(t, d, held, "held")
}

// An older installer reads any refusal of these as "use the drained path" (ADR 0012).
func TestRetiredHandoverOperationsAreUnknown(t *testing.T) {
	d, _ := laneDaemon(t, 8, nil)
	for _, op := range []string{"handover-status", "prepare-handover", "commit-handover", "cancel-handover"} {
		if _, err := d.control(op, Object{}); err == nil || err.Error() != "Unknown queue operation" {
			t.Fatalf("%s: %v", op, err)
		}
	}
}

// The controller's start recheck reads the scheduling view under d.mu, so it must
// use the cached boot identity and refuse while it is unknown.
func TestStartRecheckNeverRunsTheBootCommandUnderTheLock(t *testing.T) {
	d, _ := laneDaemon(t, 2, map[string]string{"devices": `{"schemaVersion":1,"name":"devices","lanes":[
  {"name":"inside","concurrency":1,"reservation":{"memoryMiB":6144}},
  {"name":"outside","concurrency":1,"sharesLimit":false,"reservation":{"memoryMiB":4096}}]}`})
	if e := WritePrivate(filepath.Join(d.g.State, "scheduling.json"), Object{"mode": "adaptive", "generation": "fixture-generation"}); e != nil {
		t.Fatal(e)
	}
	publishSchedulerFixture(t, d.g, fixtureResourceHost(), 0)
	outside := acquireTestLease(t, d, "outside", nil)
	id, _ := integer(outside["id"])
	d.bootMu.Lock()
	d.boot = ""
	d.bootMu.Unlock()
	d.bootFn = func() (string, error) {
		t.Error("the start recheck ran the boot identity command")
		return "", errors.New("must not run")
	}
	if _, e := d.control("start", Object{"id": id, "recheck": true}); e == nil || !strings.Contains(e.Error(), "Boot identity is not known yet") {
		t.Fatalf("a recheck with an unknown boot identity must refuse: %v", e)
	}
	if state := text(leaseState(t, d, outside)["state"]); state != "queued" {
		t.Fatalf("the refused lease changed state: %s", state)
	}
}
