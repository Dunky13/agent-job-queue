//go:build unix

package backend

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// installHost is the installer's port to what it asks the host about besides
// services. When LockHolders fails it still returns the holders listed before
// the failure, so the caller reports the first problem in listing order.
type installHost interface {
	LockHolders(ctx context.Context, path string) ([]int, error)
	VerifySignature(ctx context.Context, path string) error
}

func (install *installer) hostQueries() installHost {
	if install.host == nil {
		return installMacOSHost{install}
	}
	return install.host
}

type installMacOSHost struct{ install *installer }

func (adapter installMacOSHost) LockHolders(ctx context.Context, path string) ([]int, error) {
	// lsof also exits 1 when nothing holds path; that stays a failure.
	output, err := adapter.install.run(ctx, "/usr/sbin/lsof", "-nP", "-t", "--", path)
	if err != nil {
		return nil, err
	}
	var holders []int
	for _, holder := range strings.Fields(string(output)) {
		pid, err := strconv.Atoi(holder)
		if err != nil || pid <= 1 {
			return holders, fmt.Errorf("holder %q is not a process", holder)
		}
		holders = append(holders, pid)
	}
	return holders, nil
}

func (adapter installMacOSHost) VerifySignature(ctx context.Context, path string) error {
	_, err := adapter.install.run(ctx, "/usr/bin/codesign", "--verify", "--strict", "--verbose=2", path)
	return err
}
