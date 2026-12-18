//go:build windows

package winsec

import "golang.org/x/sys/windows"

// PrivateAttributes are owner-only security attributes for a kernel object such as a Job Object: the
// current user owns it and holds its only allowed ACE, with the given SDDL rights.
func PrivateAttributes(rights string) (*windows.SecurityAttributes, error) {
	return privateAttributes(false, rights)
}
