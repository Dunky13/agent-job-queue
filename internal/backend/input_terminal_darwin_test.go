package backend

import (
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

func TestPseudoTerminalCountsAsATerminal(t *testing.T) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	var name [128]byte
	for _, request := range []uintptr{unix.TIOCPTYGRANT, unix.TIOCPTYUNLK, unix.TIOCPTYGNAME} {
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, master.Fd(), request, uintptr(unsafe.Pointer(&name[0]))); errno != 0 {
			t.Fatal(errno)
		}
	}
	terminal, err := os.OpenFile(unix.ByteSliceToString(name[:]), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	if !isTerminal(int(terminal.Fd())) {
		t.Fatal("pseudo-terminal not reported as a terminal")
	}
}
