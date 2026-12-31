//go:build windows

package wintest

import (
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// renameWindow bounds RenameImage's retries. It is the budget cmd/go's internal/robustio gives the same failure.
const renameWindow = 2 * time.Second

// RenameImage is os.Rename for an executable image a test renames while it runs, as the installer does.
//
// Renaming a running image is allowed on NTFS, but a fresh executable is briefly opened by Defender's real-time
// scan (or the search indexer) without FILE_SHARE_DELETE, and the rename then fails with ERROR_SHARING_VIOLATION
// or ERROR_ACCESS_DENIED until that handle closes. The product never holds an image that way (it only stats one),
// so this is the runner, not a bug under test. As Go's own cmd/go does (internal/robustio), retry only those two
// errors for a bounded time; any other error, and a holder that outlasts the window, fails at once and loudly.
func RenameImage(from, to string) error {
	start := time.Now()
	for attempts := 1; ; attempts++ {
		err := os.Rename(from, to)
		if err == nil || !(errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)) {
			return err
		}
		if time.Since(start) > renameWindow {
			return fmt.Errorf("%w (still refused after %d attempts over %v: another process holds the image without FILE_SHARE_DELETE)", err, attempts, time.Since(start).Round(time.Millisecond))
		}
		time.Sleep(10 * time.Millisecond)
	}
}
