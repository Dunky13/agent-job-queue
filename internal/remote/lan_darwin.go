//go:build darwin

package remote

import "net"

// macOS finds its address with its own tools, so these are never asked.
func virtualInterface(net.Interface) bool { return false }

func interfaceCategories() map[int]networkCategory { return nil }
