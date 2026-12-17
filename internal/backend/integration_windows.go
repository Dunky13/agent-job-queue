//go:build windows

package backend

import (
	"errors"
	"fmt"
	"os"
)

var errIntegrationWindows = errors.New("agent integration is not supported on windows yet")

type integrationIdentity struct{}

// shortcut: fail-closed stub, replace with handle-based opens in the Windows port
func integrationParent(path string, create bool) (*os.File, error) {
	return nil, errIntegrationWindows
}

// shortcut: fail-closed stub, replace with handle-based reads in the Windows port
func integrationRead(parent *os.File, name string) ([]byte, *integrationIdentity, error) {
	return nil, nil, errIntegrationWindows
}

// shortcut: fail-closed stub, replace with handle-based reads in the Windows port
func integrationReadPath(path string) ([]byte, *integrationIdentity, error) {
	return nil, nil, errIntegrationWindows
}

// shortcut: fail-closed stub, replace with the Windows instruction file policy in the Windows port
func (runner integrationRunner) target() (string, error) { return "", errIntegrationWindows }

// shortcut: fail-closed stub, replace with the Windows integration in the Windows port
func IntegrationMain(args []string) int {
	fmt.Fprintln(os.Stderr, "agent-heavy:", errIntegrationWindows)
	return 1
}
