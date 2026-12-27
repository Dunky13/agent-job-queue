//go:build !linux

package remote

// Only Linux has a host firewall Go can only advise on: Windows has its own rule (firewall_windows.go) and macOS blocks nothing.
func (c *controller) hostFirewallFacts(settings *Settings) firewallFacts {
	return firewallFacts{Port: settings.Port}
}
