//go:build unix

package backend

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func isTerminal(fd int) bool {
	_, err := unix.IoctlGetTermios(fd, ioctlReadTermios)
	return err == nil
}
func RejectPipedInput() error {
	fd := int(os.Stdin.Fd())
	events := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	ready, err := unix.Poll(events, 0)
	if errors.Is(err, syscall.EINTR) {
		return nil
	}
	if err != nil {
		return err
	}
	if ready == 0 || events[0].Revents&unix.POLLIN == 0 {
		return nil
	}
	// A terminal remains available for ordinary shell use. Queued workers always
	// receive EOF; a readable pipe with data is rejected without blocking.
	if isTerminal(fd) {
		return nil
	}
	flags, err := unix.FcntlInt(os.Stdin.Fd(), unix.F_GETFL, 0)
	if err != nil {
		return err
	}
	if err = unix.SetNonblock(fd, true); err != nil {
		return err
	}
	defer unix.FcntlInt(os.Stdin.Fd(), unix.F_SETFL, flags)
	var one [1]byte
	n, err := unix.Read(fd, one[:])
	if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return err
	}
	if n > 0 {
		return errors.New("Piped/heredoc input is unsupported; use argv or an explicit input file. Queued commands receive stdin EOF")
	}
	return nil
}
