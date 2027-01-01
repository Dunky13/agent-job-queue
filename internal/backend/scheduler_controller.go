package backend

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/census"
	"github.com/Dunky13/agent-job-queue/internal/lifeline"
	"github.com/Dunky13/agent-job-queue/internal/wire"
)

type Controller struct {
	gate    *Gate
	sampler *ResourceSampler
	store   *ProfileStore
	boot    string
	brake   *swapBrake
	// groupSamples are this tick's samples of the running jobs' groups, by task id.
	groupSamples map[int]groupResult
	// tickDeadline is when this tick stops starting jobs.
	tickDeadline time.Time
	// segments is how long this tick spent in each wait that can be long.
	segments         map[string]time.Duration
	tickTotal        time.Duration
	generationBumped bool

	// The host is sampled, and the swap brake fed, by sampleHost. In a running
	// controller that is its own goroutine (RunHostSampler), so nothing a tick waits
	// for (locks, daemon requests, the history database) can leave a gap between the
	// brake's samples; a tick reads the latest sample. Without that goroutine (once
	// mode, tests) a tick takes its own sample.
	// hostMu guards brake, brakeClock, recoveryUntil, sampling and the latest sample.
	hostMu        sync.Mutex
	sampling      bool
	latest        hostSample
	hasSample     bool
	brakeClock    *clockPair // the steady and wall time of the last sample the brake saw
	recoveryUntil time.Time
	onHostSample  func()
	// tickBrake is the brake as this tick decides by it.
	tickBrake brakeState
	// lastLogged limits how often a repeated condition is written to stderr.
	lastLogged     map[string]time.Time
	runs           map[string]Object
	finalized      map[string]bool
	groups         map[string]int
	learningScopes map[string]profileIdentity
	scopesChecked  time.Time
	retryHistory   time.Time

	// Resource hogs: the latest app sample, taken only while the Mac is short of
	// resources. blockedSince is when waiting jobs were first held for that.
	readApps     func() ([]census.AppProcess, error)
	blockedSince time.Time
	hogs         []wire.Hog
	hogsSampled  time.Time
	hogsFailing  bool
}

// controllerInterval is how often the controller samples and decides.
const controllerInterval = 2 * time.Second

// A failed git probe looks like "not a repository", so an answer must not last.
const learningScopeLifetime = 10 * time.Minute

// historyPass reports whether the history pass has finished. History only
// improves grouping, so a failure must not hold admissions, and it waits before
// retrying because a failed apply rotates pending grants.
func (c *Controller) historyPass(g *Gate, now time.Time) bool {
	if now.Before(c.retryHistory) {
		return false
	}
	failure := c.store.backfillSimilarity(g)
	if failure == nil {
		return true
	}
	c.retryHistory = now.Add(learningScopeLifetime)
	if g.operationContext().Err() == nil {
		fmt.Fprintln(os.Stderr, "Learning history pass failed; retrying later:", failure)
	}
	return false
}

func (c *Controller) scopes() map[string]profileIdentity {
	if c.learningScopes == nil || time.Since(c.scopesChecked) > learningScopeLifetime {
		c.learningScopes, c.scopesChecked = map[string]profileIdentity{}, time.Now()
	}
	return c.learningScopes
}

// controllerTickBudget is how long a tick keeps starting jobs. Past it the
// remaining extras and leases above the limit wait for the next tick: their
// grants expire (fail closed). Tests shorten it.
var controllerTickBudget = 5 * time.Second

// hostSample is the latest sample of the host, or why there is none.
type hostSample struct {
	host Object
	err  error
}

// brakeState is the swap brake as a tick decides by it.
type brakeState struct {
	engaged bool
	reason  string
}

// sampleHost takes one host sample and shows it to the swap brake. Only the
// sampling goroutine does this in a running controller, on its fixed cadence,
// so the brake sees one sample per controllerInterval whatever the ticks do.
func (c *Controller) sampleHost() {
	c.hostMu.Lock()
	host, e := c.sampler.Host()
	c.hasSample = true
	if e == nil && !validHost(host) {
		e = fmt.Errorf("Invalid host resource observations")
	}
	c.latest = hostSample{host, e}
	if e == nil {
		if host["memoryPressure"] != "normal" {
			c.recoveryUntil = time.Now().Add(time.Duration(resourceRecoverySeconds * float64(time.Second)))
		}
		// The brake measures time on the steady clock, so a wall clock step cannot
		// restart it. A wall clock that moved ahead of the steady one (the machine
		// slept, or the clock was stepped forward) is missing history.
		clock := c.sampler.HostClock()
		skipped := c.brakeClock != nil && clocksSkipped(*c.brakeClock, clock)
		c.brakeClock = &clock
		c.brake.observe(swapSample{at: clock[0], skipped: skipped, swapIn: metric(host["swapInBytesPerSecond"]), swapOut: metric(host["swapOutBytesPerSecond"]), used: metric(host["swapUsedBytes"]), complete: boolean(host["complete"])})
	}
	hook := c.onHostSample
	c.hostMu.Unlock()
	if hook != nil {
		hook()
	}
}

// latestHost is the host a tick decides by. With the sampling goroutine running
// that is its latest sample for the rates and the CPU, with the memory and the
// pressure read now (Memory), so a memory change since that sample is seen. The
// read feeds nothing to the brake and does not move the rate baseline. Without
// the goroutine (once mode, before the first sample) the tick takes its own sample.
func (c *Controller) latestHost() (Object, error) {
	c.hostMu.Lock()
	if !c.sampling || !c.hasSample {
		c.hostMu.Unlock()
		c.sampleHost()
		c.hostMu.Lock()
		defer c.hostMu.Unlock()
		return c.latest.host, c.latest.err
	}
	defer c.hostMu.Unlock()
	if c.latest.err != nil {
		return nil, c.latest.err
	}
	available, pressure, e := c.sampler.Memory()
	if e != nil {
		return nil, e
	}
	if pressure != "normal" {
		c.recoveryUntil = time.Now().Add(time.Duration(resourceRecoverySeconds * float64(time.Second)))
	}
	host := maps.Clone(c.latest.host)
	host["availableMemoryBytes"], host["memoryPressure"] = available, pressure
	if !validHost(host) {
		return nil, fmt.Errorf("Invalid host resource observations")
	}
	return host, nil
}

// hostIsFresh says the host sample is recent enough to decide by. Its age is read on the wall clock that stamped it, which is the system's in a
// running controller, so a test that drives the sampler's clocks drives this too.
func (c *Controller) hostIsFresh(host Object) bool {
	age := c.sampler.wallClock() - metric(host["sampledAt"])
	return age >= 0 && age <= resourceFreshSeconds
}

// brakeSnapshot is the brake for one tick. A brake whose last sample is older
// than the freshness limit holds extras back, as one that has not observed yet:
// the sampler stopped, and nothing says the Mac is calm.
func (c *Controller) brakeSnapshot() brakeState {
	c.hostMu.Lock()
	defer c.hostMu.Unlock()
	if c.sampler.clock()-c.brake.last > brakeMaxSampleGap {
		return brakeState{true, brakeReasonObserving}
	}
	return brakeState{c.brake.engaged, c.brake.reason}
}

func (c *Controller) recoveryDeadline() time.Time {
	c.hostMu.Lock()
	defer c.hostMu.Unlock()
	return c.recoveryUntil
}

// StartHostSampler takes the first host sample, then samples every interval in
// a goroutine until the returned function is called, which waits for it to end.
// The first sample is taken here, before any tick, so that in a running
// controller nothing but the sampler ever feeds the brake.
func (c *Controller) StartHostSampler(ctx context.Context, interval time.Duration) (stop func()) {
	c.sampleHost()
	c.hostMu.Lock()
	c.sampling = true
	c.hostMu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		c.RunHostSampler(ctx, interval)
	}()
	return func() {
		cancel()
		<-finished
	}
}

// RunHostSampler samples the host every interval until ctx ends.
func (c *Controller) RunHostSampler(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	c.runHostSampler(ctx, ticker.C)
}

// runHostSampler marks the controller as sampled by this goroutine, takes a
// sample unless there is one already, and takes another after every beat.
func (c *Controller) runHostSampler(ctx context.Context, beats <-chan time.Time) {
	c.hostMu.Lock()
	c.sampling = true
	first := !c.hasSample
	c.hostMu.Unlock()
	if first {
		c.sampleHost()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-beats:
		}
		c.sampleHost()
	}
}

// timed starts measuring one of the waits of a tick; the returned function adds
// its duration to the tick's segments.
func (c *Controller) timed(name string) func() {
	began := time.Now()
	return func() { c.segments[name] += time.Since(began) }
}

// TickSegments says where the last tick's time went, longest first.
func (c *Controller) TickSegments() string {
	names := make([]string, 0, len(c.segments))
	for name := range c.segments {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool { return c.segments[names[i]] > c.segments[names[j]] })
	known := time.Duration(0)
	for _, took := range c.segments {
		known += took
	}
	if rest := c.tickTotal - known; rest > 0 {
		c.segments["other"] = rest
		names = append(names, "other")
		sort.Slice(names, func(i, j int) bool { return c.segments[names[i]] > c.segments[names[j]] })
	}
	parts := []string{}
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s %s", name, c.segments[name].Round(time.Millisecond)))
	}
	return strings.Join(parts, ", ")
}

// logEvery writes a repeated condition to stderr at most once a minute.
func (c *Controller) logEvery(key, message string) {
	if c.lastLogged == nil {
		c.lastLogged = map[string]time.Time{}
	}
	if time.Since(c.lastLogged[key]) >= time.Minute {
		c.lastLogged[key] = time.Now()
		fmt.Fprintln(os.Stderr, message)
	}
}

// controllerLockWait bounds each wait of a tick for a coordination lock, so a
// lock a worker or installer keeps cannot hold the tick (and the locks it has
// taken) for the lock's own 10 s timeout. Tests shorten it.
var controllerLockWait = time.Second

// skipAdmission ends a tick whose lock another process held for the whole
// bound. Nothing is granted or started, which fails closed, and the grants
// already published keep their own expiry. The host sampling does not wait for
// the tick, so the brake is unaffected; the next tick starts on schedule.
func (c *Controller) skipAdmission(lock string) (Object, error) {
	c.logEvery("skip "+lock, fmt.Sprintf("Scheduler tick skipped: %s stayed busy for %s; nothing was admitted this tick", lock, controllerLockWait))
	return Object{"skipped": lock}, nil
}

// markerGroup is the process group a job's marker names and the identities that
// must be found in it.
func markerGroup(marker Object) (int, []Object, error) {
	pgid, ok := integer(marker["pgid"])
	if !ok {
		return 0, nil, fmt.Errorf("Invalid resource process group")
	}
	members := []Object{}
	for _, raw := range list(marker["members"]) {
		member := obj(raw)
		if member == nil {
			return 0, nil, fmt.Errorf("Invalid resource ownership identity")
		}
		members = append(members, member)
	}
	return pgid, members, nil
}

// sampleGroups reads every running job's process group together, so that the
// process listings cost the same whether one job runs or twelve. A marker that
// does not describe a group is left for SampleRun to report.
func (c *Controller) sampleGroups(markers map[int]markerCheck) {
	c.groupSamples = map[int]groupResult{}
	requests, ids := []groupRequest{}, []int{}
	for id, check := range markers {
		if pgid, members, e := markerGroup(check.marker); check.marker != nil && e == nil {
			requests, ids = append(requests, groupRequest{pgid, members}), append(ids, id)
		}
	}
	for i, result := range c.sampler.Groups(requests) {
		c.groupSamples[ids[i]] = result
	}
}

// measuredGroup is the job's sample from this tick's sampleGroups, or a sample taken now.
func (c *Controller) measuredGroup(id, pgid int, members []Object) (Object, error) {
	if result, ok := c.groupSamples[id]; ok {
		delete(c.groupSamples, id)
		return result.value, result.err
	}
	return c.sampler.Group(pgid, members)
}

// markerCheck is one job's ownership marker, or why it could not be validated.
type markerCheck struct {
	marker Object
	err    error
}

// validateMarkers validates the marker of every running job that will be sampled
// under one acquisition of the global lock. The workers poll that lock for their
// leases, so taking it once per job made a tick wait on it once per job. The
// lock is released before any sampling starts.
func (c *Controller) validateMarkers(tasks Object, terminalTokens map[string]bool) (map[int]markerCheck, error) {
	g := c.gate
	checks := map[int]markerCheck{}
	var unlock func()
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	for key, raw := range tasks {
		task := obj(raw)
		value := CommandToken(task)
		state, _, e := taskState(task)
		if e != nil {
			return nil, e
		}
		if taskIsLease(task) || value == "" || state == "Done" && !terminalTokens[value] && c.runs[value] == nil {
			continue
		}
		id, e := schedulerTaskID(key)
		if e != nil {
			return nil, e
		}
		// A receipt that cannot be read is reported by the caller, in task order.
		if receipt, e := g.Receipt(id); e != nil || receipt == nil || receipt["pgid"] == nil {
			continue
		}
		if unlock == nil {
			var e error
			if unlock, e = lockPrivateWithin(g, "", controllerLockWait); e != nil {
				return nil, e
			}
		}
		marker, e := ValidateMarker(g, id)
		checks[id] = markerCheck{marker, e}
	}
	return checks, nil
}

func NewController(g *Gate, sampler *ResourceSampler, store *ProfileStore) (*Controller, error) {
	boot, e := BootIdentity()
	if e != nil {
		return nil, e
	}
	if sampler == nil {
		sampler = NewResourceSampler(".", nil)
	}
	if store == nil {
		store, e = NewProfileStore(g.State, false)
		if e != nil {
			return nil, e
		}
	}
	return &Controller{gate: g, sampler: sampler, store: store, boot: boot, brake: newSwapBrake(), runs: map[string]Object{}, finalized: map[string]bool{}, groups: map[string]int{}, learningScopes: map[string]profileIdentity{}, readApps: readApps}, nil
}
func (c *Controller) SampleRun(id int, value string, marker, host, prediction Object, finished bool) (Object, error) {
	run := c.runs[value]
	if run == nil {
		var e error
		run, e = ReadPrivate(filepath.Join(c.gate.State, "resource-runs", value+".json"))
		if os.IsNotExist(e) {
			observedSince := resourceNow()
			started := marker["executionStartedAt"]
			timely := schedulingNumber(started, false) && observedSince-metric(started) >= 0 && observedSince-metric(started) <= MaxSampleInterval
			start := observedSince
			if schedulingNumber(started, false) && metric(started) <= observedSince {
				start = metric(started)
			}
			run = Object{"started": start, "observedSince": observedSince, "boot": c.boot, "samples": 0, "attempts": 0, "complete": timely, "memoryBytes": 0, "peakMemoryBytes": 0, "cpuSeconds": 0.0, "cpuCores": 0.0, "peakCpuCores": 0.0, "durationSeconds": 0.0}
		} else if e != nil {
			return nil, e
		} else {
			run["complete"] = false
		}
		c.runs[value] = run
	}
	run["task_id"] = id
	run["machine"] = host["machine"]
	// A finished job holds its capacity until cleanup, but samples taken now say
	// nothing about the run, so they stay out of its evidence.
	if finished {
		run = maps.Clone(run)
	}
	pgid, members, e := markerGroup(marker)
	if e != nil {
		return nil, e
	}
	// The last sample of a job races the job's own exit, so a failed sample only
	// proves an observation gap once the job is seen again. A missed interval
	// already is a gap, even if the job has ended by now.
	if boolean(run["sampleFailed"]) {
		run["complete"] = false
	}
	measured, e := c.measuredGroup(id, pgid, members)
	if e != nil {
		run["sampleFailed"] = true
		run["latestComplete"] = false
	} else {
		run["latestComplete"] = boolean(measured["complete"])
		failed := !boolean(measured["complete"]) && (metric(run["attempts"]) > 0 || !boolean(measured["baseline"]))
		run["sampleFailed"] = failed
		if failed && !boolean(measured["intervalValid"]) {
			run["complete"] = false
		}
		run["memoryBytes"] = measured["memoryBytes"]
		run["peakMemoryBytes"] = int64(max(metric(run["peakMemoryBytes"]), metric(measured["memoryBytes"])))
		run["cpuSeconds"] = max(metric(run["cpuSeconds"]), metric(measured["cpuSeconds"]))
		run["cpuCores"] = measured["cpuCores"]
		run["peakCpuCores"] = max(metric(run["peakCpuCores"]), metric(measured["cpuCores"]))
		if boolean(measured["complete"]) {
			n, _ := integer(run["samples"])
			run["samples"] = n + 1
		}
	}
	n, _ := integer(run["attempts"])
	run["attempts"] = n + 1
	run["durationSeconds"] = max(0.0, resourceNow()-metric(run["started"]))
	// Only a good sample proves the job was observed. Finalization measures any
	// gap up to the job's end from here, so a failed sample must not close it.
	if !boolean(run["sampleFailed"]) {
		run["sampledAt"] = resourceNow()
	}
	if e = WritePrivate(filepath.Join(c.gate.State, "resource-runs", value+".json"), c.runs[value]); e != nil {
		return nil, e
	}
	c.groups[value] = pgid
	observed := resourceObservation(run)
	observed["complete"] = boolean(run["latestComplete"])
	adjusted := Object{}
	for k, v := range prediction {
		adjusted[k] = v
	}
	adjusted["memoryBytes"] = int64(max(metric(prediction["memoryBytes"]), float64(int64(metric(run["peakMemoryBytes"])*1.2))))
	adjusted["cpuCores"] = max(metric(prediction["cpuCores"]), metric(run["peakCpuCores"]))
	return Object{"prediction": adjusted, "observed": observed, "decision": nil}, nil
}
func resourceObservation(run Object) Object {
	result := Object{}
	for _, key := range []string{"memoryBytes", "peakMemoryBytes", "cpuSeconds", "cpuCores", "durationSeconds", "samples", "complete"} {
		result[key] = run[key]
	}
	return result
}

type schedulerCandidate struct {
	id              int
	token           string
	task, resources Object
	lease           bool
}
type schedulerAudit struct {
	token, mode string
	prediction  Object
	allowed     bool
	reason      string
}

func taskState(task Object) (string, Object, error) { return TaskStatus(task) }

// queueView reads the jobs a tick works on. A sampled run that has not been
// finalized still owes its final record. If more than recentDoneJobs commands
// finished after it, that takes all history.
func (c *Controller) queueView() (Object, error) {
	snapshot, e := c.gate.QueueControl("snapshot", Object{"recentDone": recentDoneJobs, "commandsOnly": true})
	if e != nil {
		return nil, e
	}
	listed := map[string]bool{}
	for _, raw := range obj(snapshot["tasks"]) {
		listed[CommandToken(obj(raw))] = true
	}
	for value := range c.runs {
		if !listed[value] && !c.finalized[value] {
			return c.gate.Snapshot()
		}
	}
	return snapshot, nil
}

// receiptTokens reads each receipt's token. A fast job can remove its receipt
// between the glob and the read; that receipt is skipped, not a failed tick.
func receiptTokens(paths []string) ([]string, error) {
	tokens := []string{}
	for _, path := range paths {
		receipt, ok, e := readPresent(path)
		if e != nil {
			return nil, e
		}
		if ok {
			tokens = append(tokens, text(receipt["token"]))
		}
	}
	return tokens, nil
}

func (c *Controller) Tick() (Object, error) {
	g := c.gate
	started := time.Now()
	c.tickDeadline = started.Add(controllerTickBudget)
	c.segments = map[string]time.Duration{}
	c.generationBumped = false
	defer func() { c.tickTotal = time.Since(started) }()
	done := c.timed("host sample")
	host, e := c.latestHost()
	done()
	c.tickBrake = c.brakeSnapshot()
	if e != nil {
		// A zero-reservation lease never waits for resource samples.
		leases, leaseError := c.admitLeasesWithoutHost()
		if leaseError != nil {
			return nil, errors.Join(e, leaseError)
		}
		return Object{"leases": leases}, e
	}
	jobs := Object{}
	active := []Object{}
	// activeLanes parallels active so the limit counts only lanes sharing it.
	activeLanes := []string{}
	addActive := func(entry Object, lane string) {
		active = append(active, entry)
		activeLanes = append(activeLanes, lane)
	}
	candidates := []schedulerCandidate{}
	audits := []schedulerAudit{}
	sampledActive := map[string]bool{}
	requests := []profileRequest{}
	collected := []struct {
		token     string
		resources Object
	}{}
	done = c.timed("queue view")
	snapshot, e := c.queueView()
	done()
	if e != nil {
		return nil, e
	}
	if _, _, e = schedulingGroup(snapshot); e != nil {
		return nil, e
	}
	tasks := obj(snapshot["tasks"])
	terminal := []schedulerCandidate{}
	for key, raw := range tasks {
		task := obj(raw)
		state, _, e := taskState(task)
		if e != nil {
			return nil, e
		}
		if state == "Done" && !taskIsLease(task) {
			id, e := schedulerTaskID(key)
			if e != nil {
				return nil, e
			}
			terminal = append(terminal, schedulerCandidate{id: id, token: CommandToken(task), task: task})
		}
	}
	sort.Slice(terminal, func(i, j int) bool {
		_, a, _ := taskState(terminal[i].task)
		_, b, _ := taskState(terminal[j].task)
		if text(a["end"]) != text(b["end"]) {
			return text(a["end"]) > text(b["end"])
		}
		return terminal[i].id > terminal[j].id
	})
	terminal = terminal[:min(recentDoneJobs, len(terminal))]
	terminalTokens := map[string]bool{}
	for _, entry := range terminal {
		terminalTokens[entry.token] = true
	}
	done = c.timed("marker validation")
	markers, e := c.validateMarkers(tasks, terminalTokens)
	done()
	if errors.Is(e, errQueueLockTimeout) {
		return c.skipAdmission("lease.lock")
	}
	if e != nil {
		return nil, e
	}
	done = c.timed("sample groups")
	c.sampleGroups(markers)
	done()
	for key, raw := range tasks {
		task := obj(raw)
		value := CommandToken(task)
		state, details, e := taskState(task)
		if e != nil {
			return nil, e
		}
		// Leases have no worker to sample and no workload to learn; their lane
		// reservations are accounted for with the current snapshot below.
		if taskIsLease(task) {
			continue
		}
		if state == "Done" && !terminalTokens[value] && c.runs[value] == nil {
			continue
		}
		if value == "" {
			if (state == "Running" || state == "Paused") && (task["group"] == nil || task["group"] == "default") {
				addActive(unknownReservation(), taskLane(task))
			}
			continue
		}
		id, e := schedulerTaskID(key)
		if e != nil {
			return nil, e
		}
		workload, e := EnsureSchedulingIdentity(g, value, id)
		if e != nil {
			return nil, e
		}
		if workload == nil {
			if state == "Running" || state == "Paused" {
				addActive(unknownReservation(), taskLane(task))
			}
			continue
		}
		description, e := ReadPrivate(filepath.Join(g.State, "metadata", value+".json"))
		if os.IsNotExist(e) {
			description = Object{}
		} else if e != nil {
			return nil, e
		}
		safe := profileSimilarityDescription(description, c.scopes())
		// Predictions are read together after every completion has been recorded.
		prediction := Object{}
		resources := Object{"prediction": prediction, "observed": nil, "decision": nil}
		receipt, e := g.Receipt(id)
		if e != nil {
			return nil, e
		}
		if receipt != nil && receipt["pgid"] != nil {
			check := markers[id]
			if check.err != nil {
				return nil, check.err
			}
			if marker := check.marker; marker != nil {
				done := c.timed("sample runs")
				resources, e = c.SampleRun(id, value, marker, host, prediction, state == "Done")
				done()
				if e != nil {
					return nil, e
				}
				addActive(resources, taskLane(task))
				sampledActive[value] = true
			}
		} else if state == "Running" || state == "Paused" {
			candidates = append(candidates, schedulerCandidate{id: id, token: value, task: task, resources: resources})
		}
		// A receipt outlives the job until its cleanup runs. Wait for it to go, then
		// finalization measures any observation gap against the job's recorded end.
		if state == "Done" && receipt == nil {
			run := c.runs[value]
			observedHere := run != nil
			if run == nil {
				run, e = ReadPrivate(filepath.Join(g.State, "resource-runs", value+".json"))
				if e != nil && !os.IsNotExist(e) {
					return nil, e
				}
			}
			// The worker's exit usage covers the whole life of a job the sampler may
			// have seen once or never.
			usage, e := readResourceUsage(g, value)
			if e != nil {
				return nil, e
			}
			ended, endOK := resourceTimestamp(details["end"])
			if started, startOK := resourceTimestamp(details["start"]); run == nil && usage != nil && startOK && endOK {
				run = Object{"started": started, "sampledAt": ended, "boot": c.boot, "machine": host["machine"], "samples": 0, "complete": true, "peakMemoryBytes": 0, "cpuSeconds": 0.0, "peakCpuCores": 0.0, "durationSeconds": 0.0}
				observedHere = true
			}
			if run != nil {
				if !observedHere {
					run["complete"] = false
				}
				if usage != nil {
					run["peakMemoryBytes"] = int64(max(metric(run["peakMemoryBytes"]), metric(usage["peakMemoryBytes"])))
					run["cpuSeconds"] = max(metric(run["cpuSeconds"]), metric(usage["cpuSeconds"]))
				}
				observedAt := metric(run["sampledAt"])
				if run["sampledAt"] == nil {
					observedAt = metric(run["started"]) + metric(run["durationSeconds"])
				}
				// A sample can land just after the end: the worker stamps it before exiting, and this tick's snapshot may predate it.
				if !endOK || ended-observedAt < -MaxSampleInterval || ended-observedAt > MaxSampleInterval || ended > resourceNow() {
					run["complete"] = false
				}
				if endOK && metric(run["started"]) <= ended && ended <= resourceNow() {
					run["durationSeconds"] = ended - metric(run["started"])
				}
				metrics := Object{"memoryBytes": run["peakMemoryBytes"], "cpuSeconds": run["cpuSeconds"], "cpuCores": run["peakCpuCores"], "durationSeconds": run["durationSeconds"], "sampledAt": observedAt, "features": description["learningFeatures"], "started": run["started"]}
				// Queue advice reads waits for the parallel limit only.
				if created, ok := resourceTimestamp(task["created_at"]); ok && snapshotSharesLimit(snapshot, taskLane(task)) {
					metrics["created"] = created
				}
				metrics["cancelled"] = task["cancelled"]
				if !c.finalized[value] {
					code, codeError := ResultCode(details["result"])
					var codePtr *int
					if codeError == nil {
						codePtr = &code
					}
					// Exit usage is one process's peak, not the group's, so it only raises a
					// peak. It completes a run no flag has censored only when the job was
					// too short for the sampler to see twice.
					complete := run["boot"] == c.boot && boolean(run["complete"]) && (metric(run["samples"]) >= 2 || usage != nil && metric(run["durationSeconds"]) <= shortJobSeconds)
					if e = c.store.Record(value, workload, text(run["machine"]), metrics, complete, codePtr); e != nil {
						return nil, e
					}
					if e = os.Remove(resourceUsagePath(g, value)); e != nil && !os.IsNotExist(e) {
						return nil, e
					}
				}
				resources["observed"] = resourceObservation(run)
			}
			c.finalized[value] = true
		} else if state == "Queued" || state == "Stashed" {
			candidates = append(candidates, schedulerCandidate{id: id, token: value, task: task, resources: resources})
		}
		requests = append(requests, profileRequest{workload, safe})
		collected = append(collected, struct {
			token     string
			resources Object
		}{value, resources})
		jobs[value] = resources
	}
	done = c.timed("collect profiles")
	collection, e := c.store.collectProfiles(requests, text(host["machine"]))
	done()
	if e != nil {
		return nil, e
	}
	defer collection.Close()
	learningRevision := collection.revision
	for i, entry := range collected {
		prediction := collection.predictions[i]
		if sampledActive[entry.token] {
			sampled := obj(entry.resources["prediction"])
			prediction["memoryBytes"] = int64(max(metric(prediction["memoryBytes"]), metric(sampled["memoryBytes"])))
			prediction["cpuCores"] = max(metric(prediction["cpuCores"]), metric(sampled["cpuCores"]))
		}
		entry.resources["prediction"] = prediction
		entry.resources["learning"] = collection.matches[i]
	}
	// Sampled before the scheduling locks, so a slow ps never holds them.
	configuration, e := SchedulingSettings(g)
	if e != nil {
		return nil, e
	}
	settings, e := LoadResourceSettings(g)
	if e != nil {
		return nil, e
	}
	c.sampleHogs(host, settings, len(active) > 0, time.Now())
	reason := "Resource predictions are ready"
	if configuration["mode"] == "fixed" {
		reason = "Runs up to the parallel limit and learns from every job"
	}
	done = c.timed("scheduling lock")
	unlockScheduling, e := lockPrivateWithin(g, "scheduling.lock", controllerLockWait)
	done()
	if errors.Is(e, errQueueLockTimeout) {
		return c.skipAdmission("scheduling.lock")
	}
	if e != nil {
		return nil, e
	}
	schedulingLocked := true
	defer func() {
		if schedulingLocked {
			unlockScheduling()
		}
	}()
	done = c.timed("lease lock")
	unlockLease, e := lockPrivateWithin(g, "", controllerLockWait)
	done()
	if errors.Is(e, errQueueLockTimeout) {
		return c.skipAdmission("lease.lock")
	}
	if e != nil {
		return nil, e
	}
	locked := true
	defer func() {
		if locked {
			unlockLease()
		}
	}()
	configuration, e = SchedulingSettings(g)
	if e != nil {
		return nil, e
	}
	admissions, e := SchedulingLedger(g, configuration)
	if e != nil {
		return nil, e
	}
	previousStatus, e := ReadPrivate(filepath.Join(g.State, "resource-status.json"))
	if e != nil && !os.IsNotExist(e) {
		return nil, e
	}
	if previous, ok := schedulingInteger(previousStatus["learningRevision"]); !ok || previous != learningRevision {
		// Automatic observation can join a family before this tick acquires the
		// scheduling locks. Retire old pending predictions before publishing the
		// new revision, just as explicit corrections retire pending grants. A
		// missing revision after startup or collection failure is stale as well.
		if e = retainActiveGrants(g, admissions); e != nil {
			return nil, e
		}
	}
	done = c.timed("queue snapshot")
	current, e := g.ActiveSnapshot()
	done()
	if e != nil {
		return nil, e
	}
	hostFresh := c.hostIsFresh(host)
	admissionReady := hostFresh && boolean(host["complete"]) && host["memoryPressure"] == "normal" && !time.Now().Before(c.recoveryDeadline())
	pass := &admissionPass{current: current, tasks: tasks, host: host, hostFresh: hostFresh, admissionReady: admissionReady, settings: settings, brake: c.tickBrake.engaged, brakeObserving: c.tickBrake.reason == brakeReasonObserving, active: active, activeLanes: activeLanes, measured: sampledActive, candidates: candidates, grants: obj(admissions["grants"])}
	if e = c.admit(pass); e != nil {
		return nil, e
	}
	candidates, selected, leaseDecisions := pass.candidates, pass.selected, pass.leases
	c.noteShortage(configuration["mode"] == "adaptive", candidates, leaseDecisions, time.Now())
	grants, currentTasks := pass.grants, obj(current["tasks"])
	// Every mode learns. Fixed mode records the decision adaptive would make.
	// Rows an older build wrote as "shadow" stay in the history, unread.
	auditMode := text(configuration["mode"])
	for _, entry := range candidates {
		if !entry.lease {
			decision := obj(entry.resources["decision"])
			audits = append(audits, schedulerAudit{entry.token, auditMode, obj(entry.resources["prediction"]), boolean(decision["allowed"]), text(decision["reason"])})
		}
	}
	// Serialize snapshot validation with the durable grant write. This read lock
	// is released before queue RPC so a slow daemon cannot block history writers.
	done = c.timed("profile validation")
	valid, releaseProfiles, e := collection.Validate()
	done()
	if e != nil {
		return nil, e
	}
	defer releaseProfiles()
	if !valid {
		releaseProfiles()
		if e = retainActiveGrants(g, admissions); e != nil {
			return nil, e
		}
		if e = WritePrivate(filepath.Join(g.State, "resource-admissions.json"), admissions); e != nil {
			return nil, e
		}
		value := c.status(configuration, host, Object{}, learningRevision, false, false, "", "Learning changed during collection; waiting for fresh predictions")
		if e = WritePrivate(filepath.Join(g.State, "resource-status.json"), value); e != nil {
			return nil, e
		}
		return value, nil
	}
	available := boolean(host["complete"]) && c.hostIsFresh(host)
	if !available {
		reason = "Collecting a complete resource interval"
	}
	value := c.status(configuration, host, jobs, learningRevision, available, admissionReady, overHeadroom(host, len(active) > 0, settings), reason)
	value["leases"] = leaseDecisions
	done = c.timed("status and grant writes")
	if e = WritePrivate(filepath.Join(g.State, "resource-status.json"), value); e != nil {
		return nil, e
	}
	for _, index := range selected {
		if entry := candidates[index]; configuration["mode"] == "adaptive" && available && !entry.lease {
			grants[entry.token] = Object{"task_id": entry.id, "manual": false, "expires": resourceNow() + resourceGrantSeconds, "prediction": entry.resources["prediction"]}
		}
	}
	if e = WritePrivate(filepath.Join(g.State, "resource-admissions.json"), admissions); e != nil {
		return nil, e
	}
	done()
	releaseProfiles()
	if configuration["mode"] == "adaptive" {
		// Only extras and leases are started here; the daemon dispatches the floor.
		// Admitted leases already met their own sample requirements: a reserved
		// lease needs a fresh sample and a zero-reservation lease needs none.
		for _, index := range selected {
			entry := candidates[index]
			if !available && !entry.lease {
				continue
			}
			state, _, e := taskState(obj(currentTasks[fmt.Sprint(entry.id)]))
			if e != nil {
				return nil, e
			}
			if state == "Queued" || state == "Stashed" {
				stop, e := c.startAdmitted(entry.id, entry.lease)
				if e != nil {
					return nil, e
				}
				if stop {
					break
				}
			}
		}
	}
	unlockLease()
	locked = false
	unlockScheduling()
	schedulingLocked = false
	if boolean(host["complete"]) {
		// A held lease is queue work: it counts at its reservation, unmeasured.
		queueMemory := pass.leaseMemory
		for _, job := range active {
			queueMemory += metric(obj(job["observed"])["memoryBytes"])
		}
		// History only informs advice, so a busy database must not hold admissions.
		done := c.timed("history writes")
		e = collection.session.transaction(true, hostMinute{sampled: metric(host["sampledAt"]), available: int64(metric(host["availableMemoryBytes"])), queueMemory: int64(queueMemory), busy: metric(host["cpuBusyCores"]), pressure: text(host["memoryPressure"]), brake: c.tickBrake.engaged, occupied: pass.occupied, waiting: pass.waiting, limit: pass.limit, mode: text(configuration["mode"])}.write)
		done()
		if e != nil {
			fmt.Fprintln(os.Stderr, "Host history was not recorded:", e)
		}
	}
	// The collection's connection serves every write: opening the history again
	// for each waiting job cost more than the writes.
	writes := []func(profileSQL) error{}
	for _, audit := range audits {
		write, e := profileDecisionWrite(audit.token, audit.mode, audit.prediction, audit.allowed, audit.reason, metric(host["sampledAt"]))
		if e != nil {
			return nil, e
		}
		writes = append(writes, write)
	}
	if len(writes) > 0 {
		if e = collection.session.transaction(true, func(db profileSQL) error {
			for _, write := range writes {
				if e := write(db); e != nil {
					return e
				}
			}
			return nil
		}); e != nil {
			return nil, e
		}
	}
	retained := map[string]bool{}
	for _, raw := range tasks {
		task := obj(raw)
		state, _, e := taskState(task)
		if e != nil {
			return nil, e
		}
		if state != "Done" {
			retained[CommandToken(task)] = true
		}
	}
	receipts, e := filepath.Glob(filepath.Join(g.Receipts, "*.json"))
	if e != nil {
		return nil, e
	}
	tokens, e := receiptTokens(receipts)
	if e != nil {
		return nil, e
	}
	for _, value := range tokens {
		retained[value] = true
	}
	for value := range c.runs {
		if !retained[value] && !terminalTokens[value] {
			delete(c.runs, value)
		}
	}
	for value, pgid := range c.groups {
		if !retained[value] {
			c.sampler.ForgetGroup(pgid)
			delete(c.groups, value)
		}
	}
	for value := range c.finalized {
		if !terminalTokens[value] {
			delete(c.finalized, value)
		}
	}
	for _, directory := range []string{"resource-runs", "resource-usage", "workloads"} {
		paths, e := filepath.Glob(filepath.Join(g.State, directory, "*.json"))
		if e != nil {
			return nil, e
		}
		type dated struct {
			path     string
			modified time.Time
		}
		files := []dated{}
		for _, path := range paths {
			info, e := os.Stat(path)
			if e != nil {
				return nil, e
			}
			files = append(files, dated{path, info.ModTime()})
		}
		sort.Slice(files, func(i, j int) bool { return files[i].modified.Before(files[j].modified) })
		for _, file := range files[:max(0, len(files)-1000)] {
			value := filepath.Base(file.path)
			value = value[:len(value)-5]
			if !retained[value] && !terminalTokens[value] {
				if e = os.Remove(file.path); e != nil {
					return nil, e
				}
			}
		}
	}
	return value, nil
}

// admissionPass is one admission decision over a daemon snapshot taken under
// the scheduling locks. active holds work already using capacity, activeLanes
// parallels it, and measured names the tokens whose workers are in active.
type admissionPass struct {
	current, tasks, host      Object
	hostFresh, admissionReady bool
	settings                  ResourceSettings
	brake, brakeObserving     bool
	active                    []Object
	activeLanes               []string
	measured                  map[string]bool
	candidates                []schedulerCandidate
	grants                    Object
	selected                  []int
	leases                    Object
	// What this pass counted against the limit, for host history.
	occupied, waiting, limit int
	leaseMemory              float64
}

// admit orders the candidates, adds queued leases, and records a decision for
// each. It selects the first admitted candidate, or -1. Grants it no longer
// counts are removed from pass.grants; persisting them is the caller's choice.
func (c *Controller) admit(pass *admissionPass) error {
	g, current, host, hostFresh := c.gate, pass.current, pass.host, pass.hostFresh
	group, limit, e := schedulingGroup(current)
	if e != nil {
		return e
	}
	active, activeLanes, candidates := pass.active, pass.activeLanes, pass.candidates
	addActive := func(entry Object, lane string) {
		active = append(active, entry)
		activeLanes = append(activeLanes, lane)
	}
	admissionReady := pass.admissionReady
	joined := map[string]bool{}
	slotExists := false
	var manifest Object
	if _, e = os.Stat(g.Slot); e == nil {
		slotExists = true
		manifest, e = SharedManifest(g)
		if e != nil {
			return e
		}
		if manifest != nil {
			members, e := os.ReadDir(filepath.Join(g.Slot, "agent-heavy-jobs"))
			if e != nil {
				return e
			}
			// A worker that joined after this tick sampled holds the estimate it
			// was ranked with; with none it holds the unknown reservation.
			ranked := map[string]Object{}
			for _, entry := range candidates {
				if entry.token != "" {
					ranked[entry.token] = obj(entry.resources["prediction"])
				}
			}
			for _, path := range members {
				member, ok, e := readPresent(filepath.Join(g.Slot, "agent-heavy-jobs", path.Name()))
				if e != nil {
					return e
				}
				if !ok {
					continue
				}
				value := text(member["token"])
				if !pass.measured[value] {
					id, _ := integer(member["task_id"])
					reservation := unknownReservation()
					if validPrediction(ranked[value]) {
						reservation = Object{"prediction": ranked[value], "observed": Object{}}
						joined[value] = true
					}
					addActive(reservation, taskLane(obj(pass.tasks[strconv.Itoa(id)])))
				}
			}
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	grants := pass.grants
	currentTasks := obj(current["tasks"])
	for value, raw := range grants {
		grant := obj(raw)
		id, _ := integer(grant["task_id"])
		task := obj(currentTasks[fmt.Sprint(id)])
		receipt, e := g.Receipt(id)
		if e != nil {
			return e
		}
		pending := receipt == nil || receipt["pgid"] == nil
		state, _, e := taskState(task)
		if e != nil {
			return e
		}
		if state == "Missing" || state == "Done" || (pending && (metric(grant["expires"]) < resourceNow() || (!boolean(grant["manual"]) && !admissionReady))) {
			delete(grants, value)
		} else if pending && !joined[value] {
			prediction := obj(grant["prediction"])
			if len(prediction) == 0 {
				prediction = Object{"memoryBytes": GiB, "cpuCores": 2.0}
			}
			addActive(Object{"prediction": prediction, "observed": Object{}}, taskLane(task))
		}
	}
	heldSharing, held, e := heldLeases(current)
	if e != nil {
		return e
	}
	occupied := heldSharing
	for _, lane := range activeLanes {
		if snapshotSharesLimit(current, lane) {
			occupied++
		}
	}
	pass.occupied, pass.limit, pass.leaseMemory = occupied, limit, held.memoryBytes
	// The daemon's lane counts include started work; a grant still counts
	// against its lane until the daemon has started it.
	pendingByLane := map[string]int{}
	for _, raw := range grants {
		id, _ := integer(obj(raw)["task_id"])
		task := obj(currentTasks[fmt.Sprint(id)])
		if state, _, e := taskState(task); e == nil && (state == "Queued" || state == "Stashed") {
			pendingByLane[taskLane(task)]++
		}
	}
	for key, raw := range currentTasks {
		task := obj(raw)
		if state, _, e := taskState(task); e != nil {
			return e
		} else if taskIsLease(task) && state == "Queued" {
			id, e := schedulerTaskID(key)
			if e != nil {
				return e
			}
			candidates = append(candidates, schedulerCandidate{id: id, task: task, lease: true})
		}
	}
	lanePriority := func(task Object) int {
		priority, _ := integer(snapshotLane(current, taskLane(task))["priority"])
		return priority
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if lanePriority(a.task) != lanePriority(b.task) {
			return lanePriority(a.task) > lanePriority(b.task)
		}
		if metric(a.task["priority"]) != metric(b.task["priority"]) {
			return metric(a.task["priority"]) > metric(b.task["priority"])
		}
		return a.id < b.id
	})
	// A lane at its own concurrency cannot start anything, so it never holds
	// back other lanes. Limit-sharing work keeps today's head-of-line fairness
	// among itself; a lane outside the limit only queues behind its own work.
	// A command the daemon already started holds its lane slot and is counted
	// in the lane's running total, so only its admission grant is pending.
	laneFull := func(task Object) bool {
		name := taskLane(task)
		lane := snapshotLane(current, name)
		if name == defaultLaneName || lane == nil {
			return false
		}
		if state, _, e := taskState(task); e == nil && !taskIsLease(task) && (state == "Running" || state == "Paused") {
			return false
		}
		concurrency, _ := integer(lane["concurrency"])
		running, _ := integer(lane["running"])
		holding, _ := integer(lane["held"])
		return running+holding+pendingByLane[name] >= concurrency
	}
	admitted := map[int]bool{} // candidates this pass starts
	head := func(index int) int {
		sharing := snapshotSharesLimit(current, taskLane(candidates[index].task))
		for i := range candidates[:index] {
			if laneFull(candidates[i].task) || admitted[i] {
				continue
			}
			if sharing && snapshotSharesLimit(current, taskLane(candidates[i].task)) || !sharing && taskLane(candidates[i].task) == taskLane(candidates[index].task) {
				return i
			}
		}
		return index
	}
	leaseDecisions := Object{}
	// Every confident extra that fits starts this pass. Each one admitted holds
	// its whole margined peak in active before the next is judged, so together
	// they stop at the headroom. A lease outside the limit still starts one per
	// pass, and its reservation counts against the extras after it.
	selected := []int{}
	leaseSelected := false
	// Below the limit the daemon dispatches the next jobs itself, in this order,
	// so those take the free slots first. Only when none are left is a job an
	// extra: it needs a confident prediction and a fit.
	floorUsed := 0
	for index, entry := range candidates {
		lane := taskLane(entry.task)
		shares := snapshotSharesLimit(current, lane)
		laneOccupied := -1
		if shares {
			laneOccupied = occupied + floorUsed
		}
		slot := shares && !laneFull(entry.task) && laneOccupied < limit
		if state, _, e := taskState(entry.task); e == nil && shares && (state == "Queued" || state == "Stashed") {
			pass.waiting++
		}
		floor := false
		var allowed bool
		var why string
		if entry.lease && shares {
			// Inside the floor the daemon grants a lease as in fixed mode, with no
			// resource check. Above it the lease waits for a slot.
			floor = slot
			allowed, why = slot, "Within the parallel job limit"
			if !slot {
				why = "Waiting for the parallel job limit"
			} else {
				floorUsed++
			}
		} else if entry.lease {
			memory, cpu := laneReservation(current, lane)
			allowed, why = leaseDecision(host, memory, cpu, active, held, pass.settings)
			if memory+cpu > 0 && !hostFresh {
				allowed, why = false, "Waiting for a fresh host resource sample"
			}
			if memory+cpu > 0 && time.Now().Before(c.recoveryDeadline()) {
				allowed, why = false, "Waiting for a stable recovery interval"
			}
		} else {
			first := head(index)
			headConfident := first == index && boolean(obj(entry.resources["prediction"])["confident"]) || first != index && !candidates[first].lease && boolean(obj(candidates[first].resources["prediction"])["confident"])
			allowed, why = resourceDecision(host, obj(entry.resources["prediction"]), active, laneOccupied, limit, held, admissionContext{settings: pass.settings, brake: pass.brake, brakeObserving: pass.brakeObserving, headConfident: headConfident})
			floor = !shares || slot
			if shares && !slot && floorUsed > 0 {
				allowed, why, floor = false, "Waiting for the parallel job limit", false
			}
			if floor && shares {
				floorUsed++
			}
			if !floor && allowed {
				// Extras need fresh telemetry; a floor job needs none.
				if !hostFresh {
					allowed, why = false, "Waiting for a fresh host resource sample"
				} else if time.Now().Before(c.recoveryDeadline()) {
					allowed, why = false, "Waiting for a stable recovery interval"
				}
			}
		}
		if group["status"] != "Running" {
			allowed, why, floor = false, "Queue is paused", false
		}
		if slotExists && manifest == nil && !entry.lease {
			// Pre-Go owners are refused at install, but a half-removed or corrupt
			// slot still holds every worker back (AcquireLease fails closed).
			allowed, why, floor = false, "Waiting for the shared job slot, which has no valid owner record", false
		}
		first := head(index)
		if !floor && !entry.lease && index > first && (lanePriority(candidates[first].task) > lanePriority(entry.task) || lanePriority(candidates[first].task) == lanePriority(entry.task) && metric(candidates[first].task["priority"]) > metric(entry.task["priority"])) {
			allowed, why = false, "Waiting behind a higher-priority job"
		}
		if !floor && !entry.lease && index > first {
			created, ok := resourceTimestamp(candidates[first].task["created_at"])
			age := resourceStarvationSeconds
			if ok {
				age = resourceNow() - created
			}
			if age >= resourceStarvationSeconds {
				allowed, why = false, "Reserving the next opportunity for an older job"
			}
		}
		if laneFull(entry.task) {
			allowed, why, floor = false, "Waiting for lane capacity", false
		}
		if !entry.lease && grants[entry.token] != nil {
			allowed, why, floor = false, "Admission is starting", false
		}
		state, _, e := taskState(obj(currentTasks[fmt.Sprint(entry.id)]))
		if e != nil {
			return e
		}
		if !containsString([]string{"Queued", "Stashed", "Running"}, state) || entry.lease && state != "Queued" {
			allowed, why, floor = false, "Job changed while resources were sampled", false
		}
		if allowed && !floor {
			switch {
			case !entry.lease:
				selected, admitted[index] = append(selected, index), true
				active = append(active, Object{"prediction": entry.resources["prediction"], "observed": Object{}})
				activeLanes = append(activeLanes, lane)
				pendingByLane[lane]++
			case !leaseSelected:
				selected, admitted[index], leaseSelected = append(selected, index), true, true
				memory, cpu := laneReservation(current, lane)
				held.memoryBytes += memory
				held.cpuCores += cpu
			default:
				allowed, why = false, "Fits the headroom; waiting for its turn, one lease starts per interval"
			}
		}
		if entry.lease {
			leaseDecisions[strconv.Itoa(entry.id)] = Object{"decision": Object{"allowed": allowed, "reason": why}}
		} else {
			entry.resources["decision"] = Object{"allowed": allowed, "reason": why}
		}
	}
	pass.candidates, pass.selected, pass.leases = candidates, selected, leaseDecisions
	return nil
}

// admitLeasesWithoutHost runs when the host sample failed. Commands and
// reserved leases keep waiting for a fresh sample; a zero-reservation lease is
// admitted by the same lane, limit and ordering rules from the daemon snapshot.
// Running work counts at the unknown reservation, and the admission ledger is
// read but never rewritten.
func (c *Controller) admitLeasesWithoutHost() (Object, error) {
	g := c.gate
	if configuration, e := SchedulingSettings(g); e != nil || configuration["mode"] != "adaptive" {
		return nil, e
	}
	unlockScheduling, e := LockPrivate(g, "scheduling.lock")
	if e != nil {
		return nil, e
	}
	defer unlockScheduling()
	unlockLease, e := LockPrivate(g, "")
	if e != nil {
		return nil, e
	}
	defer unlockLease()
	configuration, e := SchedulingSettings(g)
	if e != nil || configuration["mode"] != "adaptive" {
		return nil, e
	}
	admissions, e := SchedulingLedger(g, configuration)
	if e != nil {
		return nil, e
	}
	current, e := g.ActiveSnapshot()
	if e != nil {
		return nil, e
	}
	settings, e := LoadResourceSettings(g)
	if e != nil {
		return nil, e
	}
	pass := &admissionPass{current: current, tasks: obj(current["tasks"]), settings: settings, brake: c.tickBrake.engaged, brakeObserving: c.tickBrake.reason == brakeReasonObserving, measured: map[string]bool{}, grants: obj(admissions["grants"])}
	for key, raw := range pass.tasks {
		task := obj(raw)
		state, _, e := taskState(task)
		if e != nil {
			return nil, e
		}
		if taskIsLease(task) || !containsString([]string{"Queued", "Stashed", "Running", "Paused"}, state) {
			continue
		}
		started := state == "Running" || state == "Paused"
		value := CommandToken(task)
		if value == "" {
			if started && (task["group"] == nil || task["group"] == "default") {
				pass.active = append(pass.active, unknownReservation())
				pass.activeLanes = append(pass.activeLanes, taskLane(task))
			}
			continue
		}
		id, e := schedulerTaskID(key)
		if e != nil {
			return nil, e
		}
		receipt, e := g.Receipt(id)
		if e != nil {
			return nil, e
		}
		if receipt != nil && receipt["pgid"] != nil {
			pass.active = append(pass.active, unknownReservation())
			pass.activeLanes = append(pass.activeLanes, taskLane(task))
			pass.measured[value] = true
			continue
		}
		pass.candidates = append(pass.candidates, schedulerCandidate{id: id, token: value, task: task, resources: Object{"prediction": Object{}, "observed": nil, "decision": nil}})
	}
	if e = c.admit(pass); e != nil {
		return nil, e
	}
	for _, index := range pass.selected {
		entry := pass.candidates[index]
		if !entry.lease {
			continue
		}
		if state, _, e := taskState(snapshotTaskByID(current, entry.id)); e != nil {
			return nil, e
		} else if state == "Queued" {
			stop, e := c.startAdmitted(entry.id, true)
			if e != nil {
				return nil, e
			}
			if stop {
				break
			}
		}
	}
	return pass.leases, nil
}

// startAdmitted asks the daemon to start a job this tick admitted, with the lease
// lock held. Once the tick has run past its budget it starts nothing more (stop):
// the grants of what is left expire, which fails closed, and the next tick
// decides again. The daemon recounts the lane, so a stale view is refused, not fatal.
func (c *Controller) startAdmitted(id int, recheck bool) (stop bool, err error) {
	if time.Now().After(c.tickDeadline) {
		c.logEvery("deadline", fmt.Sprintf("Scheduler tick passed its %s budget; the jobs still to start wait for the next tick", controllerTickBudget))
		return true, nil
	}
	// A worker that read the queue before this must read it again (see
	// AcquireLease). It cannot retake the lease lock until this tick lets go of
	// it, so one bump before the first start covers all of them; if it cannot be
	// made nothing starts.
	if !c.generationBumped {
		done := c.timed("lease generation")
		bumpError := bumpLeaseGeneration(c.gate)
		done()
		if bumpError != nil {
			return false, bumpError
		}
		c.generationBumped = true
	}
	done := c.timed("start requests")
	_, err = c.gate.QueueControl("start", Object{"id": id, "recheck": recheck})
	done()
	if err != nil && !errors.Is(err, errQueueLaneFull) && !errors.Is(err, errQueueNoHeadroom) {
		return false, err
	}
	return false, nil
}
func unknownReservation() Object {
	return Object{"prediction": Object{"memoryBytes": GiB, "cpuCores": 2.0}, "observed": Object{}}
}
func (c *Controller) status(configuration, host, jobs Object, revision int, available, ready bool, over, reason string) Object {
	brake := Object{"engaged": c.tickBrake.engaged, "reason": c.tickBrake.reason}
	value := Object{"mode": configuration["mode"], "generation": configuration["generation"], "boot": c.boot, "sampledAt": resourceNow(), "updatedAt": time.Now().UTC().Format(time.RFC3339Nano), "learningRevision": revision, "available": available, "admissionReady": ready, "brake": brake, "floorOverHeadroom": over != "", "reason": reason, "host": host, "jobs": jobs}
	if over != "" {
		value["overHeadroom"] = over
	}
	if c.hogs != nil {
		value["hogs"] = c.hogs
	}
	return value
}

// floorOverHeadroom reports that queue jobs are running while the Mac has less
// than the operator's headroom free. The floor runs anyway, so this says what
// the operator would otherwise not see.
func floorOverHeadroom(host Object, running bool, settings ResourceSettings) bool {
	return overHeadroom(host, running, settings) != ""
}

// overHeadroom names the resource the floor runs over: memory, cpu, both, or
// nothing. The status publishes it so no surface has to guess which one.
func overHeadroom(host Object, running bool, settings ResourceSettings) string {
	if !running {
		return ""
	}
	memory := metric(host["availableMemoryBytes"]) < headroomReserve(host, settings)
	cpu := metric(host["cpuBusyCores"]) > headroomCPUBudget(host, settings)
	switch {
	case memory && cpu:
		return "both"
	case memory:
		return "memory"
	case cpu:
		return "cpu"
	}
	return ""
}
func (c *Controller) CensorRuns() error {
	for token, run := range c.runs {
		run["complete"] = false
		run["latestComplete"] = false
		if e := WritePrivate(filepath.Join(c.gate.State, "resource-runs", token+".json"), run); e != nil {
			return e
		}
	}
	return nil
}
func (c *Controller) Close()                  { c.store.Close() }
func ServeScheduler(g *Gate, once bool) error { return serveScheduler(g, nil, once) }
func serveScheduler(g *Gate, sampler *ResourceSampler, once bool) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	closed := make(chan os.Signal, 1)
	lifeline.Notify(closed)
	go func() {
		select {
		case <-closed:
			stop()
		case <-ctx.Done():
		}
	}()
	// The installer retains scheduling.lock until helper shutdown completes.
	// Interrupt this controller's waits without weakening that shared lock.
	controlledGate := *g
	controlledGate.controlContext = ctx
	g = &controlledGate
	if e := g.Prepare(); e != nil {
		return e
	}
	unlock, e := LockPrivate(g, "resource-controller.lock")
	if e != nil {
		return e
	}
	defer unlock()
	controller, e := NewController(g, sampler, nil)
	if e != nil {
		return e
	}
	defer controller.Close()
	if !once {
		// The brake's samples follow the clock, whatever a tick waits for.
		defer controller.StartHostSampler(ctx, controllerInterval)()
	}
	backfilled := false
	for {
		started := time.Now()
		state, tickError := controller.Tick()
		e = tickError
		if took := time.Since(started); took > controllerInterval {
			controller.logEvery("slow tick", fmt.Sprintf("Scheduler tick took %s, longer than its %s interval: %s", took.Round(time.Millisecond), controllerInterval, controller.TickSegments()))
		}
		if e == nil && state["skipped"] != nil && once {
			return fmt.Errorf("Scheduler tick skipped: %v stayed busy; nothing was admitted", state["skipped"])
		}
		regrouped := false
		// Publish this controller's revision support before the first migration.
		// The migration rotates pending grants; a fresh tick adopts its grouping.
		if e == nil && state["skipped"] == nil && !backfilled && controller.historyPass(g, started) {
			backfilled = true
			var revision int
			revision, e = controller.store.Revision()
			regrouped = metric(state["learningRevision"]) != float64(revision)
		}
		if ctx.Err() != nil {
			return nil
		}
		if e != nil {
			if censorError := controller.CensorRuns(); censorError != nil {
				return censorError
			}
			configuration, configError := SchedulingSettings(g)
			if configError != nil {
				return configError
			}
			value := Object{"mode": configuration["mode"], "generation": configuration["generation"], "boot": controller.boot, "sampledAt": resourceNow(), "updatedAt": time.Now().UTC().Format(time.RFC3339Nano), "available": false, "reason": "Resource collection failed; admissions held", "host": nil, "jobs": Object{}}
			if leases := obj(state["leases"]); leases != nil {
				value["leases"] = leases
			}
			if writeError := WritePrivate(filepath.Join(g.State, "resource-status.json"), value); writeError != nil {
				return writeError
			}
			if once {
				return e
			}
		}
		if once && !regrouped {
			return nil
		}
		delay := controllerInterval - time.Since(started)
		if delay < 0 {
			delay = 0
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}
