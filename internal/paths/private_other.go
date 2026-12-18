//go:build !unix

package paths

import "errors"

// shortcut: fail-closed stub, replace with a DACL-checked reader in the Windows port
func ReadPrivateFile(string, int64) ([]byte, error) {
	return nil, errors.New("private files need the Windows port")
}

func readPrivate(string, int, int64) ([]byte, error) { return ReadPrivateFile("", 0) }

// shortcut: fail-closed stub, replace with a DACL-checked writer in the Windows port
func writeExclusive(string, []byte, int) error {
	return errors.New("the paths record needs the Windows port")
}

func repairRecordDirectory(string, int) error { return nil }
