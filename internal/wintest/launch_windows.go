//go:build windows

package wintest

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Child is a process started under a restricted token: its stdin and stdout are pipes the test holds.
type Child struct {
	Pid     int
	Process windows.Handle
	Stdin   *os.File
	Stdout  *os.File
}

// Start runs exe with args and env as a standard user: the child's primary token is a restricted version of
// the caller's own, with the Administrators group deny-only and every privilege but the bypass of traverse
// checking removed. Microsoft documents that CreateProcessAsUser needs no extra privilege for a restricted version
// of the caller's own primary token, so this works on an elevated hosted runner. Unlike Impersonate, the whole
// child is restricted, so it can assign itself to a Job Object and start workers as a standard user would.
// A refusal by Windows is returned with its exact error, never skipped.
func Start(exe string, args, env []string, creationFlags uint32) (*Child, error) {
	var process windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ASSIGN_PRIMARY, &process); err != nil {
		return nil, fmt.Errorf("OpenProcessToken: %w", err)
	}
	defer process.Close()
	token, err := restrictedFrom(process)
	if err != nil {
		return nil, fmt.Errorf("CreateRestrictedToken: %w", err)
	}
	defer token.Close()

	inheritable := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}
	var inRead, inWrite, outRead, outWrite windows.Handle
	if err = windows.CreatePipe(&inRead, &inWrite, &inheritable, 0); err != nil {
		return nil, err
	}
	if err = windows.CreatePipe(&outRead, &outWrite, &inheritable, 0); err != nil {
		return nil, err
	}
	// The test's ends must not leak into the child.
	_ = windows.SetHandleInformation(inWrite, windows.HANDLE_FLAG_INHERIT, 0)
	_ = windows.SetHandleInformation(outRead, windows.HANDLE_FLAG_INHERIT, 0)

	application, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return nil, err
	}
	commandLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{exe}, args...)))
	if err != nil {
		return nil, err
	}
	block, err := environmentBlock(env)
	if err != nil {
		return nil, err
	}
	startup := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{})), Flags: windows.STARTF_USESTDHANDLES | windows.STARTF_USESHOWWINDOW, ShowWindow: windows.SW_HIDE, StdInput: inRead, StdOutput: outWrite, StdErr: outWrite}
	var info windows.ProcessInformation
	err = windows.CreateProcessAsUser(token, application, commandLine, nil, nil, true, creationFlags|windows.CREATE_UNICODE_ENVIRONMENT, &block[0], nil, &startup, &info)
	_ = windows.CloseHandle(inRead)
	_ = windows.CloseHandle(outWrite)
	if err != nil {
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		return nil, fmt.Errorf("CreateProcessAsUser refused the restricted token: %w", err)
	}
	_ = windows.CloseHandle(info.Thread)
	return &Child{
		Pid:     int(info.ProcessId),
		Process: info.Process,
		Stdin:   os.NewFile(uintptr(inWrite), "stdin"),
		Stdout:  os.NewFile(uintptr(outRead), "stdout"),
	}, nil
}

// Kill ends the child and lets go of it.
func (c *Child) Kill() {
	_ = windows.TerminateProcess(c.Process, 1)
	c.Close()
}

// Close releases the child's handles without ending it.
func (c *Child) Close() {
	_ = c.Stdin.Close()
	_ = c.Stdout.Close()
	_ = windows.CloseHandle(c.Process)
}

func environmentBlock(env []string) ([]uint16, error) {
	var block []uint16
	for _, entry := range env {
		encoded, err := windows.UTF16FromString(entry)
		if err != nil {
			return nil, errors.New("an environment entry has a NUL")
		}
		block = append(block, encoded...)
	}
	return append(block, 0), nil
}
