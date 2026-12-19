//go:build unix

package backend

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestQueueLaunchRejectsUnsafeLogsWithoutBlocking(t *testing.T) {
	for _, kind := range []string{"symlink", "hardlink", "fifo", "public"} {
		t.Run(kind, func(t *testing.T) {
			g := testGate(t)
			s, e := openQueueStore(g.State, true)
			if e != nil {
				t.Fatal(e)
			}
			defer s.close()
			value := strings.Repeat("f", 32)
			path := filepath.Join(g.State, "logs", "0.log")
			target := filepath.Join(g.State, "sentinel")
			if e = os.WriteFile(target, []byte("unchanged"), 0600); e != nil {
				t.Fatal(e)
			}
			switch kind {
			case "symlink":
				e = os.Symlink(target, path)
			case "hardlink":
				e = os.Link(target, path)
			case "fifo":
				e = syscall.Mkfifo(path, 0600)
			case "public":
				e = os.WriteFile(path, []byte("unchanged"), 0600)
				if e == nil {
					e = os.Chmod(path, 0644)
				}
			}
			if e != nil {
				t.Fatal(e)
			}
			if e = s.enqueue(0, value, Object{"token": value, "logPath": path, "priority": 0, "status": Object{"Queued": Object{}}}, nil); e != nil {
				t.Fatal(e)
			}
			job, e := s.job(0)
			if e != nil {
				t.Fatal(e)
			}
			sideEffect := filepath.Join(g.State, "forbidden")
			payloadPath, _ := g.PayloadPath(value)
			mustWrite(t, payloadPath, Object{"token": value, "task_id": 0, "argv": []string{"/bin/sh", "-c", `touch "$1"`, "fixture", sideEffect}, "cwd": g.State, "env": Object{}})
			mustWrite(t, g.ReceiptPath(0), Object{"task_id": 0, "token": value})
			d := queueDaemon{g: g, store: s, children: map[int]*exec.Cmd{}}
			done := make(chan error, 1)
			go func() { done <- d.launch(job) }()
			select {
			case e := <-done:
				if e != nil {
					t.Fatal(e)
				}
			case <-time.After(time.Second):
				t.Fatal("unsafe output file blocked daemon")
			}
			current, e := s.job(0)
			if e != nil || current.phase != "outcome" || !current.outcome.Valid || current.outcome.Int64 != 125 {
				t.Fatalf("unsafe log did not fail closed: %v %v", current, e)
			}
			body, e := os.ReadFile(target)
			if e != nil || string(body) != "unchanged" {
				t.Fatalf("unsafe log target modified: %q %v", body, e)
			}
			if kind == "public" {
				body, e = os.ReadFile(path)
				if e != nil || string(body) != "unchanged" {
					t.Fatal("public log modified")
				}
			}
			if _, e = os.Stat(sideEffect); !errors.Is(e, os.ErrNotExist) {
				t.Fatal("command ran with unsafe log")
			}
		})
	}
}

// A caller treats an unsafe socket as final, so a restart must only ever show it a
// private socket or a retryable absence. The daemon runs with umask 077, so a bound
// socket starts at 0700. Exit removal and replacing a stale socket can each show a
// retired inode. The pollers can only miss a bad state, so this cannot fail falsely.
func TestQueueSocketRestartNeverLooksUnsafe(t *testing.T) {
	previous := syscall.Umask(077)
	t.Cleanup(func() { syscall.Umask(previous) })
	root, err := os.MkdirTemp("/tmp", "queue-socket-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	g := testGate(t)
	g.State = root
	if err = privateDirectory(filepath.Join(root, "run")); err != nil {
		t.Fatal(err)
	}
	path := queueSocket(g)
	stop := make(chan struct{})
	bad := make(chan error, 3)
	var pollers sync.WaitGroup
	for range 3 {
		pollers.Add(1)
		go func() {
			defer pollers.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if e := safeQueueSocket(path); e != nil && !errors.Is(queueTransportError(e), errQueueTransportUnavailable) {
					bad <- e
					return
				}
			}
		}()
	}
	for cycle := range 300 {
		listener, e := listenQueueSocket(path)
		if e != nil {
			close(stop)
			t.Fatal(e)
		}
		if cycle == 299 {
			conn, e := net.Dial("unix", path)
			if e != nil {
				t.Errorf("the renamed socket must accept connections: %v", e)
			} else {
				conn.Close()
			}
		}
		listener.Close()
		// Odd cycles leave a stale socket for the next rename to replace.
		if cycle%2 == 0 {
			os.Remove(path)
		}
	}
	close(stop)
	pollers.Wait()
	select {
	case e := <-bad:
		t.Fatalf("a caller checking during a restart got a final error: %v", e)
	default:
	}
}

// An operator's pause stays the operator's across an unclean restart, so a new
// default-lane caller still runs outside the queue; the restart marks only a
// queue it paused itself.
func TestRealDaemonCrashKeepsAnOperatorPauseDeliberate(t *testing.T) {
	f := daemonAcceptance(t)
	if _, e := f.gate.QueueControl("pause", nil); e != nil {
		t.Fatal(e)
	}
	if e := f.daemon.Process.Kill(); e != nil {
		t.Fatal(e)
	}
	_ = f.daemon.Wait()
	queueRestartFixture(t, f)
	snapshot, e := f.gate.Snapshot()
	if group := obj(obj(snapshot["groups"])["default"]); e != nil || group["status"] != "Paused" || pausedByRestart(group) {
		t.Fatalf("an operator pause must stay deliberate after a crash: %v %v", group, e)
	}
	direct := f.launch(testShell, "-c", "printf direct > direct-ran")
	direct.wait(t, 0)
	if !strings.Contains(direct.errors.String(), pausedNotice) || readText(t, filepath.Join(f.root, "direct-ran")) != "direct" {
		t.Fatalf("a deliberate pause must pass the command through: %q", direct.errors.String())
	}
}
func TestRealDaemonWorkerOutcomeSurvivesDaemonDeath(t *testing.T) {
	f := daemonAcceptance(t)
	client := f.launch(testShell, "-c", `printf attempt >> "$1"; while [ ! -f "$2" ]; do sleep .05; done; printf survived; exit 23`, "fixture", filepath.Join(f.root, "attempts"), filepath.Join(f.root, "release"))
	fixtureUntil(t, 8*time.Second, func() bool { _, e := os.Stat(filepath.Join(f.root, "attempts")); return e == nil })
	id := f.taskIDs()[0]
	if e := f.daemon.Process.Kill(); e != nil {
		t.Fatal(e)
	}
	if e := f.daemon.Wait(); e == nil {
		t.Fatal("daemon did not die")
	}
	// The caller waits for the daemon instead of reporting a failed job.
	select {
	case <-client.done:
		t.Fatal("caller gave up during a short daemon outage")
	case <-time.After(time.Second):
	}
	if e := os.WriteFile(filepath.Join(f.root, "release"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	fixtureUntil(t, 8*time.Second, func() bool {
		s, e := openQueueStore(f.gate.State, false)
		if e != nil {
			return false
		}
		defer s.close()
		j, e := s.job(id)
		return e == nil && j.phase == "outcome" && j.outcome.Valid && j.outcome.Int64 == 23
	})
	queueRestartFixture(t, f)
	fixtureUntil(t, 8*time.Second, func() bool { receipt, e := f.gate.Receipt(id); return e == nil && receipt == nil })
	task, e := f.gate.Task(id)
	if e != nil {
		t.Fatal(e)
	}
	state, details, e := TaskStatus(task)
	if e != nil || state != "Done" {
		t.Fatal(state, e)
	}
	code, e := ResultCode(details["result"])
	if e != nil || code != 23 {
		t.Fatal(code, e)
	}
	body, e := os.ReadFile(filepath.Join(f.root, "attempts"))
	if e != nil || string(body) != "attempt" {
		t.Fatalf("command replayed: %q %v", body, e)
	}
	snapshot, e := f.gate.Snapshot()
	if e != nil || obj(obj(snapshot["groups"])["default"])["status"] != "Paused" {
		t.Fatal("restart must pause", e)
	}
	output, e := os.ReadFile(f.gate.LogPath(id))
	if e != nil || string(output) != "survived" {
		t.Fatalf("final log lost %q %v", output, e)
	}
	if got := client.wait(t, 23); got != "survived" {
		t.Fatalf("caller lost the job result: %q", got)
	}
}
