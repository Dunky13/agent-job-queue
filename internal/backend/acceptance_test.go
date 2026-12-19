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
	"syscall"
	"testing"
	"time"
)

type daemonFixture struct {
	t           *testing.T
	root        string
	gate        *Gate
	environment []string
	daemon      *exec.Cmd
	executable  string // the image every daemon and command starts
	log         *os.File
	clients     []*queueClient
}

// lockedBuffer lets a test read a client's output while the process still writes.
type lockedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}
func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

type queueClient struct {
	command     *exec.Cmd
	out, errors lockedBuffer
	done        chan error
}

// stderrHas waits until the client's stderr contains text, which proves the
// client reached the state that prints it.
func (c *queueClient) stderrHas(t *testing.T, text string) {
	t.Helper()
	fixtureUntil(t, 10*time.Second, func() bool { return strings.Contains(c.errors.String(), text) })
}

// stillRunning fails the test if the client has already ended.
func (c *queueClient) stillRunning(t *testing.T) {
	t.Helper()
	select {
	case err := <-c.done:
		t.Fatalf("caller ended while it had to stay: %v out=%q err=%q", err, c.out.String(), c.errors.String())
	default:
	}
}

func fixtureUntil(t *testing.T, timeout time.Duration, predicate func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if predicate() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("isolated queue condition did not become true before deadline")
}

// untilClientRuns waits like fixtureUntil, but a client that ends first fails the
// test at once with what the job and its worker logged, instead of a bare deadline.
func (f *daemonFixture) untilClientRuns(c *queueClient, timeout time.Duration, predicate func() bool) {
	f.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if predicate() {
			return
		}
		select {
		case err := <-c.done:
			f.t.Fatalf("caller ended before the condition held: %v out=%q err=%q", err, tail([]byte(c.out.String()), 2000), tail([]byte(c.errors.String()), 2000))
		case <-time.After(10 * time.Millisecond):
		}
	}
	f.t.Fatalf("isolated queue condition did not become true before deadline; out=%q err=%q", tail([]byte(c.out.String()), 2000), tail([]byte(c.errors.String()), 2000))
}

// tail keeps the end of a log: its last lines are what ended the run.
func tail(body []byte, limit int) string {
	return string(body[max(0, len(body)-limit):])
}

// jobLogs is what every job's worker wrote, including its own start failures.
func (f *daemonFixture) jobLogs() string {
	var all strings.Builder
	paths, err := filepath.Glob(filepath.Join(f.gate.State, "logs", "*.log"))
	if err != nil {
		all.WriteString("glob job logs: " + err.Error() + "\n")
	}
	for _, path := range paths {
		body, err := os.ReadFile(path)
		if err != nil {
			all.WriteString(filepath.Base(path) + ": " + err.Error() + "\n")
			continue
		}
		all.WriteString(filepath.Base(path) + ": " + tail(body, 4000) + "\n")
	}
	return all.String()
}

// freezeForDiagnosis runs when a test has already failed. It records the process
// table and the jobs' phases, SIGQUITs the daemon and any live client so their
// goroutine stacks show the stuck state in daemon.log and client stderr, waits for
// those dumps, then kills the groups started by the daemon or a client, plus
// recorded worker groups whose identity still verifies, whichever daemon started
// them: the later cleanup could no longer cancel them through the stopped daemon.
func (f *daemonFixture) freezeForDiagnosis() string {
	var report strings.Builder
	listing, err := exec.Command("/bin/ps", "-axo", "pid,ppid,pgid,stat,etime,command").CombinedOutput()
	if err != nil {
		report.WriteString("ps: " + err.Error() + "\n")
	}
	report.WriteString("processes of the daemon and the clients:\n")
	// Every group a daemon or client started, claimed or not: a worker the daemon
	// launched but that has not claimed its row has no recorded group yet.
	var groups []int
	for _, row := range f.fixtureRows(string(listing)) {
		report.WriteString(row.line + "\n")
		if row.pgid > 1 && row.pgid != processGroup() {
			groups = append(groups, row.pgid)
		}
	}
	if store, err := openQueueStore(f.gate.State, false); err != nil {
		report.WriteString("store: " + err.Error() + "\n")
	} else {
		jobs, err := store.unfinishedJobs()
		if err != nil {
			report.WriteString("unfinished jobs: " + err.Error() + "\n")
		}
		for _, j := range jobs {
			name, _, _ := TaskStatus(j.task)
			report.WriteString("row " + strconv.Itoa(j.id) + ": " + j.phase + ", " + name + "\n")
			// Workers of an earlier daemon were reparented; the record's identity says
			// the group is still the one the row named before anything is killed.
			if owned, err := VerifyGroupIdentity(j.worker); err == nil && owned {
				pgid, _ := integer(j.worker["pgid"])
				groups = append(groups, pgid)
			}
		}
		store.close()
	}
	_ = f.daemon.Process.Signal(syscall.SIGQUIT)
	for _, client := range f.clients {
		select {
		case <-client.done:
		default:
			_ = client.command.Process.Signal(syscall.SIGQUIT)
		}
	}
	// A dump is complete when its process has exited; a zombie counts as exited.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state, _ := exec.Command("/bin/ps", "-o", "stat=", "-p", strconv.Itoa(f.daemon.Process.Pid)).Output()
		if s := strings.TrimSpace(string(state)); s == "" || strings.HasPrefix(s, "Z") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, client := range f.clients {
		select {
		case <-client.done:
		case <-time.After(max(0, time.Until(deadline))):
		}
	}
	for _, pgid := range groups {
		_ = signalProcessGroup(pgid, syscall.SIGKILL)
	}
	return report.String()
}

type psRow struct {
	pid, ppid, pgid int
	line            string
}

// fixtureRows keeps the listing rows descended from the daemon or a client.
func (f *daemonFixture) fixtureRows(listing string) []psRow {
	parent := map[int]int{}
	rows := map[int]psRow{}
	for _, line := range strings.Split(listing, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, _ := strconv.Atoi(fields[0])
		ppid, _ := strconv.Atoi(fields[1])
		pgid, _ := strconv.Atoi(fields[2])
		parent[pid], rows[pid] = ppid, psRow{pid, ppid, pgid, line}
	}
	roots := map[int]bool{f.daemon.Process.Pid: true}
	for _, client := range f.clients {
		roots[client.command.Process.Pid] = true
	}
	var kept []psRow
	for pid, row := range rows {
		for at, hops := pid, 0; at > 1 && hops < 64; at, hops = parent[at], hops+1 {
			if roots[at] {
				kept = append(kept, row)
				break
			}
		}
	}
	return kept
}

func daemonAcceptance(t *testing.T) *daemonFixture {
	t.Helper()
	return daemonAcceptanceImage(t, nil)
}

// daemonAcceptanceImage is daemonAcceptance running the executable that install
// puts under root; nil means this test binary.
func daemonAcceptanceImage(t *testing.T, install func(root string) string) *daemonFixture {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "queue-go-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	g := testGate(t)
	g.State = filepath.Join(root, "state")
	g.Config = filepath.Join(root, "config.yml")
	g.Slot = filepath.Join(root, "slot")
	g.Jobs = filepath.Join(g.State, "jobs")
	g.Receipts = filepath.Join(g.State, "receipts")
	g.Metadata = filepath.Join(g.State, "metadata")
	g.Cancelled = filepath.Join(g.State, "cancelled")
	if err = g.Prepare(); err != nil {
		t.Fatal(err)
	}
	environment := map[string]string{}
	for key, value := range envMap() {
		if !strings.HasPrefix(key, "AGENT_HEAVY_") && !strings.HasPrefix(key, "PUEUE_") {
			environment[key] = value
		}
	}
	environment["AGENT_HEAVY_CONFIG"] = g.Config
	environment["AGENT_HEAVY_STATE"] = g.State
	environment["AGENT_HEAVY_LEGACY_SLOT"] = g.Slot
	environment["PATH"] = environment["PATH"] + ":" + ToolPath
	g.ControlEnv = environment
	var executable string
	if install != nil {
		executable = install(root)
	} else if executable, err = os.Executable(); err != nil {
		t.Fatal(err)
	}
	log, err := os.Create(filepath.Join(root, "daemon.log"))
	if err != nil {
		t.Fatal(err)
	}
	daemon := exec.Command(executable, "daemon")
	daemon.Env = envList(environment)
	daemon.Stdout = log
	daemon.Stderr = log
	ownProcessGroup(daemon)
	if err = daemon.Start(); err != nil {
		t.Fatal(err)
	}
	f := &daemonFixture{t: t, root: root, gate: g, environment: envList(environment), daemon: daemon, executable: executable, log: log}
	t.Cleanup(func() {
		var frozen string
		if t.Failed() {
			frozen = f.freezeForDiagnosis()
		}
		snapshot, _ := g.Snapshot()
		for key, raw := range obj(snapshot["tasks"]) {
			id, _ := strconv.Atoi(key)
			name, _, _ := TaskStatus(obj(raw))
			if name != "Done" {
				_ = Cancel(g, id)
			}
		}
		for _, client := range f.clients {
			select {
			case <-client.done:
			case <-time.After(15 * time.Second):
				_ = client.command.Process.Kill()
				<-client.done
			}
		}
		receipts, _ := os.ReadDir(g.Receipts)
		for _, entry := range receipts {
			if id, err := strconv.Atoi(strings.TrimSuffix(entry.Name(), ".json")); err == nil {
				_ = Cleanup(g, id)
			}
		}
		_ = f.daemon.Process.Signal(syscall.SIGTERM)
		ended := make(chan error, 1)
		go func() { ended <- f.daemon.Wait() }()
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			f.daemon.Process.Kill()
			<-ended
		}
		log.Close()
		if t.Failed() {
			body, err := os.ReadFile(filepath.Join(root, "daemon.log"))
			if err != nil {
				t.Logf("daemon.log: %v", err)
			}
			t.Logf("failure state:\n%s", frozen)
			// Its start, then the goroutine dump from the SIGQUIT onward.
			if at := bytes.LastIndex(body, []byte("SIGQUIT:")); at >= 0 {
				t.Logf("private daemon output before the dump: %s", tail(body[:at], 4000))
				t.Logf("private daemon goroutines: %.60000s", body[at:])
			} else {
				t.Logf("private daemon output (tail): %s", tail(body, 20000))
			}
			t.Logf("job logs:\n%s", f.jobLogs())
			for i, client := range f.clients {
				t.Logf("client %d: out=%s err=%s", i, tail([]byte(client.out.String()), 4000), tail([]byte(client.errors.String()), 8000))
			}
		}
	})
	fixtureUntil(t, 8*time.Second, func() bool { _, err := g.Snapshot(); return err == nil })
	if _, err = g.QueueControl("limit", Object{"limit": 1}); err != nil {
		t.Fatal(err)
	}
	return f
}
func (f *daemonFixture) launch(args ...string) *queueClient {
	f.t.Helper()
	return f.cli(append([]string{"run", "--"}, args...)...)
}

// cli starts the test binary as the agent-heavy command line with exactly args.
func (f *daemonFixture) cli(args ...string) *queueClient {
	f.t.Helper()
	return f.cliWithStdin(nil, args...)
}

// cliWithStdin is cli with a pipe the test controls as the command's stdin.
func (f *daemonFixture) cliWithStdin(stdin *os.File, args ...string) *queueClient {
	f.t.Helper()
	client := &queueClient{done: make(chan error, 1)}
	client.command = exec.Command(f.executable, args...)
	var err error
	client.command.Env = f.environment
	client.command.Dir = f.root
	if stdin != nil {
		client.command.Stdin = stdin
	}
	client.command.Stdout = &client.out
	client.command.Stderr = &client.errors
	ownProcessGroup(client.command)
	if err = client.command.Start(); err != nil {
		f.t.Fatal(err)
	}
	go func() { client.done <- client.command.Wait(); close(client.done) }()
	f.clients = append(f.clients, client)
	return client
}
func (c *queueClient) wait(t *testing.T, expected int) string {
	t.Helper()
	select {
	case err := <-c.done:
		code := 0
		if err != nil {
			if exit, ok := err.(*exec.ExitError); ok {
				code = exit.ExitCode()
			} else {
				t.Fatal(err)
			}
		}
		if code != expected {
			t.Fatalf("exit=%d want=%d; output=%q errors=%q", code, expected, c.out.String(), c.errors.String())
		}
		return c.out.String()
	case <-time.After(20 * time.Second):
		t.Fatalf("private queue client did not finish; output=%q errors=%q", c.out.String(), c.errors.String())
		return ""
	}
}

// waitSerial waits for clients that a serialized queue finishes one after another,
// each with exit status expected. The budget is for the queue to make progress, not
// for the whole chain: it starts again whenever a client finishes, so a slow runner
// passes and a queue that stops fails. after makes a fresh stall timer per step.
func waitSerial(clients []*queueClient, expected int, after func() <-chan time.Time) error {
	type result struct {
		index int
		err   error
	}
	finished := make(chan result, len(clients))
	for i, c := range clients {
		go func() { finished <- result{i, <-c.done} }()
	}
	for range clients {
		select {
		case r := <-finished:
			code := 0
			if r.err != nil {
				exit, ok := r.err.(*exec.ExitError)
				if !ok {
					return r.err
				}
				code = exit.ExitCode()
			}
			if c := clients[r.index]; code != expected {
				return fmt.Errorf("client %d exit=%d want=%d; output=%q errors=%q", r.index, code, expected, c.out.String(), c.errors.String())
			}
		case <-after():
			return errors.New("the queue finished no client for the whole stall budget")
		}
	}
	return nil
}

func TestConcurrentSubmittersAreWaitedForByProgress(t *testing.T) {
	clients := func() []*queueClient {
		return []*queueClient{{done: make(chan error, 1)}, {done: make(chan error, 1)}, {done: make(chan error, 1)}}
	}
	// next is the stall timer waitSerial started for its current step.
	timers := make(chan chan time.Time, 16)
	after := func() <-chan time.Time {
		timer := make(chan time.Time, 1)
		timers <- timer
		return timer
	}
	next := func(t *testing.T) chan time.Time {
		t.Helper()
		select {
		case timer := <-timers:
			return timer
		case <-time.After(2 * time.Second):
			t.Fatal("waitSerial did not start a stall timer for this step")
			return nil
		}
	}
	t.Run("a slow queue that keeps finishing clients passes", func(t *testing.T) {
		cs := clients()
		result := make(chan error, 1)
		go func() { result <- waitSerial(cs, 0, after) }()
		var stale chan time.Time
		for _, c := range cs {
			timer := next(t)
			if stale != nil {
				stale <- time.Now() // an earlier step's timer fires late: the chain's length is not a budget
			}
			c.done <- nil
			stale = timer
		}
		if err := <-result; err != nil {
			t.Fatalf("a queue that kept making progress failed: %v", err)
		}
	})
	t.Run("a queue that stops fails", func(t *testing.T) {
		cs := clients()
		result := make(chan error, 1)
		go func() { result <- waitSerial(cs, 0, after) }()
		next(t)
		cs[0].done <- nil
		next(t) <- time.Now()
		if err := <-result; err == nil {
			t.Fatal("a stalled queue passed")
		}
	})
	t.Run("a wrong exit status fails", func(t *testing.T) {
		cs := clients()
		failed := exec.Command("/bin/sh", "-c", "exit 91").Run()
		cs[0].done <- failed
		if err := waitSerial(cs[:1], 0, after); err == nil || !strings.Contains(err.Error(), "exit=91") {
			t.Fatalf("exit 91 was not reported: %v", err)
		}
	})
}

func (f *daemonFixture) taskIDs() []int {
	f.t.Helper()
	snapshot, err := f.gate.Snapshot()
	if err != nil {
		f.t.Fatal(err)
	}
	ids := []int{}
	for key := range obj(snapshot["tasks"]) {
		id, _ := strconv.Atoi(key)
		ids = append(ids, id)
	}
	return ids
}
func (f *daemonFixture) waitJobs(n int) {
	f.t.Helper()
	fixtureUntil(f.t, 8*time.Second, func() bool { snapshot, err := f.gate.Snapshot(); return err == nil && len(obj(snapshot["tasks"])) == n })
}

func TestRealDaemonLiteralArgumentsEnvironmentAndExit(t *testing.T) {
	f := daemonAcceptance(t)
	f.environment = append(f.environment, "QUEUE_LITERAL=private-value", "GOMAXPROCS=1", "GOMEMLIMIT=256MiB", "GOGC=75")
	client := f.launch("/bin/sh", "-c", "printf '%s\\n' \"$PWD\" \"$QUEUE_LITERAL\" \"$1\" \"$GOMAXPROCS,$GOMEMLIMIT,$GOGC\"; exit 7", "fixture", "literal $HOME `id`; space")
	expected := f.root + "\nprivate-value\nliteral $HOME `id`; space\n1,256MiB,75\n"
	if output := client.wait(t, 7); output != expected {
		t.Fatalf("literal forwarding: %q", output)
	}
	fixtureUntil(t, 4*time.Second, func() bool { _, err := os.Stat(f.gate.Slot); return os.IsNotExist(err) })
}

func TestRealDaemonPreservesPATHResolvedArgvZero(t *testing.T) {
	f := daemonAcceptance(t)
	client := f.launch("sh", "-c", "printf '%s' \"$0\"")
	if output := client.wait(t, 0); output != "sh" {
		t.Fatalf("argv[0] rewritten: %q", output)
	}
}
func TestRealDaemonConcurrentSubmittersRemainExclusive(t *testing.T) {
	f := daemonAcceptance(t)
	clients := []*queueClient{}
	for i := 0; i < 8; i++ {
		clients = append(clients, f.launch("/bin/sh", "-c", "mkdir active || exit 91; sleep 0.08; rmdir active"))
	}
	// The jobs run one at a time, so the last client waits for all the others: its
	// budget is progress, since a loaded runner can take seconds per job.
	if err := waitSerial(clients, 0, func() <-chan time.Time { return time.After(20 * time.Second) }); err != nil {
		t.Fatal(err)
	}
}
func TestRealDaemonLargeFinalOutputAndStdinEOF(t *testing.T) {
	f := daemonAcceptance(t)
	client := f.launch("/usr/bin/head", "-c", "150000", "/dev/zero")
	if output := client.wait(t, 0); len(output) != 150000 {
		t.Fatal("truncated final output", len(output))
	}
	client = f.launch("/bin/sh", "-c", "if read -r value; then echo unexpected; exit 90; else echo EOF; fi")
	if output := client.wait(t, 0); output != "EOF\n" {
		t.Fatal(output)
	}
}
func TestRealDaemonLegacyOwnerAndWaitingCancellation(t *testing.T) {
	f := daemonAcceptance(t)
	if err := os.Mkdir(f.gate.Slot, 0o700); err != nil {
		t.Fatal(err)
	}
	owner := filepath.Join(f.gate.Slot, "owner")
	if err := os.WriteFile(owner, []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := f.launch("/bin/sh", "-c", "echo ran > first-ran")
	second := f.launch("/bin/sh", "-c", "echo forbidden > second-ran")
	f.waitJobs(2)
	if err := second.command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	second.wait(t, 143)
	if _, err := os.Stat(filepath.Join(f.root, "first-ran")); !os.IsNotExist(err) {
		t.Fatal("ran before external owner released")
	}
	if _, err := os.Stat(filepath.Join(f.root, "second-ran")); !os.IsNotExist(err) {
		t.Fatal("cancelled waiter executed")
	}
	body, _ := os.ReadFile(owner)
	if string(body) != "external" {
		t.Fatal("changed external owner")
	}
	os.Remove(owner)
	os.Remove(f.gate.Slot)
	first.wait(t, 0)
}
func TestRealDaemonCallerDeathDoesNotReleaseWork(t *testing.T) {
	f := daemonAcceptance(t)
	client := f.launch("/bin/sh", "-c", "echo started > started; sleep 0.5; echo done > done")
	fixtureUntil(t, 8*time.Second, func() bool { _, err := os.Stat(filepath.Join(f.root, "started")); return err == nil })
	if err := client.command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-client.done
	if _, err := os.Stat(f.gate.Slot); err != nil {
		t.Fatal("caller death removed worker lease", err)
	}
	fixtureUntil(t, 8*time.Second, func() bool { _, err := os.Stat(filepath.Join(f.root, "done")); return err == nil })
	fixtureUntil(t, 8*time.Second, func() bool { _, err := os.Stat(f.gate.Slot); return os.IsNotExist(err) })
}
func TestRealDaemonCancellationRemovesDescendants(t *testing.T) {
	f := daemonAcceptance(t)
	client := f.launch("/bin/sh", "-c", "trap 'exit 130' INT HUP; sleep 60 & child=$!; echo $child > child; wait")
	var child int
	fixtureUntil(t, 8*time.Second, func() bool {
		body, err := os.ReadFile(filepath.Join(f.root, "child"))
		if err != nil {
			return false
		}
		child, _ = strconv.Atoi(strings.TrimSpace(string(body)))
		return child > 1
	})
	ids := f.taskIDs()
	if len(ids) != 1 {
		t.Fatal(ids)
	}
	if err := Cancel(f.gate, ids[0]); err != nil {
		t.Fatal(err)
	}
	client.wait(t, 130)
	fixtureUntil(t, 4*time.Second, func() bool {
		cmd := exec.Command("/bin/ps", "-o", "stat=", "-p", strconv.Itoa(child))
		out, _ := cmd.Output()
		state := strings.TrimSpace(string(out))
		return state == "" || strings.HasPrefix(state, "Z")
	})
}

// Cancel resends SIGINT until the job is done, so one can land after the command
// has ended. It must not kill the worker before it publishes the real status.
func TestRealDaemonWorkerSurvivesInterruptsWhilePublishing(t *testing.T) {
	f := daemonAcceptance(t)
	client := f.launch("/bin/sh", "-c", `trap '' INT; echo $PPID > worker; while [ ! -f go ]; do sleep .01; done; exit 7`)
	var worker int
	f.untilClientRuns(client, 8*time.Second, func() bool {
		body, err := os.ReadFile(filepath.Join(f.root, "worker"))
		if err != nil {
			return false
		}
		worker, _ = strconv.Atoi(strings.TrimSpace(string(body)))
		return worker > 1
	})
	go func() {
		// Stops at ESRCH, so it cannot reach a later process that reuses the pid.
		for signalProcess(worker, syscall.SIGINT) == nil {
			time.Sleep(100 * time.Microsecond)
		}
	}()
	if err := os.WriteFile(filepath.Join(f.root, "go"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	client.wait(t, 7)
}
func TestRealDaemonBackgroundChildCannotOutliveLease(t *testing.T) {
	f := daemonAcceptance(t)
	client := f.launch("/bin/sh", "-c", "sleep 60 & echo $! > background; echo final")
	if output := client.wait(t, 0); output != "final\n" {
		t.Fatal(output)
	}
	body, err := os.ReadFile(filepath.Join(f.root, "background"))
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(body)))
	cmd := exec.Command("/bin/ps", "-o", "stat=", "-p", strconv.Itoa(pid))
	out, _ := cmd.Output()
	state := strings.TrimSpace(string(out))
	if state != "" && !strings.HasPrefix(state, "Z") {
		t.Fatal("background child survived released lease", pid, state)
	}
}
func TestRealDaemonLimitAndStartOverrideIsolation(t *testing.T) {
	f := daemonAcceptance(t)
	first := f.launch("/bin/sh", "-c", "echo started > first; while [ ! -f release ]; do sleep 0.1; done")
	fixtureUntil(t, 8*time.Second, func() bool { _, err := os.Stat(filepath.Join(f.root, "first")); return err == nil })
	second := f.launch("/bin/sh", "-c", "trap 'exit 130' INT HUP; echo started > second; while [ ! -f release ]; do sleep 0.1; done")
	f.waitJobs(2)
	third := f.launch("/bin/sh", "-c", "echo started > third")
	f.waitJobs(3)
	var secondID, thirdID int
	snapshot, err := f.gate.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for key := range obj(snapshot["tasks"]) {
		id, _ := strconv.Atoi(key)
		if id > thirdID {
			thirdID = id
		}
	}
	for key := range obj(snapshot["tasks"]) {
		id, _ := strconv.Atoi(key)
		if id != thirdID && id > secondID {
			secondID = id
		}
	}
	if _, err = Reorder(f.gate, thirdID, "next", 0); err != nil {
		t.Fatal(err)
	}
	if err = StartJob(f.gate, secondID); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 8*time.Second, func() bool { _, err := os.Stat(filepath.Join(f.root, "second")); return err == nil })
	if err = Cancel(f.gate, secondID); err != nil {
		t.Fatal(err)
	}
	second.wait(t, 130)
	if _, err = os.Stat(filepath.Join(f.root, "third")); !os.IsNotExist(err) {
		t.Fatal("start override changed normal concurrency")
	}
	if err = SetLimit(f.gate, 2); err != nil {
		t.Fatal(err)
	}
	third.wait(t, 0)
	if err = SetLimit(f.gate, 1); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(f.root, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	first.wait(t, 0)
	store, err := openQueueStore(f.gate.State, false)
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	settings, err := store.settings()
	if limit, ok := integer(settings["parallel_tasks"]); err != nil || !ok || limit != 1 {
		t.Fatal("limit not persisted", settings, err)
	}
}

func TestRealDaemonLimitPreservesPausedJobAndQueue(t *testing.T) {
	f := daemonAcceptance(t)
	client := f.launch("/bin/sh", "-c", "echo started > paused; while [ ! -f release ]; do sleep 0.1; done")
	fixtureUntil(t, 8*time.Second, func() bool { _, err := os.Stat(filepath.Join(f.root, "paused")); return err == nil })
	ids := f.taskIDs()
	if len(ids) != 1 {
		t.Fatal(ids)
	}
	id := ids[0]
	if _, err := f.gate.QueueControl("pause-job", Object{"id": id}); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 5*time.Second, func() bool {
		task, err := f.gate.Task(id)
		if err != nil {
			return false
		}
		name, _, err := TaskStatus(task)
		return err == nil && name == "Paused"
	})
	if _, err := f.gate.QueueControl("pause", nil); err != nil {
		t.Fatal(err)
	}
	if err := SetLimit(f.gate, 2); err != nil {
		t.Fatal(err)
	}
	snapshot, err := f.gate.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if obj(obj(snapshot["groups"])["default"])["status"] != "Paused" {
		t.Fatal("limit resumed paused queue")
	}
	name, _, err := TaskStatus(obj(obj(snapshot["tasks"])[strconv.Itoa(id)]))
	if err != nil || name != "Paused" {
		t.Fatal("limit resumed paused job", err)
	}
	if _, err = f.gate.QueueControl("resume-job", Object{"id": id}); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(f.root, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	client.wait(t, 0)
}

func TestRealDaemonPausedQueuePassesCommandsThrough(t *testing.T) {
	f := daemonAcceptance(t)
	running := f.launch("/bin/sh", "-c", "echo started > started; while [ ! -e release ]; do sleep 0.05; done")
	fixtureUntil(t, 8*time.Second, func() bool { return f.fileExists("started") })
	queued := f.launch("/bin/sh", "-c", "echo $AGENT_HEAVY_ACTIVE > queued-ran; exit 3")
	f.waitJobs(2)
	runningID, queuedID := -1, -1
	for _, id := range f.taskIDs() {
		task, err := f.gate.Task(id)
		if name, _, e := TaskStatus(task); err == nil && e == nil && name == "Queued" {
			queuedID = id
		} else {
			runningID = id
		}
	}
	if queuedID < 0 || runningID < 0 {
		t.Fatal(f.taskIDs())
	}
	// A running queue keeps its queued jobs, even for a caller with the token.
	if _, err := f.gate.QueueControl("withdraw", Object{"id": queuedID, "token": text(mustTask(t, f.gate, queuedID)["token"])}); err == nil || !strings.Contains(err.Error(), "paused") {
		t.Fatal("a running queue let a job be withdrawn", err)
	}
	if _, err := f.gate.QueueControl("pause", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gate.QueueControl("withdraw", Object{"id": runningID, "token": text(mustTask(t, f.gate, runningID)["token"])}); err == nil {
		t.Fatal("a started job was withdrawn")
	}
	queued.wait(t, 3)
	if !f.fileExists("queued-ran") || !strings.Contains(queued.errors.String(), "was withdrawn, running this command outside the queue") {
		t.Fatalf("queued caller did not pass through: %q", queued.errors.String())
	}
	direct := f.launch("/bin/sh", "-c", "exit 5")
	direct.wait(t, 5)
	if !strings.Contains(direct.errors.String(), "the queue is paused; running this command outside the queue") || len(f.taskIDs()) != 2 {
		t.Fatalf("new caller did not pass through: %q %v", direct.errors.String(), f.taskIDs())
	}
	running.stillRunning(t)
	if _, err := f.gate.QueueControl("resume", nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	running.wait(t, 0)
}

func mustTask(t *testing.T, g *Gate, id int) Object {
	t.Helper()
	task, err := g.Task(id)
	if err != nil || task == nil {
		t.Fatal(id, err)
	}
	return task
}

func TestRealDaemonCrashRetainsOwnershipAndPausesRestart(t *testing.T) {
	f := daemonAcceptance(t)
	first := f.launch("/bin/sh", "-c", "echo started > crash-started; sleep 60")
	fixtureUntil(t, 8*time.Second, func() bool { _, err := os.Stat(filepath.Join(f.root, "crash-started")); return err == nil })
	f.waitJobs(1)
	firstID := f.taskIDs()[0]
	second := f.launch("/bin/sh", "-c", "echo forbidden > crash-forbidden")
	f.waitJobs(2)
	secondID := -1
	for _, id := range f.taskIDs() {
		if id != firstID {
			secondID = id
		}
	}
	if secondID < 0 {
		t.Fatal("missing queued fixture job")
	}
	fixtureUntil(t, 5*time.Second, func() bool {
		s, e := openQueueStore(f.gate.State, false)
		if e != nil {
			return false
		}
		defer s.close()
		j, e := s.job(secondID)
		return e == nil && j.phase == "queued"
	})
	if err := f.daemon.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := f.daemon.Wait(); err == nil {
		t.Fatal("expected killed daemon")
	}
	if _, err := os.Stat(f.gate.Slot); err != nil {
		t.Fatal("daemon death released live work", err)
	}
	// The waiter rides out the outage: it must neither run its target nor
	// silently bypass the missing queue daemon, and it ends only once the
	// restarted daemon lets it cancel the job.
	select {
	case <-second.done:
		t.Fatal("waiter gave up during a short daemon outage")
	case <-time.After(time.Second):
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	restarted := exec.Command(executable, "daemon")
	restarted.Env = f.environment
	restarted.Stdout = f.log
	restarted.Stderr = f.log
	ownProcessGroup(restarted)
	if err = restarted.Start(); err != nil {
		t.Fatal(err)
	}
	f.daemon = restarted
	fixtureUntil(t, 8*time.Second, func() bool { _, err := f.gate.Snapshot(); return err == nil })
	snapshot, err := f.gate.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if obj(obj(snapshot["groups"])["default"])["status"] != "Paused" {
		t.Fatal("restarted daemon did not pause")
	}
	if err = Cleanup(f.gate, firstID); err != nil {
		t.Fatal(err)
	}
	// The restart chose this pause, not the operator: the waiter keeps waiting in
	// the queue, a new caller queues behind it, and neither runs outside it.
	third := f.launch("/bin/sh", "-c", "echo queued > crash-third")
	third.stderrHas(t, "paused itself after an unclean restart")
	second.stderrHas(t, "paused itself after an unclean restart")
	time.Sleep(time.Second)
	second.stillRunning(t)
	third.stillRunning(t)
	if _, err := os.Stat(filepath.Join(f.root, "crash-forbidden")); err == nil {
		t.Fatal("a caller ran its command outside a queue the restart paused")
	}
	if _, err = f.gate.QueueControl("withdraw", Object{"id": secondID, "token": CommandToken(mustTask(t, f.gate, secondID))}); err == nil || !strings.Contains(err.Error(), "unclean restart") {
		t.Fatalf("withdraw from a queue the restart paused: %v", err)
	}
	if out := f.cli("status").wait(t, 0); !strings.Contains(out, "Queue paused by an unclean restart") {
		t.Fatalf("status must name the restart pause: %q", out)
	}
	if _, err = f.gate.QueueControl("resume", Object{}); err != nil {
		t.Fatal(err)
	}
	second.wait(t, 0)
	third.wait(t, 0)
	task, err := f.gate.Task(secondID)
	if name, _, statusErr := TaskStatus(task); err != nil || statusErr != nil || name != "Done" || boolean(task["withdrawn"]) {
		t.Fatalf("queued job after resume: %v %v %v", task, err, statusErr)
	}
	if text := readText(t, filepath.Join(f.root, "crash-third")); text != "queued\n" {
		t.Fatalf("queued command output: %q", text)
	}
	notices := second.errors.String()
	if !strings.Contains(notices, "queue daemon not responding") || !strings.Contains(notices, "queue answering again") || strings.Contains(notices, "outside the queue") {
		t.Fatalf("outage or pause was announced wrongly: %q", notices)
	}
	// Resume removes the mark, so a later operator pause passes through again.
	if s, e := f.gate.Snapshot(); e != nil || pausedByRestart(obj(obj(s["groups"])["default"])) {
		t.Fatalf("resume left the restart pause mark: %v %v", s, e)
	}
	select {
	case <-first.done:
	case <-time.After(15 * time.Second):
		t.Fatal("original caller did not reconcile daemon failure")
	}
}
