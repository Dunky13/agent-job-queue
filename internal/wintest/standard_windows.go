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
		restricted.Close()
		// A thread that still impersonates must never serve another goroutine: if the revert fails, it stays
		// locked, and Go destroys it when this goroutine ends.
		if windows.SetThreadToken(nil, 0) == nil {
			runtime.UnlockOSThread()
		}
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
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &process); err != nil {
		return 0, err
	}
	defer process.Close()
	var impersonation windows.Token
	if err := windows.DuplicateTokenEx(process, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenImpersonation, &impersonation); err != nil {
		return 0, err
	}
	defer impersonation.Close()
	return restrictedFrom(impersonation)
}

// restrictedFrom is a restricted copy of token: Administrators deny-only, every privilege but the bypass of
// traverse checking removed. A primary token gives a primary token, an impersonation token an impersonation token.
func restrictedFrom(token windows.Token) (windows.Token, error) {
	administrators, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return 0, err
	}
	deny := windows.SIDAndAttributes{Sid: administrators}
	var restricted windows.Token
	if r, _, err := procCreateRestrictedToken.Call(uintptr(token), disableMaxPrivilege, 1, uintptr(unsafe.Pointer(&deny)), 0, 0, 0, 0, uintptr(unsafe.Pointer(&restricted))); r == 0 {
		return 0, err
	}
	// An elevated token's default DACL names Administrators and SYSTEM, not the user, so with Administrators deny-only
	// the restricted user could not open its own processes. A standard user's default DACL names the user.
	if err = setDefaultDACL(restricted); err != nil {
		restricted.Close()
		return 0, err
	}
	// A normal non-elevated session runs at Medium integrity, so the restricted token does too.
	medium, err := windows.StringToSid("S-1-16-8192")
	if err != nil {
		restricted.Close()
		return 0, err
	}
	label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: medium, Attributes: windows.SE_GROUP_INTEGRITY}}
	if err = windows.SetTokenInformation(restricted, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), uint32(unsafe.Sizeof(label))+windows.GetLengthSid(medium)); err != nil {
		restricted.Close()
		return 0, fmt.Errorf("lowering the integrity level: %w", err)
	}
	return restricted, nil
}

func setDefaultDACL(token windows.Token) error {
	var size uint32
	_ = windows.GetTokenInformation(token, windows.TokenUser, nil, 0, &size)
	buffer := make([]byte, size)
	if err := windows.GetTokenInformation(token, windows.TokenUser, &buffer[0], size, &size); err != nil {
		return err
	}
	user := (*windows.Tokenuser)(unsafe.Pointer(&buffer[0])).User.Sid
	descriptor, err := windows.SecurityDescriptorFromString("D:(A;;GA;;;" + user.String() + ")(A;;GA;;;SY)")
	if err != nil {
		return err
	}
	acl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	dacl := struct{ DefaultDacl *windows.ACL }{acl}
	return windows.SetTokenInformation(token, windows.TokenDefaultDacl, (*byte)(unsafe.Pointer(&dacl)), uint32(unsafe.Sizeof(dacl)))
}

// assertStandard fails if the thread's token still has administrator rights, so a helper that silently
// stopped restricting cannot make a test pass for the wrong reason.
func assertStandard() error {
	var token windows.Token
	if err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &token); err != nil {
		return fmt.Errorf("the thread is not impersonating: %w", err)
	}
	defer token.Close()
	return checkStandard(token)
}

// CheckProcessIsStandard fails if the calling process could still act as an administrator, which a child started
// with Start checks first thing so a launcher that stopped restricting cannot make its tests pass for the wrong reason.
func CheckProcessIsStandard() error {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()
	return checkStandard(token)
}

func checkStandard(token windows.Token) error {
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
	if err = checkMedium(token); err != nil {
		return err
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
		var name [128]uint16
		length := uint32(len(name))
		_, _, _ = procLookupPrivilegeName.Call(0, uintptr(unsafe.Pointer(&privilege.Luid)), uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&length)))
		// Present counts, enabled or not: a disabled privilege can be switched on.
		if windows.UTF16ToString(name[:]) != "SeChangeNotifyPrivilege" {
			return fmt.Errorf("the restricted token still holds %s", windows.UTF16ToString(name[:]))
		}
	}
	return nil
}

// checkMedium fails if the token's integrity level is above Medium (0x2000).
func checkMedium(token windows.Token) error {
	var size uint32
	_ = windows.GetTokenInformation(token, windows.TokenIntegrityLevel, nil, 0, &size)
	buffer := make([]byte, size)
	if err := windows.GetTokenInformation(token, windows.TokenIntegrityLevel, &buffer[0], size, &size); err != nil {
		return err
	}
	label := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&buffer[0]))
	if level := label.Label.Sid.SubAuthority(uint32(label.Label.Sid.SubAuthorityCount() - 1)); level > 0x2000 {
		return fmt.Errorf("the restricted token runs at integrity 0x%x, above Medium", level)
	}
	return nil
}
