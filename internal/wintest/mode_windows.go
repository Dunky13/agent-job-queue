//go:build windows

package wintest

import (
	"io/fs"

	"github.com/Dunky13/agent-job-queue/internal/winsec"
	"golang.org/x/sys/windows"
)

// SetMode gives the file or directory at path the access a POSIX mode names, in the form winsec reads back as that mode:
// the owner holds the owner bits, and one foreign ACE for Everyone holds what the group and other bits grant together.
// Tests use it where a Unix test would chmod a file into an unsafe state, since Windows ignores the mode of os.Chmod.
// A mode with no owner bits leaves the owner no access, as 0 does on Unix; the owner can still rewrite the DACL.
func SetMode(path string, mode fs.FileMode) error {
	me, err := winsec.CurrentSID()
	if err != nil {
		return err
	}
	rights := func(bits fs.FileMode) string {
		text := ""
		if bits&4 != 0 {
			text += "GR"
		}
		if bits&2 != 0 {
			text += "GW"
		}
		if bits&1 != 0 {
			text += "GX"
		}
		return text
	}
	descriptor := "D:P"
	if owner := rights(mode >> 6 & 7); owner != "" {
		descriptor += "(A;OICI;" + owner + ";;;" + me.String() + ")"
	}
	if foreign := rights((mode>>3 | mode) & 7); foreign != "" {
		descriptor += "(A;OICI;" + foreign + ";;;WD)"
	}
	sd, err := windows.SecurityDescriptorFromString(descriptor)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}
