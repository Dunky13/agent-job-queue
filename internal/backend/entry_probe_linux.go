//go:build linux

package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/census"
	"golang.org/x/sys/unix"
)

// probeRetry is how often a daemon that is not there yet is tried again.
const probeRetry = 100 * time.Millisecond

// findDaemonImage connects to the daemon, learns the build it reports, and proves
// from the connected socket itself that the process behind it is the daemon that
// reported, then returns its open executable. Any doubt fails closed.
func (g *Gate) findDaemonImage() (daemonImage, error) {
	ctx := g.operationContext()
	deadline := time.Now().Add(15 * time.Second)
	if !g.ControlDeadline.IsZero() && g.ControlDeadline.Before(deadline) {
		deadline = g.ControlDeadline
	}
	for {
		image, err := g.probeOnce(ctx, deadline)
		if err == nil {
			return image, nil
		}
		// Only a daemon that is absent or restarting is waited for. Every other
		// failure, including a socket or process that fails a check, is final.
		wait := errors.Is(err, errQueueTransportUnavailable)
		if !wait || !time.Now().Add(probeRetry).Before(deadline) {
			return daemonImage{}, fmt.Errorf("Queue daemon unavailable; its build cannot be checked, so nothing runs: %w", err)
		}
		select {
		case <-ctx.Done():
			return daemonImage{}, ctx.Err()
		case <-time.After(probeRetry):
		}
	}
}

func (g *Gate) probeOnce(ctx context.Context, deadline time.Time) (daemonImage, error) {
	path := queueSocket(g)
	if err := safeQueueSocket(path); err != nil {
		return daemonImage{}, queueTransportError(err)
	}
	dialer := net.Dialer{Deadline: deadline}
	raw, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return daemonImage{}, queueTransportError(err)
	}
	defer raw.Close()
	conn, ok := raw.(*net.UnixConn)
	if !ok {
		return daemonImage{}, errors.New("The queue socket is not a unix socket")
	}
	if err = conn.SetDeadline(deadline); err != nil {
		return daemonImage{}, err
	}
	// The kernel's pidfd for the process that owns the other end, taken before
	// anything is read from it.
	pidfd, err := peerPidfd(conn)
	if err != nil {
		return daemonImage{}, fmt.Errorf("Cannot identify the daemon from its socket (Linux 6.5 or later is required): %w", err)
	}
	defer unix.Close(pidfd)
	if err = json.NewEncoder(conn).Encode(queueRequest{Version: 1, Operation: "build"}); err != nil {
		return daemonImage{}, queueTransportError(err)
	}
	var response queueResponse
	decoder := json.NewDecoder(&capReader{reader: conn, left: 1 << 20})
	decoder.UseNumber()
	if err = decoder.Decode(&response); err != nil {
		return daemonImage{}, fmt.Errorf("Invalid queue daemon response: %w", queueTransportError(err))
	}
	if response.Version != 1 || response.Error != "" {
		return daemonImage{}, fmt.Errorf("The daemon did not report its build: %s", response.Error)
	}
	report := response.Result
	build, okBuild := integer(report["build"])
	pid, okPid := integer(report["pid"])
	if !okBuild || !okPid || build < 0 || text(report["birth"]) == "" || text(report["boot"]) == "" {
		return daemonImage{}, errors.New("The daemon's build report is invalid")
	}
	exe, err := verifyPeerImage(pidfd, pid, text(report["birth"]), text(report["boot"]))
	if err != nil {
		return daemonImage{}, err
	}
	return daemonImage{build: build, exe: exe}, nil
}

func peerPidfd(conn *net.UnixConn) (int, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return -1, err
	}
	pidfd := -1
	var inner error
	if err = raw.Control(func(fd uintptr) { pidfd, inner = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_PEERPIDFD) }); err != nil {
		return -1, err
	}
	return pidfd, inner
}

// pidfdPID is the process a pidfd names, from its fdinfo: -1 means it exited.
func pidfdPID(pidfd int) (int, error) {
	data, err := os.ReadFile("/proc/self/fdinfo/" + strconv.Itoa(pidfd))
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if value, found := strings.CutPrefix(line, "Pid:"); found {
			pid, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || pid < 1 {
				return 0, errors.New("The daemon process is gone")
			}
			return pid, nil
		}
	}
	return 0, errors.New("Cannot read the daemon's pidfd")
}

// verifyPeerImage is the race-safe identity check. The PID comes from the pidfd,
// so it is the connected process, not a number read from the daemon. /proc/<pid>
// is opened once, as a directory, and everything else is read relative to that
// handle: a reused PID cannot swap in a different process between the checks. The
// start time and boot ID must equal what the daemon reported about itself, the
// directory must belong to this user, and the pidfd must still be alive after the
// executable is opened, so the open cannot have raced the daemon's exit.
func verifyPeerImage(pidfd, reportedPID int, birth, boot string) (*os.File, error) {
	pid, err := pidfdPID(pidfd)
	if err != nil {
		return nil, err
	}
	if pid != reportedPID {
		return nil, fmt.Errorf("The socket's process %d is not the daemon that reported process %d", pid, reportedPID)
	}
	dir, err := unix.Open("/proc/"+strconv.Itoa(pid), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("Cannot open the daemon's process: %w", err)
	}
	defer unix.Close(dir)
	var info unix.Stat_t
	if err = unix.Fstat(dir, &info); err != nil || int(info.Uid) != os.Geteuid() {
		return nil, errors.New("The daemon's process belongs to another user")
	}
	stat, err := readAt(dir, "stat")
	if err != nil {
		return nil, fmt.Errorf("Cannot read the daemon's start time: %w", err)
	}
	parsed, err := census.ParseStat(stat)
	if err != nil || strconv.FormatUint(parsed.StartTicks, 10) != birth {
		return nil, errors.New("The socket's process is not the daemon that reported (start time differs)")
	}
	ownBoot, err := BootIdentity()
	if err != nil || ownBoot != boot {
		return nil, errors.New("The daemon belongs to another boot")
	}
	fd, err := unix.Openat(dir, "exe", unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("Cannot open the daemon's executable: %w", err)
	}
	if err = unix.PidfdSendSignal(pidfd, 0, nil, 0); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("The daemon exited while it was being identified: %w", err)
	}
	return os.NewFile(uintptr(fd), "daemon image"), nil
}

func readAt(dir int, name string) ([]byte, error) {
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	buffer := make([]byte, 4096)
	n, err := file.Read(buffer)
	return buffer[:n], err
}

// reexecInto replaces this process with the daemon's own image: opening
// /proc/<pid>/exe opened the running executable even after its file was replaced
// (proc_pid_exe(5)), and /proc/self/fd/N executes that open file. Arguments keep
// the real argv[0] and put the marker first.
func reexecInto(image daemonImage, args []string) error {
	argv := append([]string{os.Args[0], reexecFlag + strconv.Itoa(image.build)}, args...)
	return syscall.Exec("/proc/self/fd/"+strconv.Itoa(int(image.exe.Fd())), argv, os.Environ())
}

// daemonLockHeld reports whether a daemon may be running, without creating or
// changing the lock file. It fails closed: a lock it cannot inspect counts as held.
func daemonLockHeld(g *Gate) bool {
	busy, err := installInspectLock(g.State, "queue-daemon.lock")
	return err != nil || busy
}

// OpenProcessImage proves that pid is the process that started at birth in this boot, with the
// same pidfd checks as the daemon's socket peer, and returns its open executable. A pidfd taken
// from the PID is pinned to that process, so a reused PID fails the start-time check.
func OpenProcessImage(pid int, birth, boot string) (*os.File, error) {
	pidfd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return nil, fmt.Errorf("Cannot identify the process: %w", err)
	}
	defer unix.Close(pidfd)
	return verifyPeerImage(pidfd, pid, birth, boot)
}
