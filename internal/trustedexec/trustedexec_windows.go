//go:build windows

package trustedexec

import "fmt"

// Check refuses every path. The tools the controllers name are Unix and macOS programs with no Windows form, and no path
// can be shown trustworthy by its name: a standard user can write under the Windows folder (Temp, Tasks, the color
// drivers folder), installers leave user-writable folders under Program Files, and NTFS folds case by its own table, not
// Unicode's, so a lookalike such as C:\WİNDOWS is another folder anyone may create. A Windows tool that is added later
// resolves its own path where it is called, from GetSystemDirectory, as the firewall helper does, and does not come
// through here.
func Check(path string) error {
	return fmt.Errorf("%w: %q: no external tool is run through this package on Windows", ErrRefused, path)
}
