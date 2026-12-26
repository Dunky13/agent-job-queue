package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/census"
)

const MaxSampleInterval = 10.0
const maxClockDrift = 1.0

type ResourceBackend interface {
	HostCounters() (Object, error)
	Members(int) ([]Object, error)
	Process(int, int) (Object, error)
}

// ProcessLister is implemented by a backend whose Members reads one table of
// every process. Groups reads that table twice for all its groups, so the cost
// of a tick does not grow with the number of running jobs.
type ProcessLister interface {
	Listing() (func(pgid int) []Object, error)
}
type clockPair [2]float64
type resourceGroup struct {
	previous         *clockPair
	attempts         int
	processes        map[string]Object
	cpu, read, write uint64
}
type ResourceSampler struct {
	backend          ResourceBackend
	diskPath         string
	clock, wallClock func() float64
	hostPrevious     Object
	hostTime         *clockPair
	groups           map[int]*resourceGroup
	hostAt           clockPair
	mu               sync.Mutex // guards the lazily made backend
}

// Memory reads the host's available memory and pressure now. It does not touch
// what Host keeps between samples (the rate baseline), so it can be read between
// them. A backend reads these with the rest of its counters, which are a few
// system calls (no process listing).
func (s *ResourceSampler) Memory() (available any, pressure string, err error) {
	reader, e := s.reader()
	if e != nil {
		return nil, "", e
	}
	raw, e := reader.HostCounters()
	if e != nil {
		return nil, "", e
	}
	pressure, _ = raw["memoryPressure"].(string)
	if _, ok := metricUint(raw["availableMemoryBytes"]); !ok || pressure == "" {
		return nil, "", fmt.Errorf("Host memory counters are invalid")
	}
	return raw["availableMemoryBytes"], pressure, nil
}

// HostClock is the steady and wall time of the last successful Host sample.
func (s *ResourceSampler) HostClock() clockPair { return s.hostAt }

// clocksSkipped says the wall clock advanced more than the steady one between
// two samples, as it does across a sleep or a forward step of the clock. Go's
// steady clock stops while the machine sleeps on macOS (mach_absolute_time) and
// Linux (CLOCK_MONOTONIC), so there a sleep of any length reads as skipped. On
// Windows it counts sleep, so a sleep is not skipped; the gap between samples
// (brakeMaxSampleGap) still restarts the brake after one of 10 s or more, and a
// shorter sleep goes unnoticed, as it did on the wall clock. A step of the wall
// clock backwards is not skipped on any of them.
func clocksSkipped(previous, current clockPair) bool {
	return (current[1]-previous[1])-(current[0]-previous[0]) > maxClockDrift
}

var monitorEpoch = time.Now()

func NewResourceSampler(path string, backend ResourceBackend) *ResourceSampler {
	return &ResourceSampler{backend: backend, diskPath: path, clock: func() float64 { return time.Since(monitorEpoch).Seconds() }, wallClock: resourceNow, groups: map[int]*resourceGroup{}}
}
func resourceNow() float64 { return float64(time.Now().UnixNano()) / 1e9 }
func (s *ResourceSampler) reader() (ResourceBackend, error) {
	// Host and Group run on different goroutines when the controller samples the host on its own schedule.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.backend == nil {
		b, e := newPlatformResourceBackend(s.diskPath)
		if e != nil {
			return nil, e
		}
		s.backend = b
	}
	return s.backend, nil
}
func sampleInterval(a, b clockPair, collection bool) (float64, bool) {
	for _, v := range []float64{a[0], a[1], b[0], b[1]} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
	}
	elapsed, wall := b[0]-a[0], b[1]-a[1]
	return elapsed, elapsed >= 0 && elapsed <= MaxSampleInterval && wall >= 0 && wall <= MaxSampleInterval && (collection || (elapsed != 0 && wall != 0)) && math.Abs(elapsed-wall) <= maxClockDrift
}
func metricUint(v any) (uint64, bool) {
	switch x := v.(type) {
	case uint64:
		return x, true
	case uint32:
		return uint64(x), true
	case int:
		if x >= 0 {
			return uint64(x), true
		}
	case int64:
		if x >= 0 {
			return uint64(x), true
		}
	case float64:
		if x >= 0 && x < 18446744073709551616 && x == math.Trunc(x) {
			return uint64(x), true
		}
	}
	if n, ok := integer(v); ok && n >= 0 {
		return uint64(n), true
	}
	return 0, false
}
func metric(v any) float64 { n, _ := number(v); return n }
func counterDelta(current, previous uint64, bits int) (uint64, bool) {
	if current >= previous {
		return current - previous, true
	}
	if bits > 0 && bits < 64 {
		limit := uint64(1) << bits
		if float64(previous) >= float64(limit)*.9 && float64(current) < float64(limit)*.1 {
			return limit - previous + current, true
		}
	}
	return 0, false
}
func (s *ResourceSampler) Host() (Object, error) {
	reader, e := s.reader()
	if e != nil {
		return nil, e
	}
	started := clockPair{s.clock(), s.wallClock()}
	raw, e := reader.HostCounters()
	if e != nil {
		return nil, e
	}
	current := clockPair{s.clock(), s.wallClock()}
	s.hostAt = current
	_, valid := sampleInterval(started, current, true)
	previous, oldTime := s.hostPrevious, s.hostTime
	s.hostPrevious = nil
	s.hostTime = nil
	if valid {
		s.hostPrevious = raw
		s.hostTime = &current
	}
	complete := false
	busy := metric(raw["cpuCores"])
	swapIn, swapOut := 0.0, 0.0
	if oldTime != nil && valid && text(raw["machine"]) == text(previous["machine"]) {
		if elapsed, ok := sampleInterval(*oldTime, current, false); ok {
			nowTicks, oldTicks := list(raw["cpuTicks"]), list(previous["cpuTicks"])
			deltas := make([]uint64, 4)
			good := len(nowTicks) == 4 && len(oldTicks) == 4
			if good {
				for i := range deltas {
					a, aok := metricUint(nowTicks[i])
					b, bok := metricUint(oldTicks[i])
					delta, ok := counterDelta(a, b, 32)
					if !aok || !bok || !ok {
						good = false
					}
					deltas[i] = delta
				}
			}
			a, aok := metricUint(raw["swapInBytes"])
			b, bok := metricUint(previous["swapInBytes"])
			inDelta, inOK := counterDelta(a, b, 0)
			good = good && aok && bok && inOK
			a, aok = metricUint(raw["swapOutBytes"])
			b, bok = metricUint(previous["swapOutBytes"])
			outDelta, outOK := counterDelta(a, b, 0)
			good = good && aok && bok && outOK
			total := deltas[0] + deltas[1] + deltas[2] + deltas[3]
			if good && total > 0 {
				busy = metric(raw["cpuCores"]) * float64(total-deltas[2]) / float64(total)
				swapIn = float64(inDelta) / elapsed
				swapOut = float64(outDelta) / elapsed
				complete = true
			}
		}
	}
	result := Object{}
	for k, v := range raw {
		if k != "cpuTicks" && k != "swapInBytes" && k != "swapOutBytes" {
			result[k] = v
		}
	}
	result["sampledAt"] = current[1]
	result["cpuBusyCores"] = busy
	result["swapInBytesPerSecond"] = swapIn
	result["swapOutBytesPerSecond"] = swapOut
	result["complete"] = complete
	return result, nil
}
func (s *ResourceSampler) ForgetGroup(pgid int) {
	delete(s.groups, pgid)
	// A backend that holds handles for a group (Windows) lets them go with it.
	if forgetter, ok := s.backend.(interface{ ForgetGroup(int) }); ok {
		forgetter.ForgetGroup(pgid)
	}
}
func memberKey(member Object) string {
	return fmt.Sprintf("%v\x00%s", member["pid"], census.NormalizeBirth(text(member["birth"])))
}
func memberSet(members []Object) map[string]bool {
	result := map[string]bool{}
	for _, m := range members {
		result[memberKey(m)] = true
	}
	return result
}
func intersect(a, b map[string]bool) bool {
	for key := range a {
		if b[key] {
			return true
		}
	}
	return false
}

// errResourceProcessExited reports a process that ended before its counters were read.
var errResourceProcessExited = errors.New("A process exited during resource sampling")

type groupRequest struct {
	pgid     int
	expected []Object
}
type groupResult struct {
	value Object
	err   error
}
type reading struct{ member, usage Object }

// groupRead is a group whose processes have been read and which waits for the
// read of its members after sampling.
type groupRead struct {
	pgid               int
	ownership          map[string]bool
	identities, exited map[string]bool
	sampled            []reading
	state              *resourceGroup
	baseline, complete bool
	started            clockPair
}

// Group samples one process group. See Groups.
func (s *ResourceSampler) Group(pgid int, expected []Object) (Object, error) {
	result := s.Groups([]groupRequest{{pgid, expected}})[0]
	return result.value, result.err
}

// Groups samples several process groups. A backend that lists every process
// (ProcessLister) is asked once before any group is read and once after the last
// is, so the cost of the listings does not grow with the number of groups and
// the read after sampling still checks every group against a fresh table. Other
// backends are asked for each group's members before and after its read.
func (s *ResourceSampler) Groups(requests []groupRequest) []groupResult {
	results := make([]groupResult, len(requests))
	reader, e := s.reader()
	if e != nil {
		for i := range results {
			results[i].err = e
		}
		return results
	}
	lister, listing := reader.(ProcessLister)
	before := reader.Members
	if listing {
		before = sharedTable(lister)
	}
	reads := make([]*groupRead, len(requests))
	for i, request := range requests {
		reads[i], results[i].err = s.readGroup(reader, before, request)
		if !listing && results[i].err == nil {
			results[i].value, results[i].err = s.finishGroup(reads[i], reader.Members)
		}
	}
	if listing {
		after := sharedTable(lister)
		for i, read := range reads {
			if results[i].err == nil {
				results[i].value, results[i].err = s.finishGroup(read, after)
			}
		}
	}
	return results
}

// sharedTable reads the process table when first asked and answers every group from it,
// a failure included.
func sharedTable(lister ProcessLister) func(int) ([]Object, error) {
	var members func(int) []Object
	var failure error
	taken := false
	return func(pgid int) ([]Object, error) {
		if !taken {
			members, failure = lister.Listing()
			taken = true
		}
		if failure != nil {
			return nil, failure
		}
		return members(pgid), nil
	}
}

func (s *ResourceSampler) readGroup(reader ResourceBackend, listMembers func(int) ([]Object, error), request groupRequest) (*groupRead, error) {
	pgid, expected := request.pgid, request.expected
	if pgid <= 1 || pgid > math.MaxInt32 {
		return nil, fmt.Errorf("Invalid resource process group")
	}
	var ownership map[string]bool
	if expected != nil {
		if len(expected) == 0 {
			return nil, fmt.Errorf("Resource group ownership identities are required")
		}
		for _, m := range expected {
			pid, ok := schedulingInteger(m["pid"])
			birth, isString := m["birth"].(string)
			if !ok || pid <= 0 || !isString || strings.TrimSpace(birth) == "" {
				return nil, fmt.Errorf("Resource group ownership identities are invalid")
			}
		}
		ownership = memberSet(expected)
	}
	started := clockPair{s.clock(), s.wallClock()}
	members, e := listMembers(pgid)
	if e != nil {
		return nil, e
	}
	identities := memberSet(members)
	if ownership != nil && !intersect(identities, ownership) {
		return nil, fmt.Errorf("Resource group ownership cannot be verified")
	}
	state := s.groups[pgid]
	if state == nil {
		state = &resourceGroup{processes: map[string]Object{}}
		s.groups[pgid] = state
	}
	baseline := state.attempts == 0
	state.attempts++
	read := &groupRead{pgid: pgid, ownership: ownership, identities: identities, exited: map[string]bool{}, state: state, baseline: baseline, complete: true, started: started}
	for _, member := range members {
		pid, _ := integer(member["pid"])
		usage, e := reader.Process(pid, pgid)
		if errors.Is(e, errResourceProcessExited) {
			read.exited[memberKey(member)] = true
			continue
		}
		if e != nil {
			continue
		}
		valid := true
		for _, key := range []string{"start", "memoryBytes", "cpuNanoseconds", "readBytes", "writeBytes"} {
			v, ok := metricUint(usage[key])
			valid = valid && ok && (key != "start" || v > 0)
		}
		if !valid {
			read.complete = false
			continue
		}
		read.sampled = append(read.sampled, reading{member, usage})
	}
	return read, nil
}

func (s *ResourceSampler) finishGroup(read *groupRead, listMembers func(int) ([]Object, error)) (Object, error) {
	state, ownership, complete, baseline := read.state, read.ownership, read.complete, read.baseline
	membersAfter, e := listMembers(read.pgid)
	if e != nil {
		return nil, e
	}
	after := memberSet(membersAfter)
	if ownership != nil && !intersect(after, ownership) {
		return nil, fmt.Errorf("Resource group ownership changed during sampling")
	}
	// Workers come and go during normal work. A sample is complete when it read
	// every process that lasted through it: an exited worker has released its
	// footprint, and a new one is read in full by the next sample.
	lasting := 0
	for key := range read.identities {
		if after[key] && !read.exited[key] {
			lasting++
		}
	}
	beforeCPU := state.cpu
	memory := uint64(0)
	count := 0
	for _, sample := range read.sampled {
		if !after[memberKey(sample.member)] {
			continue
		}
		identity := fmt.Sprintf("%s\x00%v", memberKey(sample.member), sample.usage["start"])
		old := state.processes[identity]
		if old == nil && len(state.processes) >= 32768 {
			return nil, fmt.Errorf("Resource process identity history reached its safe limit")
		}
		for _, counter := range []struct {
			key    string
			target *uint64
		}{{"cpuNanoseconds", &state.cpu}, {"readBytes", &state.read}, {"writeBytes", &state.write}} {
			value, _ := metricUint(sample.usage[counter.key])
			delta, ok := value, true
			if old != nil {
				prior, _ := metricUint(old[counter.key])
				delta, ok = counterDelta(value, prior, 0)
			}
			if !ok {
				complete = false
			} else {
				*counter.target += delta
			}
		}
		state.processes[identity] = sample.usage
		mem, _ := metricUint(sample.usage["memoryBytes"])
		memory += mem
		count++
	}
	current := clockPair{s.clock(), s.wallClock()}
	_, collectionValid := sampleInterval(read.started, current, true)
	elapsed, intervalValid := 0.0, false
	if state.previous != nil && collectionValid {
		elapsed, intervalValid = sampleInterval(*state.previous, current, false)
	}
	state.previous = nil
	if collectionValid {
		state.previous = &current
	}
	cores := 0.0
	if intervalValid {
		cores = float64(state.cpu-beforeCPU) / 1e9 / elapsed
	}
	return Object{"memoryBytes": memory, "cpuSeconds": float64(state.cpu) / 1e9, "cpuCores": cores, "processCount": count, "complete": complete && count == lasting && count > 0 && intervalValid, "intervalValid": intervalValid, "baseline": baseline && complete && count == lasting && count > 0 && collectionValid, "readBytes": state.read, "writeBytes": state.write}, nil
}

// psOutput runs ps with a bounded runtime and output and a fixed environment.
func psOutput(arguments ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "/bin/ps", arguments...)
	command.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
	command.WaitDelay = time.Second
	// Its own group, so a group SIGINT (a job's cancel) cannot kill the listing.
	ownProcessGroup(command)
	output := &boundedOutput{limit: 8 * 1024 * 1024}
	command.Stdout = output
	command.Stderr = io.Discard
	if e := command.Run(); e != nil || output.exceeded {
		return "", fmt.Errorf("The process listing is unavailable")
	}
	return output.String(), nil
}

var resourceCensusWording = census.Wording{
	Truncated:  "Process resource identity listing is invalid",
	Invalid:    "Process resource identity listing is invalid",
	Ambiguous:  "Process resource identity listing is inconsistent",
	Incomplete: "Process resource identity listing is incomplete",
	Unreadable: "Process resource identities are unavailable",
}

func parseResourceProcessTable(output string, observer census.Observer) (census.Table, error) {
	table, err := census.Parse(output, observer)
	if err != nil {
		return nil, resourceCensusWording.Of(err)
	}
	return table, nil
}
func parseResourceProcessListing(output string, pgid int, observer census.Observer) ([]Object, error) {
	table, err := parseResourceProcessTable(output, observer)
	if err != nil {
		return nil, err
	}
	return groupMemberObjects(table, pgid), nil
}
