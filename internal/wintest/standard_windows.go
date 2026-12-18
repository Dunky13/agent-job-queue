//go:build windows

package wintest

import (
	"errors"
	"fmt"
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	advapi32                  = windows.NewLazySystemDLL("advapi32.dll")
	procCreateRestrictedToken = advapi32.NewProc("CreateRestrictedToken")
	procLookupPrivilegeName   = advapi32.NewProc("LookupPrivilegeNameW")
)

const disableMaxPrivilege = 0x1

// Impersonate makes the calling OS thread act as a standard user until restore is called: the token is a
// restricted copy of the process's, with the Administrators group deny-only and every privilege except the
// bypass of traverse checking removed. Access checks made by calls on this thread (OpenProcess, OpenJobObject,
// registry reads) then see what a non-elevated user sees. Process creation uses the process token, not this
// one, and goroutines run on other threads, so the caller makes its calls directly on this goroutine.
func Impersonate() (restore func(), err error) {
	runtime.LockOSThread()
	restricted, err := restrictedToken()
	if err != nil {
		runtime.UnlockOSThread()
		return nil, err
	}
	restore = func() {
		_ = windows.SetThreadToken(nil, 0)
		restricted.Close()
		runtime.UnlockOSThread()
	}
	if err = windows.SetThreadToken(nil, restricted); err != nil {
		restore()
		return nil, err
	}
	if err = assertStandard(); err != nil {
		restore()
		return nil, err
	}
	return restore, nil
}

// AsStandardUser runs fn under Impersonate and fails the test if the impersonation cannot be set up.
func AsStandardUser(t *testing.T, fn func()) {
	t.Helper()
	restore, err := Impersonate()
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	fn()
}

func restrictedToken() (windows.Token, error) {
	var process windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY, &process); err != nil {
		return 0, err
	}
	defer process.Close()
	var impersonation windows.Token
	if err := windows.DuplicateTokenEx(process, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenImpersonation, &impersonation); err != nil {
		return 0, err
	}
	defer impersonation.Close()
	administrators, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return 0, err
	}
	deny := windows.SIDAndAttributes{Sid: administrators}
	var restricted windows.Token
	if r, _, err := procCreateRestrictedToken.Call(uintptr(impersonation), disableMaxPrivilege, 1, uintptr(unsafe.Pointer(&deny)), 0, 0, 0, 0, uintptr(unsafe.Pointer(&restricted))); r == 0 {
		return 0, err
	}
	return restricted, nil
}

// assertStandard fails if the thread's token still has administrator rights, so a helper that silently
// stopped restricting cannot make a test pass for the wrong reason.
func assertStandard() error {
	var token windows.Token
	if err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &token); err != nil {
		return fmt.Errorf("the thread is not impersonating: %w", err)
	}
	defer token.Close()
	groups, err := token.GetTokenGroups()
	if err != nil {
		return err
	}
	administrators, _ := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	for _, group := range groups.AllGroups() {
		if windows.EqualSid(group.Sid, administrators) && group.Attributes&windows.SE_GROUP_ENABLED != 0 && group.Attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY == 0 {
			return errors.New("the restricted token can still act as an administrator")
		}
	}
	var size uint32
	_ = windows.GetTokenInformation(token, windows.TokenPrivileges, nil, 0, &size)
	buffer := make([]byte, size)
	if err = windows.GetTokenInformation(token, windows.TokenPrivileges, &buffer[0], size, &size); err != nil {
		return err
	}
	// TOKEN_PRIVILEGES: a count, then that many LUID_AND_ATTRIBUTES entries.
	count := *(*uint32)(unsafe.Pointer(&buffer[0]))
	for _, privilege := range unsafe.Slice((*windows.LUIDAndAttributes)(unsafe.Pointer(&buffer[4])), count) {
		if privilege.Attributes&windows.SE_PRIVILEGE_ENABLED == 0 {
			continue
		}
		var name [128]uint16
		length := uint32(len(name))
		_, _, _ = procLookupPrivilegeName.Call(0, uintptr(unsafe.Pointer(&privilege.Luid)), uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&length)))
		if windows.UTF16ToString(name[:]) != "SeChangeNotifyPrivilege" {
			return fmt.Errorf("the restricted token still holds %s", windows.UTF16ToString(name[:]))
		}
	}
	return nil
}
