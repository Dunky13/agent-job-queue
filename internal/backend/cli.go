package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/buildinfo"
	"github.com/Dunky13/agent-job-queue/internal/lifeline"
	"github.com/Dunky13/agent-job-queue/internal/policy"
	"github.com/Dunky13/agent-job-queue/internal/wire"
)

const usage = `Usage: agent-heavy <command>
  run [--label NAME] [--lane LANE] [--on-drain wait|fail|direct] -- COMMAND [ARGUMENTS...]
  status [--json]
  lane list|acquire|wait|status|renew|release [--json]
  plugins list|validate|reload [--json]
  pause
  resume [--json]
  drain [--for DURATION] [--wait] [--cancel-queued] [--cancel-running] [--json]
  undrain [--force | --keep-paused] [--json]
  idle --json
  update-restart prepare --json | cancel
  update-gate run [--json] | cancel | release
  supervise
  daemon
  wait JOB_ID
  logs JOB_ID
  cancel|start JOB_ID [--json]
  next|last JOB_ID... [--json]
  pause-job|resume-job JOB_ID [--json]
  move JOB_ID --before|--after TARGET_ID
  priority JOB_ID PRIORITY
  limit COUNT [--json]
  scheduling fixed|adaptive [--json]
  settings get | set headroom.memory|headroom.cpu PERCENT [--json]
  scheduler [--once]
  advice [--json]
  system --json
  assist report [--json] [--names] | prepare [--runner ID] [--names] --json | parse FILE --json
  profiles list|show|edit|merge|combine|split|reset|regroup|significance
  agents status|install|remove [--runner ID] [--json]
  version [--json|--build]
  update-check [--json] [--installed]
  setup [next --json]
Commands receive stdin EOF. Supply input as argv or an explicit file.
`

func Main(args []string) int {
	// First, before anything can spawn a process: see internal/lifeline.
	lifelineHeld = lifeline.Adopt(len(args) > 0 && (args[0] == "daemon" || args[0] == "scheduler" || args[0] == "supervise" || args[0] == "update-gate"))
	setPrivateUmask()
	args, reexecBuild, reexecuted, markerErr := takeReexecMarker(args)
	if markerErr != nil {
		fmt.Fprintln(os.Stderr, "agent-heavy:", markerErr)
		return exitUsage
	}
	original := args
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Print(usage)
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	if commandHelp(args) {
		fmt.Print(usage)
		return 0
	}
	if args[0] == "--version" {
		args = append([]string{"version"}, args[1:]...)
	}
	switch args[0] {
	case "version":
		return VersionMain(args)
	case "update-check":
		return UpdateCheckMain(args[1:])
	case "profiles":
		return LearningMain(args[1:])
	case "agents":
		return IntegrationMain(args[1:])
	case "install":
		return InstallMain(args[1:])
	case "setup":
		return SetupMain(args[1:])
	case "ctrl-break":
		return ctrlBreakMain(args[1:])
	}
	if args[0] == "--" || args[0] == "--label" || args[0] == "--lane" || args[0] == "--on-drain" {
		args = append([]string{"run"}, args...)
	}
	g, err := NewGate()
	if err != nil {
		fmt.Fprintln(os.Stderr, "agent-heavy:", err)
		return 125
	}
	if err := g.entryProbe(args[0], args[1:], buildinfo.Number(), reexecuted, reexecBuild, original); err != nil {
		fmt.Fprintln(os.Stderr, "agent-heavy:", err)
		return 125
	}
	code, err := dispatch(g, args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "agent-heavy:", err)
		// run and wait return the wrapped command's status, and many tools exit
		// 2, so their own usage errors keep 125.
		var usage usageError
		if errors.As(err, &usage) && args[0] != "run" && args[0] != "wait" {
			return exitUsage
		}
		return 125
	}
	return code
}

// exitUsage is the status for a command line an admin command cannot parse, as
// for lane, plugins, agents and install, so callers can tell it from 125, a
// queue failure. run and wait keep 125 (see Main).
const exitUsage = 2

// usageError is a command line the CLI cannot parse.
type usageError string

func (e usageError) Error() string { return string(e) }

func commandHelp(args []string) bool {
	if len(args) < 2 {
		return false
	}
	if args[0] == "run" {
		for i := 1; i < len(args); i++ {
			switch {
			case args[i] == "--":
				return false
			case args[i] == "--label" || args[i] == "--lane" || args[i] == "--on-drain":
				i++
			case strings.HasPrefix(args[i], "--label=") || strings.HasPrefix(args[i], "--lane=") || strings.HasPrefix(args[i], "--on-drain="):
			case args[i] == "--help" || args[i] == "-h":
				return true
			default:
				return false
			}
		}
		return false
	}
	switch args[0] {
	case "daemon", "supervise", "update-gate", "pause", "resume", "drain", "undrain", "idle", "update-restart", "execute-attempt", "status", "wait", "cancel", "pause-job", "resume-job", "logs", "cleanup", "execute", "next", "last", "move", "priority", "limit", "start", "scheduling", "settings", "scheduler", "advice", "system", "assist", "profiles", "agents", "version", "update-check", "setup", "lane", "plugins":
		for _, arg := range args[1:] {
			if arg == "--help" || arg == "-h" {
				return true
			}
		}
	}
	return false
}
func argumentInt(value string) (int, error) {
	id, err := strconv.Atoi(value)
	if err != nil {
		return 0, usageError("Expected an integer argument")
	}
	return id, nil
}

// runLaneArguments also accepts --lane when lanes is true. Without it, a
// leading --lane stays part of the command as it always has. The fourth result
// is the --on-drain choice, wait by default.
func runLaneArguments(rest []string, lanes bool) ([]string, string, string, string, error) {
	label, lane, onDrain := "", "", drainWait
	for len(rest) > 0 {
		if rest[0] == "--" {
			return rest[1:], label, lane, onDrain, nil
		}
		if rest[0] == "--on-drain" || strings.HasPrefix(rest[0], "--on-drain=") {
			if rest[0] == "--on-drain" {
				if len(rest) < 2 {
					return nil, "", "", "", errDrainPolicy
				}
				onDrain, rest = rest[1], rest[2:]
			} else {
				onDrain, rest = strings.TrimPrefix(rest[0], "--on-drain="), rest[1:]
			}
			if onDrain != drainWait && onDrain != drainFail && onDrain != drainDirect {
				return nil, "", "", "", errDrainPolicy
			}
			continue
		}
		if lanes && (rest[0] == "--lane" || strings.HasPrefix(rest[0], "--lane=")) {
			if rest[0] == "--lane" {
				if len(rest) < 2 {
					return nil, "", "", "", errors.New("--lane requires a value")
				}
				lane, rest = rest[1], rest[2:]
			} else {
				lane, rest = strings.TrimPrefix(rest[0], "--lane="), rest[1:]
			}
			if lane != defaultLaneName && !pluginNamePattern.MatchString(lane) {
				return nil, "", "", "", errors.New("Lane names match ^[a-z][a-z0-9-]{0,31}$")
			}
			continue
		}
		if rest[0] == "--label" {
			if len(rest) < 2 {
				return nil, "", "", "", usageError("--label requires a value")
			}
			label = rest[1]
			rest = rest[2:]
		} else if strings.HasPrefix(rest[0], "--label=") {
			label = strings.TrimPrefix(rest[0], "--label=")
			rest = rest[1:]
		} else {
			return rest, label, lane, onDrain, nil
		}
		if strings.TrimSpace(label) == "" {
			return nil, "", "", "", usageError("Label must be 1 to 120 printable characters")
		}
	}
	return rest, label, lane, onDrain, nil
}

// reorderAll is next or last with several job IDs.
func reorderAll(g *Gate, command string, arguments []string) error {
	ids := make([]int, len(arguments))
	for index, argument := range arguments {
		id, err := argumentInt(argument)
		if err != nil {
			return err
		}
		if id < 0 {
			return usageError("Task ID must be nonnegative")
		}
		if slices.Contains(ids[:index], id) {
			return usageError(fmt.Sprintf("Job %d is named twice", id))
		}
		ids[index] = id
	}
	err := ReorderAll(g, ids, command)
	// An older daemon reads only a single id, so it refuses the list. This one never sees an invalid ID from here.
	if err != nil && strings.Contains(err.Error(), "Invalid queue job ID") {
		err = fmt.Errorf("%w (the running queue daemon predates moving several jobs: update agent-heavy and restart the queue)", err)
	}
	if err == nil {
		fmt.Printf("agent-heavy: moved %d jobs\n", len(ids))
	}
	return err
}

// actionMessage is the sentence an action command prints with --json, empty
// when args is not one of those actions. The ID or value is already validated
// by the action itself, so a failure never reaches it.
func actionMessage(args []string) string {
	command, rest := args[0], args[1:]
	number := func() int {
		if len(rest) == 0 {
			return -1
		}
		value, err := strconv.Atoi(rest[0])
		if err != nil {
			return -1
		}
		return value
	}
	switch command {
	case "next":
		if len(rest) > 1 {
			return policy.MovedAllFirst(len(rest))
		}
		return policy.MovedFirst(number())
	case "last":
		if len(rest) > 1 {
			return policy.MovedAllLast(len(rest))
		}
		return policy.MovedLast(number())
	case "start":
		return policy.Started(number())
	case "cancel":
		return policy.Cancelled(number())
	case "pause-job":
		return policy.JobPaused(number())
	case "resume-job":
		return policy.JobResumed(number())
	case "limit":
		return policy.LimitChanged(number())
	case "scheduling":
		if len(rest) == 1 {
			return policy.SchedulingChanged(rest[0])
		}
	case "resume":
		return policy.Resumed()
	case "undrain":
		return policy.Undrained()
	case "drain":
		if options, err := parseDrainArguments(rest); err == nil {
			return policy.Drained(options.duration, options.forGiven, options.cancelQueued, options.cancelRunning)
		}
	}
	return ""
}

// dispatch runs one command. A trailing --json on an action command makes it
// print only {"message": ...} once it succeeded, so a shell shows Go's sentence.
func dispatch(g *Gate, args []string) (int, error) {
	if len(args) < 2 || args[len(args)-1] != "--json" || actionMessage(args[:len(args)-1]) == "" {
		return dispatchCommand(g, args)
	}
	args = args[:len(args)-1]
	// The action's own notes are held back: on success only the message is printed,
	// and on failure they reach stderr as they would without --json.
	held, err := os.CreateTemp("", "agent-heavy-action-")
	if err != nil {
		return 125, err
	}
	defer os.Remove(held.Name())
	defer held.Close()
	stdout, stderr := os.Stdout, os.Stderr
	code, err := func() (int, error) {
		// The streams come back even if the command panics.
		defer func() { os.Stdout, os.Stderr = stdout, stderr }()
		os.Stdout, os.Stderr = held, held
		return dispatchCommand(g, args)
	}()
	if code != 0 || err != nil {
		if _, seekErr := held.Seek(0, io.SeekStart); seekErr == nil {
			_, _ = io.Copy(os.Stderr, held)
		}
		return code, err
	}
	return 0, json.NewEncoder(os.Stdout).Encode(wire.Result{Message: actionMessage(args)})
}

func dispatchCommand(g *Gate, args []string) (int, error) {
	command := args[0]
	rest := args[1:]
	switch command {
	case "run":
		argv, label, lane, onDrain, err := runLaneArguments(rest, true)
		if err != nil {
			if lane != "" || containsString(rest, "--lane") || errors.Is(err, errDrainPolicy) {
				fmt.Fprintln(os.Stderr, "agent-heavy:", err)
				return laneExitUsage, nil
			}
			return 125, err
		}
		return RunInLaneOnDrain(g, argv, label, lane, onDrain)
	case "lane":
		return LaneMain(g, rest, os.Stdout, os.Stderr), nil
	case "plugins":
		return PluginsMain(g, rest, os.Stdout, os.Stderr), nil
	case "status":
		if len(rest) > 1 || (len(rest) == 1 && rest[0] != "--json") {
			return 125, usageError("Usage: agent-heavy status [--json]")
		}
		data, err := StatusData(g)
		if err != nil {
			return 125, err
		}
		if len(rest) == 1 {
			return 0, json.NewEncoder(os.Stdout).Encode(data)
		}
		var limit any
		if data.Queue.Limit != nil {
			limit = *data.Queue.Limit
		}
		drainNote := ""
		if until, err := time.Parse(time.RFC3339, data.Queue.DrainUntil); err == nil {
			drainNote = ", draining until " + drainClock(until)
		} else if data.Queue.DrainError != "" {
			drainNote = ", intake closed by an invalid drain file"
		}
		status := data.Queue.Status
		if data.Queue.PausedByRestart {
			status = "paused by an unclean restart (agent-heavy resume starts its jobs)"
		}
		fmt.Printf("Queue %s%s: %v running, %v waiting; limit %v\n", status, drainNote, data.Queue.Running, data.Queue.Waiting, limit)
		fmt.Printf("Scheduling %s: %s\n", data.Scheduler.Mode, data.Scheduler.Reason)
		if len(data.Scheduler.Hogs) > 0 {
			fmt.Println("Low on resources. Using the most:")
			for _, hog := range data.Scheduler.Hogs {
				line := fmt.Sprintf("  %s: %.1f GiB, %.1f cores, processes %d. %s", hog.Name, float64(hog.MemoryBytes)/float64(GiB), hog.CPUCores, hog.Processes, hog.Suggestion)
				fmt.Println(strings.TrimRight(line, " "))
			}
		}
		for _, job := range data.Jobs {
			context := job.Project
			if job.Branch != "" {
				context += " / " + job.Branch
			}
			suffix := ""
			if job.QueuePosition != nil {
				suffix += fmt.Sprintf("; queue #%v", *job.QueuePosition)
			}
			if job.ExitCode != nil {
				suffix += fmt.Sprintf("; exit=%v", *job.ExitCode)
			}
			if job.Kind == "lease" {
				fmt.Printf("  lease %v: %s | %s | lane %s%s\n", job.ID, job.Phase, job.Title, job.Lane, suffix)
				continue
			}
			if job.Lane != "" && job.Lane != defaultLaneName {
				suffix += "; lane " + job.Lane
			}
			fmt.Printf("  job %v: %s | %s | %s%s\n", job.ID, job.Phase, job.Title, context, suffix)
		}
		if data.Queue.LegacyOccupied {
			fmt.Println("The shared job slot has no valid owner record, so jobs cannot start. Inspect it before clearing anything.")
		}
		return 0, nil
	case "daemon":
		if len(rest) != 0 {
			return 125, usageError("Usage: agent-heavy daemon")
		}
		return 0, ServeQueue(g)
	case "drain":
		return DrainMain(g, rest)
	case "undrain":
		return UndrainMain(g, rest)
	case "idle":
		return IdleMain(g, rest)
	case "update-restart":
		return UpdateRestartMain(g, rest)
	case "update-gate":
		return UpdateGateMain(g, rest)
	case "supervise":
		return SuperviseMain(g, rest)
	case "pause", "resume":
		if len(rest) != 0 {
			return 125, usageError("Usage: agent-heavy pause|resume")
		}
		_, err := g.QueueControl(command, nil)
		return 0, err
	case "execute-attempt":
		if len(rest) != 3 {
			return 125, usageError("Invalid execution attempt arguments")
		}
		id, err := argumentInt(rest[0])
		if err != nil {
			return 125, err
		}
		return ExecuteAttempt(g, id, rest[1], rest[2])
	case "execute":
		return 125, errors.New("Legacy unfenced execution is unsupported; submit through run")
	case "scheduler":
		if len(rest) > 1 || (len(rest) == 1 && rest[0] != "--once") {
			return 125, usageError("Usage: agent-heavy scheduler [--once]")
		}
		return 0, ServeScheduler(g, len(rest) == 1)
	case "scheduling":
		if len(rest) != 1 {
			return 125, usageError("Usage: agent-heavy scheduling fixed|adaptive")
		}
		if err := SetSchedulingMode(g, rest[0]); err != nil {
			return 125, err
		}
		fmt.Printf("agent-heavy: scheduling mode %s saved\n", rest[0])
		return 0, nil
	case "advice":
		return 0, AdviceMain(g, rest, os.Stdout)
	case "system":
		return 0, SystemMain(g, rest, os.Stdout)
	case "assist":
		return 0, AssistMain(g, rest, os.Stdout)
	case "settings":
		return 0, SettingsMain(g, rest, os.Stdout)
	case "move":
		moveUsage := usageError("Usage: agent-heavy move JOB_ID --before|--after TARGET_ID")
		if len(rest) != 3 || (rest[1] != "--before" && rest[1] != "--after") {
			return 125, moveUsage
		}
		id, err := argumentInt(rest[0])
		if err != nil {
			return 125, err
		}
		target, err := argumentInt(rest[2])
		if err != nil {
			return 125, err
		}
		if id < 0 || target < 0 {
			return 125, usageError("Task ID must be nonnegative")
		}
		priority, err := Move(g, id, target, rest[1] == "--after")
		// The app installs a new CLI in place while an older daemon may still run.
		if err != nil && strings.Contains(err.Error(), "Unknown queue operation") {
			err = fmt.Errorf("%w (the running queue daemon predates move: update agent-heavy and restart the queue)", err)
		}
		if err == nil {
			fmt.Printf("agent-heavy: job %d priority %d\n", id, priority)
		}
		return 0, err
	case "priority":
		if len(rest) != 2 {
			return 125, usageError("Usage: agent-heavy priority JOB_ID PRIORITY")
		}
		first, err := argumentInt(rest[0])
		if err != nil {
			return 125, err
		}
		priority, err := argumentInt(rest[1])
		if err != nil {
			return 125, err
		}
		priority, err = Reorder(g, first, command, priority)
		if err == nil {
			fmt.Printf("agent-heavy: job %d priority %d\n", first, priority)
		}
		return 0, err
	case "wait":
		if len(rest) != 1 {
			return 125, usageError("Usage: agent-heavy wait JOB_ID")
		}
		id, err := argumentInt(rest[0])
		if err != nil || id < 0 {
			return 125, usageError("Usage: agent-heavy wait JOB_ID")
		}
		return WaitJob(g, id)
	case "cancel", "pause-job", "resume-job", "logs", "cleanup", "next", "last", "limit", "start":
		if len(rest) > 1 && (command == "next" || command == "last") {
			return 0, reorderAll(g, command, rest)
		}
		if len(rest) != 1 {
			if command == "limit" {
				return 125, usageError("Usage: agent-heavy limit COUNT")
			}
			return 125, usageError("Usage: agent-heavy " + command + " JOB_ID")
		}
		value, err := argumentInt(rest[0])
		if err != nil {
			return 125, err
		}
		if value < 0 {
			return 125, usageError("Task ID must be nonnegative")
		}
		switch command {
		case "cancel":
			err = Cancel(g, value)
			if err == nil {
				fmt.Fprintf(os.Stderr, "agent-heavy: job %d cancelled\n", value)
			}
		case "pause-job", "resume-job":
			err = SetJobPaused(g, value, command == "pause-job")
			if err == nil {
				fmt.Fprintf(os.Stderr, "agent-heavy: job %d %sd\n", value, strings.TrimSuffix(command, "-job"))
			}
		case "logs":
			_, err = readLogFrom(g.LogPath(value), 0)
		case "cleanup":
			err = Cleanup(g, value)
		case "next", "last":
			var priority int
			priority, err = Reorder(g, value, command, 0)
			if err == nil {
				fmt.Printf("agent-heavy: job %d priority %d\n", value, priority)
			}
		case "limit":
			err = SetLimit(g, value)
			if err == nil {
				fmt.Printf("agent-heavy: parallel limit %d saved\n", value)
			}
		case "start":
			err = StartJob(g, value)
			if err == nil {
				fmt.Printf("agent-heavy: job %d started now\n", value)
			}
		}
		return 0, err
	}
	return 125, usageError(fmt.Sprintf("Unknown command %q; use --help", command))
}
