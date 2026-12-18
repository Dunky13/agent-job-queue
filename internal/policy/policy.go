// Package policy owns the words, tones, marks and action rules every shell
// shows (ADR 0014 decisions 2 to 5). The status, learning, settings and advice
// readings publish the results; a shell renders them and decides nothing.
package policy

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Dunky13/agent-job-queue/internal/wire"
)

// Limits and durations the queue offers.
var (
	LimitChoices = []int{1, 2, 3, 4, 5, 6, 7, 8}
	DrainChoices = []int{30, 60, 120, 240}
	Modes        = []string{"fixed", "adaptive"}
)

const (
	// DrainEffect says what a drain does, wherever a shell mentions one.
	DrainEffect = "New jobs are not accepted; queued and running jobs are unaffected."
	// HeadroomMin and HeadroomMax bound the whole percents of a headroom.
	HeadroomMin = 5
	HeadroomMax = 50
)

// IsWaiting and IsRunning classify a state as the queue's lists do: the daemon
// counts paused commands and held leases as active.
func IsWaiting(state string) bool {
	return slices.Contains([]string{"queued", "waiting", "stashed"}, state)
}
func IsRunning(state string) bool {
	return slices.Contains([]string{"running", "starting", "cancelling", "paused", "held"}, state)
}

func capitalized(value string) string {
	value = strings.ReplaceAll(value, "_", " ")
	if value == "" {
		return value
	}
	return strings.ToUpper(value[:1]) + value[1:]
}

func failed(job wire.Job) bool {
	return job.State == "failed" || job.ExitCode != nil && *job.ExitCode != 0
}

// exitWord names a finished job's non-zero exit: a kill and a stop are not the
// command's own failure.
func exitWord(code int) string {
	switch code {
	case 137:
		return "Killed (exit 137)"
	case 143:
		return "Stopped (exit 143)"
	}
	return fmt.Sprintf("Failed (exit %d)", code)
}

// StatusWord is the one word every surface shows for a job: the state while it
// runs, Waiting while it waits, the outcome once it finished.
func StatusWord(job wire.Job) string {
	lease := job.Kind == "lease"
	switch {
	case lease && IsRunning(job.State):
		return "Leased"
	case job.State == "paused":
		return "Paused"
	case IsRunning(job.State):
		if job.State == "running" {
			return "Running"
		}
		if job.ExitCode != nil && *job.ExitCode != 0 {
			return exitWord(*job.ExitCode)
		}
		return capitalized(job.State)
	case IsWaiting(job.State):
		return "Waiting"
	case job.ExitCode != nil && *job.ExitCode != 0:
		return exitWord(*job.ExitCode)
	}
	switch job.State {
	case "done", "succeeded":
		return "Succeeded"
	case "released":
		if job.Lease == nil || job.Lease.Reason == nil || *job.Lease.Reason == "released" {
			return "Released"
		}
		return "Cancelled"
	case "cancelled", "canceled":
		return "Cancelled"
	}
	return capitalized(job.State)
}

// Tone is how a surface colors the job's word and mark.
func Tone(job wire.Job) string {
	switch {
	case failed(job):
		return wire.ToneCritical
	case job.State == "cancelled" || job.State == "canceled":
		return wire.ToneNeutral
	case job.State == "paused" || IsWaiting(job.State):
		return wire.ToneCaution
	case IsRunning(job.State):
		return wire.TonePositive
	}
	return wire.ToneNeutral
}

const (
	startUnavailable  = "This job cannot be started from its current state. Return to the queue to see its latest status."
	cancelUnavailable = "This job is no longer available to cancel."
	moveUnavailable   = "This job cannot be moved from its current state."
)

func laneOf(job wire.Job) string {
	if job.Lane == "" {
		return "default"
	}
	return job.Lane
}

// atLaneEnd reports whether a waiting job already heads (front) or ends its
// lane in the daemon's order, priority descending, then job ID: moving it would
// change nothing.
func atLaneEnd(job wire.Job, jobs []wire.Job, front bool) bool {
	ahead := func(a, b wire.Job) bool { return a.Priority > b.Priority || a.Priority == b.Priority && a.ID < b.ID }
	return !slices.ContainsFunc(jobs, func(other wire.Job) bool {
		if other.ID == job.ID || !IsWaiting(other.State) || laneOf(other) != laneOf(job) {
			return false
		}
		if front {
			return ahead(other, job)
		}
		return ahead(job, other)
	})
}

func reorder(job wire.Job, jobs []wire.Job, front bool) wire.Action {
	allowed := IsWaiting(job.State) && job.CanReorder
	action := wire.Action{Enabled: allowed}
	if !allowed {
		action.Reason = moveUnavailable
	}
	action.Visible = allowed && !atLaneEnd(job, jobs, front)
	return action
}

// JobActions computes what the operator may do with job among jobs, the
// snapshot's whole list, which a lane's order needs.
func JobActions(job wire.Job, jobs []wire.Job) wire.JobActions {
	canStart := IsWaiting(job.State) && job.CanStart
	cancel := wire.Action{Enabled: job.CanCancel, Visible: job.CanCancel, Confirm: &wire.Confirm{
		Action: "Cancel job", Decline: "Keep job", Title: "Cancel this job?",
		Body: "This removes the waiting command before it starts."}}
	switch {
	case job.Kind == "lease":
		cancel.Confirm.Body = "This ends the lease or its request. No process is stopped."
	case IsRunning(job.State):
		cancel.Confirm.Body = "This stops the running command and its managed child processes. Work already written to disk remains."
	}
	if !cancel.Enabled {
		cancel.Reason, cancel.Confirm = cancelUnavailable, nil
	}
	start := wire.Action{Enabled: canStart, Visible: canStart, Confirm: &wire.Confirm{
		Action: "Start now", Decline: "Keep waiting", Title: "Start this job now?",
		Body: "This bypasses the parallel limit and adaptive resource checks and may increase CPU and memory pressure. Other queued jobs keep their order."}}
	if !start.Enabled {
		start.Reason, start.Confirm = startUnavailable, nil
	}
	return wire.JobActions{Cancel: cancel, Last: reorder(job, jobs, false), Next: reorder(job, jobs, true), Start: start}
}

// QueueMark is the queue's icon state. A pause outranks a drain, because
// queued jobs wait for a resume either way; an untrusted drain file keeps
// intake closed until someone removes it.
func QueueMark(queue wire.Queue) string {
	switch {
	case queue.DrainError != "":
		return wire.MarkAttention
	case strings.EqualFold(queue.Status, "paused"):
		return wire.MarkPaused
	case queue.DrainUntil != "":
		return wire.MarkDraining
	case queue.Running > 0:
		return wire.MarkRunning
	}
	return wire.MarkIdle
}

func queueWord(mark string) (string, string) {
	switch mark {
	case wire.MarkAttention:
		return "Drain needs attention", wire.ToneCritical
	case wire.MarkPaused:
		return "Paused", wire.ToneCaution
	case wire.MarkDraining:
		return "Draining", wire.ToneCaution
	case wire.MarkRunning:
		return "Running", wire.TonePositive
	}
	return "Idle", wire.ToneNeutral
}

// ActiveText is the count line the pill and the panel show, by kind so it
// agrees with the Running count: "3 running · 1 lease · 1 paused · 2 waiting".
func ActiveText(jobs []wire.Job) string {
	active, leases, paused, waiting := 0, 0, 0, 0
	for _, job := range jobs {
		switch {
		case IsRunning(job.State):
			active++
			if job.Kind == "lease" {
				leases++
			} else if job.State == "paused" {
				paused++
			}
		case IsWaiting(job.State):
			waiting++
		}
	}
	parts := []string{fmt.Sprintf("%d running", active-leases-paused)}
	if leases > 0 {
		parts = append(parts, plural(leases, "lease"))
	}
	if paused > 0 {
		parts = append(parts, fmt.Sprintf("%d paused", paused))
	}
	return strings.Join(append(parts, fmt.Sprintf("%d waiting", waiting)), " · ")
}

func plural(count int, word string) string {
	if count == 1 {
		return fmt.Sprintf("%d %s", count, word)
	}
	return fmt.Sprintf("%d %ss", count, word)
}

// DrainLabel is a drain's length in words.
func DrainLabel(minutes int) string {
	switch {
	case minutes < 60:
		return fmt.Sprintf("%d minutes", minutes)
	case minutes == 60:
		return "1 hour"
	}
	return fmt.Sprintf("%d hours", minutes/60)
}

// ModeLabel is a scheduling mode's name.
func ModeLabel(mode string) string { return capitalized(mode) }

// QueueActions computes the actions on the queue as a whole.
func QueueActions(queue wire.Queue, scheduler *wire.Scheduler) wire.QueueActions {
	paused := strings.EqualFold(queue.Status, "paused")
	actions := wire.QueueActions{}
	actions.Resume = wire.Action{Enabled: paused, Visible: paused}
	if !paused {
		actions.Resume.Reason = "The queue is not paused."
	}
	// Undrain also removes a drain file the daemon cannot trust.
	draining := queue.DrainUntil != "" || queue.DrainError != ""
	actions.Undrain = wire.Action{Enabled: draining, Visible: draining}
	if !draining {
		actions.Undrain.Reason = "The queue is not draining."
	}
	// A new drain replaces the end time of one already active.
	actions.Drain = wire.DrainAction{Effect: DrainEffect, Action: wire.Action{Enabled: true, Visible: true}}
	for _, minutes := range DrainChoices {
		actions.Drain.Choices = append(actions.Drain.Choices, wire.Choice[int]{Enabled: true, Label: DrainLabel(minutes), Value: minutes})
	}
	actions.Limit = wire.ChoiceAction[int]{Action: wire.Action{Enabled: true, Visible: true}}
	for _, limit := range LimitChoices {
		actions.Limit.Choices = append(actions.Limit.Choices, wire.Choice[int]{
			Enabled: queue.Limit == nil || *queue.Limit != limit, Label: fmt.Sprint(limit), Value: limit})
	}
	actions.Scheduling = wire.ChoiceAction[string]{Action: wire.Action{Enabled: scheduler != nil, Visible: scheduler != nil}}
	if scheduler == nil {
		actions.Scheduling.Reason = "Resource monitoring is unavailable."
	}
	for _, mode := range Modes {
		actions.Scheduling.Choices = append(actions.Scheduling.Choices, wire.Choice[string]{
			Enabled: scheduler != nil && scheduler.Mode != mode, Label: ModeLabel(mode), Value: mode})
	}
	return actions
}

const (
	pausedByRestartText = "Paused after a restart; resume to run queued jobs."
	pausedText          = "Queue paused. Waiting jobs will not start automatically."
)

// Apply fills the policy fields of a status reading: every job's word, tone
// and actions, and the queue's word, tone, mark, count line and actions.
func Apply(snapshot *wire.Snapshot) {
	for index := range snapshot.Jobs {
		job := &snapshot.Jobs[index]
		job.StatusWord, job.Tone = StatusWord(*job), Tone(*job)
		job.Actions = JobActions(*job, snapshot.Jobs)
	}
	queue := &snapshot.Queue
	queue.Mark = QueueMark(*queue)
	queue.StatusWord, queue.Tone = queueWord(queue.Mark)
	queue.ActiveText = ActiveText(snapshot.Jobs)
	queue.PausedText = ""
	if strings.EqualFold(queue.Status, "paused") {
		queue.PausedText = pausedText
		if queue.PausedByRestart {
			queue.PausedText = pausedByRestartText
		}
	}
	queue.Actions = QueueActions(*queue, snapshot.Scheduler)
}
