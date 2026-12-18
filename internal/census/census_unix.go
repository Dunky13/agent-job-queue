//go:build unix

package census

import "syscall"

func processGroup() int { return syscall.Getpgrp() }
