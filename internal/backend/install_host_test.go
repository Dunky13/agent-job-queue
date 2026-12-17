//go:build unix

package backend

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
)

// memoryHost is the installer's host port for tests: who holds
// each lock path and which paths fail signature verification. Every query is
// recorded as {"host", operation, path}.
type memoryHost struct {
	// holders answers LockHolders; a test replaces it to state who holds a path.
	holders func(ctx context.Context, path string) ([]int, error)
	// verify answers VerifySignature; a test wraps it to refuse a path or act then.
	verify func(path string) error
	record func(call []string) error
}

func newMemoryHost(record func([]string) error) *memoryHost {
	return &memoryHost{
		record: record,
		// lsof fails when nothing holds a path.
		holders: func(_ context.Context, path string) ([]int, error) {
			return nil, errors.New("memory host: nothing holds " + path)
		},
		verify: func(string) error { return nil },
	}
}

func (host *memoryHost) LockHolders(ctx context.Context, path string) ([]int, error) {
	if err := host.record([]string{"host", "lock-holders", path}); err != nil {
		return nil, err
	}
	holders, err := host.holders(ctx, path)
	for _, pid := range holders {
		if pid <= 1 {
			return nil, fmt.Errorf("memory host: %d cannot hold a lock", pid)
		}
	}
	return holders, err
}

func (host *memoryHost) VerifySignature(_ context.Context, path string) error {
	if err := host.record([]string{"host", "verify-signature", path}); err != nil {
		return err
	}
	// codesign refuses a path that does not exist.
	if _, err := os.Lstat(path); err != nil {
		return err
	}
	return host.verify(path)
}

// The macOS adapter's own seam is the installer's command runner.
func TestInstallMacOSHost(t *testing.T) {
	var calls [][]string
	var output string
	var failure error
	install := &installer{command: func(_ context.Context, args []string) ([]byte, error) {
		calls = append(calls, slices.Clone(args))
		return []byte(output), failure
	}}
	host, ctx := install.hostQueries(), context.Background()

	output = "123\n456\n"
	if holders, err := host.LockHolders(ctx, "/state/lock"); err != nil || !slices.Equal(holders, []int{123, 456}) {
		t.Fatalf("holders: %v %v", holders, err)
	}
	for _, refused := range []string{"abc", "1", "0", "-5"} {
		output = "123\n" + refused + "\n456\n"
		holders, err := host.LockHolders(ctx, "/state/lock")
		if err == nil || err.Error() != fmt.Sprintf("holder %q is not a process", refused) || !slices.Equal(holders, []int{123}) {
			t.Fatalf("holder %s: %v %v", refused, holders, err)
		}
	}
	output = "\n"
	if holders, err := host.LockHolders(ctx, "/state/lock"); err != nil || len(holders) != 0 {
		t.Fatalf("no holders: %v %v", holders, err)
	}

	if err := host.VerifySignature(ctx, "/Applications/Agent Queue.app"); err != nil {
		t.Fatal(err)
	}

	output, failure = "123\n", errors.New("exit status 1")
	if holders, err := host.LockHolders(ctx, "/state/lock"); holders != nil || !errors.Is(err, failure) {
		t.Fatalf("failed holder query: %v %v", holders, err)
	}
	if err := host.VerifySignature(ctx, "/Applications/Agent Queue.app"); !errors.Is(err, failure) {
		t.Fatal("signature verification hid its failure", err)
	}

	lsof := []string{"/usr/sbin/lsof", "-nP", "-t", "--", "/state/lock"}
	codesign := []string{"/usr/bin/codesign", "--verify", "--strict", "--verbose=2", "/Applications/Agent Queue.app"}
	argv := [][]string{lsof, lsof, lsof, lsof, lsof, lsof, codesign, lsof, codesign}
	if !slices.EqualFunc(calls, argv, slices.Equal[[]string]) {
		t.Fatalf("host argv: %v", calls)
	}
}
