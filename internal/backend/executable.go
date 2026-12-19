package backend

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
)

// executableHooks let a caller own its child: prepare runs before each start
// attempt and started after each child that did start.
// waited runs after Wait has reaped the child, when its exit usage is known.
type executableHooks struct{ prepare, started, waited func(*exec.Cmd) }

// runExecutableObserved matches subprocess's exec search. A failed Start cannot
// have run the command, so another PATH candidate is safe to try. Once a child
// starts, Wait's result is final, including command exit codes 126 and 127.
func runExecutableObserved(argv []string, cwd string, environment map[string]string, stdout, stderr io.Writer, hooks *executableHooks) error {
	candidates := []string{argv[0]}
	if !hasPathSeparator(argv[0]) {
		candidates = nil
		for _, directory := range searchDirectories(searchPath(environment)) {
			// Preserve symlink/.. traversal. filepath.Join would clean those paths before
			// the kernel can resolve them relative to cwd.
			for _, name := range searchNames(environment, argv[0]) {
				candidates = append(candidates, directory+string(os.PathSeparator)+name)
			}
		}
	}
	var firstError, lastError error
	for _, candidate := range candidates {
		cmd := exec.Command(candidate, argv[1:]...)
		cmd.Args[0] = argv[0]
		cmd.Dir = cwd
		cmd.Env = envList(environment)
		cmd.Stdin = nil
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		if hooks != nil && hooks.prepare != nil {
			hooks.prepare(cmd)
		}
		if err := cmd.Start(); err != nil {
			lastError = err
			// Python retains the first error other than a missing candidate or
			// non-directory PATH component if every exec attempt fails.
			if firstError == nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
				firstError = err
			}
			continue
		}
		if hooks != nil && hooks.started != nil {
			hooks.started(cmd)
		}
		err := cmd.Wait()
		if hooks != nil && hooks.waited != nil {
			hooks.waited(cmd)
		}
		return err
	}
	if firstError != nil {
		return firstError
	}
	if lastError == nil {
		// No candidate at all: a Path with no directory in it, as Windows leaves after dropping empty entries.
		return &exec.Error{Name: argv[0], Err: exec.ErrNotFound}
	}
	return lastError
}
