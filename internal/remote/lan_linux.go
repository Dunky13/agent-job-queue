//go:build linux

package remote

import (
	"context"
	"net"
	"os"
	"path/filepath"
)

// virtualInterface is an interface with no device behind it: a bridge, veth or tunnel.
func virtualInterface(entry net.Interface) bool {
	_, err := os.Stat(filepath.Join("/sys/class/net", entry.Name, "device"))
	return err != nil
}

func interfaceCategories(context.Context) map[int]networkCategory { return nil }

// rejectsDefaultRoute is a TAP VPN or a ZeroTier-like adapter: it has tun_flags, and no
// point-to-point flag, so it would otherwise pass for a LAN when it holds the default route.
func rejectsDefaultRoute(entry net.Interface, virtual bool) bool {
	_, err := os.Stat(filepath.Join("/sys/class/net", entry.Name, "tun_flags"))
	return err == nil
}
