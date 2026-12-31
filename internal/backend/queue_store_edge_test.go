package backend

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestQueueEdgeStaleFinishCannotOverwriteClaimOrOutcome(t *testing.T) {
	for _, phase := range []string{"running", "outcome"} {
		t.Run(phase, func(t *testing.T) {
			_, s := edgeQueueStore(t)
			stale := transitionCommand(t, s, 7, "starting")
			current, err := s.job(stale.id)
			if err != nil {
				t.Fatal(err)
			}
			if phase == "outcome" {
				err = s.recordOutcome(current, 0)
			} else {
				err = s.claimWorker(stale.id, stale.token, stale.attempt, Object{"pgid": 1})
			}
			if err != nil {
				t.Fatal(err)
			}
			expected, err := s.job(stale.id)
			if err != nil {
				t.Fatal(err)
			}
			if err = s.recordOutcome(stale, 130); !errors.Is(err, errQueueChanged) {
				t.Fatalf("stale finish error=%v; want errQueueChanged", err)
			}
			got, err := s.job(stale.id)
			if err != nil {
				t.Fatal(err)
			}
			if got.phase != phase || got.attempt != stale.attempt || !jsonEqual(got.task, expected.task) || !jsonEqual(got.worker, expected.worker) || got.outcome != expected.outcome || phase == "outcome" && (!got.outcome.Valid || got.outcome.Int64 != 0) {
				t.Fatalf("stale completion overwrote newer durable state: phase=%s attempt=%s task=%v outcome=%v", got.phase, got.attempt, got.task, got.outcome)
			}
		})
	}
}

func TestQueueEdgeVersionAloneDoesNotEstablishValidSchema(t *testing.T) {
	g, s := edgeQueueStore(t)
	if _, err := s.db.Exec("DROP TABLE queue_jobs"); err != nil {
		t.Fatal(err)
	}
	s.close()
	if reopened, err := openQueueStore(g.State, false); err == nil {
		reopened.close()
		t.Fatal("database with missing lifecycle table reported healthy")
	}
}

func TestQueueEdgeHistoricalIDOverflowFailsClosed(t *testing.T) {
	for _, directory := range []string{"receipts", "cancelled", "resource-runs"} {
		t.Run(directory, func(t *testing.T) {
			g := testGate(t)
			mustWrite(t, filepath.Join(g.State, directory, fmt.Sprintf("%d.json", math.MaxInt)), Object{"task_id": math.MaxInt})
			next, err := queueHistoricalNext(g.State, 0)
			if err == nil {
				t.Fatalf("exhausted numeric ID space accepted; next=%d", next)
			}
		})
	}
}

func TestQueueEdgeMalformedJSONFailsClosed(t *testing.T) {
	_, s := edgeQueueStore(t)
	for _, bad := range []string{"null", "{} trailing", "[1]"} {
		if _, err := s.db.Exec("INSERT INTO queue_jobs(id,token,phase,task) VALUES(?,?,?,?)", 7, strings.Repeat("d", 32), "queued", bad); err != nil {
			t.Fatal(err)
		}
		if _, err := s.job(7); err == nil {
			t.Fatalf("accepted malformed task %q", bad)
		}
		if _, err := s.db.Exec("DELETE FROM queue_jobs WHERE id=7"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.job(7); err != sql.ErrNoRows {
		t.Fatalf("missing job error=%v", err)
	}
}

func TestQueueEdgeStaleSaveTaskPreservesNewAttemptAndOutcome(t *testing.T) {
	for _, change := range []string{"attempt", "outcome"} {
		t.Run(change, func(t *testing.T) {
			_, s := edgeQueueStore(t)
			stale := transitionCommand(t, s, 7, "running")
			if change == "attempt" {
				if _, err := s.db.Exec("UPDATE queue_jobs SET attempt=? WHERE id=?", strings.Repeat("e", 32), stale.id); err != nil {
					t.Fatal(err)
				}
			} else {
				current, err := s.job(stale.id)
				if err != nil {
					t.Fatal(err)
				}
				if err = s.recordOutcome(current, 0); err != nil {
					t.Fatal(err)
				}
			}
			before, err := s.job(stale.id)
			if err != nil {
				t.Fatal(err)
			}
			stale.task["cancelled"] = true
			if err = s.saveTask(stale); !errors.Is(err, errQueueChanged) {
				t.Fatalf("stale update error=%v", err)
			}
			after, err := s.job(stale.id)
			if err != nil {
				t.Fatal(err)
			}
			if after.phase != before.phase || after.attempt != before.attempt || !jsonEqual(before.task, after.task) || after.outcome != before.outcome {
				t.Fatalf("stale task write changed durable state: before=%+v after=%+v", before, after)
			}
		})
	}
}

func TestQueueEdgeSubmitRetrySurvivesConsumedPayloadAndPausedQueue(t *testing.T) {
	g, s := edgeQueueStore(t)
	value := strings.Repeat("f", 32)
	path, _ := g.PayloadPath(value)
	mustWrite(t, path, Object{"token": value, "argv": []string{testTrue}, "cwd": g.State, "label": "idempotence", "env": Object{}})
	d := queueDaemon{g: g, store: s}
	first, err := d.submit(Object{"token": value})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE queue_settings SET status='Paused'"); err != nil {
		t.Fatal(err)
	}
	retry, err := d.submit(Object{"token": value})
	if err != nil {
		t.Fatal(err)
	}
	if !jsonEqual(first, retry) {
		t.Fatalf("idempotent submission changed identity: %v vs %v", first, retry)
	}
	jobs, err := s.jobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Fatalf("retry created %d jobs", len(jobs))
	}
}

func TestSubmittedCommandOutlivesItsPayload(t *testing.T) {
	g, s := edgeQueueStore(t)
	value := strings.Repeat("e", 32)
	path, _ := g.PayloadPath(value)
	mustWrite(t, path, Object{"token": value, "argv": []string{"go", "test", "-run", "it's $HOME", ""}, "cwd": g.State, "label": "command", "env": Object{}})
	d := queueDaemon{g: g, store: s}
	if _, err := d.submit(Object{"token": value}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	g.queueControl = func(string, Object) (Object, error) { return s.snapshot() }
	data, err := StatusData(g)
	if err != nil {
		t.Fatal(err)
	}
	if want := `go test -run 'it'"'"'s $HOME' ''`; len(data.Jobs) != 1 || data.Jobs[0].Command != want {
		t.Fatalf("got %+v, want the command %s", data.Jobs, want)
	}
	// A finished job keeps its command while it is recent, and gives it up later.
	done, err := queueJSON(Object{"Done": Object{"result": "Success", "start": queueNow(), "end": queueNow()}})
	if err != nil {
		t.Fatal(err)
	}
	finished := data.Jobs[0].ID
	if _, err = s.db.Exec("UPDATE queue_jobs SET phase='done',outcome=0,task=json_set(task,'$.status',json(?)) WHERE id=?", done, finished); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		id   int
		kept bool
	}{{finished + queueCommandsKept - 1, true}, {finished + queueCommandsKept, false}} {
		if err = s.enqueue(step.id, fmt.Sprintf("%032x", step.id), Object{"status": Object{"Queued": Object{}}, "command_line": "later"}, nil); err != nil {
			t.Fatal(err)
		}
		jobs, err := s.jobs()
		if err != nil {
			t.Fatal(err)
		}
		for _, job := range jobs {
			if _, kept := job.task["command_line"]; job.id == finished && kept != step.kept || job.id != finished && !kept {
				t.Fatalf("after job %d was submitted, job %d has its command: %v", step.id, job.id, kept)
			}
		}
	}
	long := []rune(commandText([]string{"sh", "-c", strings.Repeat("é", commandLimit)}))
	if len(long) != commandLimit || long[len(long)-1] != '…' {
		t.Fatalf("a long command has %d characters", len(long))
	}
}

func TestQueueEdgeLostSubmitResponseRetainsCommittedPayload(t *testing.T) {
	g, s := edgeQueueStore(t)
	d := queueDaemon{g: g, store: s}
	lost := errors.New("simulated response lost after commit")
	g.queueControl = func(op string, p Object) (Object, error) {
		if op == "snapshot" {
			return s.snapshot()
		}
		if op == "submit" {
			if _, err := d.submit(p); err != nil {
				return nil, err
			}
			return nil, lost
		}
		return nil, fmt.Errorf("unexpected operation %s", op)
	}
	_, err := RunInLaneOnDrain(g, []string{testTrue}, "lost acknowledgement", "", drainWait)
	if !errors.Is(err, lost) {
		t.Fatalf("submission error=%v", err)
	}
	jobs, err := s.jobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Fatalf("committed job count=%d", len(jobs))
	}
	path, _ := g.PayloadPath(jobs[0].token)
	if _, err = ReadPrivate(path); err != nil {
		t.Fatalf("committed command payload lost after transport error: %v", err)
	}
}

func TestQueueEdgeLostAcknowledgementReconcilesSameJobAndExecutesOnce(t *testing.T) {
	f := daemonAcceptance(t)
	wire := *f.gate
	wire.queueControl = nil
	submissions := 0
	acknowledgedID := -1
	f.gate.queueControl = func(op string, p Object) (Object, error) {
		result, err := wire.QueueControl(op, p)
		if err != nil || op != "submit" {
			return result, err
		}
		id, ok := integer(result["id"])
		if !ok {
			return nil, errors.New("fixture daemon returned invalid ID")
		}
		submissions++
		if submissions == 1 {
			acknowledgedID = id
			return nil, errors.New("simulated response lost after daemon accepted job")
		}
		if id != acknowledgedID {
			return nil, fmt.Errorf("reconciliation changed ID from %d to %d", acknowledgedID, id)
		}
		return result, nil
	}
	marker := filepath.Join(f.root, "executed-once")
	code, err := RunInLaneOnDrain(f.gate, []string{testShell, "-c", "printf x >> \"$1\"", "sh", marker}, "lost response", "", drainWait)
	if err != nil || code != 0 {
		t.Fatalf("lost acknowledgement not reconciled: code=%d err=%v", code, err)
	}
	if submissions < 2 {
		t.Fatalf("submit was not reconciled, calls=%d", submissions)
	}
	content, err := os.ReadFile(marker)
	if err != nil || string(content) != "x" {
		t.Fatalf("command execution count wrong: content=%q err=%v", content, err)
	}
	ids := f.taskIDs()
	if len(ids) != 1 || ids[0] != acknowledgedID {
		t.Fatalf("reconciliation duplicated or replaced accepted job: ids=%v expected=%d", ids, acknowledgedID)
	}
}

func TestQueueEdgeDuplicateWorkerCannotClaimAlreadyRunningAttempt(t *testing.T) {
	g, s := edgeQueueStore(t)
	j := transitionCommand(t, s, 7, "running")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(ctx, executable, "execute-attempt", strconv.Itoa(j.id), j.token, j.attempt)
	command.Env = envList(g.ControlEnv)
	ownTestProcess(command)
	output, err := command.CombinedOutput()
	if err == nil || command.ProcessState == nil || command.ProcessState.ExitCode() != 125 || !strings.Contains(string(output), "Execution attempt is no longer authorized") {
		t.Fatalf("duplicate worker result=%v output=%s", err, output)
	}
	after, err := s.job(j.id)
	if err != nil {
		t.Fatal(err)
	}
	if after.phase != j.phase || after.attempt != j.attempt || !jsonEqual(after.task, j.task) || !jsonEqual(after.worker, j.worker) || after.outcome.Valid {
		t.Fatalf("duplicate worker mutated existing attempt: %+v", after)
	}
}
func TestQueueEdgeRejectUnsafeDatabaseAndSidecars(t *testing.T) {
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		for _, kind := range []string{"symlink", "hardlink", "public"} {
			t.Run(fmt.Sprintf("%s/%s", suffix, kind), func(t *testing.T) {
				g := testGate(t)
				s, err := openQueueStore(g.State, true)
				if err != nil {
					t.Fatal(err)
				}
				s.close()
				path := QueueDatabasePath(g.State) + suffix
				if suffix == "" {
					if err = os.Remove(path); err != nil {
						t.Fatal(err)
					}
				}
				target := filepath.Join(g.State, "harmless-target")
				if err = os.WriteFile(target, []byte("sentinel"), 0600); err != nil {
					t.Fatal(err)
				}
				switch kind {
				case "symlink":
					err = os.Symlink(target, path)
				case "hardlink":
					err = os.Link(target, path)
				case "public":
					err = os.WriteFile(path, []byte("sentinel"), 0644)
					if err == nil {
						err = setTestMode(path, 0644)
					}
				}
				if err != nil {
					t.Fatal(err)
				}
				got, err := openQueueStore(g.State, false)
				if got != nil {
					got.close()
				}
				if err == nil {
					t.Fatal("accepted unsafe database or sidecar")
				}
				data, err := os.ReadFile(target)
				if err != nil || string(data) != "sentinel" {
					t.Fatalf("unsafe target changed: %q %v", data, err)
				}
			})
		}
	}
}
