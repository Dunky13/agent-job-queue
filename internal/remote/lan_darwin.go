//go:build darwin

package remote

import (
	"context"
	"net"
)

// macOS finds its address with its own tools, so these are never asked.
func virtualInterface(net.Interface) bool { return false }

func interfaceCategories(context.Context) map[int]networkCategory { return nil }

func rejectsDefaultRoute(net.Interface, bool) bool { return false }
