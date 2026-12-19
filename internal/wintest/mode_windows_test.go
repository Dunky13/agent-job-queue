//go:build windows

package wintest

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/winsec"
)

// SetMode is only useful if the queue's own inspection reads back the mode it asked for.
func TestWindowsSetModeIsReadBackAsThatMode(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	for _, test := range []struct {
		path string
		set  fs.FileMode
		want fs.FileMode
	}{
		{file, 0o600, 0o600}, {file, 0o644, 0o644}, {file, 0o666, 0o666}, {file, 0o640, 0o644}, {file, 0o600, 0o600},
		{directory, 0o700, 0o700}, {directory, 0o755, 0o755}, {directory, 0o770, 0o777}, {directory, 0o700, 0o700},
	} {
		if err := SetMode(test.path, test.set); err != nil {
			t.Fatal(err)
		}
		info, err := winsec.Lstat(test.path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != test.want {
			t.Fatalf("%s set to %o reads back as %o, want %o", filepath.Base(test.path), test.set, got, test.want)
		}
	}
}
