//go:build !linux && !darwin && !windows

package remote

import (
	"context"
	"net"
)

func virtualInterface(net.Interface) bool { return false }

func interfaceCategories(context.Context) map[int]networkCategory { return nil }

func rejectsDefaultRoute(net.Interface, bool) bool { return false }
