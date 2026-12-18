package remote

import (
	"errors"
	"reflect"
	"testing"
)

const testProgram = `C:\Users\someone\AppData\Local\Agent Queue\agent-remote.exe`

// The rule is inbound TCP to the phone-access port, for the program only, on private networks only.
func TestWindowsFirewallRuleShape(t *testing.T) {
	scope := []string{"program=" + testProgram, "protocol=TCP", "localport=8743", "profile=private", "enable=yes"}
	head := []string{"advfirewall", "firewall"}
	name := []string{"name=Agent Queue phone access", "dir=in"}
	want := map[string][]string{
		"add":    append(append(append(append([]string{}, head...), "add", "rule"), name...), append([]string{"action=allow"}, scope...)...),
		"set":    append(append(append(append([]string{}, head...), "set", "rule"), name...), append([]string{"new"}, scope...)...),
		"delete": append(append(append([]string{}, head...), "delete", "rule"), name...),
		"show":   append(append(append([]string{}, head...), "show", "rule"), name...),
	}
	got := map[string][]string{"add": firewallAddArguments(testProgram, 8743), "set": firewallSetArguments(testProgram, 8743), "delete": firewallDeleteArguments(), "show": firewallShowArguments()}
	for verb := range want {
		if !reflect.DeepEqual(got[verb], want[verb]) {
			t.Errorf("%s rule arguments:\n got %q\nwant %q", verb, got[verb], want[verb])
		}
	}
}

type fakeFirewall struct {
	exists     bool
	applied    *appliedRule
	elevations [][]string
	declined   bool
	rules      *rules
}

func newFakeFirewall() *fakeFirewall {
	f := &fakeFirewall{}
	f.rules = &rules{
		query: func(arguments []string) (bool, error) { return f.exists, nil },
		elevated: func(arguments []string) error {
			f.elevations = append(f.elevations, arguments)
			if f.declined {
				return errFirewallDeclined
			}
			f.exists = arguments[2] != "delete"
			return nil
		},
		load:  func() (*appliedRule, error) { return f.applied, nil },
		save:  func(rule appliedRule) error { f.applied = &rule; return nil },
		clear: func() error { f.applied = nil; return nil },
	}
	return f
}

func TestWindowsFirewallAsksForElevationOnceOrNever(t *testing.T) {
	f := newFakeFirewall()
	if err := f.rules.ensure(testProgram, 8743); err != nil || len(f.elevations) != 1 || f.elevations[0][2] != "add" {
		t.Fatalf("first enable: %v, %q", err, f.elevations)
	}
	if err := f.rules.ensure(testProgram, 8743); err != nil || len(f.elevations) != 1 {
		t.Fatalf("an unchanged rule prompted again: %v, %q", err, f.elevations)
	}
	if err := f.rules.ensure(testProgram, 9000); err != nil || len(f.elevations) != 2 || f.elevations[1][2] != "set" {
		t.Fatalf("a new port is one in-place change: %v, %q", err, f.elevations)
	}
	f.exists = false // removed by hand: the rule comes back with one prompt
	if err := f.rules.ensure(testProgram, 9000); err != nil || len(f.elevations) != 3 || f.elevations[2][2] != "add" {
		t.Fatalf("a deleted rule was not restored once: %v, %q", err, f.elevations)
	}
}

func TestWindowsFirewallRemovalRemovesTheRule(t *testing.T) {
	f := newFakeFirewall()
	if err := f.rules.remove(); err != nil || len(f.elevations) != 0 {
		t.Fatalf("removing a rule that does not exist prompted: %v, %q", err, f.elevations)
	}
	_ = f.rules.ensure(testProgram, 8743)
	if err := f.rules.remove(); err != nil || len(f.elevations) != 2 || f.elevations[1][2] != "delete" || f.exists || f.applied != nil {
		t.Fatalf("remove: %v, %q, exists %v, applied %v", err, f.elevations, f.exists, f.applied)
	}
}

func TestWindowsFirewallDeclinedPromptLeavesNothingRecorded(t *testing.T) {
	f := newFakeFirewall()
	f.declined = true
	if err := f.rules.ensure(testProgram, 8743); !errors.Is(err, errFirewallDeclined) || f.applied != nil {
		t.Fatalf("declined: %v, applied %v", err, f.applied)
	}
}

// A rule that the elevated command did not actually leave in place is never reported as made.
func TestWindowsFirewallChecksTheOutcome(t *testing.T) {
	f := newFakeFirewall()
	f.rules.elevated = func([]string) error { return nil }
	if err := f.rules.ensure(testProgram, 8743); err == nil || f.applied != nil {
		t.Fatalf("an absent rule was accepted: %v", err)
	}
}
