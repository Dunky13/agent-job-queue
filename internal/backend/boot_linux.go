//go:build linux

package backend

import "github.com/Dunky13/agent-job-queue/internal/census"

func bootIdentityText() (string, error) { return linuxBootIdentity(census.LinuxBootIdentity) }
