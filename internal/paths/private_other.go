//go:build !unix

package paths

import "errors"

// shortcut: fail-closed stub, replace with a DACL-checked reader in the Windows port
func readPrivate(string, int) ([]byte, error) {
	return nil, errors.New("the paths record needs the Windows port")
}

// shortcut: fail-closed stub, replace with a DACL-checked writer in the Windows port
func writeExclusive(string, []byte) error {
	return errors.New("the paths record needs the Windows port")
}
