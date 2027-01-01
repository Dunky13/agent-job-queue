package backend

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/buildinfo"
	"github.com/Dunky13/agent-job-queue/internal/lifeline"
	"github.com/Dunky13/agent-job-queue/internal/selfexec"
)

type queueRequest struct {
	Version   int    `json:"version"`
	Operation string `json:"operation"`
	Payload   Object `json:"payload"`
}
type queueResponse struct {
	Version   int    `json:"version"`
	Result    Object `json:"result"`
	Error     string `json:"error,omitempty"`
	ErrorCode string `json:"errorCode,omitempty"`
}

func queueSocket(g *Gate) string { return filepath.Join(socketDirectory(g), "queue.sock") }

// socketDirectory is the directory NewGate chose for this state directory, or <state>/run for a Gate built by hand or moved to another state.
func socketDirectory(g *Gate) string {
	if g.SocketDir != "" && g.socketFor == g.State {
		return g.SocketDir
	}
	return filepath.Join(g.State, "run")
}
func safeQueueSocket(path string) error {
	for _, directory := range []string{filepath.Dir(path), filepath.Dir(filepath.Dir(path))} {
		info, e := lstat(directory)
		if e != nil {
			return e
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !ownedByCurrentUser(info) || info.Mode().Perm()&0077 != 0 {
			return errors.New("Unsafe queue socket directory")
		}
	}
	info, e := lstat(path)
	if e != nil {
		return e
	}
	links, known := linkCountKnown(info)
	if known && links == 0 {
		return os.ErrNotExist // Lstat raced an unlink during a restart: gone, not unsafe.
	}
	if info.Mode()&os.ModeSocket == 0 || !ownedByCurrentUser(info) || info.Mode().Perm() != 0600 || !known || links != 1 {
		return errors.New("Unsafe queue socket; work is held")
	}
	return nil
}

// listenQueueSocket binds on a private name and renames the 0600 socket into
// place, so callers never see the socket at its default mode (reported as unsafe,
// which is final) and a stale socket is replaced in one rename where the platform allows it (Windows removes it first,
// under the daemon lock).
// The name matches queue.sock's length so it binds exactly when the final path can
// connect: macOS limits unix socket paths to 104 bytes.
func listenQueueSocket(path string) (*net.UnixListener, error) {
	staging := filepath.Join(filepath.Dir(path), "queue.next")
	if e := os.Remove(staging); e != nil && !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	listener, e := net.ListenUnix("unix", &net.UnixAddr{Name: staging, Net: "unix"})
	if e != nil {
		return nil, e
	}
	listener.SetUnlinkOnClose(false)
	if e = os.Chmod(staging, 0600); e == nil {
		e = replaceSocket(staging, path) // retried on Windows, where a scanner can hold the new socket briefly
	}
	if e != nil {
		listener.Close()
		os.Remove(staging)
		return nil, e
	}
	return listener, nil
}

// buildReport answers the CLI's entry probe: the build this daemon runs and the
// identity the CLI checks against the process that owns the socket.
func (d *queueDaemon) buildReport() (Object, error) {
	identity, e := d.lockedDaemonIdentity()
	if e != nil {
		return nil, e
	}
	build := installedBuild(d.g)
	if runtime.GOOS == "linux" {
		build = buildinfo.Number() // the image's own, never a file a package upgrade replaced
	}
	return Object{"build": build, "pid": identity.PID, "birth": identity.Birth, "boot": identity.BootUUID}, nil
}
func (g *Gate) QueueControl(operation string, payload Object) (Object, error) {
	ctx := g.operationContext()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if g.queueControl != nil {
		return g.queueControl(operation, payload)
	}
	if e := safeQueueSocket(queueSocket(g)); e != nil {
		return nil, fmt.Errorf("Queue daemon unavailable; nothing runs outside the queue: %w", queueTransportError(e))
	}
	deadline := time.Now().Add(15 * time.Second)
	if !g.ControlDeadline.IsZero() && g.ControlDeadline.Before(deadline) {
		deadline = g.ControlDeadline
	}
	if !deadline.After(time.Now()) {
		return nil, errors.New("Queue control deadline expired")
	}
	dialer := net.Dialer{Deadline: deadline}
	conn, e := dialer.DialContext(ctx, "unix", queueSocket(g))
	if e != nil {
		return nil, fmt.Errorf("Queue daemon unavailable; nothing runs outside the queue: %w", queueTransportError(e))
	}
	defer conn.Close()
	stopCancellation := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCancellation()
	if e = conn.SetDeadline(deadline); e != nil {
		return nil, e
	}
	if e = json.NewEncoder(conn).Encode(queueRequest{Version: 1, Operation: operation, Payload: payload}); e != nil {
		return nil, queueTransportError(e)
	}
	var response queueResponse
	decoder := json.NewDecoder(&capReader{reader: conn, left: 32*1024*1024 + 1})
	decoder.UseNumber()
	if e = decoder.Decode(&response); e != nil {
		return nil, fmt.Errorf("Invalid queue daemon response: %w", queueTransportError(e))
	}
	if response.Version != 1 {
		return nil, errors.New("Unsupported queue protocol")
	}
	if response.Error != "" {
		switch response.ErrorCode {
		case "queue-draining":
			return nil, queueCodedError(errQueueDraining, response.Error)
		case "queue-paused":
			return nil, queueCodedError(errQueuePaused, response.Error)
		case "lane-full":
			return nil, queueCodedError(errQueueLaneFull, response.Error)
		case "no-headroom":
			return nil, queueCodedError(errQueueNoHeadroom, response.Error)
		case "lane-unknown":
			return nil, queueCodedError(errQueueUnknownLane, response.Error)
		case "lease-gone":
			return nil, queueCodedError(errQueueLeaseGone, response.Error)
		case "lease-owner":
			return nil, queueCodedError(errQueueLeaseOwner, response.Error)
		}
		return nil, &queueAnsweredError{response.Error}
	}
	if response.Result == nil {
		return nil, errors.New("Empty queue daemon response")
	}
	return response.Result, nil
}

var errQueueResponseTooLarge = errors.New("Queue daemon response exceeds the size limit")

// capReader fails with a definite error once the limit is exceeded. io.LimitReader
// would end the stream early, which classifies as a lost connection and is retried.
type capReader struct {
	reader io.Reader
	left   int64
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, errQueueResponseTooLarge
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.reader.Read(p)
	c.left -= int64(n)
	return n, err
}

type queueDaemon struct {
	g          *Gate
	store      *queueStore
	mu         sync.Mutex
	children   map[int]*exec.Cmd
	errors     map[int]string
	cleaning   map[int]bool
	cleanup    sync.WaitGroup
	plugins    pluginRegistry
	retired    map[string]queueLane
	hooks      *hookRunner
	ownerAlive map[int]bool
	finished   map[int]bool
	bootMu     sync.Mutex
	bootFlight sync.Mutex // serialises resolveBoot; never held with d.mu
	boot       string
	bootFn     func() (string, error) // nil means BootIdentity
	identity   queueProcessIdentity   // guarded by bootMu; zero until known
	// serving is set once the daemon answers requests. From then on nothing under
	// mu runs a command: requests gather first (queue_preflight.go).
	serving     bool
	pre         *queuePre // the running request's gathered results, under mu
	rowVerdicts map[verdictKey]groupVerdict
	// afterGather runs between a request's gather and its lock; tests land a change there.
	afterGather func()
	// afterThawVerify runs between a thaw's verification and its lock; tests land a pause there.
	afterThawVerify func()
	// startupChecked is set once verifyRows has read the rows since the daemon started;
	// awaitingThaw holds the running rows that check has not yet decided, and freezing
	// counts the requests holding a job's group frozen. All three are guarded by mu.
	startupChecked bool
	awaitingThaw   map[int]bool
	freezing       map[int]int
	now            func() time.Time
	reported       map[int]bool
	unverified     map[unverifiedReport]bool
	logOutput      io.Writer
	// restartUntil is set from prepare-restart until cancel or timeout; dispatch is paused meanwhile.
	restartUntil time.Time
	// restartSession names the prepare call that armed the restart; cancelledSession the one a cancel ended,
	// so a poll of that call that arrives after the cancel cannot arm it again.
	restartSession, cancelledSession string
	adopted                          map[int]bool
}

// queueAnsweredError is an error the daemon itself returned. It refused the
// request, so nothing the request would have created exists.
type queueAnsweredError struct{ message string }

func (e *queueAnsweredError) Error() string { return e.message }

// queueCodedError keeps the daemon's message while restoring the sentinel the
// caller branches on; the transport only carries strings.
func queueCodedError(sentinel error, message string) error {
	if detail, ok := strings.CutPrefix(message, sentinel.Error()); ok {
		return fmt.Errorf("%w%s", sentinel, detail)
	}
	return fmt.Errorf("%w: %s", sentinel, message)
}

func queueErrorCode(err error) string {
	switch {
	case errors.Is(err, errQueueDraining):
		return "queue-draining"
	case errors.Is(err, errQueuePaused):
		return "queue-paused"
	case errors.Is(err, errQueueLaneFull):
		return "lane-full"
	case errors.Is(err, errQueueNoHeadroom):
		return "no-headroom"
	case errors.Is(err, errQueueUnknownLane):
		return "lane-unknown"
	case errors.Is(err, errQueueLeaseGone):
		return "lease-gone"
	case errors.Is(err, errQueueLeaseOwner):
		return "lease-owner"
	}
	return ""
}

func newQueueDaemon(g *Gate, store *queueStore) *queueDaemon {
	d := &queueDaemon{g: g, store: store, children: map[int]*exec.Cmd{}, errors: map[int]string{}, cleaning: map[int]bool{}, retired: map[string]queueLane{}, hooks: newHookRunner(g), ownerAlive: map[int]bool{}, finished: map[int]bool{}}
	d.plugins = loadPluginRegistry(g)
	return d
}

func ServeQueue(g *Gate) error {
	if e := g.Prepare(); e != nil {
		return e
	}
	if e := prepareSocketDirectory(g); e != nil {
		return e
	}
	unlock, e := LockPrivate(g, "queue-daemon.lock")
	if e != nil {
		return e
	}
	defer unlock()
	store, e := openQueueStore(g.State, true)
	if e != nil {
		return e
	}
	defer store.close()
	if e = store.seedIDs(); e != nil {
		return e
	}
	settings, e := store.settings()
	if e != nil {
		return e
	}
	dirty, _ := integer(settings["dirty"])
	resuming := false
	switch err := updateRestartAdoptable(g, time.Now(), installedBuild(g)); {
	case err == nil:
		resuming = true
	case !errors.Is(err, os.ErrNotExist):
		fmt.Fprintln(os.Stderr, "agent-heavy daemon: not resuming after an update:", err)
		if removeErr := os.Remove(updateRestartPath(g)); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			fmt.Fprintln(os.Stderr, "agent-heavy daemon: cannot remove the update restart marker:", removeErr)
		}
	}
	if dirty != 0 && !resuming {
		// An operator's pause stays the operator's; only a running queue is
		// marked as paused by the restart.
		if settings["status"] == "Running" {
			if e = WritePrivate(restartPausePath(g.State), Object{"pausedAt": time.Now().UTC().Format(time.RFC3339)}); e != nil {
				return e
			}
		}
		if _, e = store.db.Exec("UPDATE queue_settings SET status='Paused' WHERE id=1"); e != nil {
			return e
		}
	}
	if _, e = store.db.Exec("UPDATE queue_settings SET dirty=1 WHERE id=1"); e != nil {
		return e
	}
	path := queueSocket(g)
	if _, e = os.Lstat(path); e == nil {
		if e = safeQueueSocket(path); e != nil {
			return e
		}
		probe, e := net.DialTimeout("unix", path, 100*time.Millisecond)
		if e == nil {
			probe.Close()
			return errors.New("Queue socket already has a listener")
		}
		if !connectionRefused(e) {
			return fmt.Errorf("Cannot safely replace queue socket: %w", e)
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	listener, e := listenQueueSocket(path)
	if e != nil {
		return e
	}
	defer listener.Close()
	defer os.Remove(path)
	d := newQueueDaemon(g, store)
	defer d.hooks.wait()
	d.serving = true
	if e = d.recover(); e != nil {
		return e
	}
	if resuming {
		if e = d.noteAdopted(); e != nil {
			return e
		}
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	lifeline.Notify(stop)
	defer signal.Stop(stop)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var servers sync.WaitGroup
	servers.Add(1)
	go func() {
		defer servers.Done()
		for {
			conn, e := listener.Accept()
			if e != nil {
				return
			}
			servers.Add(1)
			go func() {
				defer servers.Done()
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(15 * time.Second))
				var req queueRequest
				dec := json.NewDecoder(io.LimitReader(conn, 32*1024*1024+1))
				dec.UseNumber()
				dec.DisallowUnknownFields()
				e := dec.Decode(&req)
				var result Object
				if e == nil && req.Version != 1 {
					e = errors.New("Unsupported queue protocol")
				}
				if e == nil {
					result, e = d.serveControl(req.Operation, req.Payload)
				}
				response := queueResponse{Version: 1, Result: result}
				if e != nil {
					response.Error = e.Error()
					response.ErrorCode = queueErrorCode(e)
				}
				json.NewEncoder(conn).Encode(response)
			}()
		}
	}()
	servers.Add(1)
	go func() {
		defer servers.Done()
		owners := time.NewTicker(leaseOwnerCheckInterval)
		defer owners.Stop()
		reported := time.Time{}
		report := func(e error) {
			if e != nil && time.Since(reported) > time.Minute {
				fmt.Fprintln(os.Stderr, "agent-heavy daemon:", e)
				reported = time.Now()
			}
		}
		report(d.ownerCheck()) // resolves boot identity at once, off the serving path
		for {
			select {
			case <-ctx.Done():
				return
			case <-owners.C:
				report(d.ownerCheck())
			}
		}
	}()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			cancel()
			listener.Close()
			servers.Wait()
			d.cleanup.Wait()
			d.mu.Lock()
			jobs, e := store.unfinishedJobs()
			active := false
			for _, j := range jobs {
				// A held lease has no process that a restart could orphan.
				active = active || !taskIsLease(j.task) && (j.phase == "starting" || j.phase == "running" || j.phase == "outcome")
			}
			if e == nil && !active {
				_, e = store.db.Exec("UPDATE queue_settings SET dirty=0 WHERE id=1")
			}
			d.mu.Unlock()
			return e
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			e = d.serveTick(resuming)
			if e == nil {
				resuming = false
			}
			if e != nil {
				fmt.Fprintln(os.Stderr, "agent-heavy daemon:", e)
			}
		}
	}
}

// serveTick is one pass of the daemon loop: verify rows outside d.mu, then continue
// groups a dead daemon left stopped and tick under it.
func (d *queueDaemon) serveTick(resuming bool) error {
	verdicts, thaws := d.verifyRows() // before d.mu: ps for rows adopted after a restart
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rowVerdicts = verdicts
	for _, r := range thaws {
		d.thawRow(r.job, r.verdict)
	}
	e := d.tick()
	if e == nil && resuming {
		d.finishAdoption()
	}
	return e
}
func (d *queueDaemon) recover() error {
	jobs, e := d.store.unfinishedJobs()
	if e != nil {
		return e
	}
	for _, j := range jobs {
		if j.phase == "starting" {
			if e = d.finish(j, 125); e != nil && !errors.Is(e, errQueueChanged) {
				return e
			}
		}
	}
	return nil
}

// queueRowRefused reports a store refusal the daemon settles instead of failing.
// Stale errors are not refusals.
func queueRowRefused(e error) bool {
	return errors.Is(e, errQueueStateDisagreement) || errors.Is(e, errQueueIllegalTransition)
}

// queuePublishedCode is the exit status a corrupted outcome row already holds: its
// column, then a result its status can still give. Only then is it unknown.
func queuePublishedCode(j queueJob) int {
	if j.outcome.Valid {
		return int(j.outcome.Int64)
	}
	if name, details, e := TaskStatus(j.task); e == nil && name == "Done" {
		if code, e := ResultCode(details["result"]); e == nil {
			return code
		}
	}
	if boolean(j.task["cancelled"]) {
		return 130
	}
	return 125
}

// reportRow writes one line per row per daemon run. daemon.log is bounded only at
// spawn, and tick repeats every 100 ms. The first report for a row stands.
func (d *queueDaemon) reportRow(j queueJob) {
	if d.reported[j.id] {
		return
	}
	if d.reported == nil {
		d.reported = map[int]bool{}
	}
	d.reported[j.id] = true
	status := "unreadable"
	if name, _, e := TaskStatus(j.task); e == nil {
		status = name
	}
	fmt.Fprintf(d.log(), "agent-heavy daemon: corrupted job %d: phase %s, status %s; settling it once no owned process remains\n", j.id, j.phase, status)
}

func (d *queueDaemon) log() io.Writer {
	if d.logOutput != nil {
		return d.logOutput
	}
	return os.Stderr
}

// unverifiedReport is a job and whether its group was seen without a recorded member, so
// a failed check that passes does not use up the line that names the group.
type unverifiedReport struct {
	id       int
	orphaned bool
}

// reportUnverified logs a running job whose worker cannot be verified, at most twice per
// daemon run. The cause's text is no key: it lists the group's processes, which change.
func (d *queueDaemon) reportUnverified(j queueJob, cause error) {
	key := unverifiedReport{j.id, errors.Is(cause, errGroupOwnershipUnverified)}
	if d.unverified[key] {
		return
	}
	if d.unverified == nil {
		d.unverified = map[unverifiedReport]bool{}
	}
	d.unverified[key] = true
	fmt.Fprintf(d.log(), "agent-heavy daemon: job %d keeps its slot until its process group is verified or gone: %v\n", j.id, cause)
}

// finish records a command's result. A row the store refuses is settled and logged.
func (d *queueDaemon) finish(j queueJob, code int) error {
	e := d.store.recordOutcome(j, code)
	if !queueRowRefused(e) {
		return e
	}
	d.reportRow(j)
	return d.store.overwriteOutcome(j, code)
}

func (d *queueDaemon) markCancelled(j queueJob) error {
	e := d.store.markCancelled(j)
	if !errors.Is(e, errQueueStateDisagreement) {
		return e
	}
	d.reportRow(j)
	return d.store.overwriteCancelled(j)
}

func (d *queueDaemon) control(op string, p Object) (Object, error) {
	if d.serving {
		return d.controlOnce(op, p) // serveControl retries, gathering again each time
	}
	for range 8 {
		value, e := d.controlOnce(op, p)
		if !errors.Is(e, errQueueChanged) {
			return value, e
		}
	}
	return nil, errQueueChanged
}
func (d *queueDaemon) controlOnce(op string, p Object) (Object, error) {
	if op == "build" {
		return d.buildReport()
	}
	if e := queuePrivateFiles(d.store.path); e != nil {
		return nil, e
	}
	switch op {
	case "handover-status", "prepare-handover", "commit-handover", "cancel-handover":
		// Retired (ADR 0012): an older installer reads this refusal as "use the drained path".
		return nil, errors.New("Unknown queue operation")
	}
	if op == "prepare-restart" {
		return d.prepareRestart(text(p["session"]))
	}
	if op == "cancel-restart" {
		return Object{}, d.cancelRestart()
	}
	switch op {
	case "snapshot":
		filter, args, e := queueSnapshotFilter(p)
		if e != nil {
			return nil, e
		}
		return d.snapshot(filter, args...)
	case "submit":
		return d.submit(p)
	case "submit-lane":
		return d.submitLane(p, text(p["lane"]))
	case "lease-acquire":
		return d.acquireLease(p)
	case "lease-renew":
		return d.renewLease(p)
	case "lease-release":
		return d.releaseLease(p)
	case "lease-status":
		id, ok := integer(p["id"])
		if !ok || id < 0 {
			return nil, errors.New("Invalid lease ID")
		}
		return d.leaseView(id)
	case "plugins-reload":
		if err := d.reloadPlugins(); err != nil {
			return nil, err
		}
		return d.snapshot(queueActiveJobs)
	}
	if op == "limit" {
		limit, ok := integer(p["limit"])
		if !ok {
			return nil, errors.New("Invalid queue limit")
		}
		if e := ValidateLimit(limit); e != nil {
			return nil, e
		}
		if _, e := d.store.db.Exec("UPDATE queue_settings SET parallel_limit=? WHERE id=1", limit); e != nil {
			return nil, e
		}
		return d.store.settings()
	}
	if op == "pause" || op == "resume" {
		status := "Paused"
		if op == "resume" {
			status = "Running"
		}
		_, e := d.store.db.Exec("UPDATE queue_settings SET status=? WHERE id=1", status)
		if e != nil {
			return nil, e
		}
		if e = os.Remove(restartPausePath(d.g.State)); e != nil && !errors.Is(e, os.ErrNotExist) {
			return nil, e
		}
		return d.store.settings()
	}
	if op == "cancel-queued" {
		return d.cancelQueued()
	}
	if op == "withdraw" {
		return d.withdraw(p)
	}
	if ids, several := p["ids"]; several && (op == "next" || op == "last") {
		return d.reorderEnds(ids, op == "next")
	}
	id, ok := integer(p["id"])
	if !ok || id < 0 {
		return nil, errors.New("Invalid queue job ID")
	}
	j, e := d.store.job(id)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, errors.New("Queue job does not exist")
	}
	if e != nil {
		return nil, e
	}
	name, _, e := TaskStatus(j.task)
	if e != nil {
		return nil, e
	}
	switch op {
	case "start":
		if name != "Queued" && name != "Stashed" {
			return nil, errors.New("Only queued jobs can be started")
		}
		if !d.restartUntil.IsZero() {
			return nil, errors.New("The queue is preparing an update restart; try again shortly")
		}
		if taskIsLease(j.task) {
			// The controller asks for this check: the daemon may have granted a
			// floor lease since the controller counted the held reservations.
			if boolean(p["recheck"]) {
				e = d.leaseStillFits(j)
			}
			if e == nil {
				e = d.grantLease(j)
			}
		} else {
			e = d.launch(j)
		}
		if e != nil {
			return nil, e
		}
		return d.snapshot(queueActiveJobs)
	case "move":
		if name != "Queued" && name != "Stashed" {
			return nil, errors.New("Only queued jobs can be reordered")
		}
		return d.moveWaiting(j, p)
	case "priority", "next", "last":
		if name != "Queued" && name != "Stashed" {
			return nil, errors.New("Only queued jobs can be reordered")
		}
		if op != "priority" {
			return d.reorderEnd(j, op == "next")
		}
		priority, valid := integer(p["priority"])
		if !valid {
			return nil, errors.New("Invalid priority")
		}
		if e = ValidatePriority(priority); e != nil {
			return nil, e
		}
		j.task["priority"] = priority
		e = d.store.saveTask(j)
		if e == nil {
			return Object{"priority": priority}, nil
		}
	case "cancel", "kill":
		if taskIsLease(j.task) {
			// Cancelling a queued lease drops it; cancelling a held lease
			// releases it. There is no process to signal.
			if name != "Done" {
				e = d.endLease(j, "cancelled")
			}
			break
		}
		if op == "kill" {
			if name != "Done" {
				if e = d.markCancelled(j); e == nil {
					e = d.signal(j, syscall.SIGKILL)
				}
			}
			break
		}
		if name == "Done" {
			return j.task, nil
		}
		if e = d.markCancelled(j); e != nil {
			return nil, e
		}
		if j.phase == "queued" || j.phase == "starting" {
			e = d.finish(j, 130)
		} else {
			e = d.signal(j, syscall.SIGINT)
			if name == "Paused" && e == nil {
				e = d.signal(j, sigCont)
			}
		}
	case "pause-job", "resume-job":
		if taskIsLease(j.task) {
			return nil, errors.New("A lease has no process to pause or resume")
		}
		if name != "Running" && name != "Paused" {
			return nil, errors.New("Only active jobs can be paused or resumed")
		}
		// Windows holds the threads it paused so that a resume starts exactly those; a pause of a paused job or a resume of
		// a running one would have nothing to match (and a resume would start threads something else suspended).
		if strictPauseState && op == "pause-job" && name != "Running" {
			return nil, errors.New("Only a running job can be paused")
		}
		if strictPauseState && op == "resume-job" && name != "Paused" {
			return nil, errors.New("Only a paused job can be resumed")
		}
		// A refusal must send nothing: a stopped process with no record stays stopped.
		if e = checkQueuePausable(j); e != nil {
			return nil, e
		}
		sig := sigStop
		if op == "resume-job" {
			sig = sigCont
		}
		if e = d.signal(j, sig); e == nil {
			e = d.store.setPaused(j, op == "pause-job")
			if e != nil && strictPauseState {
				// The row was not written, so the job goes back to what the row says. A pause is undone by a resume, which
				// also drops the held pause (it would otherwise block the next pause as "already paused" and the resume,
				// whose row is not Paused). A resume is undone by a pause, which holds the threads again: left as it is,
				// the job would run under a row that says Paused, and the next resume would have no held threads to match
				// and would start every suspended thread of the job, including one something else suspended.
				back, wording := sigStop, "the job is paused again to match its row"
				if op == "pause-job" {
					back, wording = sigCont, "the job was resumed to match its row"
				}
				if undo := d.signal(j, back); undo != nil {
					e = fmt.Errorf("%w; and the job could not be put back (%v), so it does not match its row", e, undo)
				} else {
					e = fmt.Errorf("%w; %s", e, wording)
				}
			}
		}
	default:
		return nil, errors.New("Unknown queue operation")
	}
	if e != nil {
		return nil, e
	}
	return d.snapshot(queueActiveJobs)
}

// cancelQueued cancels every job and lease that has not started, in one pass
// under the daemon lock: a job cannot start between two cancellations, and a
// started job is never touched. Each job moves through the store's own
// transitions, exactly as cancel on a queued job does.
func (d *queueDaemon) cancelQueued() (Object, error) {
	jobs, e := d.store.unfinishedJobs()
	if e != nil {
		return nil, e
	}
	cancelled := 0
	for _, j := range jobs {
		if j.phase != "queued" {
			continue
		}
		if taskIsLease(j.task) {
			e = d.endLease(j, "cancelled")
		} else {
			if e = d.markCancelled(j); e == nil {
				e = d.finish(j, 130)
			}
		}
		if e != nil {
			return nil, e
		}
		cancelled++
	}
	return Object{"cancelled": cancelled}, nil
}

// withdraw ends a default-lane job that has not started (queued or held), for its own caller to
// run the command outside a paused queue. Under the daemon lock nothing can
// claim the job in between; a job that already started is refused, untouched.
func (d *queueDaemon) withdraw(p Object) (Object, error) {
	id, ok := integer(p["id"])
	if !ok || id < 0 {
		return nil, errors.New("Invalid queue job ID")
	}
	settings, e := d.store.settings()
	if e != nil {
		return nil, e
	}
	if settings["status"] != "Paused" {
		return nil, errors.New("Only a paused queue lets a job be withdrawn")
	}
	if pausedByRestart(settings) {
		return nil, errors.New("The queue paused itself after an unclean restart; its jobs wait for agent-heavy resume")
	}
	j, e := d.store.job(id)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, errors.New("Queue job does not exist")
	}
	if e != nil {
		return nil, e
	}
	if j.token != text(p["token"]) || taskIsLease(j.task) || taskLane(j.task) != defaultLaneName || j.phase != "queued" {
		return nil, errors.New("Only a queued default-lane job can be withdrawn by its caller")
	}
	// Marks the job for its caller, which then runs the command, and for history.
	j.task["withdrawn"] = true
	if e = d.markCancelled(j); e != nil {
		return nil, e
	}
	if e = d.finish(j, 130); e != nil {
		return nil, e
	}
	return Object{"withdrawn": id}, nil
}

func (d *queueDaemon) submit(p Object) (Object, error) {
	return d.submitLane(p, defaultLaneName)
}
func (d *queueDaemon) submitLane(p Object, lane string) (Object, error) {
	value := text(p["token"])
	if !validToken(value) {
		return nil, errors.New("Invalid submission token")
	}
	existing, e := d.store.jobIDByToken(value)
	if e == nil {
		return Object{"id": existing}, nil
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return nil, e
	}
	// After the token lookup, so that a retried token still finds its job when
	// the lane was removed in the meantime.
	if _, ok := d.plugins.lanes[lane]; !ok && lane != defaultLaneName {
		return nil, fmt.Errorf("%w %q", errQueueUnknownLane, lane)
	}
	if e = d.refuseDraining(); e != nil {
		return nil, e
	}
	settings, e := d.store.settings()
	if e != nil {
		return nil, e
	}
	if settings["status"] != "Running" && !pausedByRestart(settings) {
		return nil, errQueuePaused
	}
	path, _ := d.g.PayloadPath(value)
	payload, e := ReadJobPayload(path)
	if e != nil {
		return nil, e
	}
	if payload["token"] != value {
		return nil, errors.New("Invalid private submission identity")
	}
	argv, e := stringsFrom(payload["argv"])
	if e != nil || len(argv) == 0 {
		return nil, errors.New("Invalid private command")
	}
	next, validNext := integer(settings["next_id"])
	if !validNext || next < 0 || next == math.MaxInt {
		return nil, errors.New("Queue job ID space exhausted")
	}
	task := Object{"token": value, "path": payload["cwd"], "label": payload["label"], "priority": 0, "group": "default", "created_at": queueNow(), "status": Object{"Queued": Object{}}, "logPath": filepath.Join(d.g.State, "logs", strconv.Itoa(next)+".log")}
	// Kept on the queue's record, not in the job description: Learning reads descriptions and retains no arguments.
	task["command_line"] = commandText(argv)
	if lane != defaultLaneName {
		task["lane"] = lane
	}
	e = d.store.enqueue(next, value, task, func() error {
		payload["task_id"] = next
		if e := WriteJobPayload(path, payload); e != nil {
			return e
		}
		return WritePrivate(d.g.ReceiptPath(next), Object{"task_id": next, "token": value})
	})
	if e != nil {
		d.discardUnqueuedReceipt(next, value)
		return nil, e
	}
	if lane != defaultLaneName {
		d.emitTask("job.queued", next, task, nil)
		return Object{"id": next, "lane": lane}, nil
	}
	return Object{"id": next}, nil
}

// discardUnqueuedReceipt removes the receipt a submission published when its job then failed to queue (the lock was busy,
// the disk refused the insert, the commit failed). Without a row nothing would ever clean it up, and idle and drain count
// every receipt as a cleanup still pending. It goes only when no row has the token and the file is still the one this
// submission wrote; any other answer keeps it. The caller holds d.mu, so no other submission runs between the check and
// the removal. The client discards its own payload when it is told nothing was created.
func (d *queueDaemon) discardUnqueuedReceipt(id int, value string) {
	if _, e := d.store.jobIDByToken(value); !errors.Is(e, sql.ErrNoRows) {
		return
	}
	if receipt, e := d.g.Receipt(id); e != nil || !jsonEqual(receipt, Object{"task_id": id, "token": value}) {
		return
	}
	_ = removeMissing(d.g.ReceiptPath(id))
}

func (d *queueDaemon) launch(j queueJob) error {
	if e := d.laneRoom(taskLane(j.task)); e != nil {
		return e
	}
	j, e := d.store.claimAttempt(j)
	if queueRowRefused(e) {
		return errQueueLaunchChanged // The result main gives its guard on such a row.
	}
	if e != nil {
		return e
	}
	path := text(j.task["logPath"])
	log, e := openPrivate(path, openAppendNonblock)
	if e != nil {
		return d.finish(j, 125)
	}
	defer log.Close()
	info, e := fstat(log)
	if e != nil {
		return d.finish(j, 125)
	}
	if !fileOwned(info, true) || linkCount(info) != 1 {
		return d.finish(j, 125)
	}
	// The running image, not the path on disk: a package upgrade may have replaced it.
	cmd, e := selfexec.Command("execute-attempt", strconv.Itoa(j.id), j.token, j.attempt)
	if e != nil {
		return d.finish(j, 125)
	}
	cmd.Env = envList(d.g.ControlEnv)
	ownWorkerGroup(cmd)
	cmd.Stdout = log
	cmd.Stderr = log
	if e = cmd.Start(); e != nil {
		return d.finish(j, 125)
	}
	trackWorkerGroup(cmd)
	d.children[j.id] = cmd
	d.emitTask("job.started", j.id, j.task, nil)
	go func() {
		e := cmd.Wait()
		workerExited(cmd.Process.Pid)
		d.mu.Lock()
		defer d.mu.Unlock()
		delete(d.children, j.id)
		current, readError := d.store.job(j.id)
		if readError == nil && current.attempt == j.attempt && (current.phase == "starting" || current.phase == "running") {
			code := 125
			if boolean(current.task["cancelled"]) {
				code = 130
			}
			if e != nil {
				// A worker killed by a signal leaves no message of its own.
				fmt.Fprintf(os.Stderr, "agent-heavy daemon: job %d worker ended without publishing an outcome: %v\n", j.id, e)
				if exit, ok := e.(*exec.ExitError); ok && exit.ExitCode() > 0 {
					code = workerExitCode(boolean(current.task["cancelled"]), exit.ExitCode())
				}
			}
			_ = d.finish(current, code)
		}
	}()
	return nil
}
func (d *queueDaemon) signal(j queueJob, sig syscall.Signal) error {
	if j.worker == nil {
		return nil
	}
	owned, e := d.workerVerdict(j)
	if sig == syscall.SIGKILL && owned && e == nil && !d.serving {
		// Serving, the request gathered this before it took d.mu.
		verdict := d.freeze(j.worker)
		owned, e = verdict.owned, verdict.err
	}

	if errors.Is(e, errGroupOwnershipUnverified) {
		// j can be stale: the worker may have finished and exited since it was read,
		// leaving a descendant its record does not name. Nothing is signalled either way.
		if _, settled, readErr := d.store.settledAttempt(j); readErr == nil && settled {
			return nil
		}
	}
	if e != nil {
		// The row was read before the worker may have published its outcome and
		// exited, leaving only a descendant that ignores signals. If the row has
		// moved on, nothing is signalled and the caller retries against it.
		if current, readErr := d.store.job(j.id); readErr == nil && (current.attempt != j.attempt || current.phase != j.phase) {
			return errQueueChanged
		}
		return e
	}
	if !owned {
		return nil
	}
	pgid, _ := integer(j.worker["pgid"])
	e = signalProcessGroup(pgid, sig)
	if sig == syscall.SIGKILL && d.pre != nil && (e == nil || errors.Is(e, syscall.ESRCH)) {
		d.pre.killed = true // a frozen group that was killed needs no thaw
	}
	if errors.Is(e, syscall.ESRCH) {
		return nil
	}
	return e
}

// freeze is freezeGroup for a worker's group, verified the way the daemon does.
func (d *queueDaemon) freeze(marker Object) groupVerdict {
	pgid, _ := integer(marker["pgid"])
	return freezeGroup(pgid, func() groupVerdict { return d.verifyOutside(marker) })
}

// thawRow continues j's group after a freeze that no kill followed, or one a dead
// daemon left behind. It runs under d.mu with a verdict gathered just before
// locking, and only for the same attempt the row still has: a job the user paused
// meanwhile stays stopped.
func (d *queueDaemon) thawRow(j queueJob, verdict groupVerdict) {
	if d.freezing[j.id] > 0 {
		return // another request holds the group frozen for its kill
	}
	current, err := d.store.job(j.id)
	if err != nil || verdictKeyOf(current) != verdictKeyOf(j) {
		return
	}
	if name, _, statusErr := TaskStatus(current.task); statusErr != nil || name == "Paused" {
		return
	}
	pgid, _ := integer(j.worker["pgid"])
	thawGroup(pgid, verdict)
}
func (d *queueDaemon) tick() error {
	sweepWorkerGroups()
	if !d.restartUntil.IsZero() && !d.clock().Before(d.restartUntil) {
		if e := d.cancelRestart(); e != nil {
			return e
		}
	}
	jobs, e := d.store.unfinishedJobs()
	if e != nil {
		return e
	}
	usage := map[string]*laneCount{}
	occupy := func(j queueJob) {
		lane := taskLane(j.task)
		if usage[lane] == nil {
			usage[lane] = &laneCount{}
		}
		if taskIsLease(j.task) {
			usage[lane].held++
		} else {
			usage[lane].running++
		}
	}
	waiting := []queueJob{}
	now := d.clock()
	for _, j := range jobs {
		if taskIsLease(j.task) {
			if leaseExpired(j.task, now) {
				if e = d.endLease(j, "ttl"); e != nil && !errors.Is(e, errQueueChanged) {
					return e
				}
				continue
			}
			name, _, unreadable := TaskStatus(j.task)
			if unreadable != nil {
				if e = d.endLease(j, "corrupted"); e != nil && !errors.Is(e, errQueueChanged) {
					return e
				}
				continue
			}
			if j.phase == "running" {
				occupy(j)
			} else if name == "Queued" {
				waiting = append(waiting, j)
			}
			continue
		}
		switch j.phase {
		case "starting":
			// A live child settles the row itself when it exits.
			if _, _, unreadable := TaskStatus(j.task); unreadable != nil && d.children[j.id] == nil {
				if e = d.finish(j, 125); e != nil && !errors.Is(e, errQueueChanged) {
					return e
				}
				continue
			}
			occupy(j)
		case "running":
			if d.children[j.id] != nil {
				occupy(j)
				continue
			}
			// A corrupted row with no worker recorded has nothing to verify. Any row whose
			// worker cannot be verified is neither settled nor allowed to stop the tick: a
			// dead worker's surviving child would otherwise hold up every other job.
			corrupted := queueJobAgreement(j) != nil
			owned, unverified := false, error(nil)
			if !corrupted || j.worker != nil {
				verdict, known := d.rowVerdict(j)
				if !known {
					// Verified outside the lock for the next tick; nothing is decided yet.
					occupy(j)
					continue
				}
				owned, unverified = verdict.owned, verdict.err
			}
			if errors.Is(unverified, errGroupOwnershipUnverified) && !corrupted {
				// The snapshot can be older than the worker's exit; the next tick sees its outcome.
				if _, settled, readErr := d.store.settledAttempt(j); readErr == nil && settled {
					occupy(j)
					continue
				}
			}
			if unverified != nil {
				if corrupted {
					d.reportRow(j)
				} else {
					d.reportUnverified(j, unverified)
				}
			}
			if owned || unverified != nil {
				occupy(j)
				continue
			}
			code := 125
			if boolean(j.task["cancelled"]) {
				code = 130
			} else {
				d.noteLostWorker(j)
			}
			if e = d.finish(j, code); e != nil && !errors.Is(e, errQueueChanged) {
				return e
			}
		case "outcome":
			occupy(j)
			// Its exit status stands if it has one. The next tick retires it as usual.
			if queueJobAgreement(j) != nil {
				if e = d.finish(j, queuePublishedCode(j)); e != nil && !errors.Is(e, errQueueChanged) {
					return e
				}
				continue
			}
			if !d.finished[j.id] {
				if d.finished == nil {
					d.finished = map[int]bool{}
				}
				d.finished[j.id] = true
				extra := Object{}
				if j.outcome.Valid {
					extra["exitStatus"] = j.outcome.Int64
				}
				d.emitTask("job.finished", j.id, j.task, extra)
			}
			if !d.cleaning[j.id] {
				d.cleaning[j.id] = true
				d.cleanup.Add(1)
				go func(job queueJob) {
					defer d.cleanup.Done()
					cleanupError := Cleanup(d.g, job.id)
					d.mu.Lock()
					defer d.mu.Unlock()
					delete(d.cleaning, job.id)
					if cleanupError != nil {
						// Once per cause: the tick retries, and a held receipt otherwise says nothing.
						if d.errors[job.id] != cleanupError.Error() {
							fmt.Fprintf(os.Stderr, "agent-heavy daemon: cleanup of job %d is retained: %v\n", job.id, cleanupError)
						}
						d.errors[job.id] = cleanupError.Error()
						return
					}
					// A row that already moved on is not a cleanup failure.
					if cleanupError = d.store.retire(job); cleanupError != nil && !errors.Is(cleanupError, errQueueChanged) {
						d.errors[job.id] = cleanupError.Error()
					} else {
						delete(d.errors, job.id)
						delete(d.finished, job.id)
					}
				}(j)
			}
		case "queued":
			name, _, e := TaskStatus(j.task)
			if e != nil {
				if e = d.finish(j, 125); e != nil && !errors.Is(e, errQueueChanged) {
					return e
				}
				continue
			}
			// A job an older build stashed for adaptive admission is simply waiting.
			if name == "Stashed" {
				if e = d.store.setWaiting(j, false); e != nil && !queueRowRefused(e) {
					return e
				}
				name = "Queued"
			}
			if name == "Queued" {
				waiting = append(waiting, j)
			}
		}
	}
	settings, e := d.store.settings()
	if e != nil {
		return e
	}
	if !d.restartUntil.IsZero() {
		return nil
	}
	limit, _ := integer(settings["parallel_tasks"])
	if settings["status"] != "Running" {
		return nil
	}
	count := func(name string) *laneCount {
		if usage[name] == nil {
			usage[name] = &laneCount{}
		}
		return usage[name]
	}
	sharing := 0
	for name, c := range usage {
		if lane, _ := d.lane(name, limit); lane.SharesLimit {
			sharing += c.occupied()
		}
	}
	// With only the default lane this is exactly the former "active >= limit"
	// early return: every candidate shares the global limit.
	startable := false
	for _, j := range waiting {
		lane, _ := d.lane(taskLane(j.task), limit)
		startable = startable || laneAdmissible(lane, count(lane.Name), sharing, limit)
	}
	if !startable {
		return nil
	}
	configuration, e := SchedulingSettings(d.g)
	if e != nil {
		return e
	}
	sort.Slice(waiting, func(i, j int) bool {
		laneA, _ := d.lane(taskLane(waiting[i].task), limit)
		laneB, _ := d.lane(taskLane(waiting[j].task), limit)
		if laneA.Priority != laneB.Priority {
			return laneA.Priority > laneB.Priority
		}
		a, _ := integer(waiting[i].task["priority"])
		b, _ := integer(waiting[j].task["priority"])
		if a != b {
			return a > b
		}
		return waiting[i].id < waiting[j].id
	})
	// A lease whose lane shares the limit is in the floor and is granted as in
	// fixed mode. In adaptive mode the controller grants the rest, which reserve
	// resources.
	for _, j := range waiting {
		lane, _ := d.lane(taskLane(j.task), limit)
		if !laneAdmissible(lane, count(lane.Name), sharing, limit) {
			continue
		}
		if configuration["mode"] == "adaptive" && taskIsLease(j.task) && !lane.SharesLimit {
			continue
		}
		if taskIsLease(j.task) {
			e = d.grantLease(j)
		} else {
			e = d.launch(j)
		}
		if errors.Is(e, errQueueLaneFull) || errors.Is(e, errQueueChanged) {
			continue
		}
		if e != nil {
			return e
		}
		occupy(j)
		if lane.SharesLimit {
			sharing++
		}
	}
	return nil
}

// ExecuteAttempt durably fences a worker before any command side effect. The
// worker writes its outcome itself, even when the queue daemon has died.
func ExecuteAttempt(g *Gate, id int, value, attempt string) (code int, err error) {
	if id < 0 || !validToken(value) || !validToken(attempt) {
		return 125, errors.New("Invalid execution attempt")
	}
	s, e := openQueueStore(g.State, false)
	if e != nil {
		return 125, fmt.Errorf("Cannot open the queue database for job %d: %w", id, e)
	}
	defer s.close()
	// Before the worker starts anything, so its command is born inside the group.
	if e = joinWorkerGroup(); e != nil {
		return 125, e
	}
	pgid := processGroup()
	if pgid != os.Getpid() || pgid <= 1 {
		return 125, errors.New("Worker requires its own process group")
	}
	boot, e := BootIdentity()
	if e != nil {
		return 125, e
	}
	members, e := ProcessGroupMembers(pgid)
	if e != nil {
		return 125, e
	}
	seen := false
	for _, m := range members {
		pid, _ := integer(m["pid"])
		seen = seen || pid == os.Getpid()
	}
	if !seen {
		return 125, errors.New("Cannot establish worker birth identity")
	}
	worker := Object{"pgid": pgid, "pid": os.Getpid(), "boot_uuid": boot, "members": members}
	if e = s.claimWorker(id, value, attempt, worker); e != nil {
		return 125, e
	}
	code = 125
	defer func() {
		j, e := s.job(id)
		if e != nil {
			err = errors.Join(err, e)
			return
		}
		if j.token != value || j.attempt != attempt || j.phase != "running" {
			err = errors.Join(err, errors.New("Execution attempt identity changed"))
			return
		}
		// A row settled since the read above keeps the outcome it already has.
		if e = s.recordOutcome(j, code); !errors.Is(e, errQueueChanged) {
			err = errors.Join(err, e)
		}
	}()
	return executeWithAttempt(g, value, attempt)
}
