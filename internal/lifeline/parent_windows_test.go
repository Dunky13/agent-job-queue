//go:build windows

package lifeline

import (
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

// A second Close is a no-op: the first freed the handle value, and another handle may hold it by now.
func TestWindowsParentCloseTwiceLeavesAReusedHandleOpen(t *testing.T) {
	parent, err := Attach(exec.Command("cmd"))
	if err != nil {
		t.Fatal(err)
	}
	parent.Close()
	read, write := pipe(t) // takes handle values the first Close just released
	parent.Close()
	for _, handle := range []windows.Handle{read, write} {
		if kind, typeErr := windows.GetFileType(handle); kind != windows.FILE_TYPE_PIPE {
			t.Fatalf("a second Close closed a handle it no longer owned: type %d, %v", kind, typeErr)
		}
	}
}
