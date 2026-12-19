//go:build unix

// Unix only: it drives a real supervisor through Unix signals and process groups.

package backend

import (
	"bytes"
	"errors"
	"os"
	"syscall"
	"testing"
	"time"
)

// The commands against a real daemon: the shell's whole flow.
func TestUpdateGateCommandsAgainstARealDaemon(t *testing.T) {
	w := newSuperviseWorld(t)
	daemon := w.command(nil, "daemon")
	var output bytes.Buffer
	daemon.Stdout, daemon.Stderr = &output, &output
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- daemon.Wait() }()
	t.Cleanup(func() {
		_ = daemon.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			_ = daemon.Process.Kill()
		}
		if t.Failed() {
			t.Logf("daemon output: %.3000s", output.String())
		}
	})
	g, err := NewGate()
	if err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 30*time.Second, func() bool { _, err := g.QueueControl("build", nil); return err == nil })

	run := func(args ...string) (string, error) {
		command := w.command(nil, append([]string{"update-gate"}, args...)...)
		var out, errs bytes.Buffer
		command.Stdout, command.Stderr = &out, &errs
		err := command.Run()
		if err != nil {
			err = errors.New(err.Error() + ": " + errs.String())
		}
		return out.String(), err
	}
	out, err := run("run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	// The daemon is untracked here, so nothing could adopt: it is ready, and says it is not adoptable.
	if want := `{"phase":"draining"}` + "\n" + `{"phase":"ready","adoptable":false}` + "\n"; out != want {
		t.Fatalf("progress:\n%s", out)
	}
	if _, draining, _ := drainUntil(g); !draining || !w.fileExistsAt(updateDrainMarker(g)) {
		t.Fatal("the gate did not drain and record it")
	}
	// The session ended without a relaunch: cancel resumes dispatch and releases the drain.
	if _, err := run("cancel"); err != nil {
		t.Fatal(err)
	}
	if _, draining, _ := drainUntil(g); draining || w.fileExistsAt(updateDrainMarker(g)) {
		t.Fatal("cancel left the drain")
	}
	// A relaunch releases it with `release`.
	if _, err := run("run", "--json"); err != nil {
		t.Fatal(err)
	}
	if _, err := run("release"); err != nil {
		t.Fatal(err)
	}
	if _, draining, _ := drainUntil(g); draining || w.fileExistsAt(updateDrainMarker(g)) {
		t.Fatal("release left the drain")
	}
	if _, err := run("launch"); err == nil {
		t.Fatal("an unknown update-gate command was accepted")
	}
}

func (w *superviseWorld) fileExistsAt(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
