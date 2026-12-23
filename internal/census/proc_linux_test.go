//go:build linux

package census

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// statLine builds a stat record: pid (comm) state ppid pgrp, then filler up to utime,
// stime and starttime at their real positions.
func statLine(pid int, comm, state string, ppid, pgrp int, utime, stime, start uint64) string {
	fields := make([]string, 50)
	for i := range fields {
		fields[i] = "0"
	}
	fields[0], fields[1], fields[2] = state, strconv.Itoa(ppid), strconv.Itoa(pgrp)
	fields[11], fields[12], fields[19] = strconv.FormatUint(utime, 10), strconv.FormatUint(stime, 10), strconv.FormatUint(start, 10)
	return fmt.Sprintf("%d (%s) %s\n", pid, comm, strings.Join(fields, " "))
}

type fakeProcess struct {
	pid, ppid, pgrp int
	comm, state     string
	utime, stime    uint64
	start           uint64
	exe, cmdline    string
	rssPages        int
}

func writeProc(t *testing.T, root string, processes ...fakeProcess) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "uptime"), []byte("1000.00 900.00\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range processes {
		directory := filepath.Join(root, strconv.Itoa(p.pid))
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{
			"stat":    statLine(p.pid, p.comm, p.state, p.ppid, p.pgrp, p.utime, p.stime, p.start),
			"statm":   fmt.Sprintf("100 %d 0 0 0 0 0\n", p.rssPages),
			"comm":    p.comm[:min(len(p.comm), 15)] + "\n",
			"cmdline": p.cmdline,
		}
		for name, content := range files {
			if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if p.exe != "" {
			if err := os.Symlink(p.exe, filepath.Join(directory, "exe")); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestParseStatHandlesAwkwardCommandNames(t *testing.T) {
	for _, comm := range []string{"plain", "has space", "tricky) S 1 1 (x", "(paren)", "a b) (c d"} {
		stat, err := ParseStat([]byte(statLine(7, comm, "S", 3, 4, 10, 20, 999)))
		if err != nil || stat.State != "S" || stat.PPID != 3 || stat.PGID != 4 || stat.UserTicks != 10 || stat.SystemTicks != 20 || stat.StartTicks != 999 {
			t.Errorf("comm %q: %+v %v", comm, stat, err)
		}
	}
	for name, input := range map[string]string{"no name": "7 S 1 1", "truncated": "7 (x) S 1 1 0 0", "bad number": strings.Replace(statLine(7, "x", "S", 3, 4, 1, 2, 3), "S 3 4", "S three 4", 1)} {
		if _, err := ParseStat([]byte(input)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// A task caught in state X (being reaped) has its parent, group, session and terminal fields at the kernel's defaults while
// its start time stays valid. This is the record a rejected listing named on ubuntu-24.04.
const deadTaskRecord = "29364 (sleep) X 0 -1 -1 0 -1 4227084 83 0 0 0 0 0 0 0 20 0 0 0 122596 0 0 0 0 0 0 0 0 0 0 0 0 1 0 0 17 3 0 0 0 0 0 0 0 0 0 0 0 0 0\n"

func TestParseStatTreatsADeadTaskAsGone(t *testing.T) {
	_, err := ParseStat([]byte(deadTaskRecord))
	if !errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrInvalid) || errors.Is(err, ErrTruncated) {
		t.Fatalf("a task in state X must read as gone, got %v", err)
	}
	// Each near miss is a malformed record, and malformed records still reject the listing.
	mutate := func(from, to string) string { return strings.Replace(deadTaskRecord, from, to, 1) }
	for name, record := range map[string]string{
		"state R with the dead shape":   mutate(") X 0 -1 -1", ") R 0 -1 -1"),
		"state Z with the dead shape":   mutate(") X 0 -1 -1", ") Z 0 -1 -1"),
		"state S with the dead shape":   mutate(") X 0 -1 -1", ") S 0 -1 -1"),
		"X with a parent":               mutate(") X 0 -1 -1", ") X 5 -1 -1"),
		"X with a session":              mutate(") X 0 -1 -1", ") X 0 -1 9"),
		"X with a garbage session":      mutate(") X 0 -1 -1", ") X 0 -1 abc"),
		"X with a terminal":             mutate(") X 0 -1 -1 0 -1", ") X 0 -1 -1 1025 -1"),
		"X with a foreground group":     mutate(") X 0 -1 -1 0 -1", ") X 0 -1 -1 0 0"),
		"X with a garbage user time":    mutate(" 0 0 0 0 0 0 0 20", " 0 0 0 0 x 0 0 20"),
		"X with a garbage start time":   mutate(" 122596 ", " later "),
		"X with a negative parent":      mutate(") X 0 -1 -1", ") X -1 -1 -1"),
		"X without the fields it needs": "29364 (sleep) X 0 -1 -1 0 -1 4227084 83",
	} {
		if _, err := ParseStat([]byte(record)); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: read as %v, want a rejected record", name, err)
		}
	} // A task in state X that still has a process group is not the dead shape: it is read like any other record.
	if stat, err := ParseStat([]byte(mutate(") X 0 -1 -1", ") X 0 9 -1"))); err != nil || stat.State != "X" || stat.PGID != 9 {
		t.Errorf("an X record with a process group was read as %+v %v", stat, err)
	}
}

func TestADeadTaskIsLeftOutOfTheListingButAMalformedOneRejectsIt(t *testing.T) {
	observer := Observer{PID: 1, PGID: 1}
	root := t.TempDir()
	writeProc(t, root, fakeProcess{pid: 1, pgrp: 1, comm: "x", state: "S", start: 1}, fakeProcess{pid: 2, pgrp: 2, comm: "sleep", state: "S", start: 1})
	if err := os.WriteFile(filepath.Join(root, "2", "stat"), []byte(deadTaskRecord), 0o644); err != nil {
		t.Fatal(err)
	}
	table, err := ReadTable(root, observer)
	if err != nil || len(table) != 1 {
		t.Fatalf("a dead task rejected the listing or was kept: %v %v", table, err)
	}
	if process, present, err := Lookup(root, 2); err != nil || present {
		t.Fatalf("a dead task was found present: %+v %v %v", process, present, err)
	}
	// The apps listing and the resource sampler's single-process read take it for gone as well.
	if apps, err := LinuxApps(root); err != nil || len(apps) != 1 {
		t.Fatalf("a dead task rejected the apps listing or was listed: %+v %v", apps, err)
	}
	if _, err := ReadStat(root, 2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a dead task did not read as an exited process: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "2", "stat"), []byte(strings.Replace(deadTaskRecord, ") X 0 -1 -1", ") R 0 -1 -1", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTable(root, observer); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a live-looking record with the dead task's fields was not rejected: %v", err)
	}
	// The observer itself being dead is not a listing: nothing shows the caller as running.
	if err := os.WriteFile(filepath.Join(root, "1", "stat"), []byte(deadTaskRecord), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTable(root, observer); !errors.Is(err, ErrIncomplete) && !errors.Is(err, ErrInvalid) {
		t.Fatalf("a dead observer produced a listing: %v", err)
	}
}

func TestAStartTimeOfZeroIsValid(t *testing.T) {
	// Some container kernels report 0 for their first processes.
	root := t.TempDir()
	writeProc(t, root, fakeProcess{pid: 1, pgrp: 1, comm: "init", state: "S", start: 0})
	table, err := ReadTable(root, Observer{PID: 1, PGID: 1})
	if err != nil || table[1].Birth != "0" {
		t.Fatalf("start 0: %v %v", table, err)
	}
	if _, liveness := table.Identify(1, "0"); liveness != Alive {
		t.Fatalf("liveness %v", liveness)
	}
}

func TestAnUnreadableProcessOfOursRejectsTheListing(t *testing.T) {
	root := t.TempDir()
	writeProc(t, root, fakeProcess{pid: 1, pgrp: 1, comm: "x", state: "S", start: 1}, fakeProcess{pid: 2, pgrp: 2, comm: "y", state: "S", start: 1})
	if err := os.Chmod(filepath.Join(root, "2", "stat"), 0); err != nil {
		t.Fatal(err)
	}
	if os.Getuid() == 0 {
		t.Skip("root reads every file")
	}
	if _, err := ReadTable(root, Observer{PID: 1, PGID: 1}); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("an unreadable process of ours: %v", err)
	}
}

func TestStartTimeSeparatesAReusedPID(t *testing.T) {
	root := t.TempDir()
	observer := Observer{PID: 1, PGID: 1}
	writeProc(t, root, fakeProcess{pid: 1, pgrp: 1, comm: "observer", state: "S", start: 5}, fakeProcess{pid: 4242, pgrp: 4242, comm: "worker", state: "S", start: 1000})
	first, err := ReadTable(root, observer)
	if err != nil {
		t.Fatal(err)
	}
	recorded := first[4242].Birth
	if _, liveness := first.Identify(4242, recorded); liveness != Alive {
		t.Fatalf("the recorded process reads %v, want alive", liveness)
	}
	// The same PID, a tick later: every start time differs, so the record is refused.
	writeProc(t, root, fakeProcess{pid: 4242, pgrp: 4242, comm: "worker", state: "S", start: 1001})
	reused, err := ReadTable(root, observer)
	if err != nil {
		t.Fatal(err)
	}
	if _, liveness := reused.Identify(4242, recorded); liveness != Reused {
		t.Fatalf("a PID reused one tick later reads %v, want reused", liveness)
	}
}

func TestReadTableRejectsWhatItCannotTrust(t *testing.T) {
	observer := Observer{PID: 1, PGID: 1}
	for name, build := range map[string]func(root string){
		"observer missing":    func(root string) { writeProc(t, root, fakeProcess{pid: 2, pgrp: 2, comm: "x", state: "S", start: 1}) },
		"observer in a group": func(root string) { writeProc(t, root, fakeProcess{pid: 1, pgrp: 9, comm: "x", state: "S", start: 1}) },
		"observer is a zombie": func(root string) {
			writeProc(t, root, fakeProcess{pid: 1, pgrp: 1, comm: "x", state: "Z", start: 1})
		},
		// An empty record is an entry that cannot be read, not a process that left: that is ESRCH or a missing file.
		"empty stat": func(root string) {
			writeProc(t, root, fakeProcess{pid: 1, pgrp: 1, comm: "x", state: "S", start: 1}, fakeProcess{pid: 2, pgrp: 2, comm: "y", state: "S", start: 1})
			if err := os.WriteFile(filepath.Join(root, "2", "stat"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"corrupt stat": func(root string) {
			writeProc(t, root, fakeProcess{pid: 1, pgrp: 1, comm: "x", state: "S", start: 1}, fakeProcess{pid: 2, pgrp: 2, comm: "y", state: "S", start: 1})
			if err := os.WriteFile(filepath.Join(root, "2", "stat"), []byte("2 (y"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		root := t.TempDir()
		build(root)
		if table, err := ReadTable(root, observer); err == nil {
			t.Errorf("%s: accepted %v", name, table)
		}
	}
	// A process that left between the listing and its read is just gone.
	root := t.TempDir()
	writeProc(t, root, fakeProcess{pid: 1, pgrp: 1, comm: "x", state: "S", start: 1})
	if err := os.Mkdir(filepath.Join(root, "77"), 0o755); err != nil {
		t.Fatal(err)
	}
	if table, err := ReadTable(root, observer); err != nil || len(table) != 1 {
		t.Errorf("a vanished process rejected the listing: %v %v", table, err)
	}
}

// A rejected record names its process and shows its start, and is still the error the callers map.
func TestARejectedRecordSaysWhichOne(t *testing.T) {
	root := t.TempDir()
	writeProc(t, root, fakeProcess{pid: 1, pgrp: 1, comm: "x", state: "S", start: 1}, fakeProcess{pid: 2, pgrp: 2, comm: "y", state: "S", start: 1})
	if err := os.WriteFile(filepath.Join(root, "2", "stat"), []byte("2 (y"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := ReadTable(root, Observer{PID: 1, PGID: 1})
	if !errors.Is(err, ErrTruncated) && !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "pid 2") || !strings.Contains(err.Error(), `"2 (y"`) {
		t.Fatalf("the rejection does not say which record: %v", err)
	}
}

func TestLongNamesComeFromTheExecutable(t *testing.T) {
	root := t.TempDir()
	const long = "/opt/very-long-application-name/bin/very-long-application-name-helper"
	writeProc(t, root,
		fakeProcess{pid: 10, ppid: 1, pgrp: 10, comm: "very-long-application-name-helper", state: "S", utime: 3000, stime: 1000, start: 200, exe: long + " (deleted)", cmdline: "very-long\x00--flag\x00secret", rssPages: 25},
		fakeProcess{pid: 11, ppid: 1, pgrp: 11, comm: "another-long-process-name", state: "S", start: 300, cmdline: "/usr/lib/another-long-process-name\x00--password=x"},
		fakeProcess{pid: 12, ppid: 2, pgrp: 0, comm: "kworker/0:1", state: "I", start: 400},
	)
	processes, err := LinuxApps(root)
	if err != nil {
		t.Fatal(err)
	}
	byPID := map[int]AppProcess{}
	for _, process := range processes {
		byPID[process.PID] = process
	}
	if got := byPID[10]; got.Command != long || got.Name != "very-long-application-name-helper" || len(got.Name) <= 15 || got.RSSBytes != 25*int64(os.Getpagesize()) || got.PPID != 1 || got.PGID != 10 {
		t.Errorf("executable process: %+v", got)
	}
	// 40 CPU seconds over 1000-2 seconds of life.
	if got := byPID[10].CPUPercent; got < 4.0 || got > 4.02 {
		t.Errorf("cpu %.3f, want about 4.008", got)
	}
	if got := byPID[11]; got.Command != "/usr/lib/another-long-process-name" || got.Name != "another-long-process-name" || strings.Contains(got.Command, "password") {
		t.Errorf("a process without an executable link keeps only argv[0]: %+v", got)
	}
	if got := byPID[12]; got.Command != "[kworker/0:1]" {
		t.Errorf("kernel thread: %+v", got)
	}
}

func TestRealProcShowsThisProcess(t *testing.T) {
	table, err := ReadTable(ProcRoot, Self())
	if err != nil {
		t.Fatal(err)
	}
	self := table[os.Getpid()]
	if _, liveness := table.Identify(os.Getpid(), self.Birth); liveness != Alive || self.UID != os.Getuid() {
		t.Fatalf("self: %+v %v", self, liveness)
	}
	process, present, err := Lookup(ProcRoot, os.Getpid())
	if err != nil || !present || process.Birth != self.Birth {
		t.Fatalf("lookup: %+v %v %v", process, present, err)
	}
	if _, present, err := Lookup(ProcRoot, 1<<30); err != nil || present {
		t.Fatalf("a PID beyond pid_max: %v %v", present, err)
	}
	apps, err := LinuxApps(ProcRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, app := range apps {
		if app.PID == os.Getpid() && (app.RSSBytes <= 0 || app.Command == "" || app.UID != os.Getuid()) {
			t.Fatalf("self as an app process: %+v", app)
		}
	}
}

func TestHidepidMountsFailClosedUnlessExempt(t *testing.T) {
	mount := func(options string) string {
		return "26 25 0:23 / /proc rw,nosuid,nodev,noexec,relatime shared:5 - proc proc " + options + "\n27 25 0:24 / /sys rw - sysfs sysfs rw\n"
	}
	for name, test := range map[string]struct {
		info   string
		groups []int
		hidden bool
	}{
		"no hidepid":           {mount("rw"), []int{1000}, false},
		"hidepid zero":         {mount("rw,hidepid=0"), []int{1000}, false},
		"hidepid off":          {mount("rw,hidepid=off"), []int{1000}, false},
		"noaccess":             {mount("rw,hidepid=1"), []int{1000}, true},
		"invisible":            {mount("rw,hidepid=invisible"), []int{1000}, true},
		"ptraceable":           {mount("rw,hidepid=4"), []int{1000}, true},
		"exempt group":         {mount("rw,hidepid=2,gid=1000"), []int{50, 1000}, false},
		"someone else's gid":   {mount("rw,hidepid=2,gid=999"), []int{1000}, true},
		"no proc mount":        {"27 25 0:24 / /sys rw - sysfs sysfs rw\n", []int{1000}, false},
		"a proc-like mount":    {"26 25 0:23 / /mnt/proc rw - proc proc rw,hidepid=2\n", []int{1000}, false},
		"remounted over /proc": {mount("rw,hidepid=2") + "40 25 0:30 / /proc rw - proc proc rw\n", []int{1000}, false},
	} {
		err := CheckProcMount(test.info, test.groups)
		if (err != nil) != test.hidden || test.hidden && (!errors.Is(err, ErrHidepid) || !errors.Is(err, ErrUnreadable) || !strings.Contains(err.Error(), "without hidepid")) {
			t.Errorf("%s: %v, hidden=%v", name, err, test.hidden)
		}
	}
	wording := Wording{Unreadable: "Cannot establish process identity"}
	if got := wording.Of(CheckProcMount(mount("rw,hidepid=2"), nil)).Error(); !strings.HasPrefix(got, "Cannot establish process identity: ") || !strings.Contains(got, "without hidepid") {
		t.Errorf("wording lost the remedy: %q", got)
	}
}
