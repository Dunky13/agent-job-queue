package backend

import (
	"encoding/binary"
	"errors"
	"testing"

	"golang.org/x/sys/unix"
)

// A kernel failure to read a process's arguments is an error, once: neither the executable nor the arguments are guessed
// or retried, so every ownership check that asks stays closed.
func TestProcessArgumentsFailClosedWhenTheKernelFails(t *testing.T) {
	old := procArguments
	t.Cleanup(func() { procArguments = old })
	calls := 0
	procArguments = func(int) ([]byte, error) { calls++; return nil, unix.EIO }
	if path, err := installProcessExecutable(123); !errors.Is(err, unix.EIO) || path != "" {
		t.Fatalf("EIO read as the executable %q (%v)", path, err)
	}
	if arguments, err := installProcessArguments(123); !errors.Is(err, unix.EIO) || arguments != nil {
		t.Fatalf("EIO read as the arguments %q (%v)", arguments, err)
	}
	if calls != 2 {
		t.Fatalf("the kernel was asked %d times for 2 reads: a failure must not be retried", calls)
	}
}

// What the kernel returns is an argument count, the executable path and its NUL, then the arguments.
func TestProcessExecutableComesOnlyFromAWellFormedRecord(t *testing.T) {
	old := procArguments
	t.Cleanup(func() { procArguments = old })
	record := func(argc uint32, rest string) []byte {
		raw := binary.NativeEndian.AppendUint32(nil, argc)
		return append(raw, rest...)
	}
	for name, test := range map[string]struct {
		raw  []byte
		want string
	}{
		"absolute path":      {record(2, "/Applications/Agent Queue.app/Contents/MacOS/agent-heavy\x00\x00agent-heavy\x00daemon\x00"), "/Applications/Agent Queue.app/Contents/MacOS/agent-heavy"},
		"relative path":      {record(1, "agent-heavy\x00\x00agent-heavy\x00"), ""},
		"empty path":         {record(1, "\x00\x00agent-heavy\x00"), ""},
		"no terminator":      {record(1, "/usr/bin/agent-heavy"), ""},
		"shorter than count": {[]byte{1, 0}, ""},
	} {
		procArguments = func(int) ([]byte, error) { return test.raw, nil }
		got, err := installProcessExecutable(123)
		if got != test.want || (test.want == "") != (err != nil) {
			t.Errorf("%s: %q %v, want %q", name, got, err, test.want)
		}
	}
}
