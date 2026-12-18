//go:build windows

package appservices

import "errors"

// shortcut: fail-closed stub, replace with a handle-based, DACL-checked reader in the Windows port
func readFile(boundary, filename string, limit int64, bundle, executable bool) ([]byte, error) {
	return nil, errors.New("service metadata reads are not supported on windows yet")
}
