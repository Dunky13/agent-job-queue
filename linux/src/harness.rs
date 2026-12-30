//! Runs an agent harness for Ask agent the way ADR 0007 and spec section 8.3 say, and the Mac's `AssistHarness` does: an argv with
//! an absolute executable and no shell, the prompt on standard input, a new private directory (0700) as the working directory,
//! a minimal environment, its own process group, a timeout and a 1 MiB output cap. On a timeout, an overflow or a Stop the
//! whole process group is killed. Nothing here knows what the answer means: the bytes go to Go (`assist parse`).

use std::ffi::OsString;
use std::io::{Read, Write};
use std::os::unix::ffi::OsStringExt;
use std::os::unix::process::CommandExt;
use std::path::{Path, PathBuf};
use std::process::{Command as Process, Stdio};
use std::sync::mpsc::{self, RecvTimeoutError};
use std::sync::{Arc, Condvar, Mutex, MutexGuard};
use std::thread;
use std::time::Duration;

/// 5 minutes, then the harness and everything it started are killed.
pub const TIMEOUT: Duration = Duration::from_secs(300);
/// 1 MiB of standard output.
pub const OUTPUT_LIMIT: usize = 1 << 20;
/// The last 2 KiB of standard error is kept for the message.
pub const ERROR_LIMIT: usize = 2_048;
/// How long to wait for the pipes after the harness is gone: a grandchild that left the process group can hold one open.
const PIPES_GRACE: Duration = Duration::from_secs(5);

/// The variables a harness gets (the supervisor's allowlist, spec section 8.3); `PATH` is made, not copied.
const ENVIRONMENT: [&str; 5] = ["HOME", "USER", "LOGNAME", "TMPDIR", "LANG"];

/// The harness's directory first, so a script harness finds its interpreter beside it.
const SYSTEM_PATH: &str = "/usr/bin:/bin:/usr/sbin:/sbin";

/// One harness run: its argv and the exact bytes for its standard input.
#[derive(Debug, Clone)]
pub struct Run {
    pub command: Vec<String>,
    pub prompt: Vec<u8>,
}

/// Why a run gave no answer.
#[derive(Debug, PartialEq, Eq)]
pub enum Failure {
    /// The operator pressed Stop (or closed the sheet): not an error to show.
    Stopped,
    /// What to tell the operator, in plain words.
    Message(String),
}

#[derive(Default)]
struct Inner {
    /// The harness's process group, from its start until this run has cleaned up.
    group: Option<i32>,
    stopped: bool,
    /// A run has started and has not yet cleaned up after itself, its working directory included.
    running: bool,
}

#[derive(Default)]
struct Shared {
    inner: Mutex<Inner>,
    done: Condvar,
}

/// Stops one run from another thread: kills the harness's process group, and refuses to start one that has not started yet.
#[derive(Clone, Default)]
pub struct Stopper(Arc<Shared>);

impl Stopper {
    fn lock(&self) -> MutexGuard<'_, Inner> {
        self.0.inner.lock().unwrap_or_else(|e| e.into_inner())
    }

    /// Stops the run, then waits (up to `limit`) until it has cleaned up after itself: for the app's Quit, which must not end
    /// before the harness's working directory is removed.
    pub fn stop_and_wait(&self, limit: Duration) {
        self.stop();
        let inner = self.lock();
        let _ = self
            .0
            .done
            .wait_timeout_while(inner, limit, |inner| inner.running)
            .unwrap_or_else(|e| e.into_inner());
    }

    /// The run is over and its directory is gone.
    fn finish(&self) {
        self.lock().running = false;
        self.0.done.notify_all();
    }

    pub fn stop(&self) {
        let mut inner = self.lock();
        inner.stopped = true;
        if let Some(group) = inner.group {
            kill_group(group);
        }
    }

    /// Whether the operator has pressed Stop (or closed the sheet) for this run.
    pub fn stopped(&self) -> bool {
        self.lock().stopped
    }
}

fn kill_group(group: i32) {
    // SAFETY: a negative pid names a process group. Callers signal the harness's own group only while its leader is still
    // unreaped (its pid and group id cannot be reused until it is), and never with 0, which would name the caller's own group.
    unsafe {
        libc::kill(-group, libc::SIGKILL);
    }
}

/// The command as one line a shell would read back to the same argv (the Mac's `AssistHarness.display`).
pub fn display(command: &[String]) -> String {
    command
        .iter()
        .map(|argument| {
            let plain = !argument.is_empty()
                && argument
                    .chars()
                    .all(|c| c.is_ascii_alphanumeric() || "-_./:=@%+,".contains(c));
            if plain {
                argument.clone()
            } else {
                format!("'{}'", argument.replace('\'', "'\\''"))
            }
        })
        .collect::<Vec<_>>()
        .join(" ")
}

/// The environment a harness gets from the one given: the allowlist, and `PATH` as the harness's directory then the system's.
pub fn child_environment(
    from: impl Fn(&str) -> Option<String>,
    executable: &str,
) -> Vec<(String, String)> {
    let mut out: Vec<(String, String)> = ENVIRONMENT
        .iter()
        .filter_map(|name| from(name).map(|value| ((*name).to_string(), value)))
        .collect();
    let directory = Path::new(executable)
        .parent()
        .map(|p| p.to_string_lossy().into_owned())
        .unwrap_or_default();
    out.push(("PATH".into(), format!("{directory}:{SYSTEM_PATH}")));
    out
}

/// This process's environment, narrowed.
pub fn process_environment(executable: &str) -> Vec<(String, String)> {
    child_environment(|name| std::env::var(name).ok(), executable)
}

/// A new directory only this user can open (`mkdtemp` makes it 0700), under the temporary directory.
pub fn private_directory() -> Result<PathBuf, String> {
    let mut template = std::env::temp_dir()
        .join("agent-assist.XXXXXX")
        .into_os_string()
        .into_vec();
    template.push(0);
    // SAFETY: the buffer is NUL-terminated, writable and ends in XXXXXX, which is all `mkdtemp` needs; it rewrites those six bytes.
    let made = unsafe { libc::mkdtemp(template.as_mut_ptr().cast()) };
    if made.is_null() {
        return Err("Could not create a private directory for the harness.".into());
    }
    template.pop();
    Ok(PathBuf::from(OsString::from_vec(template)))
}

/// A private directory that is removed when it goes out of scope.
pub struct Private(PathBuf);

impl Private {
    pub fn new() -> Result<Self, String> {
        private_directory().map(Self)
    }

    pub fn path(&self) -> &Path {
        &self.0
    }
}

impl Drop for Private {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.0);
    }
}

fn spoken(duration: Duration) -> String {
    let seconds = duration.as_secs();
    let (minutes, rest) = (seconds / 60, seconds % 60);
    if minutes > 0 && rest == 0 {
        format!("{minutes} minutes")
    } else if seconds == 1 {
        "1 second".into()
    } else {
        format!("{seconds} seconds")
    }
}

/// Reads a pipe to its end, keeping at most `limit` bytes of the front (`from_end` false: past it the harness is killed) or the
/// last `limit` bytes (`from_end` true), and signals when it is done.
fn read_pipe(
    mut pipe: impl Read + Send + 'static,
    kept: Arc<Mutex<Vec<u8>>>,
    limit: usize,
    from_end: bool,
    on_overflow: impl Fn() + Send + 'static,
    done: mpsc::Sender<()>,
) {
    thread::spawn(move || {
        let mut chunk = [0_u8; 65_536];
        while let Ok(count) = pipe.read(&mut chunk) {
            if count == 0 {
                break;
            }
            let mut kept = kept.lock().unwrap_or_else(|e| e.into_inner());
            kept.extend_from_slice(&chunk[..count]);
            if from_end {
                let excess = kept.len().saturating_sub(limit);
                kept.drain(..excess);
            } else if kept.len() > limit {
                drop(kept);
                on_overflow();
                break;
            }
        }
        let _ = done.send(());
    });
}

/// Runs the harness and returns what it wrote to standard output. `environment` is the whole of the child's environment.
pub fn run(
    run: &Run,
    timeout: Duration,
    environment: &[(String, String)],
    stopper: &Stopper,
) -> Result<Vec<u8>, Failure> {
    let directory = Private::new().map_err(Failure::Message)?;
    let result = run_in(run, timeout, environment, stopper, directory.path());
    // The directory goes before the run is announced as over, so `stop_and_wait` returns with it gone.
    drop(directory);
    stopper.finish();
    result
}

fn run_in(
    run: &Run,
    timeout: Duration,
    environment: &[(String, String)],
    stopper: &Stopper,
    directory: &Path,
) -> Result<Vec<u8>, Failure> {
    let message = |text: &str| Failure::Message(text.to_string());
    let Some(executable) = run.command.first().filter(|e| e.starts_with('/')) else {
        return Err(message(
            "The assist command must start with an absolute path.",
        ));
    };
    let overflow = Arc::new(Mutex::new(false));
    let (mut child, group) = {
        // Held across the spawn, so a Stop that comes now either refuses the run or finds its group.
        let mut inner = stopper.lock();
        if inner.stopped {
            return Err(Failure::Stopped);
        }
        let mut process = Process::new(executable);
        process
            .args(&run.command[1..])
            .current_dir(directory)
            .env_clear()
            .envs(environment.iter().map(|(k, v)| (k, v)))
            // The harness leads its own process group, so one signal also reaches everything it starts.
            .process_group(0)
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::piped());
        die_with_the_app(&mut process);
        let mut child = process
            .spawn()
            .map_err(|e| Failure::Message(format!("Could not start the harness: {e}")))?;
        let Ok(group) = i32::try_from(child.id()) else {
            let _ = child.kill();
            let _ = child.wait();
            return Err(message("The harness could not be started safely."));
        };
        inner.group = Some(group);
        inner.running = true;
        (child, group)
    };
    let (done, finished) = mpsc::channel();
    let output = Arc::new(Mutex::new(Vec::new()));
    let errors = Arc::new(Mutex::new(Vec::new()));
    if let Some(stdout) = child.stdout.take() {
        let (stopper, flag) = (stopper.clone(), Arc::clone(&overflow));
        read_pipe(
            stdout,
            Arc::clone(&output),
            OUTPUT_LIMIT,
            false,
            move || {
                *flag.lock().unwrap_or_else(|e| e.into_inner()) = true;
                // Killing the group is the same call a Stop makes, and it is safe while the harness is unreaped.
                let inner = stopper.lock();
                if let Some(group) = inner.group {
                    kill_group(group);
                }
            },
            done.clone(),
        );
    }
    if let Some(stderr) = child.stderr.take() {
        read_pipe(
            stderr,
            Arc::clone(&errors),
            ERROR_LIMIT,
            true,
            || {},
            done.clone(),
        );
    }
    drop(done);
    if let Some(mut stdin) = child.stdin.take() {
        let prompt = run.prompt.clone();
        // A harness that never reads must not hold the deadline: the writer ends when the harness does (the pipe breaks).
        thread::spawn(move || {
            let _ = stdin.write_all(&prompt);
        });
    }
    // The leader is waited for without being reaped: until the group is dealt with its pid, and so its group id, cannot be reused.
    let (exited_tx, exited) = mpsc::channel();
    let pid = child.id();
    thread::spawn(move || {
        wait_exited(pid);
        let _ = exited_tx.send(());
    });
    let timed_out = exited.recv_timeout(timeout) == Err(RecvTimeoutError::Timeout);
    if timed_out {
        stopper.stop_group_of(group);
        let _ = exited.recv();
    }
    {
        // Whatever the harness started in its group goes with it. After this a late Stop has no group to signal, so nothing is
        // signalled once the leader is reaped.
        let mut inner = stopper.lock();
        kill_group(group);
        inner.group = None;
    }
    let status = child.wait().ok();
    // Both pipes end once nothing holds them; a process that left the group may, so the wait is bounded.
    for _ in 0..2 {
        if finished.recv_timeout(PIPES_GRACE).is_err() {
            break;
        }
    }
    let overflowed = *overflow.lock().unwrap_or_else(|e| e.into_inner());
    // A run that hit its deadline says so even if Stop came as well: a Stop that worked ends the run before the deadline.
    if timed_out {
        return Err(Failure::Message(format!(
            "The harness did not answer within {} and was stopped.",
            spoken(timeout)
        )));
    }
    if stopper.stopped() {
        return Err(Failure::Stopped);
    }
    if overflowed {
        return Err(message(
            "The harness answer exceeds the 1 MiB limit and was stopped.",
        ));
    }
    let status = status.ok_or_else(|| message("The harness could not be stopped."))?;
    if !status.success() {
        let detail = String::from_utf8_lossy(&errors.lock().unwrap_or_else(|e| e.into_inner()))
            .trim()
            .to_string();
        let how = match std::os::unix::process::ExitStatusExt::signal(&status) {
            Some(signal) => format!("ended by signal {signal}"),
            None => format!("status {}", status.code().unwrap_or(-1)),
        };
        return Err(Failure::Message(if detail.is_empty() {
            format!("The harness failed ({how}).")
        } else {
            format!("The harness failed ({how}).\n{detail}")
        }));
    }
    let out = output.lock().unwrap_or_else(|e| e.into_inner()).clone();
    Ok(out)
}

/// Blocks until the process has exited, leaving it for `Child::wait` to reap.
fn wait_exited(pid: u32) {
    loop {
        // SAFETY: `siginfo_t` is plain data that `waitid` fills in, and WNOWAIT leaves the child unreaped.
        let (result, interrupted) = unsafe {
            let mut info: libc::siginfo_t = std::mem::zeroed();
            let result = libc::waitid(
                libc::P_PID,
                pid as libc::id_t,
                &mut info,
                libc::WEXITED | libc::WNOWAIT,
            );
            (
                result,
                std::io::Error::last_os_error().kind() == std::io::ErrorKind::Interrupted,
            )
        };
        if result == 0 || !interrupted {
            return;
        }
    }
}

/// A harness must not outlive the app that started it, however the app ends: the kernel kills it when this thread, which waits
/// for it for as long as it runs, is gone. (Elsewhere than Linux the app's own Quit stops it.)
#[cfg(target_os = "linux")]
fn die_with_the_app(process: &mut Process) {
    // The parent's pid, as a plain integer: the closure runs between fork and exec, where it may not allocate.
    let parent = std::process::id() as libc::pid_t;
    // SAFETY: `prctl` and `getppid` are async-signal-safe, and the closure touches nothing of the parent's memory.
    unsafe {
        process.pre_exec(move || {
            libc::prctl(libc::PR_SET_PDEATHSIG, libc::SIGKILL as libc::c_ulong);
            // If the app died before the signal was armed, this process was already adopted and the signal would watch the
            // wrong parent: do not start.
            if libc::getppid() != parent {
                return Err(std::io::Error::from_raw_os_error(libc::ESRCH));
            }
            Ok(())
        });
    }
}

#[cfg(not(target_os = "linux"))]
fn die_with_the_app(_process: &mut Process) {}

impl Stopper {
    /// Kills the group of a run that is past its deadline, without marking the run as stopped by the operator.
    fn stop_group_of(&self, group: i32) {
        let inner = self.lock();
        if inner.group == Some(group) {
            kill_group(group);
        }
    }
}
