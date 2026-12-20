// Package selfexec starts copies of the running program (ADR 0014, decision 9).
//
// On Linux a package upgrade replaces the binary on disk while old processes keep
// running, and os.Executable then names the new file. Every self-spawn therefore
// executes /proc/self/exe, the running image itself, keeps this process's real
// argv[0], and the child names itself at startup (see init in selfexec_linux.go),
// so ps and pgrep show the program's name instead of "exe".
//
// On Windows an installer renames a running image and writes the new build under the old name, and os.Executable
// keeps naming that old name, so a self-spawn asks the system for the path the process runs now (ADR 0015).
package selfexec
