//go:build windows

package lifeline

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/Dunky13/agent-job-queue/internal/wintest"
	"golang.org/x/sys/windows"
)

func pipe(t *testing.T) (read, write windows.Handle) {
	t.Helper()
	inheritable := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}
	if err := windows.CreatePipe(&read, &write, &inheritable, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.CloseHandle(read); _ = windows.CloseHandle(write) })
	return read, write
}

func claim(t *testing.T, handle windows.Handle, watch bool, onClose func()) bool {
	t.Helper()
	t.Setenv(Env, strconv.FormatUint(uint64(handle), 10))
	started := adopt(watch, onClose)
	if _, present := os.LookupEnv(Env); present {
		t.Fatal("the variable was left for children to forward")
	}
	return started
}

func TestWindowsLifelineEndsTheHelperWhenTheParentCloses(t *testing.T) {
	read, write := pipe(t)
	closed := make(chan struct{})
	if !claim(t, read, true, func() { close(closed) }) {
		t.Fatal("a pipe read end was not adopted")
	}
	var flags uint32
	if r, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetHandleInformation").Call(uintptr(read), uintptr(unsafe.Pointer(&flags))); r == 0 || flags&windows.HANDLE_FLAG_INHERIT != 0 {
		t.Fatalf("the read end stays inheritable (%v, %v), so a child would hold it open", flags, err)
	}
	select {
	case <-closed:
		t.Fatal("the helper ended while its parent was alive")
	case <-time.After(100 * time.Millisecond):
	}
	_ = windows.CloseHandle(write)
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the helper did not end when its parent closed the lifeline")
	}
}

func TestWindowsLifelineIgnoresHandlesThatAreNotAPipeReadEnd(t *testing.T) {
	read, write := pipe(t)
	file, err := os.CreateTemp(t.TempDir(), "file")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	never := func() { t.Error("a bogus lifeline ended the process") }
	if claim(t, write, true, never) {
		t.Fatal("the write end of a pipe was adopted")
	}
	if claim(t, windows.Handle(file.Fd()), true, never) {
		t.Fatal("a file was adopted")
	}
	if claim(t, windows.Handle(1<<20), true, never) {
		t.Fatal("a handle that does not exist was adopted")
	}
	if claim(t, read, false, never) {
		t.Fatal("a command that does not watch adopted the lifeline")
	}
	t.Setenv(Env, "not a number")
	if adopt(true, never) {
		t.Fatal("a malformed value was adopted")
	}
}

// A helper that asked to be notified gets SIGTERM, its ordinary shutdown path, instead of an abrupt exit.
func TestWindowsLifelineClosingNotifiesTheHelperInsteadOfExiting(t *testing.T) {
	read, write := pipe(t)
	notified := make(chan os.Signal, 1)
	Notify(notified)
	if !claim(t, read, true, terminateSelf) {
		t.Fatal("a pipe read end was not adopted")
	}
	_ = windows.CloseHandle(write)
	select {
	case signal := <-notified:
		if signal != syscall.SIGTERM {
			t.Fatalf("got %v", signal)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the helper was not told its lifeline closed")
	}
}

// A handle the helper does not watch is still made non-inheritable, like close-on-exec, so no child holds it.
func TestWindowsLifelineClearsInheritanceEvenWhenNotWatching(t *testing.T) {
	read, _ := pipe(t)
	if claim(t, read, false, func() {}) {
		t.Fatal("a command that does not watch adopted the lifeline")
	}
	var flags uint32
	if r, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetHandleInformation").Call(uintptr(read), uintptr(unsafe.Pointer(&flags))); r == 0 || flags&windows.HANDLE_FLAG_INHERIT != 0 {
		t.Fatalf("the handle stays inheritable (%v, %v)", flags, err)
	}
}

// A standard user adopts and watches a lifeline: pipe handles take no administrator rights.
func TestWindowsLifelineAdoptsAndEndsAsStandardUser(t *testing.T) {
	wintest.AsStandardUser(t, func() {
		read, write := pipe(t)
		closed := make(chan struct{})
		if !claim(t, read, true, func() { close(closed) }) {
			t.Fatal("a pipe read end was not adopted")
		}
		_ = windows.CloseHandle(write)
		select {
		case <-closed:
		case <-time.After(10 * time.Second):
			t.Fatal("the helper did not end when its parent closed the lifeline")
		}
	})
}

const exitModeEnv = "AGENT_QUEUE_LIFELINE_TEST_MODE"

// TestMain lets the test run a helper with no Notify listener in a child process, because that branch ends the process.
func TestMain(m *testing.M) {
	if os.Getenv(exitModeEnv) == "unwatched-exit" {
		read, write := windows.Handle(0), windows.Handle(0)
		inheritable := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}
		if err := windows.CreatePipe(&read, &write, &inheritable, 0); err != nil {
			os.Exit(1)
		}
		_ = os.Setenv(Env, strconv.FormatUint(uint64(read), 10))
		if !Adopt(true) {
			os.Exit(2)
		}
		_ = windows.CloseHandle(write)
		time.Sleep(30 * time.Second)
		os.Exit(3)
	}
	os.Exit(m.Run())
}

// A helper nobody told (no Notify listener) is ended outright when its lifeline closes, so it never runs unsupervised.
func TestWindowsLifelineEndsAHelperThatRegisteredNoListener(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), exitModeEnv+"=unwatched-exit")
	err = cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 143 {
		t.Fatalf("the helper ended with %v, want exit code 143", err)
	}
}
