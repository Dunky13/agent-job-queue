//go:build !linux

package backend

import "errors"

// The entry probe is Linux only (ADR 0014, decision 9); runEntryProbe returns
// before these are called.
func (g *Gate) findDaemonImage() (daemonImage, error) { return daemonImage{}, errors.ErrUnsupported }

func reexecInto(daemonImage, []string) error { return errors.ErrUnsupported }

// daemonLockHeld is only asked on Linux, where runEntryProbe runs; elsewhere a daemon may always be running.
func daemonLockHeld(*Gate) bool { return true }
