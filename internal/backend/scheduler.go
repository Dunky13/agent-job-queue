package backend

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/policy"
)

const resourceFreshSeconds = 10.0
const resourceGrantSeconds = 10.0
const resourceRecoverySeconds = 10.0
const resourceStarvationSeconds = 60.0

func schedulingNumber(v any, positive bool) bool {
	n, ok := number(v)
	return ok && n >= 0 && n < 9223372036854775808 && (!positive || n > 0)
}
func schedulingInteger(v any) (int, bool) {
	switch v.(type) {
	case float64, float32:
		return 0, false
	}
	return integer(v)
}
func validPrediction(v Object) bool {
	if v == nil {
		return false
	}
	memory, ok := schedulingInteger(v["memoryBytes"])
	samples, sok := schedulingInteger(v["samples"])
	if value, exists := v["familySamples"]; exists {
		if count, valid := schedulingInteger(value); !valid || count < 0 {
			return false
		}
	}
	return ok && memory > 0 && schedulingNumber(v["cpuCores"], true) && sok && samples >= 0 && containsString([]string{"variant", "family", "prior"}, text(v["source"])) && containsString([]string{"unknown", "low", "medium", "high"}, text(v["confidence"])) && (v["durationSeconds"] == nil || schedulingNumber(v["durationSeconds"], false))
}
func validHost(v Object) bool {
	if v == nil {
		return false
	}
	for _, key := range []string{"totalMemoryBytes", "availableMemoryBytes", "cpuCores", "swapUsedBytes", "diskFreeBytes"} {
		n, ok := schedulingInteger(v[key])
		if !ok || n < 0 {
			return false
		}
	}
	for _, key := range []string{"sampledAt", "cpuBusyCores", "swapInBytesPerSecond", "swapOutBytesPerSecond"} {
		if !schedulingNumber(v[key], false) {
			return false
		}
	}
	_, completeOK := v["complete"].(bool)
	return metric(v["totalMemoryBytes"]) > 0 && metric(v["availableMemoryBytes"]) <= metric(v["totalMemoryBytes"]) && metric(v["cpuCores"]) > 0 && metric(v["cpuBusyCores"]) <= metric(v["cpuCores"]) && completeOK && containsString([]string{"normal", "warning", "critical"}, text(v["memoryPressure"])) && text(v["machine"]) != ""
}

// SchedulingSettings reads scheduling.json. "shadow" is the retired Learn only
// mode: existing files that say so read as fixed, which learns the same way.
func SchedulingSettings(g *Gate) (Object, error) {
	v, e := ReadPrivate(filepath.Join(g.State, "scheduling.json"))
	if os.IsNotExist(e) {
		return Object{"mode": "fixed", "generation": "initial"}, nil
	}
	if e != nil {
		return nil, e
	}
	if len(v) != 2 || !containsString([]string{"fixed", "shadow", "adaptive"}, text(v["mode"])) || text(v["generation"]) == "" {
		return nil, fmt.Errorf("Invalid scheduling settings; new admissions are held")
	}
	if v["mode"] == "shadow" {
		v["mode"] = "fixed"
	}
	return v, nil
}
func SchedulingIdentity(g *Gate, value string) (Object, error) {
	if !validToken(value) {
		return nil, fmt.Errorf("Invalid private job token")
	}
	v, e := ReadPrivate(filepath.Join(g.State, "workloads", value+".json"))
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	if len(v) != 3 || !validProfileIdentity(v) {
		return nil, fmt.Errorf("Invalid workload identity; new admissions are held")
	}
	return v, nil
}
func EnsureSchedulingIdentity(g *Gate, value string, id int) (Object, error) {
	v, e := SchedulingIdentity(g, value)
	if e != nil || v != nil {
		return v, e
	}
	path, e := g.PayloadPath(value)
	if e != nil {
		return nil, e
	}
	payload, e := ReadJobPayload(path)
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	taskID, ok := integer(payload["task_id"])
	if text(payload["token"]) != value || !ok || taskID != id {
		return nil, fmt.Errorf("Workload payload does not match its acknowledged job")
	}
	argv, e := stringsFrom(payload["argv"])
	if e != nil {
		return nil, e
	}
	environment := map[string]string{}
	rawEnvironment := obj(payload["env"])
	if raw, present := payload["env"]; present && (raw == nil || rawEnvironment == nil) {
		return nil, fmt.Errorf("Invalid workload environment")
	}
	for k, raw := range rawEnvironment {
		v, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("Invalid workload environment")
		}
		environment[k] = v
	}
	v, e = IdentifyWorkload(argv, text(payload["cwd"]), environment)
	if e != nil {
		return nil, e
	}
	if e = WritePrivate(filepath.Join(g.State, "workloads", value+".json"), v); e != nil {
		return nil, e
	}
	return v, nil
}
func SchedulingView(g *Gate) (Object, error) { return schedulingViewBoot(g, BootIdentity) }

// schedulingViewBoot is SchedulingView with the boot identity supplied, so the
// daemon can pass its cache and never run sysctl under its lock.
func schedulingViewBoot(g *Gate, bootIdentity func() (string, error)) (Object, error) {
	configuration, e := SchedulingSettings(g)
	if e != nil {
		return nil, e
	}
	unavailable := Object{"mode": configuration["mode"], "available": false, "reason": "Resource controller is unavailable; adaptive scheduling runs as fixed", "updatedAt": nil, "host": nil, "brake": nil, "floorOverHeadroom": false, "jobs": Object{}}
	value, e := ReadPrivate(filepath.Join(g.State, "resource-status.json"))
	if os.IsNotExist(e) {
		return unavailable, nil
	}
	if e != nil {
		return nil, e
	}
	if !schedulingNumber(value["sampledAt"], false) {
		return nil, fmt.Errorf("Invalid resource heartbeat timestamp")
	}
	now := resourceNow()
	age := now - metric(value["sampledAt"])
	host := obj(value["host"])
	if value["host"] != nil && !validHost(host) {
		return nil, fmt.Errorf("Invalid host resource observations")
	}
	hostAge := 0.0
	if host != nil {
		hostAge = now - metric(host["sampledAt"])
	}
	boot, e := bootIdentity()
	if e != nil {
		return nil, e
	}
	if value["generation"] != configuration["generation"] || value["boot"] != boot || age < 0 || age > resourceFreshSeconds || hostAge < 0 || hostAge > resourceFreshSeconds {
		return unavailable, nil
	}
	_, availableOK := value["available"].(bool)
	if obj(value["jobs"]) == nil || !availableOK || (boolean(value["available"]) && host == nil) {
		return nil, fmt.Errorf("Invalid resource controller status")
	}
	store, e := NewProfileStore(g.State, true)
	if e != nil {
		return nil, e
	}
	revision, e := store.Revision()
	if e != nil {
		return nil, e
	}
	applied := value["learningRevision"]
	appliedRevision, appliedOK := schedulingInteger(applied)
	if applied != nil && (!appliedOK || appliedRevision < 0) {
		return nil, fmt.Errorf("Invalid applied learning revision")
	}
	if revision != 0 && (!appliedOK || appliedRevision != revision) {
		value["mode"] = configuration["mode"]
		value["available"] = false
		value["admissionReady"] = false
		value["jobs"] = Object{}
		value["reason"] = "Saved learning is waiting for a fresh controller pass; jobs above the limit are held"
		return value, nil
	}
	value["mode"] = configuration["mode"]
	return value, nil
}
func SchedulingLedger(g *Gate, configuration Object) (Object, error) {
	boot, e := BootIdentity()
	if e != nil {
		return nil, e
	}
	empty := Object{"boot": boot, "generation": configuration["generation"], "grants": Object{}}
	value, e := ReadPrivate(filepath.Join(g.State, "resource-admissions.json"))
	if os.IsNotExist(e) {
		return empty, nil
	}
	if e != nil {
		return nil, e
	}
	if value["boot"] != boot || value["generation"] != configuration["generation"] {
		return empty, nil
	}
	grants := obj(value["grants"])
	if grants == nil {
		return nil, fmt.Errorf("Invalid resource admission ledger")
	}
	for token, raw := range grants {
		grant := obj(raw)
		task, ok := schedulingInteger(grant["task_id"])
		_, manualOK := grant["manual"].(bool)
		if !validToken(token) || grant == nil || !ok || task < 0 || !manualOK || !schedulingNumber(grant["expires"], false) || obj(grant["prediction"]) == nil || (!boolean(grant["manual"]) && !validPrediction(obj(grant["prediction"]))) {
			return nil, fmt.Errorf("Invalid resource admission grant")
		}
	}
	return value, nil
}

// leaseReservations totals the declared reservations of held leases. Leases
// have no measured workers, so these stand in for their resource use.
type leaseReservations struct{ memoryBytes, cpuCores float64 }

// hostHeadroom is the headroom computation shared by job and lease admission:
// the host budgets and the growth active work may still claim.
type hostHeadroom struct {
	host                          Object
	reserve, cpuBudget            float64
	memoryGrowth, cpuGrowth       float64
	heldMemoryBytes, heldCPUCores float64
}

// hostComplete reports why the host cannot take new work right now, or "". Swap
// is not part of it: it brakes extras and is judged over time (swapBrake).
func hostComplete(host Object) string {
	if !boolean(host["complete"]) {
		return "Collecting a complete resource interval"
	}
	if host["memoryPressure"] != "normal" {
		return "Waiting for memory pressure to recover"
	}
	return ""
}

// leaseSettled adds the instant swap check leases have always used.
func leaseSettled(host Object) string {
	if reason := hostComplete(host); reason != "" {
		return reason
	}
	if metric(host["swapOutBytesPerSecond"]) > 1024*1024 {
		return "Waiting for active swapping to settle"
	}
	return ""
}

// headroomReserve is the memory kept free: the operator's share, at least 1 GiB.
func headroomReserve(host Object, settings ResourceSettings) float64 {
	return max(float64(policy.MinMemoryHeadroomBytes), math.Trunc(metric(host["totalMemoryBytes"])*float64(settings.MemoryHeadroom)/100))
}

// headroomCPUBudget is the CPU the queue may fill, leaving the operator's share idle.
func headroomCPUBudget(host Object, settings ResourceSettings) float64 {
	return max(1.0, metric(host["cpuCores"])*float64(100-settings.CPUHeadroom)/100)
}

func newHostHeadroom(host Object, held leaseReservations, settings ResourceSettings) hostHeadroom {
	return hostHeadroom{host: host, reserve: headroomReserve(host, settings), cpuBudget: headroomCPUBudget(host, settings), heldMemoryBytes: held.memoryBytes, heldCPUCores: held.cpuCores}
}

// reserveGrowth charges each active job's predicted growth beyond its current
// measurement. A confident job without a complete measurement yet, such as a
// pending grant or a job sampled once, is charged its whole predicted peak. It
// fails when an active reservation is not valid.
func (h *hostHeadroom) reserveGrowth(active []Object) bool {
	for _, job := range active {
		pred, observed := obj(job["prediction"]), obj(job["observed"])
		if validPrediction(pred) && boolean(pred["confident"]) && !boolean(observed["complete"]) {
			h.memoryGrowth += metric(pred["memoryBytes"])
			h.cpuGrowth += min(h.cpuBudget, metric(pred["cpuCores"]))
			continue
		}
		if !validPrediction(pred) || !schedulingNumber(observed["memoryBytes"], false) || !schedulingNumber(observed["cpuCores"], false) {
			return false
		}
		h.memoryGrowth += max(0.0, metric(pred["memoryBytes"])-metric(observed["memoryBytes"]))
		h.cpuGrowth += max(0.0, min(h.cpuBudget, metric(pred["cpuCores"]))-metric(observed["cpuCores"]))
	}
	return true
}

func (h hostHeadroom) exceedsMemoryBudget(memoryBytes float64) bool {
	return memoryBytes > metric(h.host["totalMemoryBytes"])-h.reserve
}

func (h hostHeadroom) memoryFits(memoryBytes float64) bool {
	return memoryBytes+h.reserve+h.memoryGrowth+h.heldMemoryBytes <= metric(h.host["availableMemoryBytes"])
}

func (h hostHeadroom) cpuFits(cpuCores float64) bool {
	return metric(h.host["cpuBusyCores"])+h.cpuGrowth+h.heldCPUCores+cpuCores <= h.cpuBudget
}

// admissionContext carries what a decision needs besides the host, the
// candidate and the active jobs.
type admissionContext struct {
	settings ResourceSettings
	// brake is the swap brake, and brakeObserving says it has only restarted and
	// is still watching, not that the Mac is swapping. headConfident says the
	// first waiting job that shares the limit is confident; an unfamiliar head
	// blocks extras behind it.
	brake, brakeObserving, headConfident bool
}

// decisionBrakeObserving is the refusal while the swap brake watches after a
// restart: no swapping has been seen, so it must not say there is any.
const decisionBrakeObserving = "Waiting for the swap brake to finish observing"

// resourceShortages are the refusals that mean the Mac, rather than the queue's
// own rules, is holding work back.
var resourceShortages = map[string]bool{
	"Waiting for memory pressure to recover":               true,
	"Waiting for active swapping to settle":                true,
	"Waiting for a stable recovery interval":               true,
	"Waiting for predicted peak memory headroom":           true,
	"Waiting for swapping to settle":                       true,
	decisionBrakeObserving:                                 true,
	"Waiting for predicted CPU headroom":                   true,
	"Waiting for memory headroom for the lane reservation": true,
	"Waiting for CPU headroom for the lane reservation":    true,
}

// resourceDecision decides whether a waiting job may start. occupied counts
// only work that shares the global limit (negative when the candidate's lane
// does not share it), and held lease reservations reduce headroom.
//
// Below the limit a job starts exactly as in fixed mode, with no resource
// check: the limit is a floor. Above it, only a confident job whose margined
// peak fits the remaining headroom starts, and only while the swap brake is
// released and every active job is measured.
func resourceDecision(host, prediction Object, active []Object, occupied, limit int, held leaseReservations, ctx admissionContext) (bool, string) {
	if occupied < 0 {
		return true, "Lane concurrency applies"
	}
	if occupied < limit {
		return true, "Within the parallel job limit"
	}
	if !ctx.headConfident {
		return false, "An unfamiliar job is next; it starts in the next free slot"
	}
	if !validHost(host) || !validPrediction(prediction) {
		return false, "Waiting for valid resource observations and predictions"
	}
	if !boolean(prediction["confident"]) {
		return false, "Not confident enough to run above the parallel job limit"
	}
	if reason := hostComplete(host); reason != "" {
		return false, reason
	}
	if ctx.brake {
		if ctx.brakeObserving {
			return false, decisionBrakeObserving
		}
		return false, "Waiting for swapping to settle"
	}
	for _, job := range active {
		pred := obj(job["prediction"])
		// A confident job not yet fully measured holds its whole margined peak
		// (reserveGrowth), so only jobs the queue cannot size hold extras back.
		if boolean(pred["confident"]) && validPrediction(pred) {
			continue
		}
		if !boolean(obj(job["observed"])["complete"]) {
			return false, "Waiting for complete measurements of active jobs"
		}
		if !boolean(pred["confident"]) && metric(pred["samples"]) < 3 {
			return false, "Learning an unfamiliar workload before running more above the limit"
		}
	}
	headroom := newHostHeadroom(host, held, ctx.settings)
	if headroom.exceedsMemoryBudget(metric(prediction["memoryBytes"])) {
		return false, "Predicted memory exceeds this machine's budget; reduce workers or inspect Start now"
	}
	if metric(host["diskFreeBytes"]) < max(float64(GiB), headroom.reserve) {
		return false, "Waiting for free disk space"
	}
	if !headroom.reserveGrowth(active) {
		return false, "Waiting for valid active resource reservations"
	}
	if !headroom.memoryFits(metric(prediction["memoryBytes"])) {
		return false, "Waiting for predicted peak memory headroom"
	}
	if metric(prediction["cpuCores"]) > headroom.cpuBudget {
		return false, "Predicted CPU demand exceeds this machine's budget; reduce workers or inspect Start now"
	}
	if !headroom.cpuFits(metric(prediction["cpuCores"])) {
		return false, "Waiting for predicted CPU headroom"
	}
	return true, "Predicted resource demand fits the headroom"
}

// leaseDecision admits a lease when its lane reservation fits the headroom.
// A lease is never an unfamiliar workload, and a zero reservation always fits.
func leaseDecision(host Object, memoryBytes, cpuCores float64, active []Object, held leaseReservations, settings ResourceSettings) (bool, string) {
	if memoryBytes == 0 && cpuCores == 0 {
		return true, "Lane has capacity"
	}
	if !validHost(host) {
		return false, "Waiting for valid resource observations"
	}
	if reason := leaseSettled(host); reason != "" {
		return false, reason
	}
	headroom := newHostHeadroom(host, held, settings)
	if headroom.exceedsMemoryBudget(memoryBytes) || cpuCores > headroom.cpuBudget {
		return false, "Lane reservation exceeds this machine's budget"
	}
	if !headroom.reserveGrowth(active) {
		return false, "Waiting for valid active resource reservations"
	}
	if !headroom.memoryFits(memoryBytes) {
		return false, "Waiting for memory headroom for the lane reservation"
	}
	if !headroom.cpuFits(cpuCores) {
		return false, "Waiting for CPU headroom for the lane reservation"
	}
	return true, "Lane reservation fits the current headroom"
}

// snapshotLane reads the lane registry the daemon publishes in its snapshot.
// An older daemon publishes none; callers then treat work as default-lane.
func snapshotLane(snapshot Object, name string) Object {
	return obj(obj(snapshot["lanes"])[name])
}

// snapshotSharesLimit is fail-closed: an unknown lane counts against the
// global limit.
func snapshotSharesLimit(snapshot Object, name string) bool {
	lane := snapshotLane(snapshot, name)
	return lane == nil || lane["sharesLimit"] != false
}

func laneReservation(snapshot Object, name string) (float64, float64) {
	reservation := obj(snapshotLane(snapshot, name)["reservation"])
	memory, _ := integer(reservation["memoryMiB"])
	cpu, _ := integer(reservation["cpuPercent"])
	return float64(memory) * 1024 * 1024, float64(cpu) / 100
}

// heldLeases returns how many held leases share the global limit and the total
// reservation of all held leases, which applies whether or not they share it.
func heldLeases(snapshot Object) (int, leaseReservations, error) {
	sharing := 0
	held := leaseReservations{}
	for _, raw := range obj(snapshot["tasks"]) {
		task := obj(raw)
		if !taskIsLease(task) {
			continue
		}
		state, _, err := TaskStatus(task)
		if err != nil {
			return 0, held, err
		}
		if state != "Running" {
			continue
		}
		lane := taskLane(task)
		if snapshotSharesLimit(snapshot, lane) {
			sharing++
		}
		memory, cpu := laneReservation(snapshot, lane)
		held.memoryBytes += memory
		held.cpuCores += cpu
	}
	return sharing, held, nil
}

func snapshotTaskByID(snapshot Object, id int) Object {
	return obj(obj(snapshot["tasks"])[strconv.Itoa(id)])
}

func schedulingGroup(snapshot Object) (Object, int, error) {
	group := defaultGroup(snapshot)
	limit, ok := schedulingInteger(group["parallel_tasks"])
	if !ok || limit < 1 || limit > MaxParallel {
		return nil, 0, fmt.Errorf("Invalid queue parallel job limit")
	}
	return group, limit, nil
}

// schedulingPermit lets the worker recheck its admission. sharingMembers counts
// slot members whose lanes share the global limit in the given snapshot.
//
// In adaptive mode a worker passes by the fixed rule, fewer sharing members than
// the limit, or by an unexpired automatic grant whose extra-job rule still holds.
//
// queue is the queue snapshot. A permit that needs it and gets nil reports
// errPermitNeedsSnapshot, so a caller that holds a lock reads it elsewhere.
func schedulingPermit(g *Gate, marker Object, queue Object, sharingMembers func(Object) int) (bool, error) {
	configuration, e := SchedulingSettings(g)
	if e != nil {
		return false, e
	}
	if configuration["mode"] != "adaptive" && !boolean(marker["resourceManaged"]) {
		return true, nil
	}
	admissions, e := SchedulingLedger(g, configuration)
	if e != nil {
		return false, e
	}
	grant := obj(obj(admissions["grants"])[text(marker["token"])])
	grantID, grantOK := integer(grant["task_id"])
	markerID, markerOK := integer(marker["task_id"])
	granted := grant != nil && grantOK && markerOK && grantID == markerID && resourceNow() <= metric(grant["expires"])
	if granted && boolean(grant["manual"]) {
		return true, nil
	}
	if queue == nil {
		return false, errPermitNeedsSnapshot
	}
	group, limit, e := schedulingGroup(queue)
	if e != nil {
		return false, e
	}
	// The daemon already enforced this lane's concurrency when it dispatched the
	// attempt; only limit-sharing lanes recheck the limit.
	sharing := snapshotSharesLimit(queue, taskLane(snapshotTaskByID(queue, markerID)))
	if !sharing {
		return true, nil
	}
	// Held leases in limit-sharing lanes occupy floor slots, as the daemon and
	// the controller count them.
	heldSharing, held, e := heldLeases(queue)
	if e != nil {
		return false, e
	}
	if sharingMembers(queue)+heldSharing < limit {
		return true, nil
	}
	if !granted || configuration["mode"] != "adaptive" {
		return false, nil
	}
	state, e := SchedulingView(g)
	if e != nil {
		return false, e
	}
	if !boolean(state["available"]) || !boolean(state["admissionReady"]) || group["status"] != "Running" {
		return false, nil
	}
	for _, raw := range obj(queue["tasks"]) {
		task := obj(raw)
		status, _, e := TaskStatus(task)
		if e != nil {
			return false, e
		}
		if (status == "Running" || status == "Paused") && CommandToken(task) == "" && !taskIsLease(task) && (task["group"] == nil || task["group"] == "default") {
			return false, nil
		}
	}
	// A grant the controller issued reserves its job's whole predicted peak until
	// the job is measured, so grants issued in one tick do not wait for each other.
	grants := obj(admissions["grants"])
	reservation := func(value string) Object {
		other := obj(grants[value])
		prediction := obj(other["prediction"])
		if other == nil || boolean(other["manual"]) || resourceNow() > metric(other["expires"]) || !validPrediction(prediction) || !boolean(prediction["confident"]) {
			return nil
		}
		return Object{"prediction": prediction, "observed": Object{}}
	}
	active := []Object{}
	joined := map[string]bool{text(marker["token"]): true}
	if _, e := os.Stat(g.Slot); e == nil {
		members, e := os.ReadDir(filepath.Join(g.Slot, "agent-heavy-jobs"))
		if e != nil {
			return false, e
		}
		for _, path := range members {
			member, ok, e := readPresent(filepath.Join(g.Slot, "agent-heavy-jobs", path.Name()))
			if e != nil {
				return false, e
			}
			if !ok {
				continue
			}
			value := text(member["token"])
			joined[value] = true
			measured := obj(obj(state["jobs"])[value])
			if measured == nil || obj(measured["observed"]) == nil {
				if measured = reservation(value); measured == nil {
					return false, nil
				}
			}
			active = append(active, measured)
		}
	} else if !os.IsNotExist(e) {
		return false, e
	}
	for value := range grants {
		if pending := reservation(value); pending != nil && !joined[value] {
			active = append(active, pending)
		}
	}
	settings, e := LoadResourceSettings(g)
	if e != nil {
		return false, e
	}
	// The controller already ranked this job at the head of the queue.
	allowed, _ := resourceDecision(obj(state["host"]), obj(grant["prediction"]), active, sharingMembers(queue)+heldSharing, limit, held, admissionContext{settings: settings, brake: brakeEngaged(state), brakeObserving: brakeObserving(state), headConfident: true})
	now := resourceNow()
	return allowed && now <= metric(grant["expires"]) && now-metric(state["sampledAt"]) >= 0 && now-metric(state["sampledAt"]) <= resourceFreshSeconds && now-metric(obj(state["host"])["sampledAt"]) >= 0 && now-metric(obj(state["host"])["sampledAt"]) <= resourceFreshSeconds, nil
}

// brakeEngaged reads the swap brake from a resource status. A status without a
// brake, from an older controller, is treated as engaged: missing history never
// reads as calm.
func brakeEngaged(state Object) bool {
	brake := obj(state["brake"])
	return brake == nil || boolean(brake["engaged"])
}
func brakeObserving(state Object) bool {
	return obj(state["brake"])["reason"] == brakeReasonObserving
}
func retainActiveGrants(g *Gate, admissions Object) error {
	grants := obj(admissions["grants"])
	for token, raw := range grants {
		grant := obj(raw)
		if boolean(grant["manual"]) {
			continue
		}
		id, _ := integer(grant["task_id"])
		receipt, e := g.Receipt(id)
		if e != nil {
			return e
		}
		if receipt["pgid"] == nil {
			delete(grants, token)
		}
	}
	return nil
}
func SetSchedulingMode(g *Gate, mode string) error {
	if mode == "shadow" {
		return fmt.Errorf("Learn only was retired; use fixed, which learns the same way")
	}
	if !policy.ValidMode(mode) {
		return fmt.Errorf("Scheduling mode must be %s", policy.ModeNames())
	}
	if e := g.Prepare(); e != nil {
		return e
	}
	unlock, e := LockPrivate(g, "scheduling.lock")
	if e != nil {
		return e
	}
	defer unlock()
	previous, e := SchedulingSettings(g)
	if e != nil {
		return e
	}
	if previous["mode"] == mode {
		return nil
	}
	if mode == "adaptive" {
		state, e := SchedulingView(g)
		if e != nil {
			return e
		}
		if !boolean(state["available"]) {
			return fmt.Errorf("Start the resource controller and wait for fresh telemetry before enabling adaptive mode")
		}
	}
	lease, e := LockPrivate(g, "")
	if e != nil {
		return e
	}
	defer lease()
	admissions, e := SchedulingLedger(g, previous)
	if e != nil {
		return e
	}
	configuration := Object{"mode": mode, "generation": token()}
	admissions["generation"] = configuration["generation"]
	if e = retainActiveGrants(g, admissions); e != nil {
		return e
	}
	if e = WritePrivate(filepath.Join(g.State, "resource-admissions.json"), admissions); e != nil {
		return e
	}
	return WritePrivate(filepath.Join(g.State, "scheduling.json"), configuration)
}
func ManualGrant(g *Gate, id int, value string) error {
	if id < 0 || !validToken(value) {
		return fmt.Errorf("Invalid manual resource admission")
	}
	unlock, e := LockPrivate(g, "")
	if e != nil {
		return e
	}
	defer unlock()
	configuration, e := SchedulingSettings(g)
	if e != nil {
		return e
	}
	admissions, e := SchedulingLedger(g, configuration)
	if e != nil {
		return e
	}
	obj(admissions["grants"])[value] = Object{"task_id": id, "manual": true, "expires": resourceNow() + 30, "prediction": Object{}}
	return WritePrivate(filepath.Join(g.State, "resource-admissions.json"), admissions)
}

// revokeManualGrant withdraws a Start now grant the daemon refused, so it
// cannot admit the job later outside its lane's order.
func revokeManualGrant(g *Gate, id int, value string) error {
	unlock, e := LockPrivate(g, "")
	if e != nil {
		return e
	}
	defer unlock()
	configuration, e := SchedulingSettings(g)
	if e != nil {
		return e
	}
	admissions, e := SchedulingLedger(g, configuration)
	if e != nil {
		return e
	}
	grants := obj(admissions["grants"])
	grant := obj(grants[value])
	if grantID, ok := integer(grant["task_id"]); !ok || grantID != id || !boolean(grant["manual"]) {
		return nil
	}
	delete(grants, value)
	return WritePrivate(filepath.Join(g.State, "resource-admissions.json"), admissions)
}
func schedulerTaskID(key string) (int, error) {
	id, e := strconv.Atoi(key)
	if e != nil || id < 0 {
		return 0, fmt.Errorf("Invalid queue task identity")
	}
	return id, nil
}
func resourceTimestamp(value any) (float64, bool) {
	parsed, e := time.Parse(time.RFC3339Nano, text(value))
	if e != nil {
		return 0, false
	}
	return float64(parsed.UnixNano()) / 1e9, true
}
