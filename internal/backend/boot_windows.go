//go:build windows

package backend

// shortcut: fail-closed stub, replace with the boot time from GetTickCount64 and a machine GUID in the Windows port
func bootIdentityText() (string, error) { return "", errWindows }
