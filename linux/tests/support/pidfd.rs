//! Waiting for a process that is not our child to be gone. A group kill is certain but not instant: `kill` returns once the signal
//! is queued, and a process that is not ours (a harness's own child, adopted by init) is not reaped by us, so "gone" cannot be read
//! off the moment the harness's run returned. A pidfd becomes readable when its process exits, for a child or not; it is opened
//! while the process is known to be ours (before the kill), so a recycled pid cannot stand in for it.

use std::time::{Duration, Instant};

/// A process to be watched: a pidfd, or nothing when it was already gone.
#[cfg(target_os = "linux")]
pub struct Watch(Option<std::os::fd::OwnedFd>);

/// Starts watching `pid`. A process that is already gone (`ESRCH`) is gone.
#[cfg(target_os = "linux")]
pub fn watch(pid: i32) -> Watch {
    use std::os::fd::FromRawFd;
    // SAFETY: `pidfd_open` takes a pid and flags and returns a new descriptor or -1.
    let fd = unsafe { libc::syscall(libc::SYS_pidfd_open, pid, 0) };
    if fd >= 0 {
        // SAFETY: the kernel just gave this descriptor to us and nothing else owns it.
        return Watch(Some(unsafe {
            std::os::fd::OwnedFd::from_raw_fd(fd as i32)
        }));
    }
    let error = std::io::Error::last_os_error();
    assert_eq!(
        error.raw_os_error(),
        Some(libc::ESRCH),
        "pidfd_open({pid}): {error}"
    );
    Watch(None)
}

#[cfg(target_os = "linux")]
impl Watch {
    /// Whether the process exits within `within`. The bound is a failure, not a retry.
    pub fn gone(&self, within: Duration) -> bool {
        use std::os::fd::AsRawFd;
        let Some(fd) = &self.0 else { return true };
        let mut poll = libc::pollfd {
            fd: fd.as_raw_fd(),
            events: libc::POLLIN,
            revents: 0,
        };
        let deadline = Instant::now() + within;
        loop {
            let left = deadline.saturating_duration_since(Instant::now());
            let millis = i32::try_from(left.as_millis()).unwrap_or(i32::MAX);
            // SAFETY: one valid `pollfd` that outlives the call.
            let ready = unsafe { libc::poll(&mut poll, 1, millis) };
            if ready > 0 {
                return true;
            }
            if ready == 0
                || std::io::Error::last_os_error().kind() != std::io::ErrorKind::Interrupted
            {
                return false;
            }
        }
    }
}

/// Where there is no pidfd (a developer's Mac), the same question is asked of the pid, bounded the same way.
#[cfg(not(target_os = "linux"))]
pub struct Watch(i32);

#[cfg(not(target_os = "linux"))]
pub fn watch(pid: i32) -> Watch {
    Watch(pid)
}

#[cfg(not(target_os = "linux"))]
impl Watch {
    pub fn gone(&self, within: Duration) -> bool {
        let deadline = Instant::now() + within;
        // SAFETY: signal 0 only asks whether the process exists.
        while unsafe { libc::kill(self.0, 0) } == 0 {
            if Instant::now() >= deadline {
                return false;
            }
            std::thread::yield_now();
        }
        true
    }
}
