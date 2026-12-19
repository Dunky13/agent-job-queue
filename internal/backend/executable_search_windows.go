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

// searchDirectories splits a Path the way Windows searches it. An empty entry is skipped, not read as the working
// directory (a directory with a planted program must not win a lookup, the hole Go 1.19 closed for its own search), and
// an entry in quotes loses them, or it names no directory at all. An explicit "." entry is kept: it is the job's own
// choice of its working directory, unlike the implicit one an empty entry stands for.
func searchDirectories(path string) []string {
	var directories []string
	for _, entry := range strings.Split(path, ";") {
		entry = strings.TrimSpace(entry)
		if len(entry) >= 2 && entry[0] == '"' && entry[len(entry)-1] == '"' {
			entry = strings.TrimSpace(entry[1 : len(entry)-1])
		}
		if entry != "" {
			directories = append(directories, entry)
		}
	}
	return directories
}

// hasPathSeparator says whether a command names a path, so the Path is not searched: a slash of either kind, or a drive.
func hasPathSeparator(name string) bool { return strings.ContainsAny(name, `\/:`) }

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
