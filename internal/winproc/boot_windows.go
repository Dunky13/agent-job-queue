//go:build windows

package winproc

import (
	"crypto/sha256"
	"fmt"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// systemProcess is the System process, which starts at boot.
const systemProcess = 4

// BootIdentity is a UUID that changes on every boot and on nothing else: the System process's creation
// time with the machine GUID, so two machines never share one. A creation time is stored when the process
// starts, so setting the clock afterwards does not change it; the kernel's boot time and the tick count both
// move with the clock or with sleep, and would wedge shared slots and scheduler status if it changed mid-boot.
func BootIdentity() (string, error) {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, systemProcess)
	if err != nil {
		return "", fmt.Errorf("cannot read the boot time: %w", err)
	}
	defer windows.CloseHandle(process)
	var created, exited, kernel, user windows.Filetime
	if err = windows.GetProcessTimes(process, &created, &exited, &kernel, &user); err != nil {
		return "", fmt.Errorf("cannot read the boot time: %w", err)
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
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s", created.Nanoseconds(), machine)))
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16]), nil
}
