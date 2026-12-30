//go:build windows

package remote

import "testing"

// Outside test mode a Windows install resolves like a Linux one: the app owns the service, nothing reads the Mac's installation record
// (the Windows reader refuses it) and nothing reaches for a launch tool.
func TestAWindowsInstallIsOwnedByTheApp(t *testing.T) {
	for _, name := range []string{"AGENT_REMOTE_TEST_MODE", "AGENT_QUEUE_INSTALL_TEST_MODE", "AGENT_REMOTE_STATE", "AGENT_REMOTE_CONFIG"} {
		t.Setenv(name, "")
	}
	p, err := newPaths()
	if err != nil || p.testing || !p.appOwned || p.managedApp != "" || !p.appStartsService() {
		t.Fatalf("%+v %v", p, err)
	}
	c := newController(p, nil)
	for _, action := range []string{"start", "stop"} {
		if err := c.serviceAction(action); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	if c.waitsForServiceStart() {
		t.Error("enable waits for a service that only the app starts")
	}
	if c.firewall == nil {
		t.Error("a Windows install manages its firewall rule")
	}
}
