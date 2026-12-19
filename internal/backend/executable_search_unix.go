//go:build !windows

package backend

import "strings"

// searchPath is the PATH a command is looked up in: the job's own, else the system default.
func searchPath(environment map[string]string) string {
	if path, present := environment["PATH"]; present {
		return path
	}
	return "/bin:/usr/bin"
}

// searchDirectories splits a PATH. An empty entry means the working directory, as POSIX says.
func searchDirectories(path string) []string {
	directories := strings.Split(path, ":")
	for i, directory := range directories {
		if directory == "" {
			directories[i] = "."
		}
	}
	return directories
}

// hasPathSeparator says whether a command names a path, so the PATH is not searched.
func hasPathSeparator(name string) bool { return strings.ContainsRune(name, '/') }

// searchNames is the file names tried in each PATH directory for a command: the name itself.
func searchNames(_ map[string]string, name string) []string { return []string{name} }
