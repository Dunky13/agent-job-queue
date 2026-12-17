//go:build windows

package pages

import "errors"

const fifoSupported = false

var errFIFOUnavailable = errors.New("FIFOs are not available on windows")

func mkfifo(path string) error { return errFIFOUnavailable }
