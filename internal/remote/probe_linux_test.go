//go:build linux

package remote

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/backend"
)

// probeFixture records this test process as `agent-remote serve`, so the identity checks run on a real process.
func probeFixture(t *testing.T, build int) (*controller, generationRecord) {
	t.Helper()
	p := remotePaths{testing: true, state: t.TempDir()}
	p.pid = p.state + "/processes.json"
	c := newController(p, context.Background())
	birth, err := c.birthFn(os.Getpid())
	if err != nil || birth == "" {
		t.Fatal("birth", birth, err)
	}
	boot, err := c.bootFn()
	if err != nil {
		t.Fatal(err)
	}
	record := generationRecord{Active: true, BootUUID: boot, Supervisor: processRecord{PID: os.Getpid(), Birth: birth}, Build: build}
	if err := writePrivate(p.pid, record); err != nil {
		t.Fatal(err)
	}
	return c, record
}

func TestServiceProbeIdentifiesTheRunningService(t *testing.T) {
	c, _ := probeFixture(t, 5)
	// The same build, a newer service and the commands that never probe all continue.
	for _, test := range []struct {
		action string
		own    int
	}{{"enable", 5}, {"enable", 4}, {"status", 9}, {"serve", 9}, {"migrate", 9}} {
		if err := c.probeService(test.action, test.own, false, 0, []string{test.action}); err != nil {
			t.Errorf("%s as build %d: %v", test.action, test.own, err)
		}
	}
	// A marked image must be the build it was started for.
	if err := c.probeService("enable", 5, true, 5, nil); err != nil {
		t.Error(err)
	}
	if err := c.probeService("enable", 6, true, 5, nil); err == nil {
		t.Error("a re-executed image of the wrong build continued")
	}
}

func TestServiceProbeWithoutARunningService(t *testing.T) {
	c, record := probeFixture(t, 5)
	if err := os.Remove(c.p.pid); err != nil {
		t.Fatal(err)
	}
	if err := c.probeService("enable", 9, false, 0, nil); err != nil {
		t.Errorf("no record: %v", err)
	}
	for name, change := range map[string]func(*generationRecord){
		"another boot":         func(r *generationRecord) { r.BootUUID = "another" },
		"a reused process id":  func(r *generationRecord) { r.Supervisor.Birth = "1" },
		"a record without one": func(r *generationRecord) { r.Supervisor.Birth = "" },
	} {
		changed := record
		change(&changed)
		if err := writePrivate(c.p.pid, changed); err != nil {
			t.Fatal(err)
		}
		if err := c.probeService("enable", 9, false, 0, nil); err != nil {
			t.Errorf("%s counted as a running service: %v", name, err)
		}
	}
}

// A service whose identity cannot be proved is never trusted, and the command fails.
func TestServiceProbeFailsClosedOnADoubtfulIdentity(t *testing.T) {
	c, _ := probeFixture(t, 5)
	c.birthFn = func(int) (string, error) { return "1", nil } // the record says this is the service
	var record generationRecord
	if err := readPrivate(c.p.pid, &record); err != nil {
		t.Fatal(err)
	}
	record.Supervisor.Birth = "1" // but the process started at another time
	if err := writePrivate(c.p.pid, record); err != nil {
		t.Fatal(err)
	}
	if err := c.probeService("enable", 9, false, 0, nil); err == nil || !strings.Contains(err.Error(), "start time") {
		t.Errorf("a doubtful identity continued: %v", err)
	}
}

// A CLI newer than the service hands the service's own image, with its recorded build and the
// command's arguments, to the exec; the exec itself is replaced because it would end the test.
func TestServiceProbeReexecutesAnOlderService(t *testing.T) {
	c, _ := probeFixture(t, 5)
	var gotBuild, gotFD int
	var gotArgs []string
	previous := reexecImage
	reexecImage = func(image backend.PeerImage, args []string) error {
		defer image.Exe.Close()
		gotBuild, gotFD, gotArgs = image.Build, int(image.Exe.Fd()), args
		return nil
	}
	t.Cleanup(func() { reexecImage = previous })
	err := c.probeService("enable", 6, false, 0, []string{"enable"})
	if err == nil || gotBuild != 5 || gotFD <= 2 || !slices.Equal(gotArgs, []string{"enable"}) {
		t.Fatalf("re-execution: build %d, fd %d, args %v, err %v", gotBuild, gotFD, gotArgs, err)
	}
}

// A marked image proves its build whatever it was asked to do, status included.
func TestServiceProbeChecksAMarkedImageForEveryCommand(t *testing.T) {
	c, _ := probeFixture(t, 5)
	if err := c.probeService("status", 6, true, 5, nil); err == nil {
		t.Error("a marked status ran in the wrong build")
	}
	if err := c.probeService("status", 5, true, 5, nil); err != nil {
		t.Error(err)
	}
}

// Every build reads the service's record, whatever keys a newer writer added.
func TestServiceRecordIgnoresKeysItDoesNotKnow(t *testing.T) {
	c, record := probeFixture(t, 5)
	raw, _ := json.Marshal(record)
	raw = append(raw[:len(raw)-1], []byte(`,"future":true}`)...)
	if err := writePrivate(c.p.pid, raw); err != nil {
		t.Fatal(err)
	}
	if got, err := c.generation(); err != nil || got == nil || got.Build != 5 {
		t.Fatalf("%v %v", got, err)
	}
}

func TestLinuxFirewallNotice(t *testing.T) {
	if linuxFirewallNotice(8743, false, "", false) != "" {
		t.Error("a notice without a firewall")
	}
	got := linuxFirewallNotice(8743, true, "home", true)
	for _, want := range []string{"sudo firewall-cmd --zone=home --permanent --add-port=8743/tcp && sudo firewall-cmd --reload", "sudo ufw allow 8743/tcp"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
}
