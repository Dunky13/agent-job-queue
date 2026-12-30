package remote

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
)

const testProgram = `C:\Users\someone\AppData\Local\Agent Queue\agent-remote.exe`

func goodRule() firewallRule {
	return firewallRule{Name: firewallRuleID, Enabled: "True", Direction: "Inbound", Action: "Allow", Profile: "Private", Protocol: "TCP", LocalPort: "8743", Program: testProgram, RemoteAddress: "LocalSubnet", EdgeTraversal: "Block"}
}

// The install script is the rule's exact shape: inbound TCP to the phone-access port, for the
// program only, private networks only, local subnet only, no edge traversal, under a fixed Name.
func TestWindowsFirewallInstallScriptShape(t *testing.T) {
	got, err := installScript(firewallRuleID, `C:\Users\it's O’Brien\Agent Queue\agent-remote.exe`, 8743)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`NetSecurity\New-NetFirewallRule -Name 'AgentQueue.PhoneAccess' -DisplayName 'Agent Queue phone access' -Direction Inbound -Action Allow -Protocol TCP -LocalPort 8743 -Program 'C:\Users\it''s O’’Brien\Agent Queue\agent-remote.exe' -Profile Private -RemoteAddress LocalSubnet -EdgeTraversalPolicy Block -Enabled True | Out-Null`,
		`NetSecurity\Remove-NetFirewallRule -Name 'AgentQueue.PhoneAccess'`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("install script lacks %s:\n%s", want, got)
		}
	}
	if _, err := installScript(firewallRuleID, "C:\\a\nb.exe", 8743); err == nil {
		t.Error("a control character reached a script")
	}
}

var allowedBeforeThePin = regexp.MustCompile(`^(\$ErrorActionPreference = 'Stop'|\$ProgressPreference = 'SilentlyContinue'|if \(\$ExecutionContext\.SessionState\.LanguageMode -ne 'FullLanguage'\) \{ exit 4 \}|try \{)$`)

// An elevated PowerShell must not load a module from a directory the user can write: every script
// pins the module path to the system's, imports the module from there, and calls its cmdlets by
// their module-qualified names. Its failures end in distinct exit codes, since it cannot print them.
func TestWindowsFirewallScriptsDoNotTrustTheUsersModules(t *testing.T) {
	install, _ := installScript(firewallRuleID, testProgram, 8743)
	remove, _ := removeScript(firewallRuleID)
	read, _ := readScript(firewallRuleID, testProgram)
	bare := regexp.MustCompile(`(^|[^\\\w-])((?:Get|New|Remove|Set)-NetFirewall\w+|Get-NetConnectionProfile)`)
	for name, text := range map[string]string{"install": install, "remove": remove, "read": read} {
		for _, want := range []string{
			`$env:PSModulePath = "$PSHOME\Modules"`,
			`Import-Module "$PSHOME\Modules\NetSecurity\NetSecurity.psd1"`,
			`LanguageMode -ne 'FullLanguage') { exit 4 }`,
			`} catch { exit 2 }`,
			`exit 3 }`,
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s script lacks %q", name, want)
			}
		}
		// Everything before the pin is a variable assignment, a language-mode test or the start of the
		// try block: not a command, since a command would be found through the user's own PATH and
		// module directory in the elevated process.
		before, _, _ := strings.Cut(text, "$env:PSModulePath")
		for _, line := range strings.Split(strings.TrimSpace(before), "\n") {
			if !allowedBeforeThePin.MatchString(strings.TrimSpace(line)) {
				t.Errorf("%s script runs %q before the module path is pinned", name, line)
			}
		}
		if strings.Index(text, "Import-Module") > strings.Index(text, "NetSecurity\\") {
			t.Errorf("%s script uses a cmdlet before the module is imported", name)
		}
		if found := bare.FindStringSubmatch(text); found != nil {
			t.Errorf("%s script calls %s without its module", name, found[2])
		}
	}
}

// A read that fails for any reason but "nothing found" is an error and never an empty result;
// the active store and the Private profile are read too.
func TestWindowsFirewallReadScriptNeverReadsAFailureAsNoRule(t *testing.T) {
	read, _ := readScript(firewallRuleID, testProgram)
	for _, want := range []string{
		`-PolicyStore ActiveStore -Direction Inbound -Action Block -Enabled True`,
		`NetSecurity\Get-NetFirewallProfile -PolicyStore ActiveStore -Name Private`,
		`Ignore-Missing $stored`,
		`Ignore-Missing $blocking`,
		`ExpandEnvironmentVariables`,
		`ObjectNotFound') { throw $failure }`,
	} {
		if !strings.Contains(read+scriptPrelude, want) {
			t.Errorf("read script lacks %q", want)
		}
	}
	if !strings.Contains(read, `-ieq 'Any' -or $named -eq ''`) {
		t.Error("the reader drops Block rules that name no program")
	}
	if strings.Contains(read, "SilentlyContinue)") && !strings.Contains(read, "-ErrorVariable") {
		t.Error("an error is silenced without being collected")
	}
}

func TestWindowsFirewallRuleReaderIsStrict(t *testing.T) {
	rule := `{"Name":"AgentQueue.PhoneAccess","Enabled":"True","Direction":"Inbound","Action":"Allow","Profile":"Private","Protocol":"TCP","LocalPort":"8743","Program":"C:\\p.exe","RemoteAddress":"LocalSubnet","EdgeTraversal":"Block"}`
	profile := `{"Enabled":"True","AllowInboundRules":"NotConfigured","AllowLocalFirewallRules":"NotConfigured"}`
	good := `{"Rules":[` + rule + `],"Private":` + profile + `}`
	if report, err := decodeFirewallReport([]byte(good)); err != nil || len(report.Rules) != 1 || report.Rules[0].LocalPort != "8743" {
		t.Fatalf("good: %v %v", report, err)
	}
	if report, err := decodeFirewallReport([]byte(`{"Rules":[],"Private":` + profile + `}`)); err != nil || len(report.Rules) != 0 {
		t.Fatalf("empty: %v %v", report, err)
	}
	for name, bad := range map[string]string{
		"array":      `[` + rule + `]`,
		"no rules":   `{"Private":` + profile + `}`,
		"no profile": `{"Rules":[]}`,
		"unknown":    strings.Replace(good, `"Rules"`, `"Extra":1,"Rules"`, 1),
		"no name":    strings.Replace(good, `"AgentQueue.PhoneAccess"`, `""`, 1),
		"no action":  strings.Replace(good, `"Allow"`, `""`, 1),
		"trailing":   good + good,
		"not json":   `Get-NetFirewallRule : error`,
		"empty text": ``,
	} {
		if _, err := decodeFirewallReport([]byte(bad)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestPortCovers(t *testing.T) {
	for list, want := range map[string]bool{"": true, "Any": true, "8743": true, "80": false, "80,8743": true, "8000-9000": true, "9000-9100": false, "x,8743": true, "x": false} {
		if got := portCovers(list, 8743); got != want {
			t.Errorf("portCovers(%q) = %v", list, got)
		}
	}
}

type fakeFirewall struct {
	found      []firewallRule
	profile    firewallProfile
	writes     []string
	declined   bool
	apply      func(f *fakeFirewall) // what a successful write leaves behind
	readFailed error
	rules      *rules
}

func newFakeFirewall() *fakeFirewall {
	f := &fakeFirewall{profile: firewallProfile{Enabled: "True", AllowInboundRules: "NotConfigured", AllowLocalFirewallRules: "NotConfigured"}}
	f.apply = func(f *fakeFirewall) {
		if len(f.writes) > 0 && strings.Contains(f.writes[len(f.writes)-1], "New-NetFirewallRule") {
			rule := goodRule()
			rule.LocalPort = regexp.MustCompile(`-LocalPort (\d+)`).FindStringSubmatch(f.writes[len(f.writes)-1])[1]
			f.found = []firewallRule{rule}
		} else {
			f.found = nil
		}
	}
	f.rules = &rules{id: firewallRuleID,
		read: func(string) ([]byte, error) {
			if f.readFailed != nil {
				return nil, f.readFailed
			}
			return jsonReport(f.found, f.profile), nil
		},
		write: func(script string) error {
			f.writes = append(f.writes, script)
			if f.declined {
				return errFirewallDeclined
			}
			f.apply(f)
			return nil
		},
	}
	return f
}

func jsonReport(found []firewallRule, profile firewallProfile) []byte {
	rules := []json.RawMessage{}
	for _, r := range found {
		raw, _ := json.Marshal(r)
		rules = append(rules, raw)
	}
	raw, _ := json.Marshal(map[string]any{"Rules": rules, "Private": profile})
	return raw
}

func TestWindowsFirewallAsksForElevationOnceOrNever(t *testing.T) {
	f := newFakeFirewall()
	if err := f.rules.ensure(testProgram, 8743, true); err != nil || len(f.writes) != 1 {
		t.Fatalf("first enable: %v, %d writes", err, len(f.writes))
	}
	if err := f.rules.ensure(strings.ToUpper(testProgram), 8743, true); err != nil || len(f.writes) != 1 {
		t.Fatalf("an unchanged rule (path in another case) prompted again: %v, %d writes", err, len(f.writes))
	}
	if err := f.rules.ensure(testProgram, 9000, true); err != nil || len(f.writes) != 2 {
		t.Fatalf("a new port is one prompt: %v, %d writes", err, len(f.writes))
	}
}

// Every way the rule can differ from the intended one is drift that one prompt repairs.
func TestWindowsFirewallRepairsDrift(t *testing.T) {
	for name, change := range map[string]func(*firewallRule){
		"disabled":      func(r *firewallRule) { r.Enabled = "False" },
		"other profile": func(r *firewallRule) { r.Profile = "Domain, Private, Public" },
		"any address":   func(r *firewallRule) { r.RemoteAddress = "Any" },
		"other program": func(r *firewallRule) { r.Program = `C:\other.exe` },
		"edge":          func(r *firewallRule) { r.EdgeTraversal = "Allow" },
		"other port":    func(r *firewallRule) { r.LocalPort = "1234" },
	} {
		f := newFakeFirewall()
		drifted := goodRule()
		change(&drifted)
		f.found = []firewallRule{drifted}
		if err := f.rules.ensure(testProgram, 8743, true); err != nil || len(f.writes) != 1 {
			t.Errorf("%s: %v, %d writes", name, err, len(f.writes))
		}
	}
}

func TestWindowsFirewallRefusesABlockRuleWithoutTouchingIt(t *testing.T) {
	f := newFakeFirewall()
	f.found = []firewallRule{{Name: "{GUID}", Enabled: "True", Direction: "Inbound", Action: "Block", Profile: "Public, Private", Program: strings.ToLower(testProgram)}}
	err := f.rules.ensure(testProgram, 8743, true)
	if err == nil || !strings.Contains(err.Error(), "Block rule") || len(f.writes) != 0 {
		t.Fatalf("a block rule: %v, %d writes", err, len(f.writes))
	}
	// A Block rule for another profile or a disabled one does not defeat the rule.
	f.found = []firewallRule{{Name: "a", Enabled: "True", Direction: "Inbound", Action: "Block", Profile: "Public", Program: testProgram}, {Name: "b", Enabled: "False", Direction: "Inbound", Action: "Block", Profile: "Any", Program: testProgram}}
	f.apply = func(f *fakeFirewall) { f.found = append(f.found, goodRule()) }
	if err := f.rules.ensure(testProgram, 8743, true); err != nil {
		t.Fatal(err)
	}
}

// Only a Block that can stop this connection counts: TCP (or any protocol) on this port.
func TestWindowsFirewallBlockCoverage(t *testing.T) {
	block := func(change func(*firewallRule)) firewallRule {
		r := firewallRule{Name: "b", Enabled: "True", Direction: "Inbound", Action: "Block", Profile: "Any", Protocol: "Any", LocalPort: "Any", Program: testProgram}
		change(&r)
		return r
	}
	for name, test := range map[string]struct {
		rule firewallRule
		want bool
	}{
		"any protocol":      {block(func(*firewallRule) {}), true},
		"tcp":               {block(func(r *firewallRule) { r.Protocol = "TCP" }), true},
		"udp":               {block(func(r *firewallRule) { r.Protocol = "UDP" }), false},
		"another port":      {block(func(r *firewallRule) { r.Protocol, r.LocalPort = "TCP", "53" }), false},
		"port range":        {block(func(r *firewallRule) { r.Protocol, r.LocalPort = "TCP", "8000-9000" }), true},
		"public only":       {block(func(r *firewallRule) { r.Profile = "Public" }), false},
		"domain, private":   {block(func(r *firewallRule) { r.Profile = "Domain, Private" }), true},
		"another program":   {block(func(r *firewallRule) { r.Program = `C:\other.exe` }), false},
		"allow is no block": {block(func(r *firewallRule) { r.Action = "Allow" }), false},
	} {
		if got := test.rule.blocks(testProgram, 8743); got != test.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// Group Policy and the Private profile's own switches can defeat any rule of ours.
func TestWindowsFirewallRefusesAProfileThatBlocksPhones(t *testing.T) {
	for name, set := range map[string]func(*firewallProfile){
		"shields up":          func(p *firewallProfile) { p.AllowInboundRules = "False" },
		"local rules ignored": func(p *firewallProfile) { p.AllowLocalFirewallRules = "False" },
	} {
		f := newFakeFirewall()
		set(&f.profile)
		if err := f.rules.ensure(testProgram, 8743, true); err == nil || len(f.writes) != 0 {
			t.Errorf("%s: %v, %d writes", name, err, len(f.writes))
		}
	}
}

func TestWindowsFirewallWithoutPromptNeverElevates(t *testing.T) {
	f := newFakeFirewall()
	if err := f.rules.ensure(testProgram, 8743, false); !errors.Is(err, errFirewallNeedsChange) || len(f.writes) != 0 {
		t.Fatalf("an update must not prompt: %v, %d writes", err, len(f.writes))
	}
	f.found = []firewallRule{goodRule()}
	if err := f.rules.ensure(testProgram, 8743, false); err != nil {
		t.Fatalf("a correct rule needs no change: %v", err)
	}
}

func TestWindowsFirewallRemovalRemovesTheRule(t *testing.T) {
	f := newFakeFirewall()
	if err := f.rules.remove(true); err != nil || len(f.writes) != 0 {
		t.Fatalf("removing a rule that does not exist prompted: %v, %d writes", err, len(f.writes))
	}
	f.found = []firewallRule{goodRule()}
	if err := f.rules.remove(true); err != nil || len(f.writes) != 1 || len(f.found) != 0 {
		t.Fatalf("remove: %v, %d writes, %d rules left", err, len(f.writes), len(f.found))
	}
	f.found = []firewallRule{goodRule()}
	f.declined = true
	if err := f.rules.remove(true); !errors.Is(err, errFirewallRemovalDeclined) {
		t.Fatalf("a declined removal must say the rule remains: %v", err)
	}
}

// An update may not prompt, so it leaves a rule it finds and says that it remains; a failed read is
// never a rule that is not there.
func TestWindowsFirewallRemovalWithoutPromptLeavesTheRule(t *testing.T) {
	f := newFakeFirewall()
	f.found = []firewallRule{goodRule()}
	if err := f.rules.remove(false); !errors.Is(err, errFirewallLeftover) || len(f.writes) != 0 || len(f.found) != 1 {
		t.Fatalf("%v, %d writes", err, len(f.writes))
	}
	f.found = nil
	if err := f.rules.remove(false); err != nil {
		t.Fatal(err)
	}
	f.readFailed = errors.New("provider failure")
	if err := f.rules.remove(true); err == nil {
		t.Fatal("a failed read reported that the rule is removed")
	}
}

func TestWindowsFirewallDeclinedPromptAndUnreadableFirewall(t *testing.T) {
	f := newFakeFirewall()
	f.declined = true
	if err := f.rules.ensure(testProgram, 8743, true); !errors.Is(err, errFirewallDeclined) {
		t.Fatalf("declined: %v", err)
	}
	f = newFakeFirewall()
	f.readFailed = errors.New("PowerShell is restricted")
	if err := f.rules.ensure(testProgram, 8743, true); err == nil || len(f.writes) != 0 {
		t.Fatalf("an unreadable firewall was treated as empty: %v, %d writes", err, len(f.writes))
	}
}

// A write that did not leave the intended rule is never reported as made.
func TestWindowsFirewallChecksTheOutcome(t *testing.T) {
	f := newFakeFirewall()
	f.apply = func(*fakeFirewall) {}
	if err := f.rules.ensure(testProgram, 8743, true); err == nil {
		t.Fatal("an absent rule was accepted")
	}
}

// The elevated script takes nothing the person could have steered: a port the service may bind and a drive path, or no script.
func TestWindowsFirewallInstallScriptValidatesItsArguments(t *testing.T) {
	for name, program := range map[string]string{"relative": `agent-remote.exe`, "no drive": `\\server\share\agent-remote.exe`, "rooted without a drive": `\Users\x\agent-remote.exe`, "empty": ``, "a control character": "C:\\x\\a\nb.exe"} {
		if _, err := installScript(firewallRuleID, program, 8743); err == nil {
			t.Errorf("%s: a script was made for %q", name, program)
		}
	}
	for _, port := range []int{0, 80, 1023, 65536, -1} {
		if _, err := installScript(firewallRuleID, testProgram, port); err == nil {
			t.Errorf("a script was made for port %d", port)
		}
	}
	if _, err := installScript(firewallRuleID, testProgram, 8743); err != nil {
		t.Fatal(err)
	}
}

// check never writes, never asks for administrator rights, and says what it found as a fact.
func TestWindowsFirewallCheckSaysWhatItFound(t *testing.T) {
	f := newFakeFirewall()
	if got := f.rules.check(testProgram, 8743); got != ruleMissing {
		t.Errorf("no rule: %s", got)
	}
	f.found = []firewallRule{goodRule()}
	if got := f.rules.check(testProgram, 8743); got != ruleAllowed {
		t.Errorf("our rule: %s", got)
	}
	drifted := goodRule()
	drifted.RemoteAddress = "Any"
	f.found = []firewallRule{drifted}
	if got := f.rules.check(testProgram, 8743); got != ruleChanged {
		t.Errorf("a drifted rule is not the rule, and is not no rule either: %s", got)
	}
	f.found = []firewallRule{goodRule(), goodRule()}
	if got := f.rules.check(testProgram, 8743); got != ruleChanged {
		t.Errorf("a report with two rules of our name is not the rule that was made: %s", got)
	}
	// A Group Policy Block rule can carry our name: it defeats ours, so it is blocked, not a changed rule.
	policy := goodRule()
	policy.Action, policy.RemoteAddress = "Block", "Any"
	f.found = []firewallRule{goodRule(), policy}
	if got := f.rules.check(testProgram, 8743); got != ruleBlockRule {
		t.Errorf("a Block rule with our name beside ours: %s", got)
	}
	f.found = []firewallRule{goodRule(), {Name: "{GUID}", Enabled: "True", Direction: "Inbound", Action: "Block", Profile: "Private", Program: testProgram}}
	if got := f.rules.check(testProgram, 8743); got != ruleBlockRule {
		t.Errorf("a Block rule: %s", got)
	}
	f.found = []firewallRule{goodRule()}
	f.profile.AllowInboundRules = "False"
	if got := f.rules.check(testProgram, 8743); got != ruleShieldsUp {
		t.Errorf("shields up: %s", got)
	}
	f.profile.AllowInboundRules, f.profile.AllowLocalFirewallRules = "NotConfigured", "False"
	if got := f.rules.check(testProgram, 8743); got != rulePolicy {
		t.Errorf("group policy: %s", got)
	}
	f.profile.AllowLocalFirewallRules = "NotConfigured"
	f.readFailed = errors.New("PowerShell is restricted")
	if got := f.rules.check(testProgram, 8743); got != ruleUnreadable {
		t.Errorf("an unreadable firewall is a fact, not an absent rule: %s", got)
	}
	if len(f.writes) != 0 {
		t.Errorf("a check wrote: %d", len(f.writes))
	}
}
