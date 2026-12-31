package policy

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/wire"
)

func job(id int, state string, edit func(*wire.Job)) wire.Job {
	result := wire.Job{ID: id, State: state, CanReorder: isWaiting(state), CanStart: isWaiting(state), CanCancel: state != "done"}
	if edit != nil {
		edit(&result)
	}
	return result
}

func code(value int) func(*wire.Job) { return func(j *wire.Job) { j.ExitCode = &value } }

func lease(j *wire.Job) { j.Kind = "lease" }

func TestStatusWordToneIconAndList(t *testing.T) {
	reason := "cancelled"
	for _, test := range []struct {
		job                    wire.Job
		word, tone, icon, list string
	}{
		{job(1, "running", nil), "Running", wire.TonePositive, "running", "running"},
		{job(1, "starting", nil), "Starting", wire.TonePositive, "running", "running"},
		{job(1, "starting", code(2)), "Failed (exit 2)", wire.ToneCritical, "running", "running"},
		{job(1, "paused", nil), "Paused", wire.ToneCaution, "paused", "running"},
		{job(1, "cancelling", nil), "Cancelling", wire.TonePositive, "running", "running"},
		{job(1, "held", lease), "Leased", wire.TonePositive, "running", "running"},
		{job(1, "queued", nil), "Waiting", wire.ToneCaution, "waiting", "waiting"},
		{job(1, "stashed", nil), "Waiting", wire.ToneCaution, "waiting", "waiting"},
		{job(1, "done", code(0)), "Succeeded", wire.ToneNeutral, "succeeded", "finished"},
		{job(1, "succeeded", nil), "Succeeded", wire.ToneNeutral, "succeeded", "finished"},
		{job(1, "failed", nil), "Failed", wire.ToneCritical, "failed", "finished"},
		{job(1, "done", code(7)), "Failed (exit 7)", wire.ToneCritical, "failed", "finished"},
		{job(1, "done", code(137)), "Killed (exit 137)", wire.ToneCritical, "failed", "finished"},
		{job(1, "done", code(143)), "Stopped (exit 143)", wire.ToneCritical, "failed", "finished"},
		{job(1, "released", func(j *wire.Job) { j.Lease = &wire.Lease{} }), "Released", wire.ToneNeutral, "succeeded", "finished"},
		{job(1, "released", func(j *wire.Job) { j.Lease = &wire.Lease{Reason: &reason} }), "Cancelled", wire.ToneNeutral, "stopped", "finished"},
		{job(1, "cancelled", nil), "Cancelled", wire.ToneNeutral, "stopped", "finished"},
		{job(1, "canceled", nil), "Cancelled", wire.ToneNeutral, "stopped", "finished"},
		{job(1, "expired", nil), "Expired", wire.ToneNeutral, "stopped", "finished"},
		{job(1, "dropped", nil), "Dropped", wire.ToneNeutral, "stopped", "finished"},
		{job(1, "", nil), "", wire.ToneNeutral, "stopped", "finished"},
	} {
		got := []string{StatusWord(test.job), Tone(test.job), Icon(test.job), List(test.job)}
		want := []string{test.word, test.tone, test.icon, test.list}
		for index := range got {
			if got[index] != want[index] {
				t.Errorf("%q exit %v: %v, want %v", test.job.State, test.job.ExitCode, got, want)
				break
			}
		}
	}
}

// The order of a lane is the daemon's: priority descending, then job ID.
func TestReorderIsHiddenAtLaneEnds(t *testing.T) {
	item := func(id, priority int, lane, state string) wire.Job {
		return job(id, state, func(j *wire.Job) { j.Priority, j.Lane = priority, lane })
	}
	jobs := []wire.Job{item(1, 0, "default", "queued"), item(2, 0, "", "queued"), item(3, 5, "default", "stashed"), item(4, 9, "qa", "queued"),
		item(5, 0, "default", "running"), job(6, "queued", func(j *wire.Job) { j.Priority, j.Lane, j.Kind = 0, "qa", "lease" })}
	// next, last visible.
	for id, want := range map[int][2]bool{
		3: {false, true},  // a stashed job that outranks its lane is first
		1: {true, true},   // ties run in ID order
		2: {true, false},  // a missing lane is the default lane, and job 2 is last there
		4: {false, true},  // job 4 outranks the lease in qa
		6: {true, false},  // a queued lease ranks with the commands in its lane
		5: {false, false}, // a running job is never offered the move
	} {
		actions := JobActions(jobs[id-1], jobs)
		if id == 5 {
			if actions.Next.Visible || actions.Last.Visible || actions.Next.Enabled || actions.Next.Reason == "" {
				t.Errorf("running job: %+v %+v", actions.Next, actions.Last)
			}
			continue
		}
		if actions.Next.Visible != want[0] || actions.Last.Visible != want[1] || !actions.Next.Enabled || !actions.Last.Enabled {
			t.Errorf("job %d: next %+v last %+v, want visible %v", id, actions.Next, actions.Last, want)
		}
	}
}

func TestJobActionsAlwaysConfirmStartAndCancel(t *testing.T) {
	waiting, running, finished := job(1, "queued", nil), job(2, "running", nil), job(3, "done", func(j *wire.Job) { j.CanCancel = false })
	jobs := []wire.Job{waiting, running, finished}
	if a := JobActions(waiting, jobs); !a.Start.Enabled || a.Start.Confirm == nil || !a.Cancel.Enabled || a.Cancel.Confirm.Body != "This removes the waiting command before it starts." {
		t.Errorf("waiting: %+v", a)
	}
	if a := JobActions(running, jobs); a.Start.Enabled || a.Start.Reason != startUnavailable || a.Start.Confirm == nil || a.Cancel.Confirm.Body == "" || a.Next.Enabled {
		t.Errorf("running: %+v", a)
	}
	// A finished job has no confirmation to open.
	if a := JobActions(finished, jobs); a.Cancel.Enabled || a.Cancel.Visible || a.Cancel.Reason != cancelUnavailable || a.Cancel.Confirm != nil || a.Start.Confirm != nil {
		t.Errorf("finished: %+v", a)
	}
	if a := JobActions(job(4, "held", lease), jobs); a.Cancel.Confirm.Body != "This ends the lease or its request. No process is stopped." {
		t.Errorf("lease: %+v", a.Cancel)
	}
}

func TestQueueMarkWordAndActions(t *testing.T) {
	limit := 2
	for _, test := range []struct {
		queue                    wire.Queue
		mark, word, tone, paused string
	}{
		{wire.Queue{Status: "running", Running: 1}, wire.MarkRunning, "Running", wire.TonePositive, ""},
		{wire.Queue{Status: "running"}, wire.MarkIdle, "Idle", wire.ToneNeutral, ""},
		{wire.Queue{Status: "running", DrainUntil: "2099-01-01T00:00:00Z", Running: 1}, wire.MarkDraining, "Draining", wire.ToneCaution, ""},
		{wire.Queue{Status: "Paused", DrainUntil: "x"}, wire.MarkPaused, "Paused", wire.ToneCaution, pausedText},
		{wire.Queue{Status: "paused", PausedByRestart: true}, wire.MarkPaused, "Paused", wire.ToneCaution, pausedByRestartText},
		{wire.Queue{Status: "paused", DrainError: "bad"}, wire.MarkAttention, "Drain needs attention", wire.ToneCritical, pausedText},
	} {
		queue := test.queue
		queue.Limit = &limit
		snapshot := wire.Snapshot{Queue: queue}
		Apply(&snapshot, wire.Settings{}, time.Now())
		if got := snapshot.Queue; got.Mark != test.mark || got.StatusWord != test.word || got.Tone != test.tone || got.PausedText != test.paused {
			t.Errorf("%+v: %+v", test.queue, got)
		}
	}
	// No scheduler: the scheduling control is refused with its reason.
	snapshot := wire.Snapshot{Queue: wire.Queue{Status: "running", Limit: &limit}}
	Apply(&snapshot, wire.Settings{}, time.Now())
	scheduling := snapshot.Queue.Actions.Scheduling
	if scheduling.Enabled || scheduling.Visible || scheduling.Reason == "" || scheduling.Choices[0].Enabled || scheduling.Choices[1].Enabled {
		t.Errorf("no scheduler: %+v", scheduling)
	}
	actions := snapshot.Queue.Actions
	if actions.Resume.Enabled || actions.Resume.Reason == "" || actions.Undrain.Enabled || actions.Undrain.Reason == "" ||
		len(actions.Limit.Choices) != MaxParallel || actions.Limit.Choices[1].Enabled || !actions.Limit.Choices[0].Enabled ||
		len(actions.Drain.Choices) != len(DrainChoices) || actions.Drain.Choices[1].Label != "1 hour" {
		t.Errorf("actions %+v", actions)
	}
	// A limit that is null before any daemon publishes one leaves every choice open.
	none := wire.Snapshot{Queue: wire.Queue{Status: "running"}, Scheduler: &wire.Scheduler{Mode: "adaptive"}}
	Apply(&none, wire.Settings{}, time.Now())
	if !none.Queue.Actions.Limit.Choices[0].Enabled || none.Queue.Actions.Scheduling.Choices[0].Enabled != true || none.Queue.Actions.Scheduling.Choices[1].Enabled {
		t.Errorf("no limit: %+v", none.Queue.Actions)
	}
	snapshot.Queue.DrainError = "bad"
	Apply(&snapshot, wire.Settings{}, time.Now())
	if !snapshot.Queue.Actions.Undrain.Visible {
		t.Error("an untrusted drain file is removable")
	}
}

func TestActiveText(t *testing.T) {
	for _, test := range []struct {
		jobs []wire.Job
		want string
	}{
		{nil, "0 running · 0 waiting"},
		{[]wire.Job{job(1, "running", nil), job(2, "running", nil), job(3, "held", lease), job(4, "paused", nil), job(5, "queued", nil)}, "2 running · 1 lease · 1 paused · 1 waiting"},
		{[]wire.Job{job(1, "held", lease), job(2, "held", lease)}, "0 running · 2 leases · 0 waiting"},
		{[]wire.Job{job(1, "stashed", nil), job(2, "queued", nil), job(3, "done", nil)}, "0 running · 2 waiting"},
	} {
		if got := ActiveText(test.jobs); got != test.want {
			t.Errorf("%q, want %q", got, test.want)
		}
	}
}

func TestRecentFailures(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	at := func(minutes int, exit int) wire.Job {
		finished := now.Add(-time.Duration(minutes) * time.Minute).Format(time.RFC3339)
		return job(minutes, "done", func(j *wire.Job) { j.FinishedAt, j.ExitCode = &finished, &exit })
	}
	jobs := []wire.Job{at(5, 137), at(6, 0), at(90, 7), at(59, 143), at(10, 1), at(58, 125), job(99, "done", code(1))}
	if got := RecentFailures(jobs, now); got != 2 {
		t.Errorf("%d failures, want the exit 1 and exit 125 of the last hour", got)
	}
}

// The per-job flag a shell tells a failure by and the queue's count are one decision: a kill after a real failure is
// critical in tone and in the count's hour, and is neither.
func TestCountsAsFailureIsTheCountsDecisionPerJob(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	finished := func(minutes int) *string {
		at := now.Add(-time.Duration(minutes) * time.Minute).Format(time.RFC3339)
		return &at
	}
	done := func(id, minutes, exit int) wire.Job {
		return job(id, "done", func(j *wire.Job) { j.FinishedAt, j.ExitCode = finished(minutes), &exit })
	}
	jobs := []wire.Job{
		done(1, 30, 7),   // a real failure, reported
		done(2, 20, 143), // a cancel, twenty minutes after it: critical in tone, not a failure
		done(3, 10, 137),
		done(4, 5, 0),
		job(5, "failed", func(j *wire.Job) { j.FinishedAt = finished(5) }),
		job(6, "done", code(1)), // no end time
		done(7, 200, 2),         // old: still its command's failure, only not recent
	}
	snapshot := wire.Snapshot{Jobs: jobs}
	Apply(&snapshot, wire.Settings{}, now)
	var flagged []int
	for _, j := range snapshot.Jobs {
		if j.CountsAsFailure {
			flagged = append(flagged, j.ID)
		}
		if j.ID == 2 && (j.Tone != wire.ToneCritical || j.StatusWord != "Stopped (exit 143)") {
			t.Errorf("a cancel shows as %q, %q", j.StatusWord, j.Tone)
		}
	}
	if want := []int{1, 5, 7}; fmt.Sprint(flagged) != fmt.Sprint(want) {
		t.Errorf("flagged %v, want %v", flagged, want)
	}
	// The count is the flagged jobs of the last hour, so the two cannot disagree.
	if snapshot.Queue.RecentFailures != 2 {
		t.Errorf("%d recent failures, want 2 (jobs 1 and 5)", snapshot.Queue.RecentFailures)
	}
}

func TestDrainWords(t *testing.T) {
	for length, want := range map[time.Duration]string{
		30 * time.Second: "30 seconds", time.Second: "1 second", 45 * time.Second: "45 seconds", 30 * time.Minute: "30 minutes",
		time.Hour: "1 hour", 90 * time.Minute: "1 hour 30 minutes", 2 * time.Hour: "2 hours", 24 * time.Hour: "24 hours",
		time.Hour + time.Second: "1 hour 1 second",
	} {
		if got := DrainLabel(length); got != want {
			t.Errorf("%v: %q, want %q", length, got, want)
		}
	}
	if got := Drained(90*time.Minute, true, false, false); got != "Draining for 1 hour 30 minutes. New jobs are not accepted; queued and running jobs are unaffected." {
		t.Error(got)
	}
	if got := Drained(time.Hour, false, false, false); got != "Draining. New jobs are not accepted; queued and running jobs are unaffected." {
		t.Error(got)
	}
	for _, test := range []struct {
		queued, running bool
		want            string
	}{
		{true, false, "New jobs are not accepted; queued jobs are cancelled and running jobs are unaffected."},
		{false, true, "New jobs are not accepted; running jobs are cancelled and queued jobs are unaffected."},
		{true, true, "New jobs are not accepted; queued and running jobs are cancelled."},
	} {
		if got := DrainEffect(test.queued, test.running); got != test.want {
			t.Errorf("%+v: %q", test, got)
		}
	}
}

func TestResultSentences(t *testing.T) {
	for got, want := range map[string]string{
		MovedFirst(7): "Job #7 moved to the front of its lane.", MovedLast(7): "Job #7 moved to the end of its lane.",
		MovedAllFirst(3): "3 jobs moved to the front of their lanes.", MovedAllLast(3): "3 jobs moved to the end of their lanes.",
		Started(7): "Job #7 requested to start outside the parallel limit.", Cancelled(7): "Cancellation requested for job #7.",
		Resumed(): "Queue resumed.", Undrained(): "Drain removed. New jobs are accepted.", LimitChanged(3): "Parallel job limit changed to 3.",
		SchedulingChanged("adaptive"):    "Scheduling changed to Adaptive.",
		HeadroomSaved("headroom.memory"): "Memory headroom saved. The next admission decision uses it.",
		HeadroomSaved("headroom.cpu"):    "CPU headroom saved. The next admission decision uses it.",
	} {
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestSettingsAdviceAndLearningCopy(t *testing.T) {
	if r := Range(); r.Min != HeadroomMin || r.Max != HeadroomMax || r.Text != "From 5 to 50 percent." || r.MemoryError != "Memory headroom is a whole percent from 5 to 50." || r.CPUError != "CPU headroom is a whole percent from 5 to 50." {
		t.Errorf("%+v", r)
	}
	if got := Settings(wire.Settings{HeadroomCPU: 10}); got.HeadroomRange != Range() || got.HeadroomCPU != 10 {
		t.Errorf("%+v", got)
	}
	two, one := 2, 1
	for _, test := range []struct {
		advice           wire.Advice
		word, tone, hint string
	}{
		{wire.Advice{Action: "raise", Limit: &two}, "Raise", wire.ToneCaution, "Advice: raise to 3"},
		{wire.Advice{Action: "lower", Limit: &two}, "Lower", wire.ToneCaution, "Advice: lower to 1"},
		{wire.Advice{Action: "lower", Limit: &one}, "Lower", wire.ToneCaution, ""},
		{wire.Advice{Action: "keep", Limit: &two}, "Keep", wire.TonePositive, ""},
		{wire.Advice{Action: "raise"}, "Raise", wire.ToneCaution, ""},
	} {
		if got := AdviceWords(test.advice); got.Word != test.word || got.Tone != test.tone || got.Hint != test.hint {
			t.Errorf("%+v: %+v", test.advice, got)
		}
	}
	applied := 3
	for want, got := range map[string]string{
		"Controller has applied these corrections.":                                               ControllerText(3, &applied, "x"),
		"Controller: busy. Corrections take effect on its next fresh pass. Active jobs continue.": ControllerText(4, &applied, "busy"),
		"Waiting for the controller to apply these corrections. Active jobs continue.":            ControllerText(4, nil, "applied"),
	} {
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	for operation, want := range map[string]string{"edit": CorrectionsSaved, "combine": Combined, "merge": Combined, "split": Split, "reset": Reset, "nope": ""} {
		if got := LearningMessage(operation, ""); got != want {
			t.Errorf("%s: %q", operation, got)
		}
	}
	if LearningMessage("significance", "") != PinCleared || LearningMessage("significance", "ignored") != PinSaved {
		t.Error("pin messages")
	}
	rules := Rules()
	if rules.MaxSelection != 32 || rules.MaxLabelLength != 120 || rules.MaxCPUCores != 1024 || rules.MaxMemoryBytes != 1<<50 ||
		rules.TooMany != "Select at most 32 groups or workloads per merge." || rules.LabelInvalid != "Use a name of 1 to 120 printable characters." ||
		rules.CPUInvalid != "Minimum CPU must be at most 1024 cores, or blank for automatic." ||
		rules.MemoryInvalid != "Minimum RAM must be between 1 byte and 1 PiB, or blank for automatic." {
		t.Errorf("%+v", rules)
	}
	if catalog := Catalog(wire.Catalog{Revision: 4}); catalog.Rules != rules || catalog.ControllerText == "" {
		t.Errorf("%+v", catalog)
	}
	if detail := Detail(wire.Detail{Revision: 4}); detail.Rules != rules || detail.ControllerText == "" {
		t.Errorf("%+v", detail)
	}
	for bytes, want := range map[int64]string{1 << 50: "1 PiB", 3 << 40: "3 TiB", 5 << 30: "5 GiB", 2 << 20: "2 MiB", 3 << 10: "3 KiB", 1: "1 byte", 1500: "1500 bytes"} {
		if got := MemoryWords(bytes); got != want {
			t.Errorf("%d: %q, want %q", bytes, got, want)
		}
	}
}

func TestSchedulerNotesAndOverHeadroomText(t *testing.T) {
	number := func(value string) json.Number { return json.Number(value) }
	host := func(total, available, cores, busy string) *wire.Host {
		return &wire.Host{TotalMemoryBytes: number(total), AvailableMemoryBytes: number(available), CPUCores: number(cores), CPUBusyCores: number(busy)}
	}
	settings := wire.Settings{HeadroomMemory: 10, HeadroomCPU: 10}
	tail := " The jobs your limit guarantees keep running; no extra job starts until it clears."
	for _, test := range []struct {
		name      string
		scheduler wire.Scheduler
		running   int
		want      string
	}{
		{"memory under the 1 GiB minimum", wire.Scheduler{FloorOverHeadroom: true, OverHeadroom: "memory", Host: host("8589934592", "1020054732", "8", "2.5")}, 2,
			"Over headroom: 2 queue jobs are running and 0.95 GiB of memory is free (12%), less than the 1 GiB minimum headroom." + tail},
		{"memory", wire.Scheduler{FloorOverHeadroom: true, OverHeadroom: "memory", Host: host("17179869184", "1288490188", "8", "2.5")}, 1,
			"Over headroom: 1 queue job is running and 1.2 GiB of memory is free (7%), less than your 10% headroom." + tail},
		{"cpu", wire.Scheduler{FloorOverHeadroom: true, OverHeadroom: "cpu", Host: host("17179869184", "8589934592", "8", "7.6")}, 2,
			"Over headroom: 2 queue jobs are running and 5% of the CPU is idle, less than your 10% headroom." + tail},
		{"both", wire.Scheduler{FloorOverHeadroom: true, OverHeadroom: "both", Host: host("17179869184", "1288490188", "8", "7.6")}, 2,
			"Over headroom: 2 queue jobs are running and 1.2 GiB of memory is free (7%), less than your 10% headroom, and 5% of the CPU is idle, less than your 10% headroom." + tail},
		{"which is not said", wire.Scheduler{FloorOverHeadroom: true, Host: host("17179869184", "1288490188", "8", "2.5")}, 2,
			"Over headroom: 2 queue jobs are running and less than your headroom is free." + tail},
		{"not over", wire.Scheduler{Host: host("1", "1", "1", "0")}, 1, ""},
		{"no host", wire.Scheduler{FloorOverHeadroom: true}, 1, ""},
	} {
		template, values := OverHeadroomText(test.scheduler, test.running, settings)
		if got := render(template, values); got != test.want {
			t.Errorf("%s: %q, want %q", test.name, got, test.want)
		}
		if (test.want == "") != (values == nil) {
			t.Errorf("%s: values %+v", test.name, values)
		}
	}
	brake := &wire.Brake{Engaged: true, Reason: "Swapping"}
	snapshot := wire.Snapshot{Queue: wire.Queue{Status: "running"}, Scheduler: &wire.Scheduler{Mode: "adaptive", Available: true, FloorOverHeadroom: true, Brake: brake}}
	Apply(&snapshot, settings, time.Now())
	notes := snapshot.Scheduler.Notes
	if len(notes) != 2 || notes[0].Text != "Over headroom" || notes[1].Text != "Swap brake" || notes[1].Detail != "Swapping" ||
		snapshot.Scheduler.Summary != "Adaptive · Resource monitoring active" {
		t.Errorf("%+v %q", notes, snapshot.Scheduler.Summary)
	}
	snapshot.Scheduler.Mode, snapshot.Scheduler.Available, snapshot.Scheduler.FloorOverHeadroom = "fixed", false, false
	Apply(&snapshot, settings, time.Now())
	if len(snapshot.Scheduler.Notes) != 0 || snapshot.Scheduler.Summary != "Fixed · Resource monitoring unavailable" {
		t.Errorf("%+v %q", snapshot.Scheduler.Notes, snapshot.Scheduler.Summary)
	}
}

func TestHeadroomForTheMeters(t *testing.T) {
	small := &wire.Host{TotalMemoryBytes: json.Number("8589934592")}  // 8 GiB: 10% is below the 1 GiB minimum
	large := &wire.Host{TotalMemoryBytes: json.Number("17179869184")} // 16 GiB
	settings := wire.Settings{HeadroomMemory: 10, HeadroomCPU: 20}
	if got := headroom(small, settings); got.MemoryShare != 0.125 || got.MemoryLabel != "Headroom 10%, at least 1 GiB" || got.CPUShare != 0.2 || got.CPULabel != "Headroom 20%" {
		t.Errorf("%+v", got)
	}
	if got := headroom(large, settings); got.MemoryShare != 0.1 || got.MemoryLabel != "Headroom 10%" {
		t.Errorf("%+v", got)
	}
	snapshot := wire.Snapshot{Queue: wire.Queue{Status: "running"}, Scheduler: &wire.Scheduler{Mode: "fixed", Host: large}}
	Apply(&snapshot, settings, time.Now())
	if snapshot.Scheduler.Headroom == nil {
		t.Error("a measured host has headroom marks")
	}
	snapshot.Scheduler.Host = nil
	Apply(&snapshot, settings, time.Now())
	if snapshot.Scheduler.Headroom != nil || !ValidMode("fixed") || ValidMode("turbo") {
		t.Error("an unmeasured host has none, and only the offered modes are valid")
	}
}

// render fills the template the way an English shell does; each real shell formats with its own locale.
func render(template string, values *wire.OverHeadroomValues) string {
	if values == nil {
		return template
	}
	gib := strconv.FormatFloat(math.Round(float64(values.MemoryFreeBytes)/(1<<30)*100)/100, 'f', -1, 64) + " GiB"
	percent := func(share float64) string { return fmt.Sprintf("%d%%", int(math.Round(share*100))) }
	return strings.NewReplacer("{memoryFree}", gib, "{memoryFreeShare}", percent(values.MemoryFreeShare), "{cpuIdleShare}", percent(values.CPUIdleShare)).Replace(template)
}

func TestOverHeadroomValuesStayRaw(t *testing.T) {
	scheduler := wire.Scheduler{FloorOverHeadroom: true, OverHeadroom: "both",
		Host: &wire.Host{TotalMemoryBytes: json.Number("17179869184"), AvailableMemoryBytes: json.Number("1610612736"), CPUCores: json.Number("8"), CPUBusyCores: json.Number("6")}}
	template, values := OverHeadroomText(scheduler, 2, wire.Settings{HeadroomMemory: 10, HeadroomCPU: 10})
	if values.MemoryFreeBytes != 1610612736 || values.MemoryFreeShare != 0.09375 || values.CPUIdleShare != 0.25 ||
		strings.Count(template, "{memoryFree}") != 1 || strings.Count(template, "{memoryFreeShare}") != 1 || strings.Count(template, "{cpuIdleShare}") != 1 {
		t.Errorf("%q %+v", template, values)
	}
}

func TestBrakeStateAndPressureWords(t *testing.T) {
	engaged := &wire.Brake{Engaged: true, Reason: "Swapping"}
	for _, test := range []struct {
		scheduler  wire.Scheduler
		word, tone string
	}{
		{wire.Scheduler{Mode: "adaptive"}, "Unknown", wire.ToneNeutral},
		{wire.Scheduler{Mode: "fixed", Brake: engaged}, "Off in Fixed", wire.ToneNeutral},
		{wire.Scheduler{Mode: "adaptive", Brake: engaged}, "Holding extra jobs", wire.ToneCaution},
		{wire.Scheduler{Mode: "adaptive", Brake: &wire.Brake{}}, "Not needed", wire.TonePositive},
	} {
		if got := brakeState(test.scheduler); got.Word != test.word || got.Tone != test.tone || got.Detail == "" {
			t.Errorf("%+v: %+v", test.scheduler, got)
		}
	}
	if brakeState(wire.Scheduler{Mode: "adaptive", Brake: engaged}).Detail != "Swapping" {
		t.Error("an engaged brake says why")
	}
	for level, want := range map[string][2]string{"normal": {"Pressure normal", wire.TonePositive}, "warning": {"Pressure high", wire.ToneCaution},
		"critical": {"Pressure critical", wire.ToneCritical}, "odd": {"Pressure odd", wire.ToneNeutral}} {
		if got := pressure(level); got.Word != want[0] || got.Tone != want[1] {
			t.Errorf("%s: %+v", level, got)
		}
	}
	snapshot := wire.Snapshot{Queue: wire.Queue{Status: "running"}, Scheduler: &wire.Scheduler{Mode: "adaptive", Brake: &wire.Brake{}, Host: &wire.Host{MemoryPressure: "warning", TotalMemoryBytes: json.Number("1")}}}
	Apply(&snapshot, wire.Settings{}, time.Now())
	if snapshot.Scheduler.BrakeState.Word != "Not needed" || snapshot.Scheduler.Pressure.Word != "Pressure high" {
		t.Errorf("%+v %+v", snapshot.Scheduler.BrakeState, snapshot.Scheduler.Pressure)
	}
	snapshot.Scheduler.Host = nil
	Apply(&snapshot, wire.Settings{}, time.Now())
	if snapshot.Scheduler.Pressure != nil {
		t.Error("an unmeasured host has no pressure word")
	}
}

func TestJobRowText(t *testing.T) {
	decided := func(reason string) func(*wire.Job) {
		return func(j *wire.Job) { j.Resources = &wire.Resources{Decision: &wire.Decision{Reason: reason}} }
	}
	phase := func(value string) func(*wire.Job) { return func(j *wire.Job) { j.Phase = value } }
	for name, test := range map[string]struct {
		job             wire.Job
		phaseText, wait string
		inline          bool
	}{
		"admission says waiting": {job(1, "queued", decided("Waiting for memory headroom")), "", "for memory headroom", true},
		"admission says other":   {job(1, "queued", decided("Queue paused")), "", "Queue paused", false},
		"phase when no decision": {job(1, "queued", phase("waiting_for_slot")), "Waiting for slot", "for slot", true},
		"phase equal to state":   {job(1, "queued", phase("Queued")), "", "for a free slot", true},
		"nothing says":           {job(1, "queued", nil), "", "for a free slot", true},
		"phase with underscores": {job(1, "running", phase("starting_up")), "Starting up", "", false},
	} {
		got := PhaseText(test.job)
		detail, inline := waitDetail(test.job)
		if test.job.State != "queued" {
			detail, inline = "", false
		}
		if got != test.phaseText || detail != test.wait || inline != test.inline {
			t.Errorf("%s: %q %q %v", name, got, detail, inline)
		}
	}
	snapshot := wire.Snapshot{Jobs: []wire.Job{job(1, "queued", decided("Queue paused")), job(2, "running", nil)}, Queue: wire.Queue{Status: "running"}}
	Apply(&snapshot, wire.Settings{}, time.Now())
	if snapshot.Jobs[0].WaitDetail != "Queue paused" || snapshot.Jobs[0].WaitInline || snapshot.Jobs[1].WaitDetail != "" {
		t.Errorf("%+v", snapshot.Jobs)
	}
}

func TestRowTags(t *testing.T) {
	group := func(label, operation string, features ...string) func(*wire.Job) {
		return func(j *wire.Job) {
			j.Resources = &wire.Resources{Learning: &wire.Learning{Label: label, Operation: operation, Features: features}}
		}
	}
	text := func(tags []wire.Tag) string {
		out := []string{}
		for _, tag := range tags {
			if tag.Accent {
				out = append(out, "*"+tag.Text)
			} else {
				out = append(out, tag.Text)
			}
		}
		return strings.Join(out, "|")
	}
	withContext := func(j *wire.Job) { j.Project, j.Branch, j.Lane = "app", "main", "qa" }
	for name, test := range map[string]struct {
		edit func(*wire.Job)
		want string
	}{
		"nothing":                         {nil, ""},
		"context and a lane":              {withContext, "app|main|qa"},
		"the default lane is not a tag":   {func(j *wire.Job) { j.Project, j.Lane = "app", "default" }, "app"},
		"a learned group with parameters": {func(j *wire.Job) { group("Go build", "tests", "flag:-race")(j); j.Project = "app" }, "*Go build|tests|flag:-race|app"},
		"an operation the label names":    {group("Browser tests", "browser-tests"), "*Browser tests"},
		"the operation other":             {group("Mixed", "other"), "*Mixed"},
		"a lease":                         {func(j *wire.Job) { j.Kind = "lease" }, "Lease"},
	} {
		if got := text(Tags(job(1, "queued", test.edit))); got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
}

// The over-headroom template names only the placeholders its values fill.
func TestOverHeadroomTemplateUsesKnownNames(t *testing.T) {
	host := &wire.Host{TotalMemoryBytes: json.Number("17179869184"), AvailableMemoryBytes: json.Number("1"), CPUCores: json.Number("8"), CPUBusyCores: json.Number("7")}
	for _, over := range []string{"memory", "cpu", "both", ""} {
		template, values := OverHeadroomText(wire.Scheduler{FloorOverHeadroom: true, OverHeadroom: over, Host: host}, 1, wire.Settings{HeadroomMemory: 10, HeadroomCPU: 10})
		if values == nil {
			t.Fatal("no values")
		}
		rest := strings.NewReplacer("{memoryFree}", "", "{memoryFreeShare}", "", "{cpuIdleShare}", "").Replace(template)
		if strings.ContainsAny(rest, "{}") {
			t.Errorf("%s: %q names something the values do not fill", over, template)
		}
	}
}

func TestConfidenceWordsAndUnicodePhase(t *testing.T) {
	for confidence, want := range map[string][2]string{"high": {"High confidence", wire.TonePositive}, "low": {"Low confidence", wire.ToneCaution},
		"medium": {"Medium confidence", wire.ToneNeutral}, "unknown": {"Unknown confidence", wire.ToneNeutral}} {
		got := confidenceWords(wire.Profile{Confidence: confidence})
		if got.ConfidenceText != want[0] || got.ConfidenceTone != want[1] {
			t.Errorf("%s: %+v", confidence, got)
		}
	}
	catalog := Catalog(wire.Catalog{Profiles: []wire.Profile{{Confidence: "high"}}})
	if catalog.Profiles[0].ConfidenceText != "High confidence" || Detail(wire.Detail{Profile: wire.Profile{Confidence: "low"}}).Profile.ConfidenceTone != wire.ToneCaution {
		t.Error("catalog and detail carry the confidence words")
	}
	if got := PhaseText(job(1, "queued", func(j *wire.Job) { j.Phase = "écoute des_ressources" })); got != "Écoute des ressources" {
		t.Errorf("%q", got)
	}
}

func TestRowDetailRulesAreGos(t *testing.T) {
	started := "2026-10-18T21:07:00Z"
	expected := json.Number("60")
	running := job(1, "running", func(j *wire.Job) {
		j.StartedAt = &started
		j.Resources = &wire.Resources{Prediction: wire.Prediction{DurationSeconds: &expected}}
	})
	begin := time.Date(2026, 10, 18, 21, 7, 0, 0, time.UTC)
	for name, test := range map[string]struct {
		job  wire.Job
		now  time.Time
		tone string
	}{
		"within the estimate": {running, begin.Add(30 * time.Second), wire.ToneNeutral},
		"at the estimate":     {running, begin.Add(60 * time.Second), wire.ToneNeutral},
		"over the estimate":   {running, begin.Add(61 * time.Second), wire.ToneCaution},
		"no estimate":         {job(2, "running", func(j *wire.Job) { j.StartedAt = &started }), begin.Add(time.Hour), wire.ToneNeutral},
		"a waiting job":       {job(3, "queued", nil), begin.Add(time.Hour), wire.ToneNeutral},
	} {
		if got := ElapsedTone(test.job, test.now); got != test.tone {
			t.Errorf("%s: elapsed tone %q, want %q", name, got, test.tone)
		}
	}
	// A plain running job does not say Running again; Paused, a lease and every other job say their word.
	for state, want := range map[string]bool{"running": false, "paused": true, "queued": true, "done": true} {
		if got := StatusInLine(job(1, state, nil)); got != want {
			t.Errorf("state %s: status in line %v, want %v", state, got, want)
		}
	}
	if !StatusInLine(job(1, "held", lease)) {
		t.Error("a held lease names its status, Leased")
	}
}

func TestOpenLogIsOfferedOnlyForAFinishedJobWithALog(t *testing.T) {
	logged := func(j *wire.Job) { j.LogPath = "/state/logs/1.log" }
	for name, test := range map[string]struct {
		job     wire.Job
		visible bool
	}{
		"finished with a log":    {job(1, "done", logged), true},
		"finished without a log": {job(2, "done", nil), false},
		"running with a log":     {job(3, "running", logged), false},
		"waiting with a log":     {job(4, "queued", logged), false},
	} {
		action := JobActions(test.job, []wire.Job{test.job}).OpenLog
		if action.Visible != test.visible || action.Enabled != test.visible || (!action.Enabled && action.Reason == "") {
			t.Errorf("%s: open log %+v, want visible %v and a reason when refused", name, action, test.visible)
		}
	}
}

// Go decides Pause and Resume: a running command offers Pause, a paused one Resume, and a lease, a waiting job and a finished
// job offer neither, each with the reason in words.
func TestPauseAndResumeAreOfferedByState(t *testing.T) {
	lease := func(j *wire.Job) { j.Kind = "lease" }
	for name, test := range map[string]struct {
		job           wire.Job
		pause, resume bool
	}{
		"running command": {job(1, "running", nil), true, false},
		"paused command":  {job(2, "paused", nil), false, true},
		"waiting command": {job(3, "queued", nil), false, false},
		"finished":        {job(4, "done", nil), false, false},
		"held lease":      {job(5, "held", lease), false, false},
	} {
		actions := JobActions(test.job, []wire.Job{test.job})
		for what, got := range map[string]struct {
			action wire.Action
			want   bool
		}{"pause": {actions.Pause, test.pause}, "resume": {actions.Resume, test.resume}} {
			if got.action.Visible != got.want || got.action.Enabled != got.want || (!got.want && got.action.Reason == "") || (got.want && got.action.Reason != "") {
				t.Errorf("%s: %s %+v, want offered %v with a reason only when refused", name, what, got.action, got.want)
			}
		}
	}
}
