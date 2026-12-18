//go:build !windows

package remote

import "context"

// Only Windows blocks an unprivileged program's inbound LAN connections by default.
func platformFirewall(context.Context, remotePaths) firewallControl { return nil }
