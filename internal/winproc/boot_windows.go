//go:build windows

package winproc

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// systemProcess is the System process, which starts at boot.
const systemProcess = 4

// BootTime is when the System process was created. It is read from the process table, which needs no handle
// to the System process: a standard user cannot open that process, so a handle would fail the whole queue.
// A creation time is stored when the process starts, so setting the clock afterwards does not change it.
func BootTime() (time.Time, error) {
	bootTime.Lock()
	defer bootTime.Unlock()
	if bootTime.known {
		return bootTime.at, nil
	}
	at, err := readBootTime()
	if err == nil {
		bootTime.at, bootTime.known = at, true
	}
	return at, err
}

// bootTime caches a successful read: the boot time cannot change while the process runs, and each read
// takes a snapshot of the whole process table.
var bootTime struct {
	sync.Mutex
	at    time.Time
	known bool
}

func readBootTime() (time.Time, error) {
	size := uint32(1 << 20)
	for {
		buffer := make([]byte, size)
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&buffer[0]), size, &size)
		if errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) {
			size += 1 << 16
			continue
		}
		if err != nil {
			return time.Time{}, fmt.Errorf("cannot read the process table: %w", err)
		}
		for offset := uintptr(0); ; {
			entry := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Pointer(&buffer[offset]))
			if entry.UniqueProcessID == systemProcess {
				return time.Unix(0, (entry.CreateTime-windowsToUnixEpoch)*100).UTC(), nil
			}
			if entry.NextEntryOffset == 0 {
				return time.Time{}, errors.New("the System process is not in the process table")
			}
			offset += uintptr(entry.NextEntryOffset)
		}
	}
}

// windowsToUnixEpoch is the number of 100 ns ticks between 1601-01-01 and 1970-01-01.
const windowsToUnixEpoch = 116444736000000000

// BootIdentity is a UUID that changes on every boot and on nothing else: the System process's creation
// time with the machine GUID, so two machines never share one. The kernel's boot time and the tick count
// move with the clock or with sleep, and a change mid-boot would wedge shared slots and scheduler status.
// Like the Linux boot id it survives sleep and hibernation, and so Fast Startup, which keeps the kernel
// session: the processes of the previous session are gone either way, which the identity checks see. A machine
// whose clock starts at the same value every boot (no battery clock) can repeat it, as a cloned image can.
func BootIdentity() (string, error) {
	booted, err := BootTime()
	if err != nil {
		return "", err
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Cryptography`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return "", err
	}
	defer key.Close()
	machine, _, err := key.GetStringValue("MachineGuid")
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s", booted.UnixNano(), machine)))
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16]), nil
}
