//go:build windows

package trustedexec

import (
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// trustedFolders are the Known Folders whose default access list lets only administrators and the system create files in
// them: the Windows directory and both Program Files directories. A program elsewhere, in a folder a standard user may
// write to, could have been planted by one.
var trustedFolders = []*windows.KNOWNFOLDERID{windows.FOLDERID_Windows, windows.FOLDERID_ProgramFiles, windows.FOLDERID_ProgramFilesX86}

// Check accepts an absolute path with a drive or a share that lies inside a trusted folder. A rooted path with no drive,
// which Windows resolves against the current drive, and a relative name, which it searches for, are refused.
func Check(path string) error {
	if filepath.VolumeName(path) == "" || !filepath.IsAbs(path) {
		return fmt.Errorf("%w: %q is not an absolute Windows path with a drive", ErrRefused, path)
	}
	clean := strings.ToLower(filepath.Clean(path))
	for _, id := range trustedFolders {
		folder, err := windows.KnownFolderPath(id, windows.KF_FLAG_DEFAULT)
		if err != nil || folder == "" {
			continue
		}
		root := strings.ToLower(filepath.Clean(folder)) + `\`
		if strings.HasPrefix(clean, root) {
			return nil
		}
	}
	return fmt.Errorf("%w: %q is not under the Windows or Program Files folder", ErrRefused, path)
}
