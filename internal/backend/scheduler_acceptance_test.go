package backend

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The queue, helper, lease and libproc identity census remain real. Only demand
// counters are controlled, so admission tests do not depend on host contention.
type admissionFixtureBackend struct {
	mu           sync.Mutex
	pressure     string
	available    uint64
	hostCount    uint64
	processCount map[int]uint64
	// listings counts the process tables read: a tick takes two, however many jobs run.
	// members counts per-group reads, which sampling the groups together makes unnecessary.
	listings, members int
}

func (b *admissionFixtureBackend) HostCounters() (Object, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hostCount++
	n := b.hostCount
	return Object{"totalMemoryBytes": 16 * GiB, "availableMemoryBytes": b.available, "cpuCores": 12, "cpuTicks": []any{n * 100, 0, n * 900, 0}, "memoryPressure": b.pressure, "swapUsedBytes": 0, "swapInBytes": 0, "swapOutBytes": 0, "diskFreeBytes": 100 * GiB, "machine": "acceptance-machine"}, nil
}
func (b *admissionFixtureBackend) Members(pgid int) ([]Object, error) {
	b.mu.Lock()
	b.members++
	b.mu.Unlock()
	return resourceProcessListing(pgid)
}

func (b *admissionFixtureBackend) readCounts() (listings, members int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.listings, b.members
}
func (b *admissionFixtureBackend) Process(pid, pgid int) (Object, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.processCount[pid]++
	return Object{"start": uint64(pid), "memoryBytes": uint64(16 * 1024 * 1024), "cpuNanoseconds": b.processCount[pid] * 1e6, "readBytes": uint64(0), "writeBytes": uint64(0)}, nil
}
func (b *admissionFixtureBackend) setAvailable(bytes uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.available = bytes
}

type acceptanceController struct {
	backend    *admissionFixtureBackend
	controller *Controller
	stop       chan struct{}
	done       chan struct{}
	once       sync.Once
	mu         sync.Mutex
	failure    error
	// running is the number of running commands after each tick.
	running []int
	// reengaged explains every tick after which a released brake was engaged
	// again; slow lists ticks longer than the interval and longest is the
	// longest tick, so a recurrence names its gap. lastTick is when the previous
	// tick began.
	reengaged []string
	slow      []string
	longest   time.Duration
	lastTick  time.Time
}

// startAcceptanceController starts a private controller that has already
// observed a calm minute, so the swap brake does not delay the tests that are
// about something else. The fixture host never swaps, so the brake stays
// released unless the controller itself goes quiet for longer than a sample may
// be apart; the cleanup log names such a tick.
func startAcceptanceController(t *testing.T, f *daemonFixture, pressure string) *acceptanceController {
	return startAcceptanceControllerWithBrake(t, f, pressure, false)
}

// startAcceptanceControllerWithBrake keeps the brake engaged, as after a
// restart, when engaged is true.
func startAcceptanceControllerWithBrake(t *testing.T, f *daemonFixture, pressure string, engaged bool) *acceptanceController {
	t.Helper()
	return startAcceptanceControllerEvery(t, f, pressure, engaged, 150*time.Millisecond)
}

// startAcceptanceControllerEvery ticks the controller at interval.
func startAcceptanceControllerEvery(t *testing.T, f *daemonFixture, pressure string, engaged bool, interval time.Duration) *acceptanceController {
	t.Helper()
	backend := &admissionFixtureBackend{pressure: pressure, available: 12 * GiB, processCount: map[int]uint64{}}
	controller, e := NewController(f.gate, NewResourceSampler(f.root, backend), nil)
	if e != nil {
		t.Fatal(e)
	}
	if !engaged {
		releaseBrake(t, controller)
	}
	run := &acceptanceController{backend: backend, controller: controller, stop: make(chan struct{}), done: make(chan struct{})}
	// The host is sampled on its own schedule, as the running controller does.
	stopSampler := controller.StartHostSampler(context.Background(), interval)
	brakeEngaged := func() (bool, string, float64) {
		controller.hostMu.Lock()
		defer controller.hostMu.Unlock()
		return controller.brake.engaged, controller.brake.reason, controller.brake.last
	}
	go func() {
		defer close(run.done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-run.stop:
				return
			case <-ticker.C:
				engagedBefore, _, lastBefore := brakeEngaged()
				released, began := !engagedBefore, time.Now()
				_, e := controller.Tick()
				took := time.Since(began)
				if e != nil {
					run.mu.Lock()
					run.failure = fmt.Errorf("%w (after a tick of %s, longest before %s; where it went: %s)", e, took.Round(time.Millisecond), run.longest.Round(time.Millisecond), controller.TickSegments())
					run.mu.Unlock()
					_ = controller.CensorRuns()
					return
				}
				count := 0
				if snapshot, e := f.gate.ActiveSnapshot(); e == nil {
					for _, raw := range obj(snapshot["tasks"]) {
						if state, _, e := TaskStatus(obj(raw)); e == nil && state == "Running" && !taskIsLease(obj(raw)) {
							count++
						}
					}
				}
				run.mu.Lock()
				run.running = append(run.running, count)
				run.longest = max(run.longest, took)
				if took > interval {
					run.slow = append(run.slow, fmt.Sprintf("tick %d began %s took %s, %d running: %s", len(run.running), began.UTC().Format("15:04:05.000"), took.Round(time.Millisecond), count, controller.TickSegments()))
				}
				if engagedNow, reason, last := brakeEngaged(); released && engagedNow {
					run.reengaged = append(run.reengaged, fmt.Sprintf("tick at %s took %s, %s after the previous tick began; the brake's last sample moved %.1f s during it: brake reason %q", began.UTC().Format(time.RFC3339Nano), time.Since(began).Round(time.Millisecond), began.Sub(run.lastTick).Round(time.Millisecond), last-lastBefore, reason))
				}
				run.lastTick = began
				run.mu.Unlock()
			}
		}
	}()
	t.Cleanup(func() {
		run.close()
		stopSampler()
		run.mu.Lock()
		defer run.mu.Unlock()
		for i, why := range run.slow {
			if i == 25 {
				t.Logf("and %d more ticks longer than %s", len(run.slow)-i, interval)
				break
			}
			t.Logf("%s", why)
		}
		t.Logf("%d ticks, the longest took %s (interval %s)", len(run.running), run.longest.Round(time.Millisecond), interval)
		for _, why := range run.reengaged {
			t.Logf("the released swap brake engaged again: %s", why)
		}
		if run.failure != nil {
			t.Errorf("private deterministic resource controller failed: %v", run.failure)
		}
	})
	fixtureUntil(t, 8*time.Second, func() bool { state, e := SchedulingView(f.gate); return e == nil && boolean(state["available"]) })
	return run
}
func (c *acceptanceController) runningHistory() []int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]int(nil), c.running...)
}
func (c *acceptanceController) close() {
	c.once.Do(func() { close(c.stop); <-c.done; c.controller.Close() })
}
func acceptanceHoldingCommand(start, release string) []string {
	return []string{testShell, "-c", `printf started > "$1"; i=0; while [ ! -f "$2" ]; do i=$((i+1)); [ "$i" -lt 600 ] || exit 99; sleep .05; done`, "queue-fixture", start, release}
}
func acceptanceFileExists(path string) bool { _, e := os.Stat(path); return e == nil }
func acceptanceRelease(t *testing.T, path string) {
	t.Helper()
	if e := os.WriteFile(path, []byte("release"), 0600); e != nil {
		t.Fatal(e)
	}
}
func acceptanceEnvironment(values []string) map[string]string {
	result := map[string]string{}
	for _, entry := range values {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			result[key] = value
		}
	}
	return result
}
func seedAcceptanceDemand(t *testing.T, f *daemonFixture, commands ...[]string) string {
	return seedAcceptanceDemandSized(t, f, 256*1024*1024, .2, commands...)
}

// seedAcceptanceDemandSized records five successful runs of each command, which
// makes the next one confident.
func seedAcceptanceDemandSized(t *testing.T, f *daemonFixture, memory int, cores float64, commands ...[]string) string {
	t.Helper()
	environment := acceptanceEnvironment(f.environment)
	environment["AGENT_HEAVY_PROFILE"] = "adaptive-acceptance"
	f.environment = envList(environment)
	store, e := NewProfileStore(f.gate.State, false)
	if e != nil {
		t.Fatal(e)
	}
	family := ""
	for index, command := range commands {
		identity, e := IdentifyWorkload(command, f.root, environment)
		if e != nil {
			t.Fatal(e)
		}
		family = text(identity["family"])
		for sample := 0; sample < 5; sample++ {
			e = store.Record(fmt.Sprintf("acceptance-%d-%d", index, sample), identity, "acceptance-machine", Object{"memoryBytes": memory, "cpuSeconds": .1, "cpuCores": cores, "durationSeconds": 1}, true, profileZero())
			if e != nil {
				t.Fatal(e)
			}
		}
	}
	return family
}
func acceptanceWaitStarted(t *testing.T, path string) {
	t.Helper()
	fixtureUntil(t, 10*time.Second, func() bool { return acceptanceFileExists(path) })
}

// acceptanceSharedCommand is the one command every job runs, so every job has
// the same workload identity. Each job writes a marker of its own and holds
// until the release file appears.
func acceptanceSharedCommand(prefix, release string) []string {
	return []string{testShell, "-c", `printf started > "$1.$$"; i=0; while [ ! -f "$2" ]; do i=$((i+1)); [ "$i" -lt 1200 ] || exit 99; sleep .05; done`, "queue-fixture", prefix, release}
}

// acceptanceProfile names the workload group the next launched jobs belong to.
func acceptanceProfile(f *daemonFixture, name string) {
	environment := acceptanceEnvironment(f.environment)
	environment["AGENT_HEAVY_PROFILE"] = name
	f.environment = envList(environment)
}
func acceptanceStarted(prefix string) int {
	matches, _ := filepath.Glob(prefix + ".*")
	return len(matches)
}
func acceptanceWaitStartedCount(t *testing.T, prefix string, want int) {
	t.Helper()
	fixtureUntil(t, 60*time.Second, func() bool { return acceptanceStarted(prefix) >= want })
}

// acceptanceWaitStartedExplained is acceptanceWaitStartedCount that says why when the starts do not arrive. The 60 second
// bound is unchanged and still a bound to fail by, not a measurement; what changes is that the failure names the admission
// state it ended in, so a job that stays unadmitted is told apart from a worker that never reached its command. Callers log
// acceptanceStalledState once after a successful wait, so a mistake in it shows on an ordinary run and not only on a failure.
func acceptanceWaitStartedExplained(t *testing.T, f *daemonFixture, prefix string, want int) {
	t.Helper()
	fixtureUntilExplained(t, 60*time.Second, func() bool { return acceptanceStarted(prefix) >= want },
		func() string { return acceptanceStalledState(f, prefix, want, true) })
}

// acceptanceProbe runs a process probe with the repo's usual bound.
func acceptanceProbe(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// acceptanceStalledState reports the controller's resource status and, for every queued job, its task state, its
// scheduling grant, its worker (found by id and token, so no other process matches) and what that worker has started. A
// worker alive with no command child is waiting before its command: the report shows the lease slot, the lease capacity
// and the job's grant, which is what the lease loop (execution.go) retries on every 500 ms. When quit is set, a worker
// with no command child is sent SIGQUIT after the state is captured, and its goroutine dump is read from its job log.
func acceptanceStalledState(f *daemonFixture, prefix string, want int, quit bool) string {
	var report strings.Builder
	fmt.Fprintf(&report, "start markers: %d of %d\n", acceptanceStarted(prefix), want)
	view, e := SchedulingView(f.gate)
	if e != nil {
		fmt.Fprintf(&report, "scheduling view: %v\n", e)
		view = Object{}
	}
	host := obj(view["host"])
	fmt.Fprintf(&report, "controller: available=%v admissionReady=%v reason=%q updatedAt=%v host.complete=%v memoryPressure=%v now=%s\n",
		view["available"], view["admissionReady"], text(view["reason"]), view["updatedAt"], host["complete"], host["memoryPressure"], time.Now().UTC().Format(time.RFC3339Nano))
	fmt.Fprintf(&report, "swap brake: %v\n", view["brake"])
	if status, e := ReadPrivate(filepath.Join(f.gate.State, "resource-status.json")); e == nil {
		fmt.Fprintf(&report, "resource status: sampledAt age=%.2fs updatedAt=%v admissionReady=%v\n", resourceNow()-metric(status["sampledAt"]), status["updatedAt"], status["admissionReady"])
	}
	snapshot, e := f.gate.ActiveSnapshot()
	if e != nil {
		fmt.Fprintf(&report, "active snapshot: %v\n", e)
		return report.String()
	}
	limit, _ := integer(defaultGroup(snapshot)["parallel_tasks"])
	capacity, capacityErr := LeaseCapacity(f.gate)
	members, _ := os.ReadDir(filepath.Join(f.gate.Slot, "agent-heavy-jobs"))
	names := []string{}
	for _, member := range members {
		names = append(names, member.Name())
	}
	fmt.Fprintf(&report, "lease slot: parallel_tasks=%d leaseCapacity=%d (err=%v) members=%d %v\n", limit, capacity, capacityErr, len(names), names)
	grants := Object{}
	if configuration, e := SchedulingSettings(f.gate); e == nil {
		if admissions, e := SchedulingLedger(f.gate, configuration); e == nil {
			grants = obj(admissions["grants"])
		}
	}
	ids := []int{}
	for key := range obj(snapshot["tasks"]) {
		if id, e := strconv.Atoi(key); e == nil {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	type stuckWorker struct {
		id  int
		pid string
	}
	stuck := []stuckWorker{}
	for _, id := range ids {
		task := obj(obj(snapshot["tasks"])[strconv.Itoa(id)])
		state, _, _ := TaskStatus(task)
		token := CommandToken(task)
		decision := obj(obj(obj(view["jobs"])[token])["decision"])
		grantText := "none"
		if grant := obj(grants[token]); grant != nil {
			grantID, _ := integer(grant["task_id"])
			grantText = fmt.Sprintf("task_id=%d expiresIn=%.1fs manual=%v", grantID, metric(grant["expires"])-resourceNow(), boolean(grant["manual"]))
		}
		worker, children := acceptanceWorker(id, token)
		fmt.Fprintf(&report, "job %d: state=%s decision=%q grant={%s} worker=%s children=%s\n", id, state, text(decision["reason"]), grantText, worker, children)
		if _, number := strconv.Atoi(worker); number == nil && children == "[]" {
			stuck = append(stuck, stuckWorker{id, worker})
		}
	}
	if quit && len(stuck) > 0 {
		for _, worker := range stuck {
			_, _ = acceptanceProbe("kill", "-QUIT", worker.pid)
		}
		fmt.Fprintf(&report, "workers without a command child sent SIGQUIT: %v\n", stuck)
		for _, worker := range stuck {
			// The runtime writes its dump to the worker's stderr, its job log, and then exits: read the log whole after it has.
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if _, err := acceptanceProbe("kill", "-0", worker.pid); err != nil {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			body, err := os.ReadFile(filepath.Join(f.gate.State, "logs", strconv.Itoa(worker.id)+".log"))
			if err != nil {
				fmt.Fprintf(&report, "job %d log: %v\n", worker.id, err)
				continue
			}
			dump := string(body[:min(len(body), 256*1024)])
			// The lease loop is on the main goroutine; show it before the rest.
			if at := strings.Index(dump, "\ngoroutine 1 "); at >= 0 {
				end := strings.Index(dump[at+1:], "\n\n")
				if end < 0 {
					end = len(dump) - at - 1
				}
				fmt.Fprintf(&report, "job %d main goroutine:\n%s\n", worker.id, dump[at+1:at+1+end])
			}
			fmt.Fprintf(&report, "job %d log (%d bytes):\n%s\n", worker.id, len(body), dump)
		}
	}
	return report.String()
}

// acceptanceWorker names the execute-attempt worker of a job, found by its id and token, and its children by name. A probe
// that fails is reported as an error, never as no worker.
func acceptanceWorker(id int, token string) (worker, children string) {
	if runtime.GOOS == "windows" {
		return "not inspected on this OS", "-"
	}
	out, err := acceptanceProbe("pgrep", "-f", fmt.Sprintf("execute-attempt %d %s ", id, token))
	pids := strings.Fields(out)
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return "none", "-"
	case err != nil:
		return "error: " + err.Error(), "-"
	case len(pids) == 0:
		return "none", "-"
	}
	kids, err := acceptanceProbe("pgrep", "-l", "-P", pids[0])
	var exitKids *exec.ExitError
	if err != nil && !(errors.As(err, &exitKids) && exitKids.ExitCode() == 1) {
		return pids[0], "error: " + err.Error()
	}
	names := []string{}
	for _, line := range strings.Split(kids, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			names = append(names, line)
		}
	}
	return pids[0], fmt.Sprintf("%v", names)
}

// acceptanceReason is the controller's latest admission reason for a job.
func acceptanceReason(f *daemonFixture, id int) string {
	task, e := f.gate.Task(id)
	if e != nil {
		return ""
	}
	state, e := SchedulingView(f.gate)
	if e != nil {
		return ""
	}
	return text(obj(obj(obj(state["jobs"])[CommandToken(task)])["decision"])["reason"])
}
func acceptanceWaitReason(t *testing.T, f *daemonFixture, id int, fragment string) {
	t.Helper()
	fixtureUntil(t, 20*time.Second, func() bool { return strings.Contains(acceptanceReason(f, id), fragment) })
}
func acceptanceSetLimit(t *testing.T, f *daemonFixture, limit int) {
	t.Helper()
	if _, e := f.gate.QueueControl("limit", Object{"limit": limit}); e != nil {
		t.Fatal(e)
	}
}
func acceptanceAdaptive(t *testing.T, f *daemonFixture) {
	t.Helper()
	if e := SetSchedulingMode(f.gate, "adaptive"); e != nil {
		t.Fatal(e)
	}
}

// The floor is fixed mode. With limit 2, critical memory pressure, the swap
// brake engaged and less free memory than any headroom, two queued jobs both
// start, a third takes the next free slot, and the status says why it is over
// headroom.
func TestRealDaemonFloorRunsUnderCriticalPressureTheBrakeAndOverHeadroom(t *testing.T) {
	f := daemonAcceptance(t)
	controller := startAcceptanceControllerWithBrake(t, f, "critical", true)
	controller.backend.setAvailable(GiB / 2)
	acceptanceSetLimit(t, f, 2)
	acceptanceAdaptive(t, f)
	prefix, release := filepath.Join(f.root, "floor.started"), filepath.Join(f.root, "floor.release")
	clients := []*queueClient{f.launch(acceptanceSharedCommand(prefix, release)...), f.launch(acceptanceSharedCommand(prefix, release)...)}
	acceptanceWaitStartedCount(t, prefix, 2)
	third := f.launch(acceptanceSharedCommand(prefix, release)...)
	f.waitJobs(3)
	fixtureUntil(t, 20*time.Second, func() bool {
		status, e := StatusData(f.gate)
		return e == nil && status.Scheduler != nil && status.Scheduler.Brake != nil && status.Scheduler.Brake.Engaged && status.Scheduler.FloorOverHeadroom && status.Scheduler.Host != nil && status.Scheduler.Host.MemoryPressure == "critical"
	})
	if started := acceptanceStarted(prefix); started != 2 {
		t.Fatalf("a job above the limit started under critical pressure: %d", started)
	}
	// Release the whole group: the third job takes a freed floor slot, under the same pressure.
	acceptanceRelease(t, release)
	acceptanceWaitStartedCount(t, prefix, 3)
	for _, client := range append(clients, third) {
		client.wait(t, 0)
	}
}

// Above the limit a confident job starts only when its margined peak fits
// after the active jobs' predicted peaks, using the operator's headroom.
func TestRealDaemonConfidentExtraStartsOnlyWhenItsPeakFitsTheOperatorsHeadroom(t *testing.T) {
	f := daemonAcceptance(t)
	prefix, release := filepath.Join(f.root, "fit.started"), filepath.Join(f.root, "fit.release")
	command := acceptanceSharedCommand(prefix, release)
	seedAcceptanceDemandSized(t, f, 3*GiB, .2, command)
	controller := startAcceptanceController(t, f, "normal")
	controller.backend.setAvailable(8 * GiB)
	acceptanceSetLimit(t, f, 1)
	acceptanceAdaptive(t, f)
	first := f.launch(command...)
	acceptanceWaitStartedCount(t, prefix, 1)
	second := f.launch(command...)
	f.waitJobs(2)
	id := f.latestTask()
	// Two predicted peaks of 3.75 GiB and the default 10 percent reserve do not fit in 8 GiB.
	acceptanceWaitReason(t, f, id, "peak memory headroom")
	// The operator's headroom is read by the next decision: 50 percent does not fit 11 GiB either.
	if code := f.cli("settings", "set", "headroom.memory", "50").wait(t, 0); !strings.Contains(code, "saved") {
		t.Fatal(code)
	}
	controller.backend.setAvailable(11 * GiB)
	acceptanceWaitReason(t, f, id, "peak memory headroom")
	if started := acceptanceStarted(prefix); started != 1 {
		t.Fatalf("an extra started without headroom: %d", started)
	}
	// At 10 percent it fits, and starts above the limit while the first still runs.
	f.cli("settings", "set", "headroom.memory", "10").wait(t, 0)
	acceptanceWaitStartedCount(t, prefix, 2)
	select {
	case <-first.done:
		t.Fatal("starting an extra stopped the job already running")
	default:
	}
	acceptanceRelease(t, release)
	first.wait(t, 0)
	second.wait(t, 0)
}

// Twelve small confident jobs above limit 2 all start within a few controller
// intervals: every extra that fits starts in the same interval, each holding its
// whole predicted peak until it is measured. The twelve are queued first with no
// headroom, so the clients' start-up speed (a Windows runner took three seconds
// to start them) cannot set the pace; the count starts when headroom returns.
func TestRealDaemonTwelveSmallConfidentJobsReachHighConcurrencyQuickly(t *testing.T) {
	f := daemonAcceptance(t)
	prefix, release := filepath.Join(f.root, "fan.started"), filepath.Join(f.root, "fan.release")
	command := acceptanceSharedCommand(prefix, release)
	seedAcceptanceDemand(t, f, command)
	controller := startAcceptanceController(t, f, "normal")
	acceptanceSetLimit(t, f, 2)
	acceptanceAdaptive(t, f)
	const jobs = 12
	// No extra fits, so only the floor runs while the rest are queued.
	controller.backend.setAvailable(0)
	// Two ticks on, one whole tick has read the zero: nothing queued from here can start above the floor.
	held := len(controller.runningHistory())
	fixtureUntil(t, 60*time.Second, func() bool { return len(controller.runningHistory()) >= held+2 })
	began := time.Now()
	clients := []*queueClient{}
	for i := 0; i < jobs; i++ {
		clients = append(clients, f.launch(command...))
	}
	// A bound to fail by if a client never queues, not a measurement.
	fixtureUntil(t, 60*time.Second, func() bool {
		snapshot, err := f.gate.Snapshot()
		return err == nil && len(obj(snapshot["tasks"])) == jobs
	})
	acceptanceWaitStartedCount(t, prefix, 2)
	resumed := len(controller.runningHistory())
	controller.backend.setAvailable(12 * GiB)
	acceptanceWaitStartedExplained(t, f, prefix, jobs)
	elapsed := time.Since(began)
	t.Log(acceptanceStalledState(f, prefix, jobs, false))
	// A tick records its count after its own writes, so the twelfth start can precede the tick that shows it.
	fixtureUntil(t, 60*time.Second, func() bool { return slices.Max(controller.runningHistory()) >= jobs })
	history := controller.runningHistory()
	for i, running := range history[:resumed] {
		if running > 2 {
			t.Fatalf("an extra started at interval %d with no headroom: %v", i, history)
		}
	}
	acceptanceRelease(t, release)
	for _, client := range clients {
		client.wait(t, 0)
	}
	// Sampling twelve running jobs costs two process tables per tick, not two per job.
	listings, perGroup := controller.backend.readCounts()
	ticks := len(controller.runningHistory())
	if fixtureListsProcesses && (perGroup != 0 || listings > 2*(ticks+1)) {
		t.Fatalf("%d process tables and %d per-group reads over %d ticks with up to %d jobs running", listings, perGroup, ticks, jobs)
	}
	peak, intervals := fanOut(history, resumed)
	t.Logf("peak concurrency %d of %d after %d intervals from the resume, all started in %s", peak, jobs, intervals, elapsed.Round(10*time.Millisecond))
	// One start per interval took ten intervals, and two samples per start at
	// least twenty. The slack covers the interval the headroom returned in.
	if peak != jobs || intervals > 4 {
		t.Fatalf("twelve small confident jobs did not fan out together: %v (headroom returned at interval %d)", history, resumed)
	}
}

// fanOut is the peak concurrency in history and the controller intervals it took
// to reach it from the later of the floor (two running) and resumed, the interval
// in which the extras first fitted. Intervals before that wait on headroom.
func fanOut(history []int, resumed int) (peak, intervals int) {
	floor := -1
	for i, running := range history {
		if floor < 0 && running >= 2 {
			floor = i
		}
	}
	base := max(floor, resumed)
	for i, running := range history {
		if running > peak {
			peak, intervals = running, max(i-base, 0)
		}
	}
	return peak, intervals
}

// The count starts when the extras first fit, not when the floor does: the intervals
// before it waited on headroom. A controller that then starts one job per interval,
// however slowly the clients arrived, is the regression the bound is for.
func TestFanOutCountsIntervalsFromTheResume(t *testing.T) {
	// Two running while headroom was held for five intervals, then everything at once.
	held := []int{2, 2, 2, 2, 2, 5, 9, 12}
	if peak, intervals := fanOut(held, 5); peak != 12 || intervals > 4 {
		t.Fatalf("the held intervals were counted as a slow ramp: peak %d after %d", peak, intervals)
	}
	// One start per interval after the resume.
	oneByOne := []int{2, 2, 2, 2, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	if peak, intervals := fanOut(oneByOne, 5); peak != 12 || intervals <= 4 {
		t.Fatalf("a ramp of one start per interval passed: peak %d after %d", peak, intervals)
	}
}

// An unfamiliar job never runs above the limit; while it is the head of the
// queue nothing behind it does either. It takes the next floor slot, and the
// known job behind it does not overlap it while it is still being learned.
func TestRealDaemonUnfamiliarHeadJobBlocksExtrasAndRunsInTheNextFloorSlot(t *testing.T) {
	f := daemonAcceptance(t)
	prefix, release := filepath.Join(f.root, "head.started"), filepath.Join(f.root, "head.release")
	known := acceptanceSharedCommand(prefix, release)
	seedAcceptanceDemand(t, f, known)
	controller := startAcceptanceController(t, f, "normal")
	_ = controller
	acceptanceSetLimit(t, f, 1)
	acceptanceAdaptive(t, f)
	firstRelease, unknownRelease := filepath.Join(f.root, "first.release"), filepath.Join(f.root, "unknown.release")
	unknownPrefix := filepath.Join(f.root, "unknown.started")
	first := f.launch(acceptanceSharedCommand(prefix, firstRelease)...)
	acceptanceWaitStartedCount(t, prefix, 1)
	// The unfamiliar job is first in line, the known job second. Its own
	// profile name puts it in a workload group with no history.
	acceptanceProfile(f, "unfamiliar-acceptance")
	unknown := f.launch(acceptanceSharedCommand(unknownPrefix, unknownRelease)...)
	acceptanceProfile(f, "adaptive-acceptance")
	f.waitJobs(2)
	unknownID := f.latestTask()
	behind := f.launch(known...)
	f.waitJobs(3)
	behindID := f.latestTask()
	acceptanceWaitReason(t, f, unknownID, "unfamiliar job is next")
	acceptanceWaitReason(t, f, behindID, "unfamiliar job is next")
	if acceptanceStarted(unknownPrefix) != 0 || acceptanceStarted(prefix) != 1 {
		t.Fatal("a job started above the limit behind an unfamiliar head job")
	}
	// The next free slot goes to the head job.
	acceptanceRelease(t, firstRelease)
	first.wait(t, 0)
	acceptanceWaitStartedCount(t, unknownPrefix, 1)
	// While the unfamiliar job is measured, the known job behind it still waits.
	acceptanceWaitReason(t, f, behindID, "unfamiliar workload")
	if acceptanceStarted(prefix) != 1 {
		t.Fatal("a known job overlapped an unfamiliar job still being learned")
	}
	acceptanceRelease(t, unknownRelease)
	unknown.wait(t, 0)
	acceptanceRelease(t, release)
	behind.wait(t, 0)
}

// A job that is not confident yet never starts above the limit, even when
// alone, and runs in the next floor slot.
func TestRealDaemonLowConfidenceJobNeverStartsAboveTheLimitAndRunsInTheNextSlot(t *testing.T) {
	f := daemonAcceptance(t)
	prefix, release := filepath.Join(f.root, "low.started"), filepath.Join(f.root, "low.release")
	command := acceptanceSharedCommand(prefix, release)
	// Four successful runs are one short of confident.
	environment := acceptanceEnvironment(f.environment)
	environment["AGENT_HEAVY_PROFILE"] = "adaptive-acceptance"
	f.environment = envList(environment)
	identity, e := IdentifyWorkload(command, f.root, environment)
	if e != nil {
		t.Fatal(e)
	}
	store, e := NewProfileStore(f.gate.State, false)
	if e != nil {
		t.Fatal(e)
	}
	for sample := 0; sample < 4; sample++ {
		if e = store.Record(fmt.Sprintf("low-%d", sample), identity, "acceptance-machine", Object{"memoryBytes": 256 * 1024 * 1024, "cpuSeconds": .1, "cpuCores": .2, "durationSeconds": 1}, true, profileZero()); e != nil {
			t.Fatal(e)
		}
	}
	store.Close()
	startAcceptanceController(t, f, "normal")
	acceptanceSetLimit(t, f, 1)
	acceptanceAdaptive(t, f)
	otherRelease := filepath.Join(f.root, "other.release")
	holder := f.launch(acceptanceSharedCommand(filepath.Join(f.root, "other.started"), otherRelease)...)
	acceptanceWaitStartedCount(t, filepath.Join(f.root, "other.started"), 1)
	low := f.launch(command...)
	f.waitJobs(2)
	acceptanceWaitReason(t, f, f.latestTask(), "unfamiliar job is next")
	if acceptanceStarted(prefix) != 0 {
		t.Fatal("a low-confidence job started above the limit")
	}
	acceptanceRelease(t, otherRelease)
	holder.wait(t, 0)
	acceptanceWaitStartedCount(t, prefix, 1)
	acceptanceRelease(t, release)
	low.wait(t, 0)
}

// An operator's learning correction still holds a job back above the limit, and
// removing it lets the job start without stopping the one already running.
func TestRealDaemonLearningCorrectionHoldsAndReleasesAnExtra(t *testing.T) {
	f := daemonAcceptance(t)
	prefix, release := filepath.Join(f.root, "fix.started"), filepath.Join(f.root, "fix.release")
	command := acceptanceSharedCommand(prefix, release)
	family := seedAcceptanceDemand(t, f, command)
	startAcceptanceController(t, f, "normal")
	acceptanceSetLimit(t, f, 1)
	acceptanceAdaptive(t, f)
	first := f.launch(command...)
	acceptanceWaitStartedCount(t, prefix, 1)
	detail, e := LearningInspect(f.gate, family, ProfileDetailOptions{MemberLimit: 256})
	if e != nil {
		t.Fatal(e)
	}
	revision, _ := integer(detail.Revision)
	saved, e := LearningCorrect(f.gate, "edit", family, Object{"revision": revision, "label": "Operator corrected tests", "memoryFloorBytes": 20 * GiB, "cpuFloorCores": nil})
	if e != nil {
		t.Fatal(e)
	}
	second := f.launch(command...)
	f.waitJobs(2)
	acceptanceWaitReason(t, f, f.latestTask(), "exceeds")
	if acceptanceStarted(prefix) != 1 {
		t.Fatal("Corrected operator floor did not hold the extra")
	}
	select {
	case <-first.done:
		t.Fatal("Learning correction stopped active work")
	default:
	}
	savedRevision, _ := integer(saved.Revision)
	if _, e = LearningCorrect(f.gate, "edit", family, Object{"revision": savedRevision, "label": "Operator corrected tests", "memoryFloorBytes": nil, "cpuFloorCores": nil}); e != nil {
		t.Fatal(e)
	}
	acceptanceWaitStartedCount(t, prefix, 2)
	acceptanceRelease(t, release)
	first.wait(t, 0)
	second.wait(t, 0)
}

// Adaptive degrades to fixed when the controller is gone: the floor runs.
func TestRealDaemonControllerLossRunsTheFloorLikeFixedMode(t *testing.T) {
	f := daemonAcceptance(t)
	controller := startAcceptanceController(t, f, "normal")
	acceptanceAdaptive(t, f)
	controller.close()
	started := filepath.Join(f.root, "floor-alone.started")
	client := f.launch(testShell, "-c", `printf started > "$1"`, "fixture", started)
	client.wait(t, 0)
	if !acceptanceFileExists(started) {
		t.Fatal("A job within the limit did not run without a controller")
	}
}

// Every mode learns: a finished job adds a run and, while it waits, a decision
// for fixed mode; adaptive writes the same kind of rows, and history made in fixed
// mode lets adaptive run the same job above the limit with no warm-up.
func TestRealDaemonLearningRunsInEveryModeAndFixedHistoryAdmitsAdaptiveExtras(t *testing.T) {
	f := daemonAcceptance(t)
	prefix := filepath.Join(f.root, "learn.started")
	environment := acceptanceEnvironment(f.environment)
	environment["AGENT_HEAVY_PROFILE"] = "adaptive-acceptance"
	f.environment = envList(environment)
	// One command for every run, so every run is the same workload variant: it works for a second, then holds until
	// its own release file appears. Its token is a fresh file from mktemp, not the shell's process id, which Windows
	// reuses within moments. A run is learned from only when the controller sampled it at least twice without a
	// gap, so the test releases a job only after that has happened: how many ticks a job meets depends on how fast the
	// host runs them, which the test must not.
	releases := filepath.Join(f.root, "learn.release")
	command := []string{testShell, "-c", `sleep 1; m=$(mktemp "$1.XXXXXXXX"); while [ ! -e "$2.${m##*.}" ]; do sleep .05; done`, "learn", prefix, releases}
	seen := map[string]bool{}
	// nextStarted waits for the next job to reach its command and returns the token its marker names.
	nextStarted := func() (id string) {
		fixtureUntil(t, 60*time.Second, func() bool {
			markers, _ := filepath.Glob(prefix + ".*")
			for _, marker := range markers {
				if !seen[marker] {
					seen[marker], id = true, strings.TrimPrefix(filepath.Base(marker), filepath.Base(prefix)+".")
					return true
				}
			}
			return false
		})
		return id
	}
	release := func(id string) {
		if e := os.WriteFile(releases+"."+id, nil, 0600); e != nil {
			t.Fatal(e)
		}
	}
	startAcceptanceController(t, f, "normal")
	runs := func() (rows []string) {
		store, e := NewProfileStore(f.gate.State, true)
		if e != nil {
			return nil
		}
		defer store.Close()
		_ = store.connection(false, func(c profileSQL) error {
			found, e := profileRows(c, "SELECT family,variant,success FROM runs ORDER BY sampled")
			for _, row := range found {
				rows = append(rows, fmt.Sprintf("%s|%s|%v", row["family"], row["variant"], row["success"]))
			}
			return e
		})
		return rows
	}
	fixedDecisions := func() (count int) {
		store, e := NewProfileStore(f.gate.State, true)
		if e != nil {
			return 0
		}
		defer store.Close()
		_ = store.connection(false, func(c profileSQL) error {
			return c.QueryRowContext(profileContext, "SELECT COUNT(*) FROM decisions WHERE mode='fixed'").Scan(&count)
		})
		return count
	}
	// Fixed mode: each finished job adds a successful run.
	for i := 1; i <= 5; i++ {
		job := f.launch(command...)
		id := nextStarted()
		acceptanceWaitObserved(t, f, i)
		release(id)
		job.wait(t, 0)
		want := i
		fixtureUntil(t, 20*time.Second, func() bool { return len(runs()) >= want })
	}
	fixedRows := runs()
	for _, row := range fixedRows {
		if !strings.HasSuffix(row, "|1") {
			t.Fatalf("a finished fixed-mode job did not record a successful run: %v\nthe controller's record of each run, oldest first:\n%s", fixedRows, acceptanceRunEvidence(f))
		}
	}
	// While a job waits behind a running one, fixed mode records the decision adaptive would make.
	holder := f.launch(command...)
	holderID := nextStarted()
	waiting := f.launch(command...)
	fixtureUntil(t, 20*time.Second, func() bool { return fixedDecisions() > 0 })
	acceptanceWaitObserved(t, f, 6)
	release(holderID)
	holder.wait(t, 0)
	waitingID := nextStarted()
	acceptanceWaitObserved(t, f, 7)
	release(waitingID)
	waiting.wait(t, 0)
	fixtureUntil(t, 20*time.Second, func() bool { return len(runs()) >= 7 })
	// Adaptive: the history made in fixed mode lets the same job run above the limit at once.
	acceptanceAdaptive(t, f)
	blocker := f.launch(command...)
	extra := f.launch(command...)
	// Both hold until released, so both markers appear only if they overlap.
	blockerID, extraID := nextStarted(), nextStarted()
	acceptanceWaitObserved(t, f, 9)
	release(blockerID)
	release(extraID)
	blocker.wait(t, 0)
	extra.wait(t, 0)
	fixtureUntil(t, 20*time.Second, func() bool { return len(runs()) >= 9 })
	for _, row := range runs() {
		// One command for every run, so the adaptive extra finds exact-variant history, not a sibling variant's.
		if !strings.HasSuffix(row, "|1") || strings.Split(row, "|")[0] != strings.Split(fixedRows[0], "|")[0] || strings.Split(row, "|")[1] != strings.Split(fixedRows[0], "|")[1] {
			t.Fatalf("adaptive mode did not learn into the same workload: %v\nthe controller's record of each run, oldest first:\n%s", runs(), acceptanceRunEvidence(f))
		}
	}
}

// acceptanceWaitObserved waits until the controller has sampled want runs at least twice, the least it learns a job
// from when the job outlives a controller interval.
func acceptanceWaitObserved(t *testing.T, f *daemonFixture, want int) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for acceptanceObservedRuns(f) < want {
		if name := acceptanceCensoredRun(f); name != "" {
			t.Fatalf("run %s was censored before it was sampled twice, so it cannot be learned from; the controller's record of each run:\n%s", name, acceptanceRunEvidence(f))
		}
		if time.Now().After(deadline) {
			t.Fatalf("want %d runs sampled twice; the controller's record of each run:\n%s", want, acceptanceRunEvidence(f))
		}
		// A slow poll: each one reads every run record, on the host whose slow ticks this waits out.
		time.Sleep(100 * time.Millisecond)
	}
}

// acceptanceCensoredRun names a run the controller no longer counts as observed without a gap, or "".
func acceptanceCensoredRun(f *daemonFixture) string {
	paths, _ := filepath.Glob(filepath.Join(f.gate.State, "resource-runs", "*.json"))
	for _, path := range paths {
		if run, e := ReadPrivate(path); e == nil && run["complete"] == false {
			return strings.TrimSuffix(filepath.Base(path), ".json")
		}
	}
	return ""
}

func acceptanceObservedRuns(f *daemonFixture) (count int) {
	paths, _ := filepath.Glob(filepath.Join(f.gate.State, "resource-runs", "*.json"))
	for _, path := range paths {
		if run, e := ReadPrivate(path); e == nil && metric(run["samples"]) >= 2 {
			count++
		}
	}
	return count
}

// acceptanceRunEvidence is the controller's own record of every run it sampled, oldest first. A run is recorded as a
// success only when it was observed without a gap, so a missing success is explained by these figures: too few samples,
// a failed sample, or an incomplete observation.
func acceptanceRunEvidence(f *daemonFixture) string {
	paths, e := filepath.Glob(filepath.Join(f.gate.State, "resource-runs", "*.json"))
	if e != nil {
		return "glob resource runs: " + e.Error()
	}
	type entry struct {
		started float64
		line    string
	}
	var entries []entry
	for _, path := range paths {
		run, e := ReadPrivate(path)
		if e != nil {
			entries = append(entries, entry{line: filepath.Base(path) + ": " + e.Error()})
			continue
		}
		entries = append(entries, entry{metric(run["started"]), fmt.Sprintf("  %s samples=%v attempts=%v complete=%v sampleFailed=%v latestComplete=%v duration=%.2fs peakMemory=%v", strings.TrimSuffix(filepath.Base(path), ".json"), run["samples"], run["attempts"], run["complete"], run["sampleFailed"], run["latestComplete"], metric(run["durationSeconds"]), run["peakMemoryBytes"])})
	}
	slices.SortFunc(entries, func(a, b entry) int { return cmp.Compare(a.started, b.started) })
	lines := make([]string, len(entries))
	for i, entry := range entries {
		lines[i] = entry.line
	}
	return strings.Join(lines, "\n")
}

const sharedLeasePlugin = `{"schemaVersion":1,"name":"devices","lanes":[{"name":"shared","concurrency":1,"reservation":{"memoryMiB":65536}}]}`

// A lease whose lane shares the limit is part of the floor: the daemon grants it
// as in fixed mode, with no controller, under critical pressure with the brake
// engaged, and even when its reservation exceeds the machine.
func TestRealDaemonFloorGrantsALeaseWithoutTheControllerAndUnderPressure(t *testing.T) {
	owner := strconv.Itoa(os.Getpid())
	t.Run("controller down", func(t *testing.T) {
		f := daemonAcceptance(t)
		f.writePlugin("devices", sharedLeasePlugin)
		f.reloadPlugins()
		controller := startAcceptanceController(t, f, "normal")
		acceptanceAdaptive(t, f)
		controller.close()
		if code, lease := f.lane("acquire", "shared", "--owner-pid", owner, "--timeout", "10"); code != 0 || lease["state"] != "held" {
			t.Fatalf("a lease inside the floor waited for the controller: %d %v", code, lease)
		}
	})
	t.Run("critical pressure", func(t *testing.T) {
		f := daemonAcceptance(t)
		f.writePlugin("devices", sharedLeasePlugin)
		f.reloadPlugins()
		startAcceptanceControllerWithBrake(t, f, "critical", true)
		acceptanceAdaptive(t, f)
		if code, lease := f.lane("acquire", "shared", "--owner-pid", owner, "--timeout", "10"); code != 0 || lease["state"] != "held" {
			t.Fatalf("a lease inside the floor waited for pressure: %d %v", code, lease)
		}
	})
}

// With the floor full, the controller does not start a limit-sharing lease: it
// waits for a slot however much headroom there is.
func TestRealDaemonControllerNeverStartsALeaseAboveTheLimit(t *testing.T) {
	f := daemonAcceptance(t)
	f.writePlugin("devices", `{"schemaVersion":1,"name":"devices","lanes":[{"name":"shared","concurrency":1}]}`)
	f.reloadPlugins()
	startAcceptanceController(t, f, "normal")
	acceptanceAdaptive(t, f)
	prefix, release := filepath.Join(f.root, "lease.started"), filepath.Join(f.root, "lease.release")
	holder := f.launch(acceptanceSharedCommand(prefix, release)...)
	acceptanceWaitStartedCount(t, prefix, 1)
	owner := strconv.Itoa(os.Getpid())
	code, queued := f.lane("acquire", "shared", "--owner-pid", owner, "--timeout", "2")
	if code != laneExitTimedOut {
		t.Fatalf("a lease started above the limit: %d %v", code, queued)
	}
	acceptanceRelease(t, release)
	holder.wait(t, 0)
	if code, granted := f.lane("wait", strconv.Itoa(mustInteger(queued["id"])), "--timeout", "10"); code != 0 || granted["state"] != "held" {
		t.Fatalf("the lease did not take the freed slot: %d %v", code, granted)
	}
}
