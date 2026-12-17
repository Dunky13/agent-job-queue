//go:build unix

package pages

import "syscall"

const fifoSupported = true

func mkfifo(path string) error { return syscall.Mkfifo(path, 0o600) }
