package remote

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

var updateContract = flag.Bool("update", false, "rewrite the status fixtures the Linux shell tests parse")

func TestLinuxFirewallAdvice(t *testing.T) {
	if linuxFirewallAdvice(8743, false, "", false) != nil {
		t.Error("advice without a firewall")
	}
	got := linuxFirewallAdvice(8743, true, "home", true)
	want := []string{"sudo firewall-cmd --zone=home --permanent --add-port=8743/tcp && sudo firewall-cmd --reload", "sudo ufw allow 8743/tcp"}
	if got == nil || !slices.Equal(got.Commands, want) {
		t.Fatalf("commands %v, want %v", got, want)
	}
	if !strings.Contains(got.Message, "port 8743") || strings.Contains(got.Message, "sudo") {
		t.Errorf("the message names the port and carries no command: %q", got.Message)
	}
	// The terminal that ran enable reads the same advice as one line, as it did before the commands had a field of their own.
	if text := got.text(); !strings.HasSuffix(text, "To allow it, run: "+strings.Join(want, " ; ")) {
		t.Errorf("text = %q", text)
	}
	if got := linuxFirewallAdvice(8743, true, "", false); got == nil || got.Commands[0] != "sudo firewall-cmd --permanent --add-port=8743/tcp && sudo firewall-cmd --reload" {
		t.Errorf("a firewalld with no zone for the LAN interface names the default zone: %v", got)
	}
}

// The Linux shell parses `agent-remote status --json` strictly (an unknown or missing field is an error), against these files. They
// are written from Go's own output; regenerate with `go test -p 2 ./internal/remote -run '^TestStatusContractGolden$' -update`.
func TestStatusContractGolden(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Linux shell's fixtures hold slash-separated paths")
	}
	c := fixtureController(t)
	fixedState := "/srv/queue-account/.local/state/agent-queue/remote"
	certificate := strings.Replace(c.p.certificate, c.p.state, fixedState, 1)
	if certificate == c.p.certificate {
		t.Fatalf("the certificate %s is not under the state directory %s", c.p.certificate, c.p.state)
	}
	url := "https://192.168.1.20:8443/"
	// Phone access was never set up: what the controller itself reads from an empty state directory.
	off, err := c.status()
	if err != nil {
		t.Fatal(err)
	}
	admission := defaultAuthAdmission()
	for name, document := range map[string]map[string]any{
		"remote-status-off-linux.json": off,
		// A password is saved and access is off.
		"remote-status-saved-linux.json": statusDocument(admission, false, true, false, url, 8443, certificate, nil, nil),
		// On, serving, with a host firewall Go can only advise on.
		"remote-status-ready-linux.json": statusDocument(admission, true, true, true, url, 8443, certificate, nil, linuxFirewallAdvice(8443, true, "home", true)),
		// On, and the service did not come up.
		"remote-status-attention-linux.json": statusDocument(admission, true, true, false, url, 8443, certificate, remoteNotRunning, nil),
	} {
		golden(t, name, document)
	}
}

func golden(t *testing.T, name string, document map[string]any) {
	t.Helper()
	body, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, body, "", "  "); err != nil {
		t.Fatal(err)
	}
	indented.WriteByte('\n')
	path := filepath.Join("../../native/tests/fixtures", name)
	if *updateContract {
		if err := os.WriteFile(path, indented.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, indented.Bytes()) {
		t.Errorf("%s is stale (%v): go test -p 2 ./internal/remote -run '^TestStatusContractGolden$' -update", path, err)
	}
}

// The status of an install the app supervises (every Linux install) has the shape of any other, and says who starts the service.
func TestLinuxAppEnableRecordsTheChoiceAndStartsNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Linux install: the service tools it stops are Unix's")
	}
	c := fixtureController(t)
	c.p.linuxApp = true
	if err := writePrivate(c.p.config, testSettings()); err != nil {
		t.Fatal(err)
	}
	if err := c.enable(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(c.p.plist); !os.IsNotExist(err) {
		t.Fatalf("a launch definition was written for a service the app starts: %v", err)
	}
	status, err := c.status()
	if err != nil || status["enabled"] != true || status["running"] != false {
		t.Fatal(status, err)
	}
	c.explainManagedEnable(status)
	if status["error"] != managedEnableNotice {
		t.Fatalf("enable did not say who starts phone access: %v", status["error"])
	}
}

func TestLinuxAppStartsItsOwnService(t *testing.T) {
	c := newController(remotePaths{linuxApp: true}, nil)
	// Neither action reaches a launch tool, and enable does not wait for a service the app starts after it returns.
	for _, action := range []string{"start", "stop"} {
		if err := c.serviceAction(action); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	if c.waitsForServiceStart() {
		t.Error("enable waits for a service that only the app starts")
	}
	if !(remotePaths{managedApp: "/Applications/Agent Queue.app"}).appStartsService() || (remotePaths{}).appStartsService() {
		t.Error("only a managed install or a Linux install is started by the app")
	}
}
