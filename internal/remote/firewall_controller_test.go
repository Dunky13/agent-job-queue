package remote

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

type recordingFirewall struct {
	ensureErr, removeErr error
	ensures              []bool // the prompt argument of each call
	ports                []int
	removes              []bool    // the prompt argument of each call
	during               func()    // runs inside each call, as the prompt would
	found                ruleState // what check finds; empty is allowed
	checks               int
	onCheck              func() // runs inside check, as the minute of PowerShell would
}

func (f *recordingFirewall) check(string, int) ruleState {
	f.checks++
	if f.onCheck != nil {
		f.onCheck()
	}
	if f.found == "" {
		return ruleAllowed
	}
	return f.found
}

func (f *recordingFirewall) ensure(_ string, port int, prompt bool) error {
	if f.during != nil {
		f.during()
	}
	f.ensures = append(f.ensures, prompt)
	f.ports = append(f.ports, port)
	if f.ensureErr != nil && (prompt || !errors.Is(f.ensureErr, errFirewallDeclined)) {
		return f.ensureErr
	}
	return nil
}

func (f *recordingFirewall) remove(prompt bool) error {
	if f.during != nil {
		f.during()
	}
	f.removes = append(f.removes, prompt)
	if f.removeErr != nil && (prompt || !errors.Is(f.removeErr, errFirewallRemovalDeclined)) {
		return f.removeErr
	}
	return nil
}

func enabledOf(t *testing.T, c *controller) bool {
	t.Helper()
	settings, err := loadSettings(c.p)
	if err != nil || settings == nil {
		t.Fatal(settings, err)
	}
	return settings.Enabled
}

func firewallController(t *testing.T, enabled bool) (*controller, *recordingFirewall) {
	t.Helper()
	c := fixtureController(t)
	c.bootFn = func() (string, error) { return "fixture-boot", nil }
	settings := testSettings()
	settings.Enabled = enabled
	if err := writePrivate(c.p.config, settings); err != nil {
		t.Fatal(err)
	}
	f := &recordingFirewall{}
	c.firewall = f
	return c, f
}

func TestEnableAllowsThePortOncePerCommand(t *testing.T) {
	c, f := firewallController(t, false)
	if err := c.enable(); err != nil {
		t.Fatal(err)
	}
	if len(f.ensures) != 1 || !f.ensures[0] || f.ports[0] != testSettings().Port || !enabledOf(t, c) {
		t.Fatalf("enable: %v %v", f.ensures, f.ports)
	}
}

func TestDeclinedFirewallPromptLeavesPhoneAccessOff(t *testing.T) {
	c, f := firewallController(t, false)
	f.ensureErr = errFirewallDeclined
	if err := c.enable(); !errors.Is(err, errFirewallDeclined) || enabledOf(t, c) || len(f.ensures) != 1 {
		t.Fatalf("enable: %v, enabled %v, %d prompts", err, enabledOf(t, c), len(f.ensures))
	}
}

// configure writes the new port before it enables; a declined prompt must not leave
// remote.json saying phone access is on for a port the firewall does not allow.
func TestDeclinedFirewallPromptDuringConfigureLeavesPhoneAccessOff(t *testing.T) {
	c, f := firewallController(t, true)
	t.Setenv("AGENT_REMOTE_BIND", "127.0.0.1")
	f.ensureErr = errFirewallDeclined
	previous, _ := loadSettings(c.p)
	err := c.applyConfiguration(&preparedConfiguration{passwordHash: previous.PasswordHash, port: 9123})
	if !errors.Is(err, errFirewallDeclined) || enabledOf(t, c) || len(f.ensures) != 1 || f.ports[0] != 9123 {
		t.Fatalf("configure: %v, enabled %v, ensures %v %v", err, enabledOf(t, c), f.ensures, f.ports)
	}
}

func TestDisableRemovesTheRuleOnce(t *testing.T) {
	c, f := firewallController(t, true)
	if err := c.disable(); err != nil || len(f.removes) != 1 || !f.removes[0] || enabledOf(t, c) {
		t.Fatalf("disable: %v, removals %v", err, f.removes)
	}
	f.removeErr = errFirewallRemovalDeclined
	if err := c.disable(); !errors.Is(err, errFirewallRemovalDeclined) || enabledOf(t, c) {
		t.Fatalf("a declined removal still leaves phone access off: %v", err)
	}
}

func recordedReason(t *testing.T, c *controller) string {
	t.Helper()
	var failure map[string]any
	if err := readPrivate(c.p.errorFile, &failure); err != nil {
		return ""
	}
	return failure["error"].(string)
}

// An update's migration never prompts and never fails: it turns phone access off and records why.
func TestMigrationNeverPromptsForTheFirewall(t *testing.T) {
	for name, cause := range map[string]error{
		"needs a change": errFirewallNeedsChange,
		"unreadable":     errors.New("PowerShell is restricted"),
		"a Block rule":   errors.New("Windows Firewall has a Block rule"),
	} {
		c, f := firewallController(t, true)
		c.installMigration = true
		f.ensureErr = cause
		if err := c.migrate(); err != nil {
			t.Fatalf("%s: the update failed: %v", name, err)
		}
		if len(f.ensures) != 1 || f.ensures[0] || enabledOf(t, c) || recordedReason(t, c) != cause.Error() {
			t.Fatalf("%s: prompts %v, enabled %v, reason %q", name, f.ensures, enabledOf(t, c), recordedReason(t, c))
		}
	}
	// An update with the rule already right turns nothing off.
	c, f := firewallController(t, true)
	c.installMigration = true
	if err := c.migrate(); err != nil || !enabledOf(t, c) || recordedReason(t, c) != "" {
		t.Fatalf("a migration with a correct rule: %v %q", err, recordedReason(t, c))
	}
	_ = f
}

// Phone access that is already off is not asked about its rule during an update, and the reason an
// earlier update recorded survives.
func TestMigrationOfDisabledPhoneAccessNeverPromptsAndKeepsTheReason(t *testing.T) {
	c, f := firewallController(t, false)
	c.installMigration = true
	if err := writePrivate(c.p.errorFile, map[string]any{"error": errFirewallNeedsChange.Error()}); err != nil {
		t.Fatal(err)
	}
	f.removeErr = errFirewallLeftover
	if err := c.migrate(); err != nil {
		t.Fatal(err)
	}
	if len(f.removes) != 1 || f.removes[0] || recordedReason(t, c) != errFirewallNeedsChange.Error() {
		t.Fatalf("removals %v, reason %q", f.removes, recordedReason(t, c))
	}
	// With nothing recorded yet, a leftover rule is recorded.
	c, f = firewallController(t, false)
	c.installMigration = true
	f.removeErr = errFirewallLeftover
	if err := c.migrate(); err != nil || recordedReason(t, c) != errFirewallLeftover.Error() {
		t.Fatalf("%v %q", err, recordedReason(t, c))
	}
	// And with nothing wrong, the reason of an earlier update is still not erased by this one.
	c, f = firewallController(t, false)
	c.installMigration = true
	if err := writePrivate(c.p.errorFile, map[string]any{"error": "earlier reason"}); err != nil {
		t.Fatal(err)
	}
	if err := c.migrate(); err != nil || recordedReason(t, c) != "earlier reason" || len(f.removes) != 1 || f.removes[0] {
		t.Fatalf("%v %q %v", err, recordedReason(t, c), f.removes)
	}
}

// The answer to an administrator prompt is the user's time: it is added to the lifecycle's deadline
// instead of being spent from it. A fake clock stands in for the user's wait.
func TestFirewallPromptTimeDoesNotUseTheLifecycleDeadline(t *testing.T) {
	c, f := firewallController(t, false)
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now := base
	c.now = func() time.Time { return now }
	deadline := base.Add(120 * time.Second)
	c.ctx, c.release = context.WithDeadline(context.Background(), deadline)
	f.during = func() { now = now.Add(45 * time.Second) }
	if err := c.enable(); err != nil {
		t.Fatal(err)
	}
	got, ok := c.ctx.Deadline()
	if !ok || !got.Equal(deadline.Add(45*time.Second)) {
		t.Fatalf("deadline %v, want %v", got, deadline.Add(45*time.Second))
	}
	c.release()
}

// Removing the rule by hand clears the reason that it remained, and only that reason.
func TestUpdateClearsAStaleLeftoverReason(t *testing.T) {
	c, _ := firewallController(t, false)
	c.installMigration = true
	if err := writePrivate(c.p.errorFile, map[string]any{"error": errFirewallLeftover.Error()}); err != nil {
		t.Fatal(err)
	}
	if err := c.migrate(); err != nil || recordedReason(t, c) != "" {
		t.Fatalf("%v %q", err, recordedReason(t, c))
	}
}

func TestDomainNetworkIsReportedAsThePhoneAccessError(t *testing.T) {
	c, _ := firewallController(t, false)
	c.lanCategory = categoryDomain
	if err := c.enable(); err != nil || recordedReason(t, c) != domainNetworkNotice {
		t.Fatalf("%v %q", err, recordedReason(t, c))
	}
}

func TestPublicNetworkIsReportedAsThePhoneAccessError(t *testing.T) {
	c, _ := firewallController(t, false)
	c.lanCategory = categoryPublic
	if err := c.enable(); err != nil || !enabledOf(t, c) || recordedReason(t, c) != publicNetworkNotice {
		t.Fatalf("%v %q", err, recordedReason(t, c))
	}
	status, err := c.status()
	if err != nil || status["error"] != publicNetworkNotice {
		t.Fatalf("status: %v %v", status["error"], err)
	}
}

// The status says what the rule was found to be, for the port in use, and only after it was looked at.
func TestStatusSaysWhatTheFirewallRuleWasFoundToBe(t *testing.T) {
	c, f := firewallController(t, false)
	rule := func() map[string]any {
		t.Helper()
		status, err := c.status()
		if err != nil {
			t.Fatal(err)
		}
		value, present := status["firewallRule"]
		if !present {
			t.Fatal("a firewall Go manages has no firewallRule in its status")
		}
		if value == nil || value.(*firewallRuleStatus) == nil {
			return nil
		}
		shown := value.(*firewallRuleStatus)
		return map[string]any{"state": shown.State, "message": shown.Message}
	}
	if rule() != nil {
		t.Fatal("a rule nobody looked at has a state")
	}
	if err := c.enable(); err != nil {
		t.Fatal(err)
	}
	if got := rule(); got["state"] != "allowed" || !strings.Contains(got["message"].(string), "8743") {
		t.Fatalf("after enable: %v", got)
	}
	if f.checks != 0 {
		t.Fatal("enable and status read the firewall again after ensure had verified it")
	}
	// A status read never looks; --check-firewall does, and what it finds is kept.
	f.found = ruleBlockRule
	if got := rule(); got["state"] != "allowed" || f.checks != 0 {
		t.Fatalf("a plain status looked: %v %d", got, f.checks)
	}
	c.checkFirewall()
	if got := rule(); got["state"] != "blocked" || !strings.Contains(got["message"].(string), "Block rule") || f.checks != 1 {
		t.Fatalf("after a check: %v %d", got, f.checks)
	}
	f.found = ruleUnreadable
	c.checkFirewall()
	if got := rule(); got["state"] != "unreadable" {
		t.Fatalf("an unreadable firewall: %v", got)
	}
	// Facts kept for another port are nothing, and so is a file that is not exactly the facts.
	other := testSettings()
	other.Port, other.Enabled = 9000, true
	if err := writePrivate(c.p.config, other); err != nil {
		t.Fatal(err)
	}
	if rule() != nil {
		t.Error("a state kept for another port")
	}
	for _, text := range []string{`{"port":8743,"state":"allowed","message":"run this"}`, `{"port":8743,"state":"fine"}`, `not json`} {
		on := testSettings()
		on.Enabled = true
		if err := writePrivate(c.p.config, on); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(c.p.firewallFile, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if rule() != nil {
			t.Errorf("%s was believed", text)
		}
	}
	// Turning access off forgets it; looking again says no rule is needed.
	if err := c.disable(); err != nil {
		t.Fatal(err)
	}
	if rule() != nil {
		t.Error("disable kept the state")
	}
	f.found = ruleMissing
	c.checkFirewall()
	if got := rule(); got["state"] != "missing" || got["message"] != "Phone access is off, so Windows Firewall needs no rule." {
		t.Fatalf("off and no rule: %v", got)
	}
}

// A declined prompt leaves no state that says the rule is there.
func TestADeclinedPromptRecordsNoRule(t *testing.T) {
	c, f := firewallController(t, false)
	f.ensureErr = errFirewallDeclined
	_ = c.enable()
	if _, err := os.Lstat(c.p.firewallFile); !os.IsNotExist(err) {
		t.Fatalf("a rule was recorded after a declined prompt: %v", err)
	}
}

// A failed enable never leaves an older "allowed" standing: what it found is kept when it found something, and the fact is forgotten when it
// did not (a declined prompt says nothing about the rule).
func TestAFailedEnableDoesNotLeaveAStaleAllowed(t *testing.T) {
	for name, cause := range map[string]error{
		"a Block rule":           &firewallBlocked{ruleBlockRule, "Windows Firewall has a Block rule"},
		"shields up":             &firewallBlocked{ruleShieldsUp, "shields up"},
		"a declined prompt":      errFirewallDeclined,
		"an unreadable firewall": errors.New("PowerShell is restricted"),
	} {
		c, f := firewallController(t, false)
		c.recordRule(testSettings().Port, ruleAllowed)
		f.ensureErr = cause
		if err := c.enable(); err == nil {
			t.Fatalf("%s: enable succeeded", name)
		}
		var blocked *firewallBlocked
		status, err := c.status()
		if err != nil {
			t.Fatal(err)
		}
		shown, _ := status["firewallRule"].(*firewallRuleStatus)
		switch {
		case errors.As(cause, &blocked):
			if shown == nil || shown.State != "blocked" {
				t.Errorf("%s: the status says %+v", name, shown)
			}
		case shown != nil:
			t.Errorf("%s: a stale fact survived: %+v", name, shown)
		}
	}
}

// What a check found is kept only if no change ran meanwhile: it must not overwrite what enable or disable recorded.
func TestACheckThatRacedAChangeKeepsNothing(t *testing.T) {
	c, f := firewallController(t, true)
	c.recordRule(testSettings().Port, ruleAllowed)
	f.found = ruleMissing
	f.onCheck = func() {
		settings, _ := loadSettings(c.p)
		settings.Enabled = false
		if err := writePrivate(c.p.config, settings); err != nil {
			t.Fatal(err)
		}
	}
	c.checkFirewall()
	var facts ruleFacts
	if err := readPrivate(c.p.firewallFile, &facts); err != nil || facts.State != ruleAllowed {
		t.Fatalf("a check that began before a change recorded %+v (%v)", facts, err)
	}
	// And with the lock held by a change in progress, it records nothing either.
	f.onCheck = nil
	unlock, err := c.lock("control.lock", true)
	if err != nil {
		t.Fatal(err)
	}
	c.checkFirewall()
	unlock()
	if err := readPrivate(c.p.firewallFile, &facts); err != nil || facts.State != ruleAllowed {
		t.Fatalf("a check recorded while a change held the lock: %+v (%v)", facts, err)
	}
}

// A change that finishes while a check looks and leaves access and the port as they were (a configure with the same port, a disable and an enable) has
// still rewritten what was kept: the check's older answer must not replace it.
func TestACheckThatRacedAFinishedChangeKeepsNothing(t *testing.T) {
	c, f := firewallController(t, true)
	port := testSettings().Port
	c.recordRule(port, ruleChanged)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(c.p.firewallFile, old, old); err != nil {
		t.Fatal(err)
	}
	f.found = ruleChanged                                  // what the look sees, as it began
	f.onCheck = func() { c.recordRule(port, ruleAllowed) } // what an enable that repaired the rule recorded meanwhile
	c.checkFirewall()
	var facts ruleFacts
	if err := readPrivate(c.p.firewallFile, &facts); err != nil || facts.State != ruleAllowed {
		t.Fatalf("a check that began before a finished change replaced what it recorded: %+v (%v)", facts, err)
	}
	// Without a change meanwhile it is kept, and a change that removed the facts (a disable) is not undone either.
	f.onCheck = nil
	f.found = ruleMissing
	c.checkFirewall()
	if err := readPrivate(c.p.firewallFile, &facts); err != nil || facts.State != ruleMissing {
		t.Fatalf("an unraced check kept nothing: %+v (%v)", facts, err)
	}
	f.onCheck = func() { _ = removeIfExists(c.p.firewallFile) }
	f.found = ruleAllowed
	c.checkFirewall()
	if _, err := os.Lstat(c.p.firewallFile); !os.IsNotExist(err) {
		t.Fatalf("a check brought back facts that a change removed meanwhile: %v", err)
	}
}

// The same on Linux, where the advice is kept in the same file.
func TestALinuxCheckThatRacedAFinishedChangeKeepsNothing(t *testing.T) {
	c := fixtureController(t)
	c.p.appOwned = true
	settings := testSettings()
	settings.Enabled = true
	if err := writePrivate(c.p.config, settings); err != nil {
		t.Fatal(err)
	}
	c.keepFirewallFacts(&settings, firewallFacts{Firewalld: true, Zone: "home"})
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(c.p.firewallFile, old, old); err != nil {
		t.Fatal(err)
	}
	// The look began with firewalld closed; an enable recorded ufw meanwhile.
	c.firewallProbe = func(*Settings) firewallFacts {
		c.keepFirewallFacts(&settings, firewallFacts{UFW: true})
		return firewallFacts{Firewalld: true, Zone: "home"}
	}
	c.checkFirewall()
	var facts firewallFacts
	if err := readPrivate(c.p.firewallFile, &facts); err != nil || !facts.UFW || facts.Firewalld {
		t.Fatalf("a check that began before a finished change replaced what it kept: %+v (%v)", facts, err)
	}
}
