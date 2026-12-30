package remote

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/backend"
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
// are written from Go's own output; regenerate with `go test -p 2 ./internal/remote -run '^TestStatusContractGolden' -update`.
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

// The Windows shell parses the same status strictly, and `firewallRule`, against these files and the two failures a command prints. Its
// cases are Go's own: the rule as found, the declined prompt, the refused password. Regenerate with the same command (-update).
func TestStatusContractGoldenWindows(t *testing.T) {
	certificate := `C:\Users\queue-account\AppData\Local\agent-heavy\state\remote\caddy\pki\authorities\local\root.crt`
	url := "https://192.168.1.20:8443/"
	admission := defaultAuthAdmission()
	off := statusDocument(admission, false, false, false, "", defaultPort, "", nil, nil)
	for name, document := range map[string]map[string]any{
		// Never set up: no password, so nothing to look at.
		"remote-status-off-windows.json": withFirewallRule(off, nil),
		// A password is saved and access is off; the rule was looked at and none is needed.
		"remote-status-saved-windows.json": withFirewallRule(statusDocument(admission, false, true, false, url, 8443, certificate, nil, nil), ruleStatusFor(false, 8443, ruleMissing)),
		// On, serving, and the rule in place.
		"remote-status-ready-windows.json": withFirewallRule(statusDocument(admission, true, true, true, url, 8443, certificate, nil, nil), ruleStatusFor(true, 8443, ruleAllowed)),
		// On, and the service did not come up.
		"remote-status-attention-windows.json": withFirewallRule(statusDocument(admission, true, true, false, url, 8443, certificate, remoteNotRunning, nil), ruleStatusFor(true, 8443, ruleAllowed)),
		// On and serving on a network the rule does not cover: Go's own notice is the error.
		"remote-status-public-windows.json": withFirewallRule(statusDocument(admission, true, true, true, url, 8443, certificate, publicNetworkNotice, nil), ruleStatusFor(true, 8443, ruleAllowed)),
		// On, and something in Windows Firewall defeats the rule.
		"remote-status-blocked-windows.json": withFirewallRule(statusDocument(admission, true, true, true, url, 8443, certificate, nil, nil), ruleStatusFor(true, 8443, ruleBlockRule)),
		// On, and the rule is ours by name but has been edited or widened.
		"remote-status-changed-windows.json": withFirewallRule(statusDocument(admission, true, true, true, url, 8443, certificate, nil, nil), ruleStatusFor(true, 8443, ruleChanged)),
		// Configured, but not yet looked at again.
		"remote-status-unchecked-windows.json": withFirewallRule(statusDocument(admission, true, true, true, url, 8443, certificate, nil, nil), nil),
		// What a failed command prints: the declined prompt, and the one refusal that is about the password.
		"remote-failure-declined.json": failureDocument(errFirewallDeclined),
		"remote-failure-password.json": failureDocument(passwordRefusal("Use at least 4 characters. No special characters required.")),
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
		t.Errorf("%s is stale (%v): go test -p 2 ./internal/remote -run '^TestStatusContractGolden' -update", path, err)
	}
}

// The status of an install the app supervises (every Linux install) has the shape of any other, and says who starts the service.
func TestLinuxAppEnableRecordsTheChoiceAndStartsNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Linux install: the service tools it stops are Unix's")
	}
	c := fixtureController(t)
	c.p.appOwned = true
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
	c := newController(remotePaths{appOwned: true}, nil)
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
	c.p.appOwned = true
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

// A published Linux build never takes the state, settings and tools of a test mode, whoever set the variables.
func TestAPublishedBuildRefusesTestMode(t *testing.T) {
	for name, p := range map[string]remotePaths{"test mode": {testing: true}, "installer test mode": {installTesting: true}} {
		if err := refuseTestMode(p, true); err == nil || !strings.Contains(err.Error(), "published Linux build") {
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

// Go never echoes what configure was given, so the shell shows its sentences as Go wrote them. Every refusal on the path from standard
// input to the hash is driven here with a distinctive input: none names a run of four characters of it, and only Go's refusal of
// the password itself is of the kind "password".
func TestConfigureRefusalsNeverContainTheInput(t *testing.T) {
	secret := "xq7vkrwzpl-9482"
	long := strings.Repeat(secret, 5) // 75 bytes: over bcrypt's limit
	quote := func(value string) string { encoded, _ := json.Marshal(value); return string(encoded) }
	for name, input := range map[string]struct {
		stdin    string
		password bool
	}{
		"a short password":           {`{"password":"xq7"}`, true},
		"a password over 72":         {`{"password":` + quote(long) + `}`, true},
		"a control character":        {`{"password":` + quote(secret+"\n") + `}`, true},
		"not a string":               {`{"password":123456789}`, true},
		"null":                       {`{"password":null}`, true},
		"not JSON":                   {secret, false},
		"JSON that is not an object": {`[` + quote(secret) + `]`, false},
		"another key":                {`{"password":` + quote(secret) + `,"` + secret + `":1}`, false},
		"no password":                {`{"port":8443}`, false},
		"oversize":                   {`{"password":` + quote(secret) + `,"pad":"` + strings.Repeat("x", 5000) + `"}`, false},
		"a port out of range":        {`{"password":` + quote(secret) + `,"port":80}`, false},
		"a port that is text":        {`{"password":` + quote(secret) + `,"port":` + quote(secret) + `}`, false},
		"limits that are text":       {`{"password":` + quote(secret) + `,"auth_admission":` + quote(secret) + `}`, false},
		"limits with a stray key":    {`{"password":` + quote(secret) + `,"auth_admission":{"` + secret + `":1}}`, false},
	} {
		fields, err := readConfigurationInput(strings.NewReader(input.stdin))
		if err == nil {
			_, err = prepareConfiguration(fields)
		}
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		var refusal passwordRefusal
		if got := errors.As(err, &refusal); got != input.password {
			t.Errorf("%s: kind password = %v: %v", name, got, err)
		}
		for _, run := range runsOf(secret, 4) {
			if strings.Contains(err.Error(), run) {
				t.Errorf("%s: the refusal names %q of the input: %v", name, run, err)
			}
		}
	}
}

// runsOf is every run of n bytes of text.
func runsOf(text string, n int) []string {
	var runs []string
	for start := 0; start+n <= len(text); start++ {
		runs = append(runs, text[start:start+n])
	}
	return runs
}

// The refusal is printed as JSON with its kind only for the password, and as Go wrote it.
func TestAPasswordRefusalIsPrintedWithItsKind(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the controller's lock needs Unix tools")
	}
	fixtureController(t)
	for stdin, want := range map[string]string{
		`{"password":"abc"}`:                           `{"error":"Use at least 4 characters. No special characters required.","kind":"password"}`,
		`{"password":"correct horse","port":80}`:       `{"error":"Port must be from 1024 to 65535"}`,
		`{"password":"correct horse","surprise":true}`: `{"error":"Configure accepts only password, optional port and auth_admission"}`,
	} {
		_, output := runConfigure(t, stdin)
		if strings.TrimSpace(output) != want {
			t.Errorf("%s printed %s, want %s", stdin, output, want)
		}
	}
}

func runConfigure(t *testing.T, stdin string) (int, string) {
	t.Helper()
	output, err := os.CreateTemp(t.TempDir(), "remote-stdout")
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = output
	code := runMain([]string{"configure"}, strings.NewReader(stdin), prepareConfiguration, defaultLifecycleContext)
	os.Stdout = original
	if err := output.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(output.Name())
	if err != nil {
		t.Fatal(err)
	}
	return code, string(raw)
}

// A zone that is not a plain name leaves out firewalld's command and keeps ufw's, which is about another firewall.
func TestAnUnbelievableZoneKeepsUfwsAdvice(t *testing.T) {
	advice := firewallFacts{Port: 8743, Firewalld: true, Zone: "home; sudo rm -rf /", UFW: true}.advice()
	if advice == nil || !slices.Equal(advice.Commands, []string{"sudo ufw allow 8743/tcp"}) {
		t.Fatalf("%v", advice)
	}
	if (firewallFacts{Port: 8743, Firewalld: true, Zone: "no zone"}).advice() != nil {
		t.Error("advice from nothing but a zone that is not believed")
	}
	if (firewallFacts{Port: 80, UFW: true}).advice() != nil {
		t.Error("advice for a port that is not believable")
	}
}

// The app's supervisor starts `agent-remote serve` when remote.json says access is on, which it reads itself every few seconds and is told of at once: what an
// app-owned enable (Linux, Windows) leaves behind is exactly what it reads, and a disable takes it away.
func TestAnAppOwnedEnableLeavesWhatTheSupervisorReads(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the controller's lock needs Unix tools here; the Windows supervisor's own test starts the phone service on the same command")
	}
	c := fixtureController(t)
	c.p.appOwned = true
	if err := writePrivate(c.p.config, testSettings()); err != nil {
		t.Fatal(err)
	}
	enabled := func() any {
		t.Helper()
		settings, err := backend.ReadPrivate(c.p.config)
		if err != nil {
			t.Fatal(err)
		}
		return settings["enabled"]
	}
	if enabled() != false {
		t.Fatal("access starts off")
	}
	if err := c.enable(); err != nil {
		t.Fatal(err)
	}
	if enabled() != true {
		t.Fatal("enable did not leave what the supervisor reads to start the service")
	}
	if err := c.disable(); err != nil {
		t.Fatal(err)
	}
	if enabled() != false {
		t.Fatal("disable left access on for the supervisor")
	}
}
