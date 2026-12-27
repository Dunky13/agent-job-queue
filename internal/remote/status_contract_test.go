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
	if linuxFirewallAdvice(8743, false, "", false, false) != nil {
		t.Error("advice without a firewall")
	}
	got := linuxFirewallAdvice(8743, true, "home", false, true)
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
	// firewalld says the port is open already: its command goes, ufw's (unreadable without root) stays.
	open := linuxFirewallAdvice(8743, true, "home", true, true)
	if open == nil || !slices.Equal(open.Commands, []string{"sudo ufw allow 8743/tcp"}) {
		t.Errorf("an open firewalld port: %v", open)
	}
	if linuxFirewallAdvice(8743, true, "home", true, false) != nil {
		t.Error("advice after the port was opened")
	}
	if got := linuxFirewallAdvice(8743, true, "", false, false); got == nil || got.Commands[0] != "sudo firewall-cmd --permanent --add-port=8743/tcp && sudo firewall-cmd --reload" {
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
		"remote-status-ready-linux.json": statusDocument(admission, true, true, true, url, 8443, certificate, nil, linuxFirewallAdvice(8443, true, "home", false, true)),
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
	// A stray installation record that names a Mac app does not send Linux to the Mac's launch tool.
	c.p.managedApp = "/Applications/Agent Queue.app"
	for _, action := range []string{"start", "stop"} {
		if err := c.serviceAction(action); err != nil {
			t.Fatalf("%s with a stray record: %v", action, err)
		}
	}
	if !(remotePaths{managedApp: "/Applications/Agent Queue.app"}).appStartsService() || (remotePaths{}).appStartsService() {
		t.Error("only a managed install or a Linux install is started by the app")
	}
}

// A status read runs no tool: the advice is worked out when access is enabled or when the person asks again, kept with the state, and
// read back for the port in use. The probe is a seam, so no test asks this host's firewall.
func TestFirewallAdviceIsKeptAndRecomputedOnRequest(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Linux install: the service tools it stops are Unix's")
	}
	c := fixtureController(t)
	c.p.linuxApp = true
	if err := writePrivate(c.p.config, testSettings()); err != nil {
		t.Fatal(err)
	}
	asked := 0
	facts := firewallFacts{Firewalld: true, Zone: "home"}
	advice := linuxFirewallAdvice(8743, true, "home", false, false)
	c.firewallProbe = func(*Settings) firewallFacts { asked++; return facts }
	if err := c.enable(); err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Fatalf("enable asked the firewall %d times", asked)
	}
	shown := func() *firewallAdvice {
		status, err := c.status()
		if err != nil {
			t.Fatal(err)
		}
		got, _ := status["firewall"].(*firewallAdvice)
		return got
	}
	for range 3 {
		if got := shown(); got == nil || !slices.Equal(got.Commands, advice.Commands) {
			t.Fatalf("status shows %v", got)
		}
	}
	if asked != 1 {
		t.Fatalf("a status read asked the firewall (%d)", asked)
	}
	// The owner opened the port: asking again, as the page does on open and on Refresh, drops the advice.
	facts.FirewalldOpen = true
	c.checkFirewall()
	if asked != 2 || shown() != nil {
		t.Fatalf("asked %d times, shows %v", asked, shown())
	}
	// Advice kept for another port is not shown, and turning access off forgets it.
	facts = firewallFacts{Firewalld: true}
	c.checkFirewall()
	other := testSettings()
	other.Port = 9000
	other.Enabled = true
	if err := writePrivate(c.p.config, other); err != nil {
		t.Fatal(err)
	}
	if shown() != nil {
		t.Error("advice for another port")
	}
	on := testSettings()
	on.Enabled = true
	if err := writePrivate(c.p.config, on); err != nil {
		t.Fatal(err)
	}
	if shown() == nil {
		t.Fatal("the advice for this port is back")
	}
	if err := c.disable(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(c.p.firewallFile); !os.IsNotExist(err) {
		t.Errorf("disable kept the advice: %v", err)
	}
}

func TestStatusArgumentsAcceptEachFlagOnce(t *testing.T) {
	for arguments, want := range map[string]bool{
		"": true, "--json": true, "--check-firewall": true, "--json --check-firewall": true, "--check-firewall --json": true,
		"--json --json": false, "--check-firewall --check-firewall": false, "--now": false, "--json --now": false,
	} {
		if got := statusArguments(strings.Fields(arguments)); got != want {
			t.Errorf("%q: %v", arguments, got)
		}
	}
}

// What is kept is facts, never command text, and a file that is not exactly those facts shows nothing: a corrupt or tampered file
// cannot put a line of its own in front of someone who will paste it after sudo.
func TestAFirewallFileThatIsNotFactsShowsNothing(t *testing.T) {
	c := fixtureController(t)
	settings := testSettings()
	settings.Enabled = true
	good := `{"port":8743,"firewalld":true,"zone":"home","firewalldOpen":false,"ufw":false}`
	for name, body := range map[string]string{
		"good":                good,
		"corrupt":             `{"port":`,
		"extra key":           `{"port":8743,"firewalld":true,"zone":"home","firewalldOpen":false,"ufw":false,"commands":["sudo rm -rf /"]}`,
		"old advice":          `{"port":8743,"advice":{"message":"x","commands":["sudo rm -rf /"]}}`,
		"a zone with text":    `{"port":8743,"firewalld":true,"zone":"home; sudo rm -rf /","firewalldOpen":false,"ufw":false}`,
		"another port":        `{"port":9000,"firewalld":true,"zone":"home","firewalldOpen":false,"ufw":false}`,
		"a port out of range": `{"port":80,"firewalld":true,"zone":"","firewalldOpen":false,"ufw":false}`,
	} {
		if err := os.WriteFile(c.p.firewallFile, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		got := c.storedFirewallAdvice(&settings)
		if (name == "good") != (got != nil) {
			t.Errorf("%s: %v", name, got)
		}
		if got != nil && !strings.Contains(got.Commands[0], "--zone=home --permanent --add-port=8743/tcp") {
			t.Errorf("%s: the commands are Go's, built from the facts: %v", name, got.Commands)
		}
	}
	// A file others can write is not read either.
	if err := os.WriteFile(c.p.firewallFile, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	setMode(t, c.p.firewallFile, 0o666)
	if got := c.storedFirewallAdvice(&settings); got != nil {
		t.Errorf("a writable file: %v", got)
	}
}

// A published build never takes the state, settings and tools of a test mode, whoever set the variables.
func TestAPublishedBuildRefusesTestMode(t *testing.T) {
	for name, p := range map[string]remotePaths{"test mode": {testing: true}, "installer test mode": {installTesting: true}} {
		if err := refuseTestMode(p, true); err == nil || !strings.Contains(err.Error(), "published build") {
			t.Errorf("%s in a published build: %v", name, err)
		}
		if err := refuseTestMode(p, false); err != nil {
			t.Errorf("%s in a build that is not published: %v", name, err)
		}
	}
	if err := refuseTestMode(remotePaths{}, true); err != nil {
		t.Errorf("a published build outside test mode: %v", err)
	}
}

// Go never echoes what configure was given, so the shell shows its sentence as it is: a refusal names no part of the input.
func TestConfigureRefusalsNeverContainTheInput(t *testing.T) {
	for _, password := range []string{"abc", "pass\nword", "tab\tbed", "nul\x00char", strings.Repeat("é", 37), strings.Repeat("longpassword", 8)} {
		data, _ := json.Marshal(map[string]any{"password": password})
		fields, _ := decodeObject(data)
		_, err := prepareConfiguration(fields)
		if err == nil {
			t.Fatalf("accepted %q", password)
		}
		runs := []string{password}
		if len(password) >= 4 {
			runs = append(runs, password[:4])
		}
		for _, run := range runs {
			if len(run) >= 3 && strings.Contains(err.Error(), run) {
				t.Errorf("the refusal of %q names %q: %v", password, run, err)
			}
		}
	}
}
