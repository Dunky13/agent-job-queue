package remote

import (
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
	want := `$ErrorActionPreference = 'Stop'
Remove-NetFirewallRule -Name 'AgentQueue.PhoneAccess' -ErrorAction SilentlyContinue
New-NetFirewallRule -Name 'AgentQueue.PhoneAccess' -DisplayName 'Agent Queue phone access' -Direction Inbound -Action Allow -Protocol TCP -LocalPort 8743 -Program 'C:\Users\it''s O’’Brien\Agent Queue\agent-remote.exe' -Profile Private -RemoteAddress LocalSubnet -EdgeTraversalPolicy Block -Enabled True | Out-Null`
	if got != want {
		t.Errorf("install script:\n got %s\nwant %s", got, want)
	}
	if _, err := installScript(firewallRuleID, "C:\\a\nb.exe", 8743); err == nil {
		t.Error("a control character reached a script")
	}
	if got, _ := removeScript(firewallRuleID); !strings.Contains(got, "Remove-NetFirewallRule -Name 'AgentQueue.PhoneAccess'") {
		t.Errorf("remove script: %s", got)
	}
}

func TestWindowsFirewallRuleReaderIsStrict(t *testing.T) {
	good := `[{"Name":"AgentQueue.PhoneAccess","Enabled":"True","Direction":"Inbound","Action":"Allow","Profile":"Private","Protocol":"TCP","LocalPort":"8743","Program":"C:\\p.exe","RemoteAddress":"LocalSubnet","EdgeTraversal":"Block"}]`
	if rules, err := decodeFirewallRules([]byte(good)); err != nil || len(rules) != 1 || rules[0].LocalPort != "8743" {
		t.Fatalf("good: %v %v", rules, err)
	}
	if rules, err := decodeFirewallRules([]byte(`[]`)); err != nil || len(rules) != 0 {
		t.Fatalf("empty: %v %v", rules, err)
	}
	for name, bad := range map[string]string{
		"object":     `{"Name":"x"}`,
		"unknown":    strings.Replace(good, `"Name"`, `"Extra":"1","Name"`, 1),
		"no name":    strings.Replace(good, `"AgentQueue.PhoneAccess"`, `""`, 1),
		"no action":  strings.Replace(good, `"Allow"`, `""`, 1),
		"trailing":   good + good,
		"not json":   `Get-NetFirewallRule : error`,
		"empty text": ``,
	} {
		if _, err := decodeFirewallRules([]byte(bad)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

type fakeFirewall struct {
	found      []firewallRule
	writes     []string
	declined   bool
	apply      func(f *fakeFirewall) // what a successful write leaves behind
	readFailed error
	rules      *rules
}

func newFakeFirewall() *fakeFirewall {
	f := &fakeFirewall{}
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
			return jsonRules(f.found), nil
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

func jsonRules(found []firewallRule) []byte {
	var parts []string
	for _, r := range found {
		parts = append(parts, `{"Name":"`+r.Name+`","Enabled":"`+r.Enabled+`","Direction":"`+r.Direction+`","Action":"`+r.Action+`","Profile":"`+r.Profile+`","Protocol":"`+r.Protocol+`","LocalPort":"`+r.LocalPort+`","Program":"`+strings.ReplaceAll(r.Program, `\`, `\\`)+`","RemoteAddress":"`+r.RemoteAddress+`","EdgeTraversal":"`+r.EdgeTraversal+`"}`)
	}
	return []byte("[" + strings.Join(parts, ",") + "]")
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
	if err := f.rules.remove(); err != nil || len(f.writes) != 0 {
		t.Fatalf("removing a rule that does not exist prompted: %v, %d writes", err, len(f.writes))
	}
	f.found = []firewallRule{goodRule()}
	if err := f.rules.remove(); err != nil || len(f.writes) != 1 || len(f.found) != 0 {
		t.Fatalf("remove: %v, %d writes, %d rules left", err, len(f.writes), len(f.found))
	}
	f.found = []firewallRule{goodRule()}
	f.declined = true
	if err := f.rules.remove(); !errors.Is(err, errFirewallRemovalDeclined) {
		t.Fatalf("a declined removal must say the rule remains: %v", err)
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
