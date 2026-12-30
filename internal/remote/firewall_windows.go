//go:build windows

package remote

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/Dunky13/agent-job-queue/internal/appservices"
	"golang.org/x/sys/windows"
)

// platformFirewall manages the rule with the system's own PowerShell and nothing of ours running
// elevated: the prompt names powershell.exe with an encoded script of fixed text, so no
// user-writable file ever runs with administrator rights. An already elevated administrator gets
// no prompt. The owner window for the prompt is the app's, which WP10 passes; 0 is none.
func platformFirewall(ctx context.Context, p remotePaths) firewallControl {
	if p.testing {
		return nil
	}
	return newWindowsRules(ctx, firewallRuleID, 0)
}

func newWindowsRules(ctx context.Context, id string, owner windows.Handle) *rules {
	// A read that follows a prompt is outside the caller's deadline, which the prompt may have used up.
	var prompted atomic.Bool
	return &rules{
		id: id,
		read: func(script string) ([]byte, error) {
			if prompted.Load() {
				return powershellOutput(context.WithoutCancel(ctx), script)
			}
			return powershellOutput(ctx, script)
		},
		write: func(script string) error {
			defer prompted.Store(true)
			return powershellElevated(ctx, owner, script)
		},
		longPath: func(path string) (string, error) {
			name, err := windows.UTF16PtrFromString(path)
			if err != nil {
				return "", err
			}
			buffer := make([]uint16, windows.MAX_LONG_PATH)
			n, err := windows.GetLongPathName(name, &buffer[0], uint32(len(buffer)))
			if err != nil || n == 0 || int(n) > len(buffer) {
				return "", fmt.Errorf("Cannot resolve the long path of %s: %w", path, err)
			}
			return windows.UTF16ToString(buffer[:n]), nil
		},
	}
}

func powershellArguments(script string) []string {
	units := utf16.Encode([]rune(script))
	raw := make([]byte, 0, 2*len(units))
	for _, unit := range units {
		raw = append(raw, byte(unit), byte(unit>>8))
	}
	return []string{"-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(raw)}
}

func powershellPath() (string, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	return filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"), nil
}

const powershellRestricted = "Windows PowerShell could not manage the firewall (it may be restricted by AppLocker or Constrained Language mode)"

var clixmlError = regexp.MustCompile(`<S S="Error">([^<]*)</S>`)

// powershellCommand runs PowerShell under a copy of this process's token whose default DACL lets
// SYSTEM and administrators use the objects it creates. The service itself sets an owner-only
// default (winsec.PrivateDefaults) that children inherit, and with it the WMI provider host, which
// runs as SYSTEM, cannot open the client's objects: NetSecurity then fails with "Provider load
// failure" and "Access denied".
func powershellCommand(ctx context.Context, program string, arguments []string) (*exec.Cmd, func(), error) {
	var own windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY, &own); err != nil {
		return nil, nil, err
	}
	defer own.Close()
	var duplicate windows.Token
	if err := windows.DuplicateTokenEx(own, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenPrimary, &duplicate); err != nil {
		return nil, nil, err
	}
	user, err := own.GetTokenUser()
	if err != nil {
		duplicate.Close()
		return nil, nil, err
	}
	// Administrators are in the default only for an elevated token, which they already control.
	admins := ""
	if own.IsElevated() {
		admins = "(A;;GA;;;BA)"
	}
	sd, err := windows.SecurityDescriptorFromString("D:(A;;GA;;;SY)" + admins + "(A;;GA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		duplicate.Close()
		return nil, nil, err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		duplicate.Close()
		return nil, nil, err
	}
	// An elevated administrator's own default owner is the Administrators group, which the
	// service replaced with the user; the firewall's configuration provider rejects the user.
	if own.IsElevated() {
		admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
		if err != nil {
			duplicate.Close()
			return nil, nil, err
		}
		owner := struct{ Owner *windows.SID }{admins}
		if err := windows.SetTokenInformation(duplicate, windows.TokenOwner, (*byte)(unsafe.Pointer(&owner)), uint32(unsafe.Sizeof(owner))); err != nil {
			duplicate.Close()
			return nil, nil, err
		}
	}
	defaults := struct{ DefaultDacl *windows.ACL }{dacl}
	err = windows.SetTokenInformation(duplicate, windows.TokenDefaultDacl, (*byte)(unsafe.Pointer(&defaults)), uint32(unsafe.Sizeof(defaults)))
	runtime.KeepAlive(sd)
	if err != nil {
		duplicate.Close()
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, program, arguments...)
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(duplicate)}
	return cmd, func() { duplicate.Close() }, nil
}

// plainStderr is what PowerShell wrote to stderr, with the CLIXML wrapper it uses when it has no
// console reduced to the error text, and bounded.
func plainStderr(text string) string {
	if lines := clixmlError.FindAllStringSubmatch(text, -1); len(lines) > 0 {
		var plain []string
		for _, line := range lines {
			plain = append(plain, line[1])
		}
		text = strings.NewReplacer("_x000D__x000A_", " ", "&lt;", "<", "&gt;", ">", "&amp;", "&", "&apos;", "'", "&quot;", `"`).Replace(strings.Join(plain, ""))
	}
	text = strings.TrimSpace(text)
	if len(text) > 2000 {
		text = text[:2000]
	}
	return text
}

// powershellOutput runs a script without elevation and returns its output; any failure is an
// error, so an unreadable firewall is never mistaken for an empty one. It honours the caller's
// context and has a budget of a minute within it.
func powershellOutput(ctx context.Context, script string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, appservices.FirewallReadTimeout)
	defer cancel()
	program, err := powershellPath()
	if err != nil {
		return nil, err
	}
	cmd, closeToken, err := powershellCommand(ctx, program, powershellArguments(script))
	if err != nil {
		return nil, err
	}
	defer closeToken()
	// The cap is enforced while reading, so a runaway script cannot fill memory first.
	output := &boundedBuffer{limit: 1 << 20}
	cmd.Stdout = output
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if message := describeExit(uint32(exit.ExitCode()), true); message != "" {
				return nil, errors.New(message + ": " + plainStderr(stderr.String()))
			}
			err = fmt.Errorf("%w: %s", err, plainStderr(stderr.String()))
		}
		return nil, fmt.Errorf("%s: %w", powershellRestricted, err)
	}
	return output.Bytes(), nil
}

// describeExit explains an exit code of the scripts' own, or is empty for any other.
func describeExit(code uint32, reading bool) string {
	switch code {
	case exitRestricted:
		return powershellRestricted + ": its language mode is restricted"
	case exitModuleLoad:
		return "Windows PowerShell could not load its NetSecurity module from the system directory"
	case exitCmdlet:
		if reading {
			return "Windows Firewall could not be read"
		}
		return "Windows Firewall refused the change"
	}
	return ""
}

func powershellElevated(ctx context.Context, owner windows.Handle, script string) error {
	// The prompt is the user's time: it must not be cut short by the lifecycle's deadline, and the
	// run after it has a budget of its own.
	ctx = context.WithoutCancel(ctx)
	program, err := powershellPath()
	if err != nil {
		return err
	}
	arguments := powershellArguments(script)
	if windows.GetCurrentProcessToken().IsElevated() {
		ctx, cancel := context.WithTimeout(ctx, appservices.FirewallElevatedTimeout)
		defer cancel()
		cmd, closeToken, err := powershellCommand(ctx, program, arguments)
		if err != nil {
			return err
		}
		defer closeToken()
		var stderr strings.Builder
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				if message := describeExit(uint32(exit.ExitCode()), false); message != "" {
					return errors.New(message + ": " + plainStderr(stderr.String()))
				}
			}
			return fmt.Errorf("%s: %w: %s", powershellRestricted, err, plainStderr(stderr.String()))
		}
		return nil
	}
	return runAs(ctx, owner, program, windows.ComposeCommandLine(arguments))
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

// runAs shows the one UAC prompt, over the owner window when there is one, and waits for the
// elevated program to finish or the context to end.
func runAs(ctx context.Context, owner windows.Handle, program, parameters string) error {
	// ShellExecuteEx wants COM initialized on its thread, and shows the prompt from it.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// S_FALSE (1) means COM was already initialized here, and still needs its CoUninitialize.
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err == nil || errors.Is(err, syscall.Errno(1)) {
		defer windows.CoUninitialize()
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	var text [4]*uint16
	for i, value := range []string{"runas", program, parameters, system} {
		if text[i], err = windows.UTF16PtrFromString(value); err != nil {
			return err
		}
	}
	info := shellExecuteInfo{mask: seeMaskNoCloseProcess, window: owner, verb: text[0], file: text[1], parameters: text[2], directory: text[3], show: windows.SW_HIDE}
	info.size = uint32(unsafe.Sizeof(info))
	if r, _, callErr := shellExecuteEx.Call(uintptr(unsafe.Pointer(&info))); r == 0 {
		if errors.Is(callErr, windows.ERROR_CANCELLED) {
			return errFirewallDeclined
		}
		if errors.Is(callErr, windows.ERROR_ACCESS_DENIED) {
			return fmt.Errorf("Cannot ask for administrator rights (%s): %w", powershellRestricted, callErr)
		}
		return fmt.Errorf("Cannot ask for administrator rights: %w", callErr)
	}
	defer windows.CloseHandle(info.process)
	// The prompt is answered; what runs after it has its own budget.
	ctx, cancel := context.WithTimeout(ctx, appservices.FirewallElevatedTimeout)
	defer cancel()
	for {
		event, err := windows.WaitForSingleObject(info.process, 200)
		if err != nil {
			return fmt.Errorf("Waiting for the firewall change failed: %w", err)
		}
		if event == windows.WAIT_OBJECT_0 {
			break
		}
		if ctx.Err() != nil {
			return errors.New("The firewall change did not finish in time")
		}
	}
	var code uint32
	if err := windows.GetExitCodeProcess(info.process, &code); err != nil {
		return fmt.Errorf("Cannot tell whether the firewall change worked: %w", err)
	}
	if code != 0 {
		if message := describeExit(code, false); message != "" {
			return errors.New(message)
		}
		return fmt.Errorf("The firewall change failed with exit code %d (%s)", code, powershellRestricted)
	}
	return nil
}
