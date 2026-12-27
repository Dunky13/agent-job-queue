package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/census"

	"github.com/Dunky13/agent-job-queue/internal/trustedexec"
)

func jsonEqual(a, b any) bool {
	left, e1 := json.Marshal(a)
	right, e2 := json.Marshal(b)
	return e1 == nil && e2 == nil && string(left) == string(right)
}
func identityCommand(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := trustedexec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
	cmd.WaitDelay = time.Second
	// Its own group: a job's cancel signals the worker's group, and must not kill the probe.
	// The group is set after fork, so a worker that can still be signalled also ignores SIGINT.
	ownProcessGroup(cmd)
	out := &boundedOutput{limit: 8 * 1024 * 1024}
	cmd.Stdout = out
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil || out.exceeded {
		// The message stays fixed for users; the cause is what makes a rare failure diagnosable.
		fmt.Fprintf(os.Stderr, "agent-heavy: %s failed (output over limit: %t): %v\n", args[0], out.exceeded, err)
		return "", errors.New("Cannot establish process identity; shared slot retained")
	}
	return out.String(), nil
}
func linuxBootIdentity(read func() (string, error)) (string, error) {
	id, err := read()
	if errors.Is(err, census.ErrInvalidBootID) {
		return "", errors.New("Invalid boot identity; shared slot retained")
	}
	return id, err
}
func BootIdentity() (string, error) {
	value, err := bootIdentityText()
	if err != nil {
		return "", err
	}
	id, valid := census.ParseBootIdentity(value)
	if !valid {
		return "", errors.New("Invalid boot identity; shared slot retained")
	}
	return id, nil
}

// reportRejectedListing writes why a listing was rejected, for a record that parsed badly: that is a rare
// race worth a cause. An unreadable /proc or a hidepid mount is the same every time and the caller words it.
// The message users see stays fixed.
func reportRejectedListing(err error) {
	if errors.Is(err, census.ErrInvalid) || errors.Is(err, census.ErrTruncated) {
		fmt.Fprintf(os.Stderr, "agent-heavy: process listing rejected: %v\n", err)
	}
}

// identityCensus is the backend's complete process table. A rejected listing is
// an error in the caller's words, so no caller can read it as an exited process.
func identityCensus(wording census.Wording) (census.Table, error) {
	table, err := platformCensus(census.Self())
	if err != nil {
		reportRejectedListing(err)
		return nil, wording.Of(err)
	}
	return table, nil
}
func groupMemberObjects(table census.Table, pgid int) []Object {
	members := []Object{}
	for _, process := range groupProcesses(table, pgid) {
		members = append(members, Object{"pid": process.PID, "birth": process.Birth})
	}
	return members
}

var processIdentityWording = census.Wording{
	Truncated:  "Invalid process identity listing; shared slot retained",
	Invalid:    "Invalid process identity listing; shared slot retained",
	Ambiguous:  "Ambiguous process identity listing; shared slot retained",
	Incomplete: "Incomplete process identity listing; shared slot retained",
	Unreadable: "Cannot establish process identity; shared slot retained",
}

func ProcessGroupMembers(pgid int) ([]Object, error) {
	table, err := identityCensus(processIdentityWording)
	if err != nil {
		return nil, err
	}
	return groupMemberObjects(table, pgid), nil
}

type groupState struct {
	PID          int
	Birth, State string
}

var processStateWording = census.Wording{
	Truncated:  "Invalid process state listing; shared slot retained",
	Invalid:    "Invalid process state listing; shared slot retained",
	Ambiguous:  "Ambiguous process state listing; shared slot retained",
	Incomplete: "Incomplete process state listing; shared slot retained",
	Unreadable: "Cannot establish process identity; shared slot retained",
}

func processGroupStates(pgid int) ([]groupState, error) {
	table, err := identityCensus(processStateWording)
	if err != nil {
		return nil, err
	}
	members := []groupState{}
	for _, process := range groupProcesses(table, pgid) {
		members = append(members, groupState{process.PID, process.Birth, process.State})
	}
	return members, nil
}
func GroupExists(pgid int) (bool, error) {
	return groupExistsWith(pgid, signalProcess, processGroupStates)
}

// groupExistsWith keeps the kernel probes and complete process snapshots in one
// decision, allowing deterministic coverage of processes reaped between probes.
func groupExistsWith(pgid int, probe func(int, syscall.Signal) error, snapshot func(int) ([]groupState, error)) (bool, error) {
	if pgid <= 1 {
		return false, errors.New("Unsafe process group")
	}
	err := probe(-pgid, 0)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, syscall.ESRCH) {
		return false, nil
	}
	if errors.Is(err, syscall.EPERM) {
		initial, e := snapshot(pgid)
		if e != nil {
			return false, e
		}
		if len(initial) == 0 && errors.Is(probe(-pgid, 0), syscall.ESRCH) {
			return false, nil
		}
		zombies := len(initial) > 0
		for _, entry := range initial {
			zombies = zombies && census.IsZombie(entry.State)
		}
		if zombies {
			again := probe(-pgid, 0)
			if errors.Is(again, syscall.ESRCH) {
				return false, nil
			}
			if again == nil {
				return true, nil
			}
			if errors.Is(again, syscall.EPERM) {
				current, e := snapshot(pgid)
				if e != nil {
					return false, e
				}
				if retainedZombieSubset(initial, current) {
					return false, nil
				}
				last := probe(-pgid, 0)
				if errors.Is(last, syscall.ESRCH) {
					return false, nil
				}
			}
		}
	}
	if !errors.Is(err, syscall.EPERM) {
		// Keep the reason: on Windows it says descendants of an unreachable group may still run.
		return false, fmt.Errorf("Cannot verify the owned process group; retaining its lock: %w", err)
	}
	return false, errGroupLivenessUndecided
}

// errGroupLivenessUndecided says the kernel denied the zero-signal probe and the
// listing did not show a settled group of reaped zombies. Darwin denies the probe
// while members are still leaving (exiting, or zombie and not yet reaped), and a
// member of another user answers it the same way. Nothing reads it as gone and
// nothing signals on it; a caller that has just signalled the group keeps waiting
// for the departure and retains the lock if it does not complete.
var errGroupLivenessUndecided = errors.New("Cannot verify the owned process group; retaining its lock")

// A complete, nonempty snapshot containing only the same zombie identities
// cannot gain live work while members are reaped. Empty or changed identities
// still need an authoritative ESRCH; they never establish quiescence alone.
func retainedZombieSubset(initial, current []groupState) bool {
	if len(initial) == 0 || len(current) == 0 || len(current) > len(initial) {
		return false
	}
	known := make(map[int]string, len(initial))
	for _, entry := range initial {
		if entry.PID <= 1 || entry.Birth == "" || !census.IsZombie(entry.State) {
			return false
		}
		if _, duplicate := known[entry.PID]; duplicate {
			return false
		}
		known[entry.PID] = entry.Birth
	}
	seen := make(map[int]bool, len(current))
	for _, entry := range current {
		if entry.PID <= 1 || entry.Birth == "" || !census.IsZombie(entry.State) || known[entry.PID] != entry.Birth || seen[entry.PID] {
			return false
		}
		seen[entry.PID] = true
	}
	return true
}

func SharedManifest(g *Gate) (Object, error) {
	manifest, err := ReadPrivate(filepath.Join(g.Slot, "agent-heavy-lease.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	version, ok1 := integer(manifest["version"])
	uid, ok2 := integer(manifest["uid"])
	if len(manifest) != 4 || !ok1 || version != 1 || !ok2 || uid != os.Getuid() || !validToken(text(manifest["lease_id"])) || text(manifest["boot_uuid"]) == "" {
		return nil, errors.New("Invalid shared lease ownership; retaining the validation slot")
	}
	for _, directory := range []string{g.Slot, filepath.Join(g.Slot, "agent-heavy-jobs")} {
		info, err := lstat(directory)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || !ownedByCurrentUser(info) || info.Mode().Perm()&0o077 != 0 {
			return nil, errors.New("Unsafe shared lease directory; retaining the validation slot")
		}
	}
	entries, err := os.ReadDir(g.Slot)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	if !reflect.DeepEqual(names, []string{"agent-heavy-jobs", "agent-heavy-lease.json", "owner"}) {
		return nil, errors.New("Unexpected shared lease metadata; retaining the validation slot")
	}
	entries, err = os.ReadDir(filepath.Join(g.Slot, "agent-heavy-jobs"))
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		member, err := ReadPrivate(filepath.Join(g.Slot, "agent-heavy-jobs", entry.Name()))
		if err != nil {
			return nil, err
		}
		id, valid := integer(member["task_id"])
		if !valid || id < 0 || !validToken(text(member["token"])) || entry.Name() != fmt.Sprintf("%d-%s.json", id, text(member["token"])) || member["lease_id"] != manifest["lease_id"] || member["boot_uuid"] != manifest["boot_uuid"] {
			return nil, errors.New("Invalid shared lease member; retaining the validation slot")
		}
	}
	return manifest, nil
}
func JobMarkerPath(g *Gate, marker Object) string {
	id, _ := integer(marker["task_id"])
	if _, ok := marker["lease_id"]; ok {
		return filepath.Join(g.Slot, "agent-heavy-jobs", fmt.Sprintf("%d-%s.json", id, text(marker["token"])))
	}
	return filepath.Join(g.Slot, "agent-heavy.json")
}
func LeaseCapacity(g *Gate) (int, error) {
	snapshot, err := g.ActiveSnapshot()
	if err != nil {
		return 0, err
	}
	limit, ok := integer(defaultGroup(snapshot)["parallel_tasks"])
	if !ok {
		return 0, errors.New("Invalid parallel limit")
	}
	if err = ValidateLimit(limit); err != nil {
		return 0, err
	}
	admitted := 0
	for _, raw := range obj(snapshot["tasks"]) {
		task := obj(raw)
		name, _, err := TaskStatus(task)
		if err != nil {
			// Counting a row raises this ceiling, so an unreadable one stays uncounted
			// and nothing extra is admitted. A live worker still has a slot member,
			// which AcquireLease counts against the ceiling.
			continue
		}
		group := text(task["group"])
		// A held lease is Running but never claims a slot member.
		if (group == "" || group == "default") && (name == "Running" || name == "Paused") && !taskIsLease(task) {
			admitted++
		}
	}
	return max(limit, admitted), nil
}

// errPermitNeedsSnapshot says the scheduling permit has to read the queue from
// the daemon, which is not done while holding the lease lock.
var errPermitNeedsSnapshot = errors.New("The scheduling permit needs the queue snapshot")

// leaseGenerationPath is a counter the controller bumps, with the lease lock
// held, each time it asks the daemon to start work. It lets a worker that read
// the queue outside the lock know that the queue may have changed since.
func leaseGenerationPath(g *Gate) string { return filepath.Join(g.State, "lease-generation.json") }

func leaseGeneration(g *Gate) (int, error) {
	value, e := ReadPrivate(leaseGenerationPath(g))
	if os.IsNotExist(e) {
		return 0, nil
	}
	if e != nil {
		return 0, e
	}
	n, ok := integer(value["generation"])
	if !ok || n < 0 {
		return 0, errors.New("Invalid lease generation")
	}
	return n, nil
}

// bumpLeaseGeneration is called with the lease lock held.
func bumpLeaseGeneration(g *Gate) error {
	n, e := leaseGeneration(g)
	if e != nil {
		return e
	}
	return WritePrivate(leaseGenerationPath(g), Object{"generation": n + 1})
}

// acquireLeaseAttempts bounds the reads of the queue one call may make.
const acquireLeaseAttempts = 3

// AcquireLease takes a slot member. Every worker waiting for a slot calls it
// twice a second, and the controller needs the same lock to sample and admit, so
// the lock is never held across a daemon request: when the permit needs the
// queue, the lock is released, the snapshot read, and the whole check run again
// under the lock. The slot members change only under that lock, so the count the
// permit uses is exact. What the controller starts while it holds the lock
// (held leases count against the limit from the snapshot) is covered by the
// lease generation: the snapshot is only used when the generation, read under
// the lock before the read and again under it after, is the same, which means
// no start was made in between and the snapshot includes every one before. The
// snapshot is otherwise as old as a daemon round trip, like the rest of the
// daemon's state (the limit, pauses, submissions) always was, for these do not
// take the lock. When the queue has changed under every one of the
// acquireLeaseAttempts passes a worker is not admitted this time and asks again.
func AcquireLease(g *Gate, marker Object, capacity int) (bool, error) {
	var queue Object
	generation := -1
	for attempt := 0; attempt < acquireLeaseAttempts; attempt++ {
		acquired, seen, err := acquireLease(g, marker, capacity, queue, generation)
		if !errors.Is(err, errPermitNeedsSnapshot) {
			return acquired, err
		}
		generation = seen
		if attempt == acquireLeaseAttempts-1 {
			break
		}
		if queue, err = g.ActiveSnapshot(); err != nil {
			return false, err
		}
	}
	return false, nil
}

// acquireLease is one pass under the lease lock. queue was read when the lease
// generation was generation (-1: not read); a pass that finds another generation
// asks for a new read and reports the generation it saw.
func acquireLease(g *Gate, marker Object, capacity int, queue Object, generation int) (bool, int, error) {
	unlock, err := LockPrivate(g, "")
	if err != nil {
		return false, 0, err
	}
	defer unlock()
	seen, err := leaseGeneration(g)
	if err != nil {
		return false, 0, err
	}
	if queue != nil && seen != generation {
		return false, seen, errPermitNeedsSnapshot
	}
	acquired, err := acquireLeaseLocked(g, marker, capacity, queue)
	if errors.Is(err, errPermitNeedsSnapshot) {
		return false, seen, err
	}
	return acquired, seen, err
}

func acquireLeaseLocked(g *Gate, marker Object, capacity int, queue Object) (bool, error) {
	var err error
	var manifest Object
	members := []int{}
	if _, err = os.Lstat(g.Slot); err == nil {
		manifest, err = SharedManifest(g)
		if err != nil {
			return false, err
		}
		if manifest == nil {
			return false, nil
		}
		entries, e := os.ReadDir(filepath.Join(g.Slot, "agent-heavy-jobs"))
		if e != nil {
			return false, e
		}
		for _, entry := range entries {
			// SharedManifest validated every member name as ID-token.json.
			prefix, _, _ := strings.Cut(entry.Name(), "-")
			id, e := strconv.Atoi(prefix)
			if e != nil {
				return false, errors.New("Invalid shared lease member; retaining the validation slot")
			}
			members = append(members, id)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	permitted, err := schedulingPermit(g, marker, queue, func(snapshot Object) int {
		sharing := 0
		for _, id := range members {
			if snapshotSharesLimit(snapshot, taskLane(snapshotTaskByID(snapshot, id))) {
				sharing++
			}
		}
		return sharing
	})
	if err != nil || !permitted {
		return false, err
	}
	if err = os.Mkdir(g.Slot, 0o700); err == nil {
		// Windows ignores the mode, so the directory is made owner-only before anything is created in it.
		if err = protectDirectory(g.Slot); err != nil {
			return false, err
		}
		manifest = Object{"version": 1, "lease_id": token(), "uid": os.Getuid(), "boot_uuid": marker["boot_uuid"]}
		if err = os.Mkdir(filepath.Join(g.Slot, "agent-heavy-jobs"), 0o700); err != nil {
			return false, err
		}
		file, e := os.OpenFile(filepath.Join(g.Slot, "owner"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if e != nil {
			return false, e
		}
		_, e = file.WriteString("agent-heavy shared validation lease\n")
		closeErr := file.Close()
		if e != nil {
			return false, e
		}
		if closeErr != nil {
			return false, closeErr
		}
		if err = WritePrivate(filepath.Join(g.Slot, "agent-heavy-lease.json"), manifest); err != nil {
			return false, err
		}
	} else if errors.Is(err, os.ErrExist) {
		manifest, err = SharedManifest(g)
		if err != nil {
			return false, err
		}
		if manifest == nil {
			return false, nil
		}
	} else {
		return false, err
	}
	if manifest["boot_uuid"] != marker["boot_uuid"] {
		return false, errors.New("Shared lease belongs to another boot; inspect retained owners before recovery")
	}
	entries, err := os.ReadDir(filepath.Join(g.Slot, "agent-heavy-jobs"))
	if err != nil {
		return false, err
	}
	if len(entries) >= capacity {
		return false, nil
	}
	marker["lease_id"] = manifest["lease_id"]
	marker["executionStartedAt"] = float64(time.Now().UnixNano()) / 1e9
	path := JobMarkerPath(g, marker)
	if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return false, errors.New("Job already owns a validation lease member")
	}
	if err = WritePrivate(path, marker); err != nil {
		return false, err
	}
	id, _ := integer(marker["task_id"])
	if err = WritePrivate(g.ReceiptPath(id), marker); err != nil {
		return false, err
	}
	return true, nil
}
func ValidateMarker(g *Gate, id int) (Object, error) {
	receipt, err := g.Receipt(id)
	if err != nil || receipt == nil {
		return nil, err
	}
	if _, ok := receipt["pgid"]; !ok {
		return nil, nil
	}
	if _, ok := receipt["lease_id"]; ok {
		manifest, err := SharedManifest(g)
		if err != nil {
			return nil, err
		}
		if manifest == nil || manifest["lease_id"] != receipt["lease_id"] {
			return nil, errors.New("Shared lease identity changed; refusing cleanup")
		}
	}
	marker, err := ReadPrivate(JobMarkerPath(g, receipt))
	if err != nil {
		return nil, fmt.Errorf("Owned job marker unavailable; refusing cleanup: %w", err)
	}
	immutable := Object{}
	expected := Object{}
	for k, v := range marker {
		if k != "members" {
			immutable[k] = v
		}
	}
	for k, v := range receipt {
		if k != "members" {
			expected[k] = v
		}
	}
	markerID, ok := integer(marker["task_id"])
	if !jsonEqual(immutable, expected) || !ok || markerID != id || !validToken(text(marker["token"])) {
		return nil, errors.New("Shared slot belongs to another owner; refusing cleanup")
	}
	pgid, ok := integer(marker["pgid"])
	if !ok || pgid <= 1 || pgid == processGroup() {
		return nil, errors.New("Unsafe cleanup process group; retaining the shared slot")
	}
	members := list(marker["members"])
	if text(marker["boot_uuid"]) == "" || len(members) == 0 {
		return nil, errors.New("Missing process birth identities; retaining the shared slot")
	}
	for _, raw := range members {
		member := obj(raw)
		pid, ok := integer(member["pid"])
		if !ok || pid <= 1 || text(member["birth"]) == "" {
			return nil, errors.New("Invalid process birth identities; retaining the shared slot")
		}
	}
	return marker, nil
}
func VerifyGroupIdentity(marker Object) (bool, error) {
	return verifyGroupIdentityBoot(marker, BootIdentity)
}

// verifyGroupIdentityBoot is VerifyGroupIdentity with the boot identity supplied,
// so the daemon can use its cached value and never run sysctl under its lock.
func verifyGroupIdentityBoot(marker Object, bootIdentity func() (string, error)) (bool, error) {
	pgid, ok := integer(marker["pgid"])
	if !ok || pgid <= 1 || pgid == processGroup() {
		return false, errors.New("Unsafe process group; shared slot retained")
	}
	noteGroupLeader(pgid, marker["members"])
	exists, err := GroupExists(pgid)
	if err != nil || !exists {
		return false, err
	}
	boot, err := bootIdentity()
	if err != nil {
		return false, err
	}
	if boot != text(marker["boot_uuid"]) {
		return false, errors.New("Process group boot identity changed; shared slot retained without signalling")
	}
	current, err := ProcessGroupMembers(pgid)
	if err != nil {
		return false, err
	}
	for _, member := range current {
		for _, raw := range list(marker["members"]) {
			known := obj(raw)
			pid, _ := integer(member["pid"])
			knownPID, _ := integer(known["pid"])
			if pid == knownPID && census.NormalizeBirth(text(member["birth"])) == census.NormalizeBirth(text(known["birth"])) {
				return true, nil
			}
		}
	}
	exists, err = GroupExists(pgid)
	if err != nil || !exists {
		return false, err
	}
	return false, fmt.Errorf("%w; compared group %d, recorded members %s, current members %s%s", errGroupOwnershipUnverified, pgid, memberIdentities(marker["members"]), memberIdentities(current), groupNote(pgid))
}

// errGroupOwnershipUnverified says a process group exists but none of its
// members is one the record names. A caller never signals on it. One whose row
// can have settled meanwhile reads the row again: the worker publishes its
// outcome before it exits, so an unrecorded descendant outliving it is then
// left to the settled job's cleanup, not to a signal.
var errGroupOwnershipUnverified = errors.New("Process group ownership cannot be verified; shared slot retained without signalling")

func memberIdentities(members any) string {
	parts := []string{}
	for _, raw := range list(members) {
		member := obj(raw)
		pid, _ := integer(member["pid"])
		parts = append(parts, fmt.Sprintf("%d@%s", pid, census.NormalizeBirth(text(member["birth"]))))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}
func removeMissing(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// cleanupTermWait is how long Cleanup waits for a group to end after SIGTERM before it kills it.
var cleanupTermWait = 2 * time.Second

func Cleanup(g *Gate, id int) error {
	if id < 0 {
		return errors.New("Task ID must be nonnegative")
	}
	if err := g.Prepare(); err != nil {
		return err
	}
	unlock, err := LockPrivate(g, "")
	if err != nil {
		return err
	}
	marker, err := ValidateMarker(g, id)
	unlock()
	if err != nil {
		return err
	}
	if marker == nil {
		receipt, err := g.Receipt(id)
		if err != nil {
			return err
		}
		if receipt != nil {
			path, err := g.PayloadPath(text(receipt["token"]))
			if err != nil {
				return err
			}
			if err = removeMissing(path); err != nil {
				return err
			}
			return removeMissing(g.ReceiptPath(id))
		}
		return nil
	}
	pgid, _ := integer(marker["pgid"])
	for _, step := range []struct {
		sig  syscall.Signal
		wait time.Duration
	}{{syscall.SIGTERM, cleanupTermWait}, {syscall.SIGKILL, 4 * time.Second}} {
		verify := func() groupVerdict {
			owned, err := VerifyGroupIdentity(marker)
			return groupVerdict{owned, err}
		}
		var verdict groupVerdict
		if step.sig == syscall.SIGKILL {
			verdict = freezeGroup(pgid, verify)
		} else {
			verdict = verify()
		}
		owned, err := verdict.owned, verdict.err
		if err != nil {
			return err
		}
		if !owned {
			break
		}
		err = signalProcessGroup(pgid, step.sig)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if err != nil {
			exists, e := GroupExists(pgid)
			if e != nil {
				return e
			}
			if exists {
				return errors.New("Cannot signal the owned process group; retaining its lock")
			}
			break
		}
		if err := waitGroupDeparture(pgid, step.wait, GroupExists); err != nil {
			return err
		}
	}
	return releaseCompletedLease(g, id, marker)
}

// waitGroupDeparture polls a group that was just signalled until it is gone or
// the wait ends. Right after the signal an undecided verdict usually means members
// are still exiting. It can also be a foreign group (a reused pgid, a member that
// changed user), so it is never acted on: the wait keeps polling and returns the
// verdict if the window ends with it. Any other error ends the wait.
func waitGroupDeparture(pgid int, wait time.Duration, exists func(int) (bool, error)) error {
	var undecided error
	for deadline := time.Now().Add(wait); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		present, err := exists(pgid)
		if errors.Is(err, errGroupLivenessUndecided) {
			undecided = err
			continue
		}
		if err != nil {
			return err
		}
		if !present {
			return nil
		}
		undecided = nil
	}
	return undecided
}

func releaseCompletedLease(g *Gate, id int, marker Object) error {
	pgid, _ := integer(marker["pgid"])
	if exists, err := GroupExists(pgid); err != nil {
		return err
	} else if exists {
		return fmt.Errorf("Job %d process group %d remains; shared slot retained", id, pgid)
	}
	unlock, err := LockPrivate(g, "")
	if err != nil {
		return err
	}
	defer unlock()
	current, err := ValidateMarker(g, id)
	if err != nil {
		return err
	}
	// Another cleanup may have removed the receipt while this caller waited for
	// the process group to exit. Nothing remains for this caller to release.
	if current == nil {
		receipt, err := g.Receipt(id)
		if err != nil {
			return err
		}
		if receipt == nil {
			return nil
		}
	}
	if !jsonEqual(current, marker) {
		return errors.New("Slot ownership changed during cleanup; shared slot retained")
	}
	if _, shared := marker["lease_id"]; shared {
		if err = os.Remove(JobMarkerPath(g, marker)); err != nil {
			return err
		}
		entries, err := os.ReadDir(filepath.Join(g.Slot, "agent-heavy-jobs"))
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			for _, path := range []string{filepath.Join(g.Slot, "agent-heavy-jobs"), filepath.Join(g.Slot, "owner"), filepath.Join(g.Slot, "agent-heavy-lease.json"), g.Slot} {
				if err = os.Remove(path); err != nil {
					return err
				}
			}
		}
	} else {
		entries, err := os.ReadDir(g.Slot)
		if err != nil {
			return err
		}
		names := []string{}
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		sort.Strings(names)
		if !reflect.DeepEqual(names, []string{"agent-heavy.json", "owner"}) {
			return errors.New("Unexpected shared slot metadata; shared slot retained")
		}
		for _, path := range []string{filepath.Join(g.Slot, "owner"), filepath.Join(g.Slot, "agent-heavy.json"), g.Slot} {
			if err = os.Remove(path); err != nil {
				return err
			}
		}
	}
	path, err := g.PayloadPath(text(marker["token"]))
	if err != nil {
		return err
	}
	if err = removeMissing(path); err != nil {
		return err
	}
	return removeMissing(g.ReceiptPath(id))
}
