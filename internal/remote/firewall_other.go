//go:build !windows

package remote

// Only Windows blocks inbound LAN connections by default for an unprivileged program.
func platformFirewall(remotePaths) firewallControl { return nil }
