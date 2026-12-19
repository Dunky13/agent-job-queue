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
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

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
	return &rules{
		id:    id,
		read:  func(script string) ([]byte, error) { return powershellOutput(ctx, script) },
		write: func(script string) error { return powershellElevated(ctx, owner, script) },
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

// powershellOutput runs a script without elevation and returns its output; any failure is an
// error, so an unreadable firewall is never mistaken for an empty one.
var clixmlError = regexp.MustCompile(`<S S="Error">([^<]*)</S>`)

// withStderr adds what PowerShell said to a failed exit, so the cause is not just a status.
func withStderr(err error) error {
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		text := string(exit.Stderr)
		// PowerShell wraps errors in CLIXML when it has no console; keep just their text.
		if lines := clixmlError.FindAllStringSubmatch(text, -1); len(lines) > 0 {
			var plain []string
			for _, line := range lines {
				plain = append(plain, line[1])
			}
			text = strings.NewReplacer("_x000D__x000A_", " ", "&lt;", "<", "&gt;", ">", "&amp;", "&", "&apos;", "'", "&quot;", `"`).Replace(strings.Join(plain, ""))
		}
		if len(text) > 2000 {
			text = text[:2000]
		}
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(text))
	}
	return err
}

func powershellOutput(ctx context.Context, script string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	program, err := powershellPath()
	if err != nil {
		return nil, err
	}
	output, err := exec.CommandContext(ctx, program, powershellArguments(script)...).Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", powershellRestricted, withStderr(err))
	}
	if len(output) > 1<<20 {
		return nil, errors.New("Windows Firewall reported too many rules")
	}
	return output, nil
}

func powershellElevated(ctx context.Context, owner windows.Handle, script string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute) // time to answer the prompt
	defer cancel()
	program, err := powershellPath()
	if err != nil {
		return err
	}
	arguments := powershellArguments(script)
	if windows.GetCurrentProcessToken().IsElevated() {
		if _, err := exec.CommandContext(ctx, program, arguments...).Output(); err != nil {
			return fmt.Errorf("%s: %w", powershellRestricted, withStderr(err))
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
		return fmt.Errorf("Cannot ask for administrator rights: %w", callErr)
	}
	defer windows.CloseHandle(info.process)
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
	if err := windows.GetExitCodeProcess(info.process, &code); err != nil || code != 0 {
		return fmt.Errorf("The firewall change failed with exit code %d", code)
	}
	return nil
}
