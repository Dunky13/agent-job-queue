//go:build !linux && !darwin && !windows

package remote

import "net"

func virtualInterface(net.Interface) bool { return false }

func interfaceCategories() map[int]networkCategory { return nil }
