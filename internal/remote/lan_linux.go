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
