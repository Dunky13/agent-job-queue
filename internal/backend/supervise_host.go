package backend

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/buildinfo"
	"github.com/Dunky13/agent-job-queue/internal/lifeline"
	"github.com/Dunky13/agent-job-queue/internal/selfexec"
)

// execChild is a helper started as a process of its own.
type execChild struct {
	cmd  *exec.Cmd
	life *lifeline.Parent
	done chan superviseExit
}

func (c *execChild) PID() int                     { return c.cmd.Process.Pid }
func (c *execChild) Exited() <-chan superviseExit { return c.done }
func (c *execChild) Kill()                        { _ = c.cmd.Process.Kill() }

// Terminate is the graceful stop: SIGTERM where there is one, and always the end of the helper's
// own lifeline, which is the graceful stop on Windows and a second request elsewhere.
func (c *execChild) Terminate() {
	superviseTerminate(c.cmd.Process)
	c.life.Close()
}

// superviseEnvironment is the allowlisted environment of every helper: never the app's own
// variables, which may carry test and override settings. On Linux the paths come from setup's record
// and are passed explicitly, so no helper depends on the session's environment (ADR 0016).
func superviseEnvironment(g *Gate) []string {
	environment := map[string]string{}
	for name, value := range g.ControlEnv {
		environment[name] = value
	}
	if runtime.GOOS == "linux" {
		environment["AGENT_HEAVY_STATE"], environment["AGENT_HEAVY_CONFIG"] = g.State, g.Config
	}
	return envList(environment)
}

// superviseRemoteExecutable is agent-remote next to this program. Only a test binary may name
// another file, since a test binary is not installed beside one.
func superviseRemoteExecutable() (string, error) {
	if testing.Testing() {
		if override := os.Getenv("AGENT_HEAVY_TEST_REMOTE"); override != "" {
			return override, nil
		}
	}
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	name := "agent-remote"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(filepath.Dir(self), name), nil
}

// superviseCheckBuild is build pinning (ADR 0014, decision 8): a binary on disk whose build differs
// from this process's own is never launched. `version --build` prints the build linked into that
// file, so a package or app update replaced under a running supervisor is seen here, and the update
// gate must run first so builds never mix.
func superviseCheckBuild(executable string, own int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, executable, "version", "--build").Output()
	if err != nil {
		return fmt.Errorf("Cannot read the build of %s on disk, so it is not launched: %w", filepath.Base(executable), err)
	}
	build, err := strconv.Atoi(strings.TrimSpace(string(output)))
	if err != nil || build < 0 {
		return fmt.Errorf("%s on disk reports no build, so it is not launched", filepath.Base(executable))
	}
	if build != own {
		return fmt.Errorf("%s on disk is build %d but the running supervisor is build %d; run the update gate and restart Agent Queue instead", filepath.Base(executable), build, own)
	}
	return nil
}

// openHelperLog opens the bounded private log of a helper, or nil when the directory or file is
// unsafe, in which case the helper's output is discarded.
func openHelperLog(path string) *os.File {
	if privateDirectory(filepath.Dir(path)) != nil {
		return nil
	}
	file, err := openPrivate(path, openAppendNoFollow)
	if err != nil {
		return nil
	}
	info, err := file.Stat()
	links, known := linkCountKnown(info)
	if err != nil || !info.Mode().IsRegular() || !ownedByCurrentUser(info) || !known || links != 1 ||
		(info.Size() > superviseLogLimit && file.Truncate(0) != nil) {
		file.Close()
		return nil
	}
	return file
}

// newSuperviseHost returns how this supervisor starts helpers and which launch it refuses.
func newSuperviseHost(g *Gate) (func(superviseLaunch) (superviseChild, error), func(helperName) error, error) {
	remote, err := superviseRemoteExecutable()
	if err != nil {
		return nil, nil, err
	}
	environment := superviseEnvironment(g)
	own := buildinfo.Number()
	self, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	pin := superviseHostPin(runtime.GOOS, self, remote, own)
	spawn := func(launch superviseLaunch) (superviseChild, error) {
		var cmd *exec.Cmd
		if launch.name == helperRemote {
			cmd = exec.Command(remote, launch.name.arguments()...)
			cmd.Args[0] = "agent-remote"
		} else {
			var err error
			if cmd, err = selfexec.Command(launch.name.arguments()...); err != nil {
				return nil, err
			}
		}
		cmd.Env = environment
		if log := openHelperLog(launch.log); log != nil {
			defer log.Close()
			cmd.Stdout, cmd.Stderr = log, log
		}
		if err := superviseIsolate(cmd); err != nil {
			return nil, err
		}
		life, err := lifeline.Attach(cmd)
		if err != nil {
			return nil, err
		}
		if err := lifeline.StartHelper(cmd); err != nil {
			life.Close()
			return nil, err
		}
		life.Started()
		child := &execChild{cmd: cmd, life: life, done: make(chan superviseExit, 1)}
		go func() {
			_ = cmd.Wait()
			exit := superviseExit{code: cmd.ProcessState.ExitCode()}
			if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				exit = superviseExit{signal: status.Signal().String()}
			}
			// The lifeline ends with the helper, so a restarted one never inherits a stale pipe.
			life.Close()
			child.done <- exit
		}()
		return child, nil
	}
	return spawn, pin, nil
}

// superviseHostPin is which launches are refused for a changed build: agent-remote always, and agent-heavy
// wherever its helpers run the file on disk, which an update may have replaced under this supervisor. On Linux
// they run this process's own image (ADR 0014, decision 9), so there is nothing to compare.
func superviseHostPin(goos, self, remote string, own int) func(helperName) error {
	return func(name helperName) error {
		switch {
		case name == helperRemote:
			return superviseCheckBuild(remote, own)
		case goos == "linux":
			return nil
		}
		return superviseCheckBuild(self, own)
	}
}
