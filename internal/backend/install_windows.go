//go:build windows

package backend

import (
	"errors"
	"fmt"
	"io"
	"os"
)

var errInstallWindows = errors.New("managed installation is not supported on windows yet")

// shortcut: fail-closed stub, replace with the Windows installer in the Windows port
func InstallMain(args []string) int {
	fmt.Fprintln(os.Stderr, "agent-heavy:", errInstallWindows)
	return 1
}

// installReadInfo reads the installed build identity through a handle. The Windows installer does not exist yet, so this
// only serves what a test or a manual install put under the data directory.
func installReadInfo(filename string) (BuildInfo, error) {
	file, err := openPrivate(filename, openReadNoFollow)
	if err != nil {
		return BuildInfo{}, err
	}
	defer file.Close()
	info, err := fstat(file)
	if err != nil {
		return BuildInfo{}, err
	}
	// Owned by the user and writable by nobody else, as the Unix reader requires.
	if !fileOwned(info, false) || linkCount(info) != 1 {
		return BuildInfo{}, errors.New("build-info.json is not a private file of this user")
	}
	raw, err := io.ReadAll(io.LimitReader(file, 16385))
	if err != nil {
		return BuildInfo{}, err
	}
	if len(raw) > 16384 {
		return BuildInfo{}, errors.New("build-info.json exceeds its size limit")
	}
	return ValidateBuildInfo(raw)
}

// shortcut: fail-closed stub, replace with the Windows install location policy in the Windows port
func installValidateAppPath(home, app string) error { return errInstallWindows }

// shortcut: fail-closed stub, replace with handle-based opens in the Windows port
func installPayloadParent(root, filename string) (*os.File, error) { return nil, errInstallWindows }

// shortcut: fail-closed stub, replace with handle-based reads in the Windows port
func installReadPayload(root, filename string, limit int64) ([]byte, error) {
	return nil, errInstallWindows
}
