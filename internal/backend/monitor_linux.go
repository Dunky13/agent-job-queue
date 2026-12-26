//go:build linux

package backend

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/Dunky13/agent-job-queue/internal/census"
)

// The Linux monitor reads the proc filesystem and statfs; it runs no command.
// Gaps against macOS: there is no per-process physical footprint, so memory is
// the proportional set size from smaps_rollup; memory pressure comes from PSI
// and falls back to MemAvailable on kernels without it; an app is a systemd
// app-*.scope cgroup, so processes outside one (a terminal's children, a
// session started without systemd) have no app, where macOS names each
// process's "responsible" app. Host memory and pressure are the machine's, not a
// container's or cgroup's: inside a container with a memory limit the sampler
// sees the host, so the limit is not a headroom it knows about.

type linuxResourceBackend struct {
	proc, diskPath, machine string
	total, cores            uint64
}

func newPlatformResourceBackend(path string) (ResourceBackend, error) {
	return newLinuxResourceBackend(census.ProcRoot, path)
}

func newLinuxResourceBackend(proc, path string) (*linuxResourceBackend, error) {
	memory, err := readMeminfo(proc)
	if err != nil {
		return nil, err
	}
	_, cores, err := readCPUTicks(proc)
	if err != nil {
		return nil, err
	}
	var name unix.Utsname
	if err := unix.Uname(&name); err != nil {
		return nil, fmt.Errorf("Host resource capacity is invalid")
	}
	machine := strings.TrimRight(string(name.Machine[:]), "\x00")
	hash := sha256.Sum256(bytes.Join([][]byte{[]byte("linux"), []byte(machine), []byte(strconv.FormatUint(memory["MemTotal"], 10)), []byte(strconv.FormatUint(cores, 10))}, []byte{0}))
	return &linuxResourceBackend{proc: proc, diskPath: path, machine: hex.EncodeToString(hash[:])[:24], total: memory["MemTotal"], cores: cores}, nil
}

// readMeminfo returns /proc/meminfo in bytes. The kernel prints kB.
func readMeminfo(proc string) (map[string]uint64, error) {
	data, err := os.ReadFile(filepath.Join(proc, "meminfo"))
	if err != nil {
		return nil, fmt.Errorf("Host memory counters are unavailable")
	}
	values := map[string]uint64{}
	for _, line := range strings.Split(string(data), "\n") {
		name, rest, found := strings.Cut(line, ":")
		fields := strings.Fields(rest)
		if !found || len(fields) == 0 {
			continue
		}
		value, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("Host memory counters are invalid")
		}
		if len(fields) == 2 && fields[1] == "kB" {
			value *= 1024
		}
		values[name] = value
	}
	for _, name := range []string{"MemTotal", "MemAvailable", "SwapTotal", "SwapFree"} {
		if _, present := values[name]; !present {
			return nil, fmt.Errorf("Host memory counters are unavailable")
		}
	}
	if values["MemTotal"] == 0 || values["SwapFree"] > values["SwapTotal"] {
		return nil, fmt.Errorf("Host memory counters are invalid")
	}
	return values, nil
}

// readCPUTicks returns the user, system, idle and nice ticks in the order the
// sampler expects, and the number of CPUs. Guest time is already in user time;
// iowait counts as idle, and steal, irq and softirq as system.
func readCPUTicks(proc string) ([]any, uint64, error) {
	data, err := os.ReadFile(filepath.Join(proc, "stat"))
	if err != nil {
		return nil, 0, fmt.Errorf("Host CPU counters are unavailable")
	}
	var ticks []any
	var cores uint64
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		switch {
		case len(fields) > 0 && fields[0] == "cpu":
			if len(fields) < 9 {
				return nil, 0, fmt.Errorf("Host CPU counters are invalid")
			}
			values := make([]uint64, 8)
			for i := range values {
				if values[i], err = strconv.ParseUint(fields[i+1], 10, 64); err != nil {
					return nil, 0, fmt.Errorf("Host CPU counters are invalid")
				}
			}
			user, nice, system, idle, iowait, irq, softirq, steal := values[0], values[1], values[2], values[3], values[4], values[5], values[6], values[7]
			ticks = []any{user, system + irq + softirq + steal, idle + iowait, nice}
		case len(fields) > 0 && strings.HasPrefix(fields[0], "cpu") && len(fields[0]) > 3:
			cores++
		}
	}
	if ticks == nil || cores == 0 {
		return nil, 0, fmt.Errorf("Host CPU counters are unavailable")
	}
	return ticks, cores, nil
}

func readVMStat(proc string) (swapIn, swapOut uint64, err error) {
	data, err := os.ReadFile(filepath.Join(proc, "vmstat"))
	if err != nil {
		return 0, 0, fmt.Errorf("Host swap counters are unavailable")
	}
	found := 0
	for _, line := range strings.Split(string(data), "\n") {
		name, value, _ := strings.Cut(line, " ")
		switch name {
		case "pswpin", "pswpout":
			n, parseErr := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
			if parseErr != nil {
				return 0, 0, fmt.Errorf("Host swap counters are invalid")
			}
			found++
			if name == "pswpin" {
				swapIn = n
			} else {
				swapOut = n
			}
		}
	}
	if found != 2 {
		return 0, 0, fmt.Errorf("Host swap counters are unavailable")
	}
	return swapIn, swapOut, nil
}

var pressureLine = regexp.MustCompile(`^(some|full) avg10=([0-9.]+) `)

// memoryPressureLevel maps PSI's ten second averages: critical when tasks lose
// 15% of the time or more with every task stalled ("full"), or 40% with any
// task stalled ("some"); warning from 10% of "some". Without PSI it uses the
// available memory: critical below 5% of the total, warning below 10%.
func memoryPressureLevel(proc string, available, total uint64) (string, error) {
	data, err := os.ReadFile(filepath.Join(proc, "pressure", "memory"))
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.EOPNOTSUPP) {
		// A kernel without PSI, or booted with psi=0, has no file or refuses the read.
		switch {
		case available*20 < total:
			return "critical", nil
		case available*10 < total:
			return "warning", nil
		}
		return "normal", nil
	}
	if err != nil {
		return "", fmt.Errorf("Host memory pressure is unavailable")
	}
	var some, full float64
	seen := 0
	for _, line := range strings.Split(string(data), "\n") {
		match := pressureLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		value, err := strconv.ParseFloat(match[2], 64)
		if err != nil {
			return "", fmt.Errorf("Host memory pressure is unavailable")
		}
		seen++
		if match[1] == "some" {
			some = value
		} else {
			full = value
		}
	}
	if seen != 2 {
		return "", fmt.Errorf("Host memory pressure is unavailable")
	}
	switch {
	case full >= 15 || some >= 40:
		return "critical", nil
	case some >= 10:
		return "warning", nil
	}
	return "normal", nil
}

func (b *linuxResourceBackend) HostCounters() (Object, error) {
	memory, err := readMeminfo(b.proc)
	if err != nil {
		return nil, err
	}
	ticks, _, err := readCPUTicks(b.proc)
	if err != nil {
		return nil, err
	}
	swapIn, swapOut, err := readVMStat(b.proc)
	if err != nil {
		return nil, err
	}
	pageSize := uint64(os.Getpagesize())
	level, err := memoryPressureLevel(b.proc, memory["MemAvailable"], memory["MemTotal"])
	if err != nil {
		return nil, err
	}
	var disk unix.Statfs_t
	if err := unix.Statfs(b.diskPath, &disk); err != nil {
		return nil, fmt.Errorf("Available disk capacity is unavailable")
	}
	return Object{"totalMemoryBytes": b.total, "availableMemoryBytes": min(b.total, memory["MemAvailable"]), "cpuCores": b.cores, "cpuTicks": ticks, "memoryPressure": level, "swapUsedBytes": memory["SwapTotal"] - memory["SwapFree"], "swapInBytes": swapIn * pageSize, "swapOutBytes": swapOut * pageSize, "diskFreeBytes": uint64(disk.Bavail) * uint64(disk.Bsize), "machine": b.machine}, nil
}

func (b *linuxResourceBackend) Members(pgid int) ([]Object, error) {
	return resourceProcessListing(pgid)
}

func (b *linuxResourceBackend) Listing() (func(pgid int) []Object, error) {
	return resourceProcessTable()
}

// Process reports start as the start time plus one: the kernel allows a start
// time of 0 (some container kernels report it for early processes), and the
// sampler reads 0 as "unknown".
func (b *linuxResourceBackend) Process(pid, pgid int) (Object, error) {
	before, err := census.ReadStat(b.proc, pid)
	if errors.Is(err, os.ErrNotExist) || err == nil && census.IsZombie(before.State) {
		return nil, errResourceProcessExited
	}
	if err != nil || before.PGID != pgid {
		return nil, fmt.Errorf("A process resource identity is unavailable")
	}
	directory := filepath.Join(b.proc, strconv.Itoa(pid))
	memory, memoryErr := proportionalSetSize(directory)
	read, write, ioErr := processIO(directory)
	after, err := census.ReadStat(b.proc, pid)
	if errors.Is(err, os.ErrNotExist) || err == nil && census.IsZombie(after.State) {
		return nil, errResourceProcessExited
	}
	if err != nil || after.PGID != pgid || after.StartTicks != before.StartTicks {
		return nil, fmt.Errorf("A process resource identity changed")
	}
	if memoryErr != nil || ioErr != nil {
		return nil, fmt.Errorf("A process resource counter is unavailable")
	}
	return Object{"start": after.StartTicks + 1, "memoryBytes": memory, "cpuNanoseconds": (after.UserTicks + after.SystemTicks) * (1e9 / census.ClockTicks), "readBytes": read, "writeBytes": write}, nil
}

// proportionalSetSize is smaps_rollup's Pss: shared pages count in proportion,
// so a group's members add up to what the group uses.
func proportionalSetSize(directory string) (uint64, error) {
	data, err := os.ReadFile(filepath.Join(directory, "smaps_rollup"))
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if rest, found := strings.CutPrefix(line, "Pss:"); found {
			fields := strings.Fields(rest)
			if len(fields) != 2 || fields[1] != "kB" {
				break
			}
			value, err := strconv.ParseUint(fields[0], 10, 64)
			return value * 1024, err
		}
	}
	return 0, errors.New("smaps_rollup has no Pss")
}

// processIO reads the bytes the process caused the storage layer to read and
// write. A kernel without task I/O accounting has no file, which counts as zero.
func processIO(directory string) (read, write uint64, err error) {
	data, err := os.ReadFile(filepath.Join(directory, "io"))
	if errors.Is(err, os.ErrNotExist) {
		if _, statErr := os.Stat(directory); statErr != nil {
			return 0, 0, statErr
		}
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	found := 0
	for _, line := range strings.Split(string(data), "\n") {
		name, value, _ := strings.Cut(line, ": ")
		n, parseErr := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
		switch {
		case name == "read_bytes" && parseErr == nil:
			read, found = n, found+1
		case name == "write_bytes" && parseErr == nil:
			write, found = n, found+1
		}
	}
	if found != 2 {
		return 0, 0, errors.New("io has no byte counters")
	}
	return read, write, nil
}

// processFootprint is the proportional set size, which counts shared memory in
// proportion where resident size would count it for every process.
func processFootprint(pid int) (int64, bool) {
	bytes, err := proportionalSetSize(filepath.Join(census.ProcRoot, strconv.Itoa(pid)))
	return int64(bytes), err == nil
}

// processPath is the kernel's path to a process's executable, or "".
func processPath(pid int) string {
	exe, err := os.Readlink(filepath.Join(census.ProcRoot, strconv.Itoa(pid), "exe"))
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(exe, " (deleted)")
}

// responsiblePID has no Linux counterpart; processApp attributes by cgroup instead.
func responsiblePID(int) int { return 0 }

// processApp names the desktop app whose systemd scope or service holds the
// process, or "".
func processApp(pid int) string {
	data, err := os.ReadFile(filepath.Join(census.ProcRoot, strconv.Itoa(pid), "cgroup"))
	if err != nil {
		return ""
	}
	return appFromCgroup(string(data))
}

var (
	appUnit     = regexp.MustCompile(`^app-(.+)\.(?:scope|service)$`)
	appLauncher = regexp.MustCompile(`^(?:gnome|kde|flatpak|snap|dbus|systemd|xdg)-`)
	appInstance = regexp.MustCompile(`(?:@[^-]*)?(?:-[0-9]+)?$`)
	unitEscape  = regexp.MustCompile(`\\x([0-9a-f]{2})`)
)

// appFromCgroup reads a cgroup v2 file for an app-<launcher>-<name>-<id>.scope
// (or .service) unit, which GNOME, KDE and other systemd desktops start per app.
func appFromCgroup(cgroup string) string {
	for _, line := range strings.Split(cgroup, "\n") {
		path, found := strings.CutPrefix(line, "0::")
		if !found {
			continue
		}
		// The innermost app unit is the app; an app's own scopes nest below it.
		var name string
		for _, part := range strings.Split(path, "/") {
			if match := appUnit.FindStringSubmatch(part); match != nil {
				name = match[1]
			}
		}
		if name == "" {
			continue
		}
		name = unitEscape.ReplaceAllStringFunc(name, func(escaped string) string {
			value, _ := strconv.ParseUint(escaped[2:], 16, 8)
			return string(rune(value))
		})
		name = appInstance.ReplaceAllString(name, "")
		name = appLauncher.ReplaceAllString(name, "")
		if name != "" && !strings.ContainsAny(name, "/\x00") {
			return name
		}
	}
	return ""
}
