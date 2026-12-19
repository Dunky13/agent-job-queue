//go:build !windows

package backend

// searchPath is the PATH a command is looked up in: the job's own, else the system default.
func searchPath(environment map[string]string) string {
	if path, present := environment["PATH"]; present {
		return path
	}
	return "/bin:/usr/bin"
}

// searchNames is the file names tried in each PATH directory for a command: the name itself.
func searchNames(_ map[string]string, name string) []string { return []string{name} }
