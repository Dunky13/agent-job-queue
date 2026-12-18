package policy

import (
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/wire"
)

func job(id int, state string, edit func(*wire.Job)) wire.Job {
	result := wire.Job{ID: id, State: state, CanReorder: IsWaiting(state), CanStart: IsWaiting(state), CanCancel: state != "done"}
	if edit != nil {
		edit(&result)
	}
	return result
}

func TestStatusWordAndTone(t *testing.T) {
	code := func(value int) func(*wire.Job) { return func(j *wire.Job) { j.ExitCode = &value } }
	reason := "cancelled"
	for _, test := range []struct {
		job        wire.Job
		word, tone string
	}{
		{job(1, "running", nil), "Running", wire.TonePositive},
		{job(1, "paused", nil), "Paused", wire.ToneCaution},
		{job(1, "cancelling", nil), "Cancelling", wire.TonePositive},
		{job(1, "held", func(j *wire.Job) { j.Kind = "lease" }), "Leased", wire.TonePositive},
		{job(1, "queued", nil), "Waiting", wire.ToneCaution},
		{job(1, "done", code(0)), "Succeeded", wire.ToneNeutral},
		{job(1, "done", code(1)), "Failed (exit 1)", wire.ToneCritical},
		{job(1, "done", code(137)), "Killed (exit 137)", wire.ToneCritical},
		{job(1, "done", code(143)), "Stopped (exit 143)", wire.ToneCritical},
		{job(1, "released", func(j *wire.Job) { j.Lease = &wire.Lease{} }), "Released", wire.ToneNeutral},
		{job(1, "released", func(j *wire.Job) { j.Lease = &wire.Lease{Reason: &reason} }), "Cancelled", wire.ToneNeutral},
		{job(1, "cancelled", nil), "Cancelled", wire.ToneNeutral},
		{job(1, "expired", nil), "Expired", wire.ToneNeutral},
	} {
		if word, tone := StatusWord(test.job), Tone(test.job); word != test.word || tone != test.tone {
			t.Errorf("%s: got %q %q, want %q %q", test.job.State, word, tone, test.word, test.tone)
		}
	}
}

func TestReorderIsHiddenAtLaneEnds(t *testing.T) {
	jobs := []wire.Job{job(1, "queued", nil), job(2, "queued", nil), job(3, "queued", nil), job(4, "queued", func(j *wire.Job) { j.Lane = "other" })}
	for id, want := range map[int][2]bool{1: {false, true}, 2: {true, true}, 3: {true, false}, 4: {false, false}} {
		actions := JobActions(jobs[id-1], jobs)
		if actions.Next.Visible != want[0] || actions.Last.Visible != want[1] || !actions.Next.Enabled || !actions.Last.Enabled {
			t.Errorf("job %d: next %+v last %+v, want visible %v", id, actions.Next, actions.Last, want)
		}
	}
	running := job(5, "running", nil)
	if actions := JobActions(running, jobs); actions.Next.Enabled || actions.Start.Enabled || actions.Start.Reason == "" || !actions.Cancel.Visible || actions.Cancel.Confirm == nil {
		t.Errorf("a running job: %+v", actions)
	}
}

func TestQueuePolicy(t *testing.T) {
	limit := 2
	snapshot := wire.Snapshot{Jobs: []wire.Job{job(1, "running", nil), job(2, "paused", nil), job(3, "held", func(j *wire.Job) { j.Kind = "lease" }), job(4, "queued", nil)},
		Queue: wire.Queue{Status: "paused", Limit: &limit, Running: 3, PausedByRestart: true}, Scheduler: &wire.Scheduler{Mode: "fixed"}}
	Apply(&snapshot)
	queue := snapshot.Queue
	if queue.Mark != wire.MarkPaused || queue.StatusWord != "Paused" || queue.Tone != wire.ToneCaution ||
		queue.ActiveText != "1 running · 1 lease · 1 paused · 1 waiting" || queue.PausedText != pausedByRestartText {
		t.Errorf("queue %+v", queue)
	}
	actions := queue.Actions
	if !actions.Resume.Visible || actions.Undrain.Enabled || actions.Limit.Choices[1].Enabled != false || !actions.Limit.Choices[0].Enabled ||
		actions.Scheduling.Choices[0].Enabled || !actions.Scheduling.Choices[1].Enabled || actions.Drain.Choices[1].Label != "1 hour" {
		t.Errorf("actions %+v", actions)
	}
	snapshot.Queue = wire.Queue{Status: "running", DrainError: "bad", Running: 1}
	Apply(&snapshot)
	if snapshot.Queue.Mark != wire.MarkAttention || !snapshot.Queue.Actions.Undrain.Visible || snapshot.Queue.PausedText != "" {
		t.Errorf("drain error %+v", snapshot.Queue)
	}
}

func TestLearningCopy(t *testing.T) {
	applied := 3
	if ControllerText(3, &applied, "x") != "Controller has applied these corrections." ||
		ControllerText(4, &applied, "busy") != "Controller: busy. Corrections take effect on its next fresh pass. Active jobs continue." ||
		ControllerText(4, nil, "applied") != "Waiting for the controller to apply these corrections. Active jobs continue." {
		t.Error("controller text")
	}
	if LearningMessage("significance", "") != PinCleared || LearningMessage("significance", "ignored") != PinSaved || LearningMessage("nope", "") != "" {
		t.Error("learning messages")
	}
	if word := AdviceWords(wire.Advice{Action: "raise"}); word.Word != "Raise" || word.Tone != wire.ToneCaution {
		t.Errorf("advice %+v", word)
	}
}
