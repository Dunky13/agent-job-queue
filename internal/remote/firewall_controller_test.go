package remote

import (
	"context"
	"errors"
	"testing"
	"time"
)

type recordingFirewall struct {
	ensureErr, removeErr error
	ensures              []bool // the prompt argument of each call
	ports                []int
	removes              []bool // the prompt argument of each call
	during               func() // runs inside each call, as the prompt would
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
