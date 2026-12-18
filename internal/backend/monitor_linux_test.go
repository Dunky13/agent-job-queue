//go:build linux

package backend

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

func TestLinuxMonitorReadsTheRealProc(t *testing.T) {
	backend, err := newPlatformResourceBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host, err := backend.HostCounters()
	if err != nil {
		t.Fatal(err)
	}
	total, _ := metricUint(host["totalMemoryBytes"])
	available, _ := metricUint(host["availableMemoryBytes"])
	cores, _ := metricUint(host["cpuCores"])
	free, _ := metricUint(host["diskFreeBytes"])
	if total == 0 || available == 0 || available > total || cores == 0 || free == 0 || len(list(host["cpuTicks"])) != 4 || text(host["machine"]) == "" {
		t.Fatalf("implausible host counters: %v", host)
	}
	if level := text(host["memoryPressure"]); level != "normal" && level != "warning" && level != "critical" {
		t.Fatalf("pressure %q", level)
	}
	pgid := syscall.Getpgrp()
	process, err := backend.Process(os.Getpid(), pgid)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"start", "memoryBytes", "cpuNanoseconds", "readBytes", "writeBytes"} {
		if _, ok := metricUint(process[key]); !ok {
			t.Fatalf("%s is not a counter: %v", key, process)
		}
	}
	if memory, _ := metricUint(process["memoryBytes"]); memory == 0 {
		t.Fatalf("no memory for this process: %v", process)
	}
	if _, err := backend.Process(os.Getpid(), pgid+1); err == nil {
		t.Fatal("a process in another group was sampled as a member")
	}
	if _, err := backend.Process(1<<30, pgid); err != errResourceProcessExited {
		t.Fatalf("an exited process: %v", err)
	}
	members, err := backend.Members(pgid)
	if err != nil || len(members) == 0 {
		t.Fatalf("members: %v %v", members, err)
	}
}

func TestLinuxSamplerCompletesAGroupSample(t *testing.T) {
	// A child in its own group, so the group is never the test's (which is 1 in a container).
	child := exec.Command("sleep", "30")
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	pgid := child.Process.Pid
	sampler := NewResourceSampler(t.TempDir(), nil)
	for range 2 {
		if _, err := sampler.Host(); err != nil {
			t.Fatal(err)
		}
	}
	members, err := resourceProcessListing(pgid)
	if err != nil || len(members) != 1 {
		t.Fatalf("members: %v %v", members, err)
	}
	sample, err := sampler.Group(pgid, members)
	if err != nil {
		t.Fatal(err)
	}
	if count, _ := metricUint(sample["processCount"]); count != 1 {
		t.Fatalf("sample: %v", sample)
	}
}

func writeProcFile(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryPressureLevels(t *testing.T) {
	psi := func(some, full string) string {
		return "some avg10=" + some + " avg60=0.00 avg300=0.00 total=1\nfull avg10=" + full + " avg60=0.00 avg300=0.00 total=1\n"
	}
	for name, test := range map[string]struct{ some, full, want string }{
		"calm": {"0.00", "0.00", "normal"}, "stalled sometimes": {"12.50", "0.00", "warning"}, "stalled often": {"45.00", "1.00", "critical"}, "everything stalled": {"20.00", "16.00", "critical"},
	} {
		root := t.TempDir()
		writeProcFile(t, root, "pressure/memory", psi(test.some, test.full))
		if got, err := memoryPressureLevel(root, 1<<30, 1<<30); err != nil || got != test.want {
			t.Errorf("%s: %q %v, want %q", name, got, err, test.want)
		}
	}
	root := t.TempDir()
	for name, test := range map[string]struct {
		available uint64
		want      string
	}{"plenty": {50, "normal"}, "low": {8, "warning"}, "exhausted": {4, "critical"}} {
		if got, err := memoryPressureLevel(root, test.available, 100); err != nil || got != test.want {
			t.Errorf("without PSI, %s: %q %v, want %q", name, got, err, test.want)
		}
	}
	writeProcFile(t, root, "pressure/memory", "garbage\n")
	if _, err := memoryPressureLevel(root, 1, 1); err == nil {
		t.Error("unreadable PSI was accepted")
	}
}

func TestHostCountersParseFixtureProc(t *testing.T) {
	root := t.TempDir()
	writeProcFile(t, root, "meminfo", "MemTotal: 1000 kB\nMemAvailable: 400 kB\nSwapTotal: 200 kB\nSwapFree: 150 kB\n")
	writeProcFile(t, root, "stat", "cpu 10 2 3 100 20 1 1 4 0 0\ncpu0 5 1 1 50 10 0 0 2 0 0\ncpu1 5 1 2 50 10 1 1 2 0 0\nintr 1\n")
	writeProcFile(t, root, "vmstat", "nr_free_pages 1\npswpin 7\npswpout 9\n")
	backend, err := newLinuxResourceBackend(root, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host, err := backend.HostCounters()
	if err != nil {
		t.Fatal(err)
	}
	ticks := list(host["cpuTicks"])
	want := []uint64{10, 3 + 1 + 1 + 4, 100 + 20, 2}
	for i, tick := range ticks {
		if got, _ := metricUint(tick); got != want[i] {
			t.Errorf("tick %d = %d, want %d", i, got, want[i])
		}
	}
	for key, want := range map[string]uint64{"totalMemoryBytes": 1000 * 1024, "availableMemoryBytes": 400 * 1024, "swapUsedBytes": 50 * 1024, "cpuCores": 2, "swapInBytes": 7 * uint64(os.Getpagesize()), "swapOutBytes": 9 * uint64(os.Getpagesize())} {
		if got, _ := metricUint(host[key]); got != want {
			t.Errorf("%s = %d, want %d", key, got, want)
		}
	}
	writeProcFile(t, root, "meminfo", "MemTotal: 1000 kB\n")
	if _, err := backend.HostCounters(); err == nil {
		t.Error("an incomplete meminfo was accepted")
	}
}

func TestAppFromCgroup(t *testing.T) {
	for cgroup, want := range map[string]string{
		"0::/user.slice/user-1000.slice/user@1000.service/app.slice/app-gnome-firefox-4242.scope\n":             "firefox",
		"0::/user.slice/user-1000.slice/user@1000.service/app.slice/app-flatpak-org.mozilla.firefox-77.scope\n": "org.mozilla.firefox",
		"0::/user.slice/user-1000.slice/user@1000.service/app.slice/app-org.gnome.Nautilus@autostart.service\n": "org.gnome.Nautilus",
		"0::/user.slice/user-1000.slice/user@1000.service/app.slice/app-gnome-my\\x2dapp-9.scope\n":             "my-app",
		"0::/user.slice/user-1000.slice/user@1000.service/app.slice/app-gnome-a-1.scope/app-gnome-b-2.scope\n":  "b",
		"0::/user.slice/user-1000.slice/session-3.scope\n":                                                      "",
		"0::/user.slice/user-1000.slice/user@1000.service/app.slice/app-gnome-vte\\x2dspawn-ab.scope\n":         "vte-spawn-ab",
		"12:memory:/legacy/app-gnome-x-1.scope\n":                                                               "",
		"": "",
	} {
		if got := appFromCgroup(cgroup); got != want {
			t.Errorf("%q -> %q, want %q", cgroup, got, want)
		}
	}
}
