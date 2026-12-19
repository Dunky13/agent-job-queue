//go:build windows

package lifeline

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Parent is the app's side of a lifeline: the write end of the pipe whose read end the helper inherits.
type Parent struct{ read, write windows.Handle }

// Attach prepares cmd, before it starts, to inherit the read end and to name it in Env. The write end
// stays with the caller and is not inheritable, so no child holds it open.
func Attach(cmd *exec.Cmd) (*Parent, error) {
	var read, write windows.Handle
	inheritable := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}
	if err := windows.CreatePipe(&read, &write, &inheritable, 0); err != nil {
		return nil, err
	}
	if err := windows.SetHandleInformation(write, windows.HANDLE_FLAG_INHERIT, 0); err != nil {
		_ = windows.CloseHandle(read)
		_ = windows.CloseHandle(write)
		return nil, err
	}
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	cmd.Env = append(cmd.Env, Env+"="+strconv.FormatUint(uint64(read), 10))
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.AdditionalInheritedHandles = append(cmd.SysProcAttr.AdditionalInheritedHandles, syscall.Handle(read))
	return &Parent{read, write}, nil
}

// Started closes the parent's copy of the read end once the helper has started, so it does not leak. The helper
// reads EOF when the write end closes, whatever happens to the read end.
func (p *Parent) Started() {
	_ = windows.CloseHandle(p.read)
	p.read = 0
}

// Close ends the lifeline: the helper reads EOF and shuts down. Dying has the same effect.
func (p *Parent) Close() {
	if p.read != 0 {
		_ = windows.CloseHandle(p.read)
		p.read = 0
	}
	if p.write != 0 {
		_ = windows.CloseHandle(p.write)
		p.write = 0 // a second Close must not close whatever now holds this handle value
	}
}
