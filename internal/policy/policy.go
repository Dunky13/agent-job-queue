// Package policy owns the words, tones, marks and action rules every shell
// shows (ADR 0014 decisions 2 to 5). The status, learning, settings and advice
// readings publish the results; a shell renders them and decides nothing.
package policy

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Dunky13/agent-job-queue/internal/wire"
)

// The numbers every shell and validator shares. The sentences below are built
// from them, so a limit changes in one place.
const (
	// HeadroomMin and HeadroomMax bound the whole percents of a headroom.
	HeadroomMin = 5
	HeadroomMax = 50
	// MaxParallel is the highest parallel limit.
	MaxParallel = 8
	// MaxSelection is how many groups and workloads one merge takes.
	MaxSelection = 32
	// MaxLabelLength is a group name's length in characters.
	MaxLabelLength = 120
	// MaxSearchLength is the longest search text of the learning screens.
	MaxSearchLength = 120
	// MaxCPUFloorCores and MaxMemoryFloorBytes bound an operator's minimums.
	MaxCPUFloorCores    = 1024
	MaxMemoryFloorBytes = 1 << 50
	// MinMemoryHeadroomBytes is the memory the controller always keeps free, more
	// than a small headroom on a small Mac.
	MinMemoryHeadroomBytes = 1 << 30
)

// Choices the queue offers.
var (
	// DrainChoices are the drain lengths, in minutes.
	DrainChoices = []int{30, 60, 120, 240}
	modes        = []string{"fixed", "adaptive"}
)

// isWaiting and isRunning classify a state as the queue's lists do: the daemon
// counts paused commands and held leases as active.
func isWaiting(state string) bool {
	return slices.Contains([]string{"queued", "waiting", "stashed"}, state)
}
func isRunning(state string) bool {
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

// releasedCleanly reports whether a released lease was released by its owner; a
// cancelled or corrupted one is also reported as released, with the reason.
func releasedCleanly(job wire.Job) bool {
	return job.Lease == nil || job.Lease.Reason == nil || *job.Lease.Reason == "released"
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
	case lease && isRunning(job.State):
		return "Leased"
	case job.State == "paused":
		return "Paused"
	case isRunning(job.State):
		if job.State == "running" {
			return "Running"
		}
		if job.ExitCode != nil && *job.ExitCode != 0 {
			return exitWord(*job.ExitCode)
		}
		return capitalized(job.State)
	case isWaiting(job.State):
		return "Waiting"
	case job.ExitCode != nil && *job.ExitCode != 0:
		return exitWord(*job.ExitCode)
	}
	switch job.State {
	case "done", "succeeded":
		return "Succeeded"
	case "released":
		if releasedCleanly(job) {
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
	case job.State == "paused" || isWaiting(job.State):
		return wire.ToneCaution
	case isRunning(job.State):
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
		if other.ID == job.ID || !isWaiting(other.State) || laneOf(other) != laneOf(job) {
			return false
		}
		if front {
			return ahead(other, job)
		}
		return ahead(job, other)
	})
}

func reorder(job wire.Job, jobs []wire.Job, front bool) wire.Action {
	allowed := isWaiting(job.State) && job.CanReorder
	action := wire.Action{Enabled: allowed}
	if !allowed {
		action.Reason = moveUnavailable
	}
	action.Visible = allowed && !atLaneEnd(job, jobs, front)
	return action
}

// JobActions computes what the operator may do with job among jobs, the
// snapshot's whole list, which a lane's order needs. Start and Cancel carry their
// confirmation on every unfinished job, whether or not the action is allowed
// now, so a surface that opened it keeps its words; Enabled and Reason say
// whether it can proceed.
func JobActions(job wire.Job, jobs []wire.Job) wire.JobActions {
	canStart := isWaiting(job.State) && job.CanStart
	cancel := wire.Action{Enabled: job.CanCancel, Visible: job.CanCancel, Confirm: &wire.Confirm{
		Action: "Cancel job", Decline: "Keep job", Title: "Cancel this job?",
		Body: "This removes the waiting command before it starts."}}
	switch {
	case job.Kind == "lease":
		cancel.Confirm.Body = "This ends the lease or its request. No process is stopped."
	case isRunning(job.State):
		cancel.Confirm.Body = "This stops the running command and its managed child processes. Work already written to disk remains."
	}
	if !cancel.Enabled {
		cancel.Reason = cancelUnavailable
	}
	start := wire.Action{Enabled: canStart, Visible: canStart, Confirm: &wire.Confirm{
		Action: "Start now", Decline: "Keep waiting", Title: "Start this job now?",
		Body: "This bypasses the parallel limit and adaptive resource checks and may increase CPU and memory pressure. Other queued jobs keep their order."}}
	if !start.Enabled {
		start.Reason = startUnavailable
	}
	// A finished job has no confirmation to open; one opened before it finished keeps its own words.
	if List(job) == "finished" {
		cancel.Confirm, start.Confirm = nil, nil
	}
	openLog := wire.Action{Enabled: List(job) == "finished" && job.LogPath != "", Visible: List(job) == "finished" && job.LogPath != ""}
	if !openLog.Enabled {
		openLog.Reason = openLogUnavailable
	}
	// A lease has no process to pause. A command that is running or paused can be, whatever the platform: the daemon
	// refuses what it cannot do, with its reason.
	canPause, canResume := job.Kind != "lease" && job.State == "running", job.Kind != "lease" && job.State == "paused"
	pause := wire.Action{Enabled: canPause, Visible: canPause}
	if !canPause {
		pause.Reason = pauseUnavailable
	}
	resume := wire.Action{Enabled: canResume, Visible: canResume}
	if !canResume {
		resume.Reason = resumeUnavailable
	}
	return wire.JobActions{Cancel: cancel, Last: reorder(job, jobs, false), Next: reorder(job, jobs, true), OpenLog: openLog, Pause: pause, Resume: resume, Start: start}
}

// StatusInLine is whether a row's detail line names the status word: not for a plain running job, whose glyph and
// section already say it.
func StatusInLine(job wire.Job) bool { return !(List(job) == "running" && job.State == "running") }

// ElapsedTone is caution once a running job has run longer than its estimate, neutral before and for every other job.
func ElapsedTone(job wire.Job, now time.Time) string {
	if List(job) != "running" || job.StartedAt == nil || job.Resources == nil || job.Resources.Prediction.DurationSeconds == nil {
		return wire.ToneNeutral
	}
	started, err := time.Parse(time.RFC3339Nano, *job.StartedAt)
	expected, parseErr := job.Resources.Prediction.DurationSeconds.Float64()
	if err != nil || parseErr != nil || now.Sub(started).Seconds() <= expected {
		return wire.ToneNeutral
	}
	return wire.ToneCaution
}

// List names the list a job belongs to: running, waiting or finished.
func List(job wire.Job) string {
	switch {
	case isRunning(job.State):
		return "running"
	case isWaiting(job.State):
		return "waiting"
	}
	return "finished"
}

// Icon names the glyph a surface draws for a job: running, paused, waiting,
// failed, succeeded (also a released lease) or stopped.
func Icon(job wire.Job) string {
	switch {
	case job.State == "paused":
		return "paused"
	case isRunning(job.State):
		return "running"
	case failed(job):
		return "failed"
	case isWaiting(job.State):
		return "waiting"
	}
	if job.State == "done" || job.State == "succeeded" || job.State == "released" && releasedCleanly(job) {
		return "succeeded"
	}
	return "stopped"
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
		case isRunning(job.State):
			active++
			if job.Kind == "lease" {
				leases++
			} else if job.State == "paused" {
				paused++
			}
		case isWaiting(job.State):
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

// PhaseText is the job's phase when it says more than its state, in sentence
// case: "Waiting for memory headroom", not "waiting_for_memory_headroom".
func PhaseText(job wire.Job) string {
	phase := strings.TrimSpace(strings.ReplaceAll(job.Phase, "_", " "))
	if phase == "" || strings.EqualFold(phase, strings.TrimSpace(strings.ReplaceAll(job.State, "_", " "))) {
		return ""
	}
	first, size := utf8.DecodeRuneInString(phase)
	return string(unicode.ToUpper(first)) + phase[size:]
}

// waitDetail is why a waiting job has not started, in the admission's words.
// It continues the status word ("for memory headroom") when the reason starts
// "Waiting ", and stands alone otherwise; inline says which.
func waitDetail(job wire.Job) (detail string, inline bool) {
	reason := ""
	if job.Resources != nil && job.Resources.Decision != nil {
		reason = job.Resources.Decision.Reason
	}
	if reason == "" {
		reason = PhaseText(job)
	}
	if reason == "" {
		reason = "Waiting for a free slot"
	}
	const lead = "waiting "
	if len(reason) > len(lead) && strings.EqualFold(reason[:len(lead)], lead) {
		return reason[len(lead):], true
	}
	return reason, false
}

// Tags are the labels of a job's row: the learned group first, its operation
// and parameters, then where the job comes from.
func Tags(job wire.Job) []wire.Tag {
	tags := []wire.Tag{}
	if learning := job.Resources; learning != nil && learning.Learning != nil {
		group := learning.Learning
		tags = append(tags, wire.Tag{Text: group.Label, Accent: true})
		// "other" says nothing, and a label such as "Browser tests" already names its operation.
		if group.Operation != "" && group.Operation != "other" && !strings.Contains(strings.ToLower(group.Label), strings.ReplaceAll(group.Operation, "-", " ")) {
			tags = append(tags, wire.Tag{Text: group.Operation})
		}
		for _, feature := range group.Features {
			tags = append(tags, wire.Tag{Text: feature})
		}
	}
	for _, text := range []string{job.Project, job.Branch} {
		if text != "" {
			tags = append(tags, wire.Tag{Text: text})
		}
	}
	if job.Lane != "" && job.Lane != "default" {
		tags = append(tags, wire.Tag{Text: job.Lane})
	}
	if job.Kind == "lease" {
		tags = append(tags, wire.Tag{Text: "Lease"})
	}
	return tags
}

// CountsAsFailure is whether a job is its command's own failure: it failed and has an end time. A kill or a stop (exit 137
// or 143) is what a cancel leaves, not the command's own failure. The queue's recent failures and every shell's failure
// notification are this one answer.
func CountsAsFailure(job wire.Job) bool {
	return failed(job) && !(job.ExitCode != nil && (*job.ExitCode == 137 || *job.ExitCode == 143)) && job.FinishedAt != nil
}

// RecentFailures counts the jobs that count as a failure and finished within the hour before now.
func RecentFailures(jobs []wire.Job, now time.Time) int {
	count := 0
	for _, job := range jobs {
		if !CountsAsFailure(job) {
			continue
		}
		if finished, err := time.Parse(time.RFC3339, *job.FinishedAt); err == nil && now.Sub(finished) < time.Hour {
			count++
		}
	}
	return count
}

// DrainLabel is a drain's length in words: "30 minutes", "1 hour", "1 hour 30 minutes".
func DrainLabel(length time.Duration) string {
	length = length.Round(time.Second)
	hours, minutes, seconds := int(length/time.Hour), int(length/time.Minute)%60, int(length/time.Second)%60
	parts := []string{}
	for _, part := range []struct {
		count int
		word  string
	}{{hours, "hour"}, {minutes, "minute"}, {seconds, "second"}} {
		if part.count > 0 {
			parts = append(parts, plural(part.count, part.word))
		}
	}
	return strings.Join(parts, " ")
}

// DrainEffect says what a drain does. Cancelling queued or running jobs, which
// a drain can do besides closing intake, changes the sentence.
func DrainEffect(cancelQueued, cancelRunning bool) string {
	switch {
	case cancelQueued && cancelRunning:
		return "New jobs are not accepted; queued and running jobs are cancelled."
	case cancelQueued:
		return "New jobs are not accepted; queued jobs are cancelled and running jobs are unaffected."
	case cancelRunning:
		return "New jobs are not accepted; running jobs are cancelled and queued jobs are unaffected."
	}
	return "New jobs are not accepted; queued and running jobs are unaffected."
}

// ModeNames reads the modes aloud: "fixed or adaptive".
func ModeNames() string { return strings.Join(modes, " or ") }

// ValidMode reports whether mode is one the queue schedules by.
func ValidMode(mode string) bool { return slices.Contains(modes, mode) }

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
	actions.Drain = wire.DrainAction{Effect: DrainEffect(false, false), Action: wire.Action{Enabled: true, Visible: true}}
	for _, minutes := range DrainChoices {
		actions.Drain.Choices = append(actions.Drain.Choices, wire.Choice[int]{Enabled: true, Label: DrainLabel(time.Duration(minutes) * time.Minute), Value: minutes})
	}
	actions.Limit = wire.ChoiceAction[int]{Action: wire.Action{Enabled: true, Visible: true}}
	for limit := 1; limit <= MaxParallel; limit++ {
		actions.Limit.Choices = append(actions.Limit.Choices, wire.Choice[int]{
			Enabled: queue.Limit == nil || *queue.Limit != limit, Label: fmt.Sprint(limit), Value: limit})
	}
	actions.Scheduling = wire.ChoiceAction[string]{Action: wire.Action{Enabled: scheduler != nil, Visible: scheduler != nil}}
	if scheduler == nil {
		actions.Scheduling.Reason = "Resource monitoring is unavailable."
	}
	for _, mode := range modes {
		actions.Scheduling.Choices = append(actions.Scheduling.Choices, wire.Choice[string]{
			Enabled: scheduler != nil && scheduler.Mode != mode, Label: ModeLabel(mode), Value: mode})
	}
	return actions
}

const (
	pausedByRestartText = "Paused after a restart; resume to run queued jobs."
	pausedText          = "Queue paused. Waiting jobs will not start automatically."
)

// notes are what the status pill adds: the floor running over the headroom,
// and, in adaptive mode, the swap brake holding back extra jobs.
func notes(scheduler wire.Scheduler) []wire.Note {
	result := []wire.Note{}
	if scheduler.FloorOverHeadroom {
		result = append(result, wire.Note{Text: "Over headroom", Detail: "The jobs your parallel limit guarantees leave less than your headroom free. They keep running."})
	}
	if scheduler.Mode == "adaptive" && scheduler.Brake != nil && scheduler.Brake.Engaged {
		result = append(result, wire.Note{Text: "Swap brake", Detail: scheduler.Brake.Reason})
	}
	return result
}

// OverHeadroomText is the over-headroom notice for the resource the controller
// says is over, as a template: {memoryFree}, {memoryFreeShare} and
// {cpuIdleShare} stand for the numbers in the values, which each shell formats
// with its own locale. Both are empty while the floor leaves the headroom free.
func OverHeadroomText(scheduler wire.Scheduler, running int, settings wire.Settings) (string, *wire.OverHeadroomValues) {
	host := scheduler.Host
	if !scheduler.FloorOverHeadroom || host == nil {
		return "", nil
	}
	number := func(value json.Number) float64 { result, _ := value.Float64(); return result }
	total, available := math.Max(number(host.TotalMemoryBytes), 1), number(host.AvailableMemoryBytes)
	cores := math.Max(number(host.CPUCores), 1)
	idle := 1 - number(host.CPUBusyCores)/cores
	jobs := fmt.Sprintf("%d queue jobs are", running)
	if running == 1 {
		jobs = "1 queue job is"
	}
	memory := "{memoryFree} of memory is free ({memoryFreeShare})"
	// The controller keeps at least 1 GiB free, more than a small headroom on a small Mac.
	if total*float64(settings.HeadroomMemory)/100 < MinMemoryHeadroomBytes {
		memory += ", less than the " + MemoryWords(MinMemoryHeadroomBytes) + " minimum headroom"
	} else {
		memory += fmt.Sprintf(", less than your %d%% headroom", settings.HeadroomMemory)
	}
	cpu := fmt.Sprintf("{cpuIdleShare} of the CPU is idle, less than your %d%% headroom", settings.HeadroomCPU)
	state := "less than your headroom is free"
	switch scheduler.OverHeadroom {
	case "memory":
		state = memory
	case "cpu":
		state = cpu
	case "both":
		state = memory + ", and " + cpu
	}
	text := fmt.Sprintf("Over headroom: %s running and %s. The jobs your limit guarantees keep running; no extra job starts until it clears.", jobs, state)
	return text, &wire.OverHeadroomValues{CPUIdleShare: idle, MemoryFreeBytes: int64(available), MemoryFreeShare: available / total}
}

// brakeState is the swap brake in plain words.
func brakeState(scheduler wire.Scheduler) *wire.BrakeState {
	switch {
	case scheduler.Brake == nil:
		return &wire.BrakeState{Word: "Unknown", Detail: "The resource controller has not reported the swap brake.", Tone: wire.ToneNeutral}
	case scheduler.Mode == "fixed":
		return &wire.BrakeState{Word: "Off in Fixed", Detail: "The swap brake only holds back the extra jobs Adaptive adds.", Tone: wire.ToneNeutral}
	case scheduler.Brake.Engaged:
		return &wire.BrakeState{Word: "Holding extra jobs", Detail: scheduler.Brake.Reason, Tone: wire.ToneCaution}
	}
	return &wire.BrakeState{Word: "Not needed", Detail: "This computer is not swapping, so Adaptive may add jobs.", Tone: wire.TonePositive}
}

// pressure is the memory pressure as a word in its tone.
func pressure(level string) *wire.Pressure {
	switch level {
	case "normal":
		return &wire.Pressure{Word: "Pressure normal", Tone: wire.TonePositive}
	case "warning":
		return &wire.Pressure{Word: "Pressure high", Tone: wire.ToneCaution}
	case "critical":
		return &wire.Pressure{Word: "Pressure critical", Tone: wire.ToneCritical}
	}
	return &wire.Pressure{Word: "Pressure " + level, Tone: wire.ToneNeutral}
}

// headroom is what the capacity meters mark as kept free.
func headroom(host *wire.Host, settings wire.Settings) *wire.Headroom {
	total, _ := host.TotalMemoryBytes.Float64()
	share := math.Max(float64(settings.HeadroomMemory)/100, MinMemoryHeadroomBytes/math.Max(total, 1))
	result := &wire.Headroom{MemoryShare: share, MemoryLabel: fmt.Sprintf("Headroom %d%%", settings.HeadroomMemory),
		CPUShare: float64(settings.HeadroomCPU) / 100, CPULabel: fmt.Sprintf("Headroom %d%%", settings.HeadroomCPU)}
	if share > float64(settings.HeadroomMemory)/100 {
		result.MemoryLabel += ", at least " + MemoryWords(MinMemoryHeadroomBytes)
	}
	return result
}

// Apply fills the policy fields of a status reading: every job's word, tone,
// icon, list and actions, and the queue's word, tone, mark, count line,
// failures and actions, and the scheduler's notes. settings are the operator's
// headroom, which the over-headroom notice names; now dates the recent failures.
func Apply(snapshot *wire.Snapshot, settings wire.Settings, now time.Time) {
	for index := range snapshot.Jobs {
		job := &snapshot.Jobs[index]
		job.StatusWord, job.Tone = StatusWord(*job), Tone(*job)
		job.Icon, job.List = Icon(*job), List(*job)
		job.PhaseText, job.Tags = PhaseText(*job), Tags(*job)
		job.WaitDetail, job.WaitInline = "", false
		if job.List == "waiting" {
			job.WaitDetail, job.WaitInline = waitDetail(*job)
		}
		job.Actions = JobActions(*job, snapshot.Jobs)
		job.StatusInLine, job.ElapsedTone = StatusInLine(*job), ElapsedTone(*job, now)
		job.CountsAsFailure = CountsAsFailure(*job)
	}
	queue := &snapshot.Queue
	queue.Mark = QueueMark(*queue)
	queue.StatusWord, queue.Tone = queueWord(queue.Mark)
	queue.ActiveText = ActiveText(snapshot.Jobs)
	queue.RecentFailures = RecentFailures(snapshot.Jobs, now)
	queue.PausedText = ""
	if strings.EqualFold(queue.Status, "paused") {
		queue.PausedText = pausedText
		if queue.PausedByRestart {
			queue.PausedText = pausedByRestartText
		}
	}
	queue.Actions = QueueActions(*queue, snapshot.Scheduler)
	if scheduler := snapshot.Scheduler; scheduler != nil {
		scheduler.Notes = notes(*scheduler)
		scheduler.OverHeadroomText, scheduler.OverHeadroomValues = OverHeadroomText(*scheduler, queue.Running, settings)
		scheduler.BrakeState = brakeState(*scheduler)
		scheduler.Headroom, scheduler.Pressure = nil, nil
		if scheduler.Host != nil {
			scheduler.Headroom = headroom(scheduler.Host, settings)
			scheduler.Pressure = pressure(scheduler.Host.MemoryPressure)
		}
		state := "unavailable"
		if scheduler.Available {
			state = "active"
		}
		scheduler.Summary = fmt.Sprintf("%s · Resource monitoring %s", ModeLabel(scheduler.Mode), state)
	}
}
