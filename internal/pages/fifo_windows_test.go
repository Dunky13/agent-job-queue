//go:build windows

package pages

import "errors"

func mkfifo(path string) error { return errors.New("FIFOs are not available on windows") }
