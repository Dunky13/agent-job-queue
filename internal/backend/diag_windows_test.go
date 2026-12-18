//go:build windows

package backend

import (
	"testing"

	"golang.org/x/sys/windows"
)

func diagnose(t *testing.T, path string) {
	name, _ := windows.UTF16PtrFromString(path)
	for label, access := range map[string]uint32{"none": 0, "read attributes": windows.FILE_READ_ATTRIBUTES, "read control": windows.READ_CONTROL, "both": windows.READ_CONTROL | windows.FILE_READ_ATTRIBUTES, "generic read": windows.GENERIC_READ} {
		handle, err := windows.CreateFile(name, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err == nil {
			windows.CloseHandle(handle)
		}
		t.Logf("diagnose %s: %v", label, err)
	}
}
