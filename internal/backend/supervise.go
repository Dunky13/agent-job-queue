package backend

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/lifeline"
)

// supervise is the one helper an app starts (ADR 0014, decision 8). It starts the daemon, the
// scheduler and, while phone access is on, `agent-remote serve`, with the rules the macOS app's
// Swift supervisor had: an allowlisted environment, private bounded logs, a restart throttle
// measured from the previous start, adoption of a daemon that already serves, and a graceful then
// forced stop. The protocol with the app is in the ADR: a lifeline on descriptor 3 (or an
// inherited pipe handle on Windows), JSON lines out on stdout, JSON lines in on stdin.

const (
	superviseThrottle = 10 * time.Second
	superviseGrace    = 8 * time.Second
	// superviseKillWait is how long a stop waits after SIGKILL before it gives up on a helper.
	superviseKillWait   = 2 * time.Second
	superviseReach      = 250 * time.Millisecond
	superviseSettings   = 2 * time.Second
	superviseLogLimit   = 1 << 20
	superviseSettingMax = 1 << 20
)

type helperName string

const (
	helperQueue     helperName = "queue"
	helperResources helperName = "resources"
	helperRemote    helperName = "remote"
)

var helperNames = []helperName{helperQueue, helperResources, helperRemote}

func (n helperName) arguments() []string {
	switch n {
	case helperQueue:
		return []string{"daemon"}
	case helperResources:
		return []string{"scheduler"}
	}
	return []string{"serve"}
}

// logPath is relative to the state directory.
func (n helperName) logPath() string {
	switch n {
	case helperQueue:
		return "daemon.log"
	case helperResources:
		return "resources.log"
	}
	return filepath.Join("remote", "service.log")
}

// The phases a helper reports. A shell shows them; none of them is computed there.
const (
	phaseStarting = "starting"
	phaseRunning  = "running"
	// phaseAdopted: another daemon already serves, so none was started.
	phaseAdopted = "adopted"
	phaseFailed  = "failed"
	phaseWaiting = "waiting-to-restart"
	// phaseStopping: SIGTERM is sent and the helper has until the grace period ends to finish its
	// jobs' bookkeeping; `stop-waiting` ends the wait.
	phaseStopping = "stopping"
	phaseStopped  = "stopped"
)

// superviseLine is one line of the status channel on stdout.
type superviseLine struct {
	// Type is "helper", "startup", "stopped" or "error".
	Type string `json:"type"`
	// Helper is queue, resources or remote, and Phase one of the phase constants.
	Helper helperName `json:"helper,omitempty"`
	Phase  string     `json:"phase,omitempty"`
	PID    int        `json:"pid,omitempty"`
	Reason string     `json:"reason,omitempty"`
	// State is the startup state: starting, ready or failed. Message is its text.
	State   string `json:"state,omitempty"`
	Message string `json:"message,omitempty"`
}

// superviseCommand is one line of the command channel on stdin.
type superviseCommand struct {
	Command string `json:"command"`
	Enabled *bool  `json:"enabled,omitempty"`
}

func parseSuperviseCommand(line []byte) (superviseCommand, error) {
	var command superviseCommand
	decoder := json.NewDecoder(strings.NewReader(string(line)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&command); err != nil {
		return superviseCommand{}, errors.New("The command is not a known JSON object")
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return superviseCommand{}, errors.New("The command has trailing data")
	}
	switch command.Command {
	case "retry", "stop-waiting", "stop":
		if command.Enabled != nil {
			return superviseCommand{}, fmt.Errorf("%s takes no enabled field", command.Command)
		}
	case "phone-access":
		if command.Enabled == nil {
			return superviseCommand{}, errors.New("phone-access needs enabled true or false")
		}
	default:
		return superviseCommand{}, fmt.Errorf("Unknown command %q", command.Command)
	}
	return command, nil
}

// superviseExit is how a helper ended.
type superviseExit struct {
	code   int
	signal string
}

func (e superviseExit) reason() string {
	if e.signal != "" {
		return "was killed by " + e.signal
	}
	return fmt.Sprintf("exited with code %d", e.code)
}

// superviseChild is a started helper. Terminate asks it to stop and ends its lifeline; Kill is the
// forced stop. Exited yields once, when the process has been reaped.
type superviseChild interface {
	PID() int
	Terminate()
	Kill()
	Exited() <-chan superviseExit
}

type superviseLaunch struct {
	name helperName
	// log is the private log file's path.
	log string
}

type superviseClock interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func()) (stop func())
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }
func (realClock) AfterFunc(d time.Duration, f func()) func() {
	timer := time.AfterFunc(d, f)
	return func() { timer.Stop() }
}

// superviseOptions is everything the engine needs from outside, so tests supply their own.
type superviseOptions struct {
	throttle, grace, killWait, reachEvery time.Duration
	clock                                 superviseClock
	// spawn starts a helper; it is called only from the engine's goroutine.
	spawn func(superviseLaunch) (superviseChild, error)
	// reachable reports whether some daemon answers.
	reachable func() bool
	// pin refuses a launch from a binary whose build changed on disk. Nil pins nothing.
	pin func(helperName) error
	// phoneAccess reports whether remote.json asks for phone access.
	phoneAccess func() bool
	emit        func(superviseLine)
}

type superviseSlot struct {
	name       helperName
	phase      string
	wanted     bool
	stopping   bool
	child      superviseChild
	generation int
	lastStart  time.Time
	started    bool
	timerGen   int
	cancel     func()
	probing    bool
}

type exitEvent struct {
	slot       *superviseSlot
	generation int
	exit       superviseExit
}
type timerEvent struct {
	slot *superviseSlot
	gen  int
}
type killEvent struct {
	slot       *superviseSlot
	generation int
}
type probeEvent struct {
	slot    *superviseSlot
	adopted bool
}
type pinEvent struct {
	slot *superviseSlot
	err  error
}

// barrierEvent is answered once the engine has handled everything posted before it and no probe or pin is
// still running, so a test can assert that nothing more will happen.
type barrierEvent struct{ done chan struct{} }
type reachEvent struct{}
type commandEvent struct{ command superviseCommand }
type settingsEvent struct{}
type stopEvent struct{}
type giveUpEvent struct{}

type supervisor struct {
	opts     superviseOptions
	slots    map[helperName]*superviseSlot
	events   chan any
	quit     chan struct{}
	shutting bool
	startup  string
	reaching bool
	final    func()
	// async counts the probes and pin checks in flight; barriers wait for it to reach zero.
	async    int
	barriers []chan struct{}
}

func newSupervisor(opts superviseOptions) *supervisor {
	s := &supervisor{opts: opts, slots: map[helperName]*superviseSlot{}, events: make(chan any, 64), quit: make(chan struct{})}
	for _, name := range helperNames {
		s.slots[name] = &superviseSlot{name: name, phase: phaseStopped}
	}
	return s
}

// post delivers an event from any goroutine and gives up once the engine has ended.
func (s *supervisor) post(event any) {
	select {
	case s.events <- event:
	case <-s.quit:
	}
}

func (s *supervisor) helper(slot *superviseSlot, phase string, reason string) {
	slot.phase = phase
	line := superviseLine{Type: "helper", Helper: slot.name, Phase: phase, Reason: reason}
	if slot.child != nil && phase == phaseRunning {
		line.PID = slot.child.PID()
	}
	s.opts.emit(line)
}

func (s *supervisor) setStartup(state, message string) {
	if s.startup == state {
		return
	}
	s.startup = state
	s.opts.emit(superviseLine{Type: "startup", State: state, Message: message})
}

// run is the engine loop. It returns once every helper it started is gone.
func (s *supervisor) run() {
	defer close(s.quit)
	s.setStartup("starting", "Starting Agent Queue…")
	s.want(s.slots[helperQueue])
	s.want(s.slots[helperResources])
	if s.opts.phoneAccess() {
		s.want(s.slots[helperRemote])
	}
	for {
		switch event := (<-s.events).(type) {
		case exitEvent:
			s.exited(event)
		case timerEvent:
			if event.gen == event.slot.timerGen && event.slot.cancel != nil {
				event.slot.cancel = nil
				s.attempt(event.slot)
			}
		case killEvent:
			if event.slot.child != nil && event.slot.generation == event.generation {
				event.slot.child.Kill()
			}
		case probeEvent:
			s.probed(event)
		case pinEvent:
			s.pinned(event)
		case barrierEvent:
			s.barriers = append(s.barriers, event.done)
		case reachEvent:
			s.reaching = false
			s.setStartup("ready", "Agent Queue is running.")
		case commandEvent:
			s.command(event.command)
		case settingsEvent:
			remote := s.slots[helperRemote]
			if !s.shutting && remote.phase == phaseStopped && !remote.wanted && s.opts.phoneAccess() {
				s.want(remote)
			}
		case stopEvent:
			s.shutdown()
		case giveUpEvent:
			s.opts.emit(superviseLine{Type: "error", Message: "A helper did not stop after it was killed"})
			s.opts.emit(superviseLine{Type: "stopped"})
			return
		}
		if s.async == 0 {
			for _, done := range s.barriers {
				close(done)
			}
			s.barriers = nil
		}
		if s.shutting && !s.anyChild() {
			if s.final != nil {
				s.final()
			}
			s.opts.emit(superviseLine{Type: "stopped"})
			return
		}
	}
}

func (s *supervisor) anyChild() bool {
	for _, slot := range s.slots {
		if slot.child != nil {
			return true
		}
	}
	return false
}

func (s *supervisor) want(slot *superviseSlot) {
	slot.wanted = true
	s.schedule(slot)
}

func (s *supervisor) disarm(slot *superviseSlot) {
	slot.timerGen++
	if slot.cancel != nil {
		slot.cancel()
		slot.cancel = nil
	}
}

func (s *supervisor) arm(slot *superviseSlot, d time.Duration) {
	s.disarm(slot)
	gen := slot.timerGen
	slot.cancel = s.opts.clock.AfterFunc(d, func() { s.post(timerEvent{slot, gen}) })
}

// schedule starts the helper once its throttle, measured from the previous start, has passed.
func (s *supervisor) schedule(slot *superviseSlot) {
	if !slot.wanted || s.shutting || slot.stopping || slot.child != nil || slot.cancel != nil || slot.probing {
		return
	}
	if slot.started {
		if wait := s.opts.throttle - s.opts.clock.Now().Sub(slot.lastStart); wait > 0 {
			s.arm(slot, wait) // armed before it is announced, so a shell that acts on the line finds it
			s.helper(slot, phaseWaiting, "")
			return
		}
	}
	s.attempt(slot)
}

// attempt adopts a daemon that already serves, such as an orphan of a crashed app, instead of racing it.
func (s *supervisor) attempt(slot *superviseSlot) {
	if !slot.wanted || s.shutting || slot.stopping || slot.child != nil || slot.probing {
		return
	}
	if slot.name != helperQueue {
		s.launch(slot)
		return
	}
	slot.probing = true
	s.async++
	go func() { s.post(probeEvent{slot, s.opts.reachable()}) }()
}

func (s *supervisor) probed(event probeEvent) {
	slot := event.slot
	slot.probing = false
	s.async--
	if !slot.wanted || s.shutting || slot.stopping || slot.child != nil {
		return
	}
	if !event.adopted {
		s.launch(slot)
		return
	}
	s.arm(slot, s.opts.throttle) // another daemon serves; look again every throttle interval
	if slot.phase != phaseAdopted {
		s.helper(slot, phaseAdopted, "")
	}
	s.watchReach()
}

// watchReach reports "ready" once some daemon answers, so the shell need not flash an error at launch.
func (s *supervisor) watchReach() {
	if s.startup == "ready" || s.reaching {
		return
	}
	s.reaching = true
	go func() {
		for !s.opts.reachable() {
			select {
			case <-s.quit:
				return
			case <-time.After(s.opts.reachEvery):
			}
		}
		s.post(reachEvent{})
	}()
}

// launch checks the pin off the engine goroutine, since reading a build runs a program, so a stop is never
// queued behind it; pinned finishes the launch.
func (s *supervisor) launch(slot *superviseSlot) {
	slot.lastStart, slot.started = s.opts.clock.Now(), true
	if s.opts.pin == nil {
		s.spawn(slot)
		return
	}
	slot.probing = true
	s.async++
	go func() { s.post(pinEvent{slot, s.opts.pin(slot.name)}) }()
}

func (s *supervisor) pinned(event pinEvent) {
	slot := event.slot
	slot.probing = false
	s.async--
	if !slot.wanted || s.shutting || slot.stopping || slot.child != nil {
		return
	}
	if event.err != nil {
		s.failed(slot, event.err.Error())
		return
	}
	s.spawn(slot)
}

func (s *supervisor) spawn(slot *superviseSlot) {
	s.helper(slot, phaseStarting, "")
	child, err := s.opts.spawn(superviseLaunch{name: slot.name, log: slot.name.logPath()})
	if err != nil {
		s.failed(slot, "could not start: "+err.Error())
		return
	}
	slot.generation++
	generation := slot.generation
	slot.child = child
	s.helper(slot, phaseRunning, "")
	go func() { s.post(exitEvent{slot, generation, <-child.Exited()}) }()
	if slot.name == helperQueue {
		s.watchReach()
	}
}

func (s *supervisor) failed(slot *superviseSlot, reason string) {
	s.helper(slot, phaseFailed, reason)
	if slot.name == helperQueue && s.startup != "ready" {
		s.setStartup("failed", "Agent Queue could not start: "+reason)
	}
	if slot.wanted && !s.shutting && !slot.stopping {
		s.schedule(slot)
	}
}

func (s *supervisor) exited(event exitEvent) {
	slot := event.slot
	if slot.generation != event.generation || slot.child == nil {
		return
	}
	slot.child = nil
	stopped := s.shutting || slot.stopping
	slot.stopping = false
	switch {
	case stopped:
		s.helper(slot, phaseStopped, "")
		if slot.wanted && !s.shutting {
			s.schedule(slot) // phone access was switched back on while the service stopped
		}
	case slot.name == helperRemote && event.exit.code == 0 && event.exit.signal == "" && !s.opts.phoneAccess():
		// The service exits 0 at once while phone access is off.
		slot.wanted = false
		s.helper(slot, phaseStopped, "")
	default:
		s.failed(slot, event.exit.reason())
	}
}

// terminate asks a helper to stop and forces it after the grace period.
func (s *supervisor) terminate(slot *superviseSlot) {
	if slot.child == nil {
		return
	}
	slot.stopping = true
	s.helper(slot, phaseStopping, "")
	slot.child.Terminate()
	generation := slot.generation
	s.opts.clock.AfterFunc(s.opts.grace, func() { s.post(killEvent{slot, generation}) })
}

func (s *supervisor) shutdown() {
	if s.shutting {
		return
	}
	s.shutting = true
	for _, slot := range s.slots {
		slot.wanted = false
		s.disarm(slot)
		if slot.child != nil {
			s.terminate(slot)
		} else if slot.phase != phaseStopped {
			s.helper(slot, phaseStopped, "")
		}
	}
	// A helper that survives SIGKILL must not keep the app waiting for ever.
	s.final = s.opts.clock.AfterFunc(s.opts.grace+s.opts.killWait, func() { s.post(giveUpEvent{}) })
}

func (s *supervisor) command(command superviseCommand) {
	switch command.Command {
	case "stop":
		s.shutdown()
	case "stop-waiting":
		if !s.shutting {
			s.opts.emit(superviseLine{Type: "error", Message: "stop-waiting only applies while helpers are stopping"})
			return
		}
		for _, slot := range s.slots {
			if slot.child != nil {
				slot.child.Kill()
			}
		}
	case "retry":
		if s.shutting {
			return
		}
		retried := false
		for _, slot := range s.slots {
			// Retry ends a throttle wait and a failed state; it never touches a running helper.
			if slot.wanted && slot.child == nil && !slot.probing {
				retried = true
				s.disarm(slot)
				slot.started = false
				s.attempt(slot)
			}
		}
		// Startup says "starting" only when something is starting again: otherwise nothing would ever end it.
		if retried {
			s.setStartup("starting", "Starting Agent Queue…")
		}
	case "phone-access":
		remote := s.slots[helperRemote]
		if s.shutting {
			return
		}
		if *command.Enabled {
			s.want(remote)
			return
		}
		remote.wanted = false
		s.disarm(remote)
		if remote.child != nil {
			s.terminate(remote)
		} else if remote.phase != phaseStopped {
			s.helper(remote, phaseStopped, "")
		}
	}
}

// phoneAccessEnabled reads remote.json the way the app's own supervisor did: anything unreadable is
// off, since the service would only exit again at once.
func phoneAccessEnabled(file string) bool {
	settings, err := ReadPrivate(file)
	if err != nil {
		return false
	}
	enabled, _ := settings["enabled"].(bool)
	return enabled
}

// superviseStatusWriter serialises the status channel.
type superviseStatusWriter struct {
	mu  sync.Mutex
	out io.Writer
}

func (w *superviseStatusWriter) emit(line superviseLine) {
	w.mu.Lock()
	defer w.mu.Unlock()
	data, err := json.Marshal(line)
	if err == nil {
		_, _ = w.out.Write(append(data, '\n'))
	}
}

// readSuperviseCommands turns stdin lines into events. End of input means the app closed its end.
func (s *supervisor) readCommands(in io.Reader) {
	reader := bufio.NewReaderSize(in, 4096)
	for {
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			// A line this long is no command: refuse it and skip the rest of it, never mistaking it for the end of input.
			s.opts.emit(superviseLine{Type: "error", Message: "The command line is too long"})
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = reader.ReadSlice('\n')
			}
			if err != nil {
				break
			}
			continue
		}
		if text := bytes.TrimSpace(line); len(text) > 0 {
			if command, parseErr := parseSuperviseCommand(text); parseErr != nil {
				s.opts.emit(superviseLine{Type: "error", Message: parseErr.Error()})
			} else {
				s.post(commandEvent{command})
			}
		}
		if err != nil {
			break
		}
	}
	s.post(stopEvent{})
}

// lifelineHeld records whether Main adopted a valid lifeline at startup.
var lifelineHeld bool

var errNoLifeline = errors.New("supervise needs the app's lifeline (a pipe on descriptor 3, named in " + lifeline.Env + ") and refuses to start without one: it must never outlive the app")

// SuperviseMain runs the supervisor for the app that started it.
func SuperviseMain(g *Gate, args []string) (int, error) {
	if len(args) != 0 {
		return exitUsage, usageError("Usage: agent-heavy supervise")
	}
	if !lifelineHeld {
		return 125, errNoLifeline
	}
	spawn, pin, err := newSuperviseHost(g)
	if err != nil {
		return 125, err
	}
	if job, err := superviseConfine(); err != nil {
		fmt.Fprintln(os.Stderr, "agent-heavy: helpers are guarded by the lifeline alone:", err)
	} else {
		defer func() { _ = job }() // kept open for the life of the process
	}
	stateLogs := func(launch superviseLaunch) superviseLaunch {
		launch.log = filepath.Join(g.State, launch.log)
		return launch
	}
	// agent-remote reads its settings from the same directory, found the same way.
	home, err := homeDirectory()
	if err != nil {
		return 125, err
	}
	configDirectory, err := defaultConfigDirectory(home)
	if err != nil {
		return 125, err
	}
	settings := filepath.Join(configDirectory, "remote.json")
	out := &superviseStatusWriter{out: os.Stdout}
	engine := newSupervisor(superviseOptions{
		throttle: superviseThrottle, grace: superviseGrace, killWait: superviseKillWait, reachEvery: superviseReach,
		clock: realClock{},
		spawn: func(launch superviseLaunch) (superviseChild, error) { return spawn(stateLogs(launch)) },
		reachable: func() bool {
			probe := *g
			probe.ControlDeadline = time.Now().Add(2 * time.Second)
			_, err := probe.QueueControl("build", nil)
			return err == nil
		},
		pin:         pin,
		phoneAccess: func() bool { return phoneAccessEnabled(settings) },
		emit:        out.emit,
	})
	// The app can die with a status line unread: the write then fails instead of ending supervise before it stops its helpers.
	signal.Ignore(syscall.SIGPIPE)
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, syscall.SIGTERM, os.Interrupt)
	lifeline.Notify(signals)
	defer signal.Stop(signals)
	go func() {
		<-signals
		engine.post(stopEvent{})
	}()
	go engine.readCommands(os.Stdin)
	go func() {
		for {
			select {
			case <-engine.quit:
				return
			case <-time.After(superviseSettings):
				engine.post(settingsEvent{})
			}
		}
	}()
	// Helpers start from one goroutine that outlives them (see lifeline.StartHelper).
	lifeline.RunOnOwnThread(engine.run)
	return 0, nil
}
