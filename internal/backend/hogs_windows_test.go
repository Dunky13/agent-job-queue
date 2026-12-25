//go:build windows

package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/census"
)

// The hog list on Windows reads real processes: this test binary is among them with real memory, an image path in the
// form the category patterns match, and the owner the hog list refines by.
func TestWindowsReadAppsListsRealProcesses(t *testing.T) {
	processes, err := readApps()
	if err != nil {
		t.Fatal(err)
	}
	var self *census.AppProcess
	for i := range processes {
		if processes[i].PID == os.Getpid() {
			self = &processes[i]
		}
	}
	if self == nil {
		t.Fatalf("this process is not among %d listed", len(processes))
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The base name only: the same file can be named by its short or its long path.
	want := strings.TrimSuffix(strings.ToLower(filepath.Base(exe)), ".exe")
	if !strings.HasSuffix(strings.ToLower(self.Command), "/"+want) || self.Name != filepath.Base(self.Command) || self.PGID != self.PID || self.UID != os.Getuid() || self.PPID != os.Getppid() || self.RSSBytes < 1<<20 || self.Name == "" || strings.Contains(self.Name, "/") {
		t.Fatalf("misread: %+v (want command %s)", *self, want)
	}
}

// A queue job's processes join its worker's group, so the list counts them as Queue jobs; the same processes outside a
// queue job are named as the apps they are. Everything comes from real processes and the real Job Object.
func TestWindowsHogListCountsAQueueJobAsQueueJobs(t *testing.T) {
	job := startTicker(t, false)
	processes, err := readApps()
	if err != nil {
		t.Fatal(err)
	}
	tagQueueGroups(processes, map[int]bool{job.pid: true})
	tagged := map[int]int{}
	for _, process := range processes {
		if process.PGID == job.pid {
			tagged[process.PID] = process.PGID
		}
	}
	if len(tagged) != 2 || tagged[job.pid] == 0 || tagged[job.counter] == 0 {
		t.Fatalf("the Job Object's processes were not given the worker's group: %v", tagged)
	}
	hogs := groupHogs(processes, builtinAgentPatterns(), map[int]bool{job.pid: true}, 1, os.Getuid(), systemProbe)
	queue, found := hogsByName(hogs)["queue:Queue jobs"]
	if !found || queue.Processes != 2 || queue.MemoryBytes < 1<<18 {
		t.Fatalf("the queue job is not counted as Queue jobs: %+v", hogs)
	}
}

// The patterns for Windows apps match the image paths readApps reports, whatever the case, and an unlisted app is named by
// its file name.
func TestWindowsHogCategoriesMatchImagePaths(t *testing.T) {
	const gib = 1 << 30
	for command, want := range map[string]string{
		"C:/Program Files/Google/Chrome/Application/chrome":           "browsers:Browsers",
		"c:/program files (x86)/microsoft/edge/application/msedge":    "browsers:Browsers",
		"C:/Users/me/AppData/Local/Programs/Microsoft VS Code/Code":   "ides:IDEs",
		"C:/Program Files/Docker/Docker/resources/com.docker.backend": "containers:Containers and VMs",
		"vmmem":                         "containers:Containers and VMs",
		"C:/Users/me/.local/bin/claude": "agents:Agent sessions",
		"C:/Tools/Obscure/obscure":      "other:obscure",
	} {
		name := command[strings.LastIndexByte(command, '/')+1:]
		processes := []census.AppProcess{{PID: 100, PPID: 1, PGID: 100, UID: 501, RSSBytes: 3 * gib, Command: command, Name: name}}
		if _, found := hogsByName(groupFake(processes, nil, 8*gib))[want]; !found {
			t.Errorf("%s was not counted as %s: %+v", command, want, groupFake(processes, nil, 8*gib))
		}
	}
}
