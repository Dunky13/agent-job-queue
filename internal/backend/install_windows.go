//go:build windows

package backend

import (
	"errors"
	"fmt"
	"os"
)

var errInstallWindows = errors.New("managed installation is not supported on windows yet")

// shortcut: fail-closed stub, replace with the Windows installer in the Windows port
func InstallMain(args []string) int {
	fmt.Fprintln(os.Stderr, "agent-heavy:", errInstallWindows)
	return 1
}

// shortcut: fail-closed stub, replace with handle-based reads in the Windows port
func installReadInfo(filename string) (BuildInfo, error) { return BuildInfo{}, errInstallWindows }

// shortcut: fail-closed stub, replace with the Windows install location policy in the Windows port
func installValidateAppPath(home, app string) error { return errInstallWindows }

// shortcut: fail-closed stub, replace with handle-based opens in the Windows port
func installPayloadParent(root, filename string) (*os.File, error) { return nil, errInstallWindows }

// shortcut: fail-closed stub, replace with handle-based reads in the Windows port
func installReadPayload(root, filename string, limit int64) ([]byte, error) {
	return nil, errInstallWindows
}
