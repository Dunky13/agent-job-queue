//go:build !linux

package backend

import (
	"errors"
	"os"
)

// The entry probe is Linux only (ADR 0014, decision 9); runEntryProbe returns
// before these are called.
func (g *Gate) findDaemonImage() (daemonImage, error) { return daemonImage{}, errors.ErrUnsupported }

func reexecInto(daemonImage, []string) error { return errors.ErrUnsupported }

// daemonLockHeld is only asked on Linux, where runEntryProbe runs; elsewhere a daemon may always be running.
func daemonLockHeld(*Gate) bool { return true }

// OpenProcessImage is only asked on Linux, where ProbeEntry runs.
func OpenProcessImage(int, string, string) (*os.File, error) { return nil, errors.ErrUnsupported }
