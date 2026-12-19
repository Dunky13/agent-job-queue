//go:build windows

package backend

import (
	"os"
	"path/filepath"
	"strings"
)

// lookupEnvironment finds a variable the way Windows does, regardless of case: the caller's environment spells it
// Path, not PATH.
func lookupEnvironment(environment map[string]string, name string) (string, bool) {
	for key, value := range environment {
		if strings.EqualFold(key, name) {
			return value, true
		}
	}
	return "", false
}

// searchPath is the Path a command is looked up in: the job's own, else this process's.
func searchPath(environment map[string]string) string {
	if path, present := lookupEnvironment(environment, "PATH"); present {
		return path
	}
	return os.Getenv("PATH")
}

// searchNames is the file names tried in each Path directory: a command with an executable extension as given, else the
// name with each PathExt extension in turn (the job's own PathExt, else the system default), as the shell does.
func searchNames(environment map[string]string, name string) []string {
	extensions, present := lookupEnvironment(environment, "PATHEXT")
	if !present || extensions == "" {
		extensions = ".COM;.EXE;.BAT;.CMD"
	}
	var names []string
	given := strings.ToUpper(filepath.Ext(name))
	for _, extension := range strings.Split(extensions, ";") {
		if extension == "" {
			continue
		}
		if strings.EqualFold(given, extension) {
			return []string{name}
		}
		names = append(names, name+extension)
	}
	return append(names, name)
}
