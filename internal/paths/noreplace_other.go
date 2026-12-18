//go:build unix && !linux && !darwin

package paths

func renameNoReplace(string, string) error { return errNoRename }
