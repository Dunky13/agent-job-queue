//go:build windows

package winproc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The listing names this process the way the hog list reads it: its owner, parent, image and a resident size that is real.
func TestWindowsAppsReadsThisProcess(t *testing.T) {
	apps, err := Apps()
	if err != nil {
		t.Fatal(err)
	}
	var self *App
	for i := range apps {
		if apps[i].PID == os.Getpid() {
			self = &apps[i]
		}
	}
	if self == nil {
		t.Fatalf("this process is not among %d listed", len(apps))
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !self.Mine || self.ParentPID != os.Getppid() || !strings.EqualFold(filepath.Base(self.Image), filepath.Base(exe)) {
		t.Fatalf("misread: %+v (want parent %d, image %s)", *self, os.Getppid(), exe)
	}
	// A Go test binary holds well over a megabyte of its own pages. Its CPU share is a lifetime average and the clock that
	// measures it ticks coarsely, so a young process can honestly read zero; it can never be negative.
	if self.MemoryBytes < 1<<20 || self.CPUPercent < 0 {
		t.Fatalf("no real memory or a negative CPU share: %+v", *self)
	}
	// Every listed process has an image name, even one this user cannot open.
	for _, app := range apps {
		if filepath.Base(app.Image) == "." || app.Image == "" {
			t.Fatalf("process %d has no image", app.PID)
		}
	}
}
