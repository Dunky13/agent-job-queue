//go:build windows

package backend

import "github.com/Dunky13/agent-job-queue/internal/winproc"

func bootIdentityText() (string, error) { return winproc.BootIdentity() }
