package remote

import (
	"errors"
	"os"
	"testing"
)

type recordingFirewall struct {
	ensureErr, removeErr error
	ensures              []bool // the prompt argument of each call
	ports                []int
	removes              int
}

func (f *recordingFirewall) ensure(_ string, port int, prompt bool) error {
	f.ensures = append(f.ensures, prompt)
	f.ports = append(f.ports, port)
	if f.ensureErr != nil && (prompt || !errors.Is(f.ensureErr, errFirewallDeclined)) {
		return f.ensureErr
	}
	return nil
}

func (f *recordingFirewall) remove() error { f.removes++; return f.removeErr }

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
	if err := c.disable(); err != nil || f.removes != 1 || enabledOf(t, c) {
		t.Fatalf("disable: %v, %d removals", err, f.removes)
	}
	f.removeErr = errFirewallRemovalDeclined
	if err := c.disable(); !errors.Is(err, errFirewallRemovalDeclined) || enabledOf(t, c) {
		t.Fatalf("a declined removal still leaves phone access off: %v", err)
	}
}

// An update's migration never prompts: it turns phone access off and records why.
func TestMigrationNeverPromptsForTheFirewall(t *testing.T) {
	c, f := firewallController(t, true)
	c.installMigration = true
	f.ensureErr = errFirewallNeedsChange
	if err := c.migrate(); err != nil {
		t.Fatal(err)
	}
	if len(f.ensures) != 1 || f.ensures[0] || enabledOf(t, c) {
		t.Fatalf("migrate: prompts %v, enabled %v", f.ensures, enabledOf(t, c))
	}
	var failure map[string]any
	if err := readPrivate(c.p.errorFile, &failure); err != nil || failure["error"] != errFirewallNeedsChange.Error() {
		t.Fatalf("the reason was not recorded: %v %v", failure, err)
	}
	// An update with the rule already right turns nothing off.
	c, f = firewallController(t, true)
	c.installMigration = true
	if err := c.migrate(); err != nil || !enabledOf(t, c) {
		t.Fatalf("a migration with a correct rule: %v", err)
	}
	if _, err := os.Stat(c.p.errorFile); err == nil {
		var failure map[string]any
		_ = readPrivate(c.p.errorFile, &failure)
		t.Fatalf("a stale error: %v", failure)
	}
}
