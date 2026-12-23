//go:build linux

package census

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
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

// The record a rejected listing named on ubuntu-24.04: a sleep being reaped. The fields the kernel fills under the task's
// sighand lock (parent, group, session, terminal, foreground group, thread count) are at their defaults; the start time is valid.
const releasedRecord = "29364 (sleep) X 0 -1 -1 0 -1 4227084 83 0 0 0 0 0 0 0 20 0 0 0 122596 0 0 0 0 0 0 0 0 0 0 0 0 1 0 0 17 3 0 0 0 0 0 0 0 0 0 0 0 0 0\n"

// A live process's record, for the second read.
func liveRecord(pid int, start uint64) string {
	return statLine(pid, "sleep", "S", 1, pid, 3, 4, start)
}

func TestParseStatMarksOnlyTheShapeOfAReleasedTask(t *testing.T) {
	// The state letter is read before the lock, so the same shape appears with any letter.
	for _, state := range []string{"X", "Z", "R", "S"} {
		record := strings.Replace(releasedRecord, ") X ", ") "+state+" ", 1)
		if _, err := ParseStat([]byte(record)); !errors.Is(err, errReleased) || !errors.Is(err, ErrInvalid) || errors.Is(err, os.ErrNotExist) {
			t.Errorf("state %s: %v, want the released shape, still an invalid record", state, err)
		}
	}
	// One field off the shape is an ordinary record: malformed (rejected) or well formed, never the released shape.
	mutate := func(from, to string) string { return strings.Replace(releasedRecord, from, to, 1) }
	for name, record := range map[string]string{
		"a parent":                mutate(") X 0 -1 -1", ") X 5 -1 -1"),
		"a session":               mutate(") X 0 -1 -1", ") X 0 -1 9"),
		"a terminal":              mutate(") X 0 -1 -1 0 -1", ") X 0 -1 -1 1025 -1"),
		"a foreground group":      mutate(") X 0 -1 -1 0 -1", ") X 0 -1 -1 0 0"),
		"a thread":                mutate(" 20 0 0 0 122596", " 20 0 1 0 122596"),
		"a garbage session":       mutate(") X 0 -1 -1", ") X 0 -1 abc"),
		"a garbage user time":     mutate(" 83 0 0 0 0 0", " 83 0 0 0 x 0"),
		"a garbage system time":   mutate(" 83 0 0 0 0 0", " 83 0 0 0 0 x"),
		"a garbage start time":    mutate(" 122596 ", " later "),
		"a negative parent":       mutate(") X 0 -1 -1", ") X -1 -1 -1"),
		"too few fields":          "29364 (sleep) X 0 -1 -1 0 -1 4227084 83",
		"a garbage thread count":  mutate(" 20 0 0 0 122596", " 20 0 many 0 122596"),
		"a real process group":    mutate(") X 0 -1 -1", ") X 0 9 -1"),
		"a real group and parent": mutate(") X 0 -1 -1", ") X 5 9 9"),
	} {
		if _, err := ParseStat([]byte(record)); errors.Is(err, errReleased) {
			t.Errorf("%s was taken for the released shape", name)
		}
	}
}

// reads scripts what the kernel answers on the next reads of one process's stat record: the first is the caller's,
// the rest are the second read.
type scriptedRead struct {
	data string
	err  error
}

// scripted makes the stat reads of the processes in script answer in order, and everything else read for real.
func scripted(t *testing.T, script map[int][]scriptedRead) {
	t.Helper()
	oldIn, oldFile := readIn, readStatFile
	t.Cleanup(func() { readIn, readStatFile = oldIn, oldFile })
	next := func(pid int) (scriptedRead, bool) {
		queue, ok := script[pid]
		if !ok || len(queue) == 0 {
			return scriptedRead{}, false
		}
		script[pid] = queue[1:]
		return queue[0], true
	}
	readIn = func(directory *os.File, name string) ([]byte, error) {
		pid, _ := strconv.Atoi(filepath.Base(directory.Name()))
		if read, ok := next(pid); ok && name == "stat" {
			return []byte(read.data), read.err
		}
		return oldIn(directory, name)
	}
	readStatFile = func(path string) ([]byte, error) {
		pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(path)))
		if read, ok := next(pid); ok {
			return []byte(read.data), read.err
		}
		return oldFile(path)
	}
}

func gone(name string) error {
	return &os.PathError{Op: "open", Path: name, Err: syscall.ENOENT}
}

func twoProcesses(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeProc(t, root, fakeProcess{pid: 1, pgrp: 1, comm: "x", state: "S", start: 1}, fakeProcess{pid: 2, pgrp: 2, comm: "sleep", state: "S", start: 5})
	return root
}

// A record with the shape of a released task is not believed on its own: the kernel is asked again, and only an entry that
// has gone means the task exited.
func TestAReleasedRecordIsReadAgainBeforeItIsBelieved(t *testing.T) {
	observer := Observer{PID: 1, PGID: 1}
	released := scriptedRead{data: releasedRecord}
	for name, tc := range map[string]struct {
		second  scriptedRead
		listed  bool
		start   string
		wantErr error
	}{
		"the entry has gone":              {second: scriptedRead{err: gone("stat")}},
		"the process is reported missing": {second: scriptedRead{err: &os.PathError{Op: "read", Path: "stat", Err: syscall.ESRCH}}},
		"it is the live process":          {second: scriptedRead{data: liveRecord(2, 99)}, listed: true, start: "99"},
		"it is still the released shape":  {second: released, wantErr: ErrInvalid},
		"it is garbage":                   {second: scriptedRead{data: "2 (sleep"}, wantErr: ErrInvalid},
		"it cannot be read":               {second: scriptedRead{err: &os.PathError{Op: "read", Path: "stat", Err: syscall.EACCES}}, wantErr: ErrUnreadable},
	} {
		t.Run("listing, "+name, func(t *testing.T) {
			scripted(t, map[int][]scriptedRead{2: {released, tc.second}})
			table, err := ReadTable(twoProcesses(t), observer)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("want %v, got %v %v", tc.wantErr, table, err)
				}
				return
			}
			process, listed := table[2]
			if err != nil || listed != tc.listed || listed && process.Birth != tc.start {
				t.Fatalf("listed=%v %+v err=%v, want listed=%v start %q", listed, process, err, tc.listed, tc.start)
			}
		})
		t.Run("lookup, "+name, func(t *testing.T) {
			scripted(t, map[int][]scriptedRead{2: {released, tc.second}})
			process, present, err := Lookup(twoProcesses(t), 2)
			switch {
			case tc.wantErr != nil:
				if err == nil {
					t.Fatalf("a record that could not be trusted was found %+v present=%v", process, present)
				}
			case tc.listed:
				if err != nil || !present || process.Birth != tc.start {
					t.Fatalf("the live process was not found: %+v %v %v", process, present, err)
				}
			default:
				if err != nil || present {
					t.Fatalf("an exited process was found: %+v %v %v", process, present, err)
				}
			}
		})
	}
	// ReadStat and the apps listing read the same way.
	scripted(t, map[int][]scriptedRead{2: {released, {err: gone("stat")}}})
	if _, err := ReadStat(twoProcesses(t), 2); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a gone task did not read as exited: %v", err)
	}
	scripted(t, map[int][]scriptedRead{2: {released, {err: gone("stat")}}})
	if apps, err := LinuxApps(twoProcesses(t)); err != nil || len(apps) != 1 {
		t.Errorf("a gone task rejected the apps listing or was listed: %+v %v", apps, err)
	}
	scripted(t, map[int][]scriptedRead{2: {released, {data: liveRecord(2, 99)}}})
	if stat, err := ReadStat(twoProcesses(t), 2); err != nil || stat.StartTicks != 99 {
		t.Errorf("the live process was not read the second time: %+v %v", stat, err)
	}
	// A record that never changes (no reader scripted) is a released shape twice: the listing is rejected.
	root := twoProcesses(t)
	if err := os.WriteFile(filepath.Join(root, "2", "stat"), []byte(releasedRecord), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTable(root, observer); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "pid 2") {
		t.Errorf("a record that stays released did not reject the listing: %v", err)
	}
	// The observer's own record is no exception: gone means no listing shows the caller, and a stuck shape rejects.
	scripted(t, map[int][]scriptedRead{1: {released, {err: gone("stat")}}})
	if _, err := ReadTable(twoProcesses(t), observer); !errors.Is(err, ErrIncomplete) {
		t.Errorf("a gone observer produced a listing: %v", err)
	}
}

// Between EXIT_DEAD and the release the kernel prints state X with the task's real fields; that is a live record, and it
// has to stay present.
func TestATaskInStateXWithRealFieldsStaysPresent(t *testing.T) {
	root := t.TempDir()
	writeProc(t, root, fakeProcess{pid: 1, pgrp: 1, comm: "x", state: "S", start: 1}, fakeProcess{pid: 2, pgrp: 9, ppid: 5, comm: "sleep", state: "X", start: 5})
	table, err := ReadTable(root, Observer{PID: 1, PGID: 1})
	if err != nil || table[2].State != "X" || table[2].PGID != 9 {
		t.Fatalf("a state X record with real fields was left out: %+v %v", table, err)
	}
	if process, present, err := Lookup(root, 2); err != nil || !present || process.PGID != 9 {
		t.Fatalf("a state X record with real fields was not found: %+v %v %v", process, present, err)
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
