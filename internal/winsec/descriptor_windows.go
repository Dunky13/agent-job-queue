//go:build windows

package winsec

import "golang.org/x/sys/windows"

// PrivateDescriptor is an owner-only security descriptor for a kernel object such as a Job Object:
// the current user owns it and holds its only allowed ACE, with the given SDDL rights.
func PrivateDescriptor(rights string) (*windows.SECURITY_DESCRIPTOR, error) {
	return descriptor(false, rights)
}
