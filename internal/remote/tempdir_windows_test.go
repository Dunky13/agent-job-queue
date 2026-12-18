//go:build windows

package remote

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

// shortTemporaryRoot is the default temporary directory, which is short enough for a socket path.
const shortTemporaryRoot = ""

// setMode is chmod for fixtures: Windows has no mode bits, so it replaces the DACL. The
// owner keeps read, write and execute as the 0700 bits say; Everyone gets what the 0007
// bits say, which makes a file wider than the owner-only DACL the code requires.
func setMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	rights := func(bits os.FileMode, shift uint) string {
		out := ""
		if bits>>shift&4 != 0 {
			out += "FR"
		}
		if bits>>shift&2 != 0 {
			out += "FW"
		}
		if bits>>shift&1 != 0 {
			out += "FX"
		}
		return out
	}
	sddl := "D:P"
	if owner := rights(mode, 6); owner != "" {
		sddl += "(A;OICI;" + owner + ";;;" + me.User.Sid.String() + ")"
	}
	// Group and other bits both widen access for Everyone in a fixture.
	if other := rights(mode|mode>>3, 0); other != "" {
		sddl += "(A;OICI;" + other + ";;;WD)"
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
}

// accessDeniedText is how the platform words a refused write.
const accessDeniedText = "Access is denied"
