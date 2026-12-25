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

// A queue job's processes join its worker's group, so the list counts them as Queue jobs. The grouping is checked on the test's
// own processes: the ranking of a whole host (eight groups at most) depends on what else the runner is doing.
func TestWindowsHogListCountsAQueueJobAsQueueJobs(t *testing.T) {
	job := startTicker(t, false)
	processes, err := readApps()
	if err != nil {
		t.Fatal(err)
	}
	tagQueueGroups(processes, map[int]bool{job.pid: true})
	ours := []census.AppProcess{}
	for _, process := range processes {
		if process.PID == job.pid || process.PID == job.counter {
			if process.PGID != job.pid {
				t.Fatalf("process %d has group %d, not its worker's %d", process.PID, process.PGID, job.pid)
			}
			ours = append(ours, process)
		}
	}
	if len(ours) != 2 {
		t.Fatalf("the worker and its counter are not both listed: %+v", ours)
	}
	// Nothing else is in the worker's group: the tagging reached the Job Object's processes and no others.
	for _, process := range processes {
		if process.PGID == job.pid && process.PID != job.pid && process.PID != job.counter {
			t.Fatalf("process %d was given a worker's group it does not belong to", process.PID)
		}
	}
	hogs := groupHogs(ours, builtinAgentPatterns(), map[int]bool{job.pid: true}, 1, os.Getuid(), systemProbe)
	queue, found := hogsByName(hogs)["queue:Queue jobs"]
	if !found || len(hogs) != 1 || queue.Processes != 2 || queue.MemoryBytes == 0 {
		t.Fatalf("the queue job is not counted as Queue jobs: %+v", hogs)
	}
}

// Tagging reads a group without holding it: the scheduler samples receipts of jobs it never tracks, and a held group would
// pin their process and Job Object handles. Starting the ticker registered its group (the setup asks for its members), so the
// test lets go of that first; a tagging that used acquireGroup would then put it back, and a group that was already held
// would gain a reference it never put.
func TestWindowsTaggingQueueGroupsHoldsNoHandles(t *testing.T) {
	job := startTicker(t, false)
	forgetGroup(job.pid)
	registered := func() (refs int, held bool) {
		heldGroups.Lock()
		defer heldGroups.Unlock()
		group := heldGroups.byPID[job.pid]
		if group == nil {
			return 0, false
		}
		return group.refs, true
	}
	if _, held := registered(); held {
		t.Fatal("the group is still held after it was forgotten: the test has nothing to start from")
	}
	processes, err := readApps()
	if err != nil {
		t.Fatal(err)
	}
	tagQueueGroups(processes, map[int]bool{job.pid: true})
	if refs, held := registered(); held {
		t.Fatalf("tagging registered a held group (%d references)", refs)
	}

	group, err := acquireGroup(job.pid)
	if err != nil {
		t.Fatal(err)
	}
	defer group.put()
	before, _ := registered()
	tagQueueGroups(processes, map[int]bool{job.pid: true})
	if after, _ := registered(); after != before {
		t.Fatalf("tagging changed the references of a held group from %d to %d", before, after)
	}
}

// The console hosts Windows starts are told by their full path, so a process that only borrows their name is still reported.
func TestWindowsConsoleHostsAreToldByTheirPath(t *testing.T) {
	const system, files = `C:\Windows\System32`, `C:\Program Files`
	for path, want := range map[string]bool{
		`C:\Windows\System32\conhost.exe`: true,
		`c:\windows\system32\CONHOST.EXE`: true,
		`C:\Program Files\WindowsApps\Microsoft.WindowsTerminal_1.0_x64__8wekyb3d8bbwe\OpenConsole.exe`: true,
		`C:\Temp\conhost.exe`:                 false,
		`C:\build\OpenConsole.exe`:            false,
		`C:\Windows\System32\other.exe`:       false,
		`C:\Windows\System32\sub\conhost.exe`: false,
		``:                                    false,
	} {
		if got := consoleHost(path, system, files); got != want {
			t.Errorf("%q: %v, want %v", path, got, want)
		}
	}
	if consoleHost(`C:\build\WindowsApps\OpenConsole.exe`, system, "") {
		t.Error("an empty Program Files exempted a path")
	}
}

// The patterns for Windows apps match the image paths readApps reports, whatever the case, and an unlisted app is named by
// its file name.
func TestWindowsHogCategoriesMatchImagePaths(t *testing.T) {
	const gib = 1 << 30
	for command, want := range map[string]string{
		"C:/Program Files/Google/Chrome/Application/chrome":           "browsers:Browsers",
		"c:/program files (x86)/microsoft/edge/application/msedge":    "browsers:Browsers",
		"C:/Program Files/Microsoft VS Code/Code":                     "ides:IDEs",
		"C:/Program Files/Docker/Docker/resources/com.docker.backend": "containers:Containers and VMs",
		"vmmem":                              "containers:Containers and VMs",
		"C:/Program Files/Claude/bin/claude": "agents:Agent sessions",
		"C:/Tools/Obscure/obscure":           "other:obscure",
	} {
		name := command[strings.LastIndexByte(command, '/')+1:]
		processes := []census.AppProcess{{PID: 100, PPID: 1, PGID: 100, UID: 501, RSSBytes: 3 * gib, Command: command, Name: name}}
		if _, found := hogsByName(groupOn("windows", processes, nil, 8*gib))[want]; !found {
			t.Errorf("%s was not counted as %s: %+v", command, want, groupOn("windows", processes, nil, 8*gib))
		}
	}
}
