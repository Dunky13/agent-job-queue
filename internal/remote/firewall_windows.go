//go:build windows

package remote

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// platformFirewall adds the rule with the system's own netsh and nothing of ours running elevated:
// the prompt names netsh with fixed arguments, so no user-writable file ever runs with
// administrator rights. A user who is already an elevated administrator gets no prompt.
func platformFirewall(p remotePaths) firewallControl {
	if p.testing {
		return nil
	}
	return recordedRules(p, &rules{query: netshQuery, elevated: netshElevated})
}

func netshPath() (string, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	return filepath.Join(system, "netsh.exe"), nil
}

// netshQuery reports whether netsh exited with success; the output is localized and never read.
func netshQuery(arguments []string) (bool, error) {
	netsh, err := netshPath()
	if err != nil {
		return false, err
	}
	err = exec.Command(netsh, arguments...).Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return false, nil
	}
	return err == nil, err
}

func netshElevated(arguments []string) error {
	netsh, err := netshPath()
	if err != nil {
		return err
	}
	if windows.GetCurrentProcessToken().IsElevated() {
		if err := exec.Command(netsh, arguments...).Run(); err != nil {
			return fmt.Errorf("netsh failed: %w", err)
		}
		return nil
	}
	return runAs(netsh, windows.ComposeCommandLine(arguments))
}

type shellExecuteInfo struct {
	size       uint32
	mask       uint32
	window     windows.Handle
	verb       *uint16
	file       *uint16
	parameters *uint16
	directory  *uint16
	show       int32
	instance   windows.Handle
	idList     uintptr
	class      *uint16
	classKey   windows.Handle
	hotKey     uint32
	icon       windows.Handle
	process    windows.Handle
}

const seeMaskNoCloseProcess = 0x40

var shellExecuteEx = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

// runAs shows the one UAC prompt and waits for the elevated program to finish.
func runAs(program, parameters string) error {
	verb, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	file, err := windows.UTF16PtrFromString(program)
	if err != nil {
		return err
	}
	arguments, err := windows.UTF16PtrFromString(parameters)
	if err != nil {
		return err
	}
	info := shellExecuteInfo{mask: seeMaskNoCloseProcess, verb: verb, file: file, parameters: arguments, show: windows.SW_HIDE}
	info.size = uint32(unsafe.Sizeof(info))
	if r, _, callErr := shellExecuteEx.Call(uintptr(unsafe.Pointer(&info))); r == 0 {
		if errors.Is(callErr, windows.ERROR_CANCELLED) {
			return errFirewallDeclined
		}
		return fmt.Errorf("Cannot ask for administrator rights: %w", callErr)
	}
	defer windows.CloseHandle(info.process)
	if event, err := windows.WaitForSingleObject(info.process, windows.INFINITE); err != nil || event != windows.WAIT_OBJECT_0 {
		return errors.New("Waiting for the firewall change failed")
	}
	var code uint32
	if err := windows.GetExitCodeProcess(info.process, &code); err != nil || code != 0 {
		return fmt.Errorf("The firewall change failed with exit code %d", code)
	}
	return nil
}
