//! The app's helper supervisor: it starts `agent-heavy supervise`, holds the lifeline for as long as
//! the app lives, reads the status channel strictly and sends commands (ADR 0014, decision 8).
//!
//! * **Lifeline.** The app keeps the write end of a pipe; `supervise` gets the read end as
//!   descriptor 3, named in `AGENT_QUEUE_LIFELINE=3`, and ends every helper when the write end
//!   closes. A crash or a SIGKILL of the app closes it, so no helper outlives the app, and queue
//!   jobs (which have their own owners) keep running.
//! * **Build pinning.** The app does not start `supervise` from a file whose build differs from its
//!   own (`agent-heavy version --build`); it reports that **Restart to finish the update** must
//!   come first. An untracked app (build 0) never compares.
//! * **Status channel.** One JSON object per line on standard output; an unknown field, tag or phase
//!   is an error shown to the operator, never skipped.
//! * **Commands.** One JSON object per line on standard input.

use crate::buildinfo::{self, Pinned};
use crate::client::Client;
use serde::{Deserialize, Serialize};
use std::collections::BTreeMap;
use std::fmt;
use std::fs::File;
use std::io::{BufRead, BufReader, Write};
use std::os::fd::{FromRawFd, OwnedFd, RawFd};
use std::os::unix::process::CommandExt;
use std::process::{Child, ChildStdin, Command, Stdio};
use std::thread;
use std::time::Duration;
use wait_timeout::ChildExt;

/// The descriptor `supervise` reads its lifeline from, and the variable that names it.
const LIFELINE_FD: RawFd = 3;
const LIFELINE_ENV: &str = "AGENT_QUEUE_LIFELINE";
/// How long a graceful stop may take before the child is ended: Go forces its helpers after
/// eight seconds and gives up two seconds later.
const STOP_GRACE: Duration = Duration::from_secs(12);

#[derive(Debug, PartialEq, Eq)]
pub struct SupervisorError(pub String);

impl fmt::Display for SupervisorError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.0)
    }
}

impl std::error::Error for SupervisorError {}

#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum HelperName {
    Queue,
    Resources,
    Remote,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum Phase {
    Starting,
    Running,
    Failed,
    WaitingToRestart,
    Adopted,
    Stopping,
    Stopped,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum StartupState {
    Starting,
    Ready,
    Failed,
}

/// One line of the status channel.
#[derive(Debug, Clone, PartialEq, Deserialize)]
#[serde(tag = "type", rename_all = "lowercase", deny_unknown_fields)]
pub enum Line {
    Helper {
        helper: HelperName,
        phase: Phase,
        #[serde(default)]
        pid: Option<u32>,
        #[serde(default)]
        reason: Option<String>,
    },
    Startup {
        state: StartupState,
        #[serde(default)]
        message: Option<String>,
    },
    Error {
        message: String,
    },
    Stopped,
}

/// Parses one status line, refusing anything the protocol does not define.
pub fn decode_line(text: &str) -> Result<Line, String> {
    serde_json::from_str(text).map_err(|e| {
        format!(
            "The helper supervisor sent a status line this app does not understand ({e}): {text}"
        )
    })
}

/// What the status channel says so far; the tray and the window render it.
#[derive(Debug, Default, Clone, PartialEq)]
pub struct State {
    pub startup: Option<(StartupState, String)>,
    pub helpers: BTreeMap<HelperName, Phase>,
    pub stopped: bool,
    pub last_error: Option<String>,
}

impl State {
    pub fn apply(&mut self, line: &Line) {
        match line {
            Line::Helper { helper, phase, .. } => {
                self.helpers.insert(*helper, *phase);
            }
            Line::Startup { state, message } => {
                self.startup = Some((*state, message.clone().unwrap_or_default()))
            }
            Line::Error { message } => self.last_error = Some(message.clone()),
            Line::Stopped => self.stopped = true,
        }
    }

    /// The line the tray shows while helpers start or fail; nothing once they run.
    pub fn status_line(&self) -> Option<String> {
        match &self.startup {
            Some((StartupState::Starting, message)) => Some(if message.is_empty() {
                "Starting…".into()
            } else {
                message.clone()
            }),
            Some((StartupState::Failed, message)) => Some(if message.is_empty() {
                "Agent Queue could not start its helpers.".into()
            } else {
                message.clone()
            }),
            _ => None,
        }
    }

    pub fn failed(&self) -> bool {
        matches!(self.startup, Some((StartupState::Failed, _)))
    }

    /// **Stop waiting** applies only while a helper is finishing before it is forced.
    pub fn stopping(&self) -> bool {
        self.helpers.values().any(|phase| *phase == Phase::Stopping)
    }
}

/// A command on standard input.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Control {
    Retry,
    StopWaiting,
    PhoneAccess(bool),
    Stop,
}

#[derive(Serialize)]
struct Wire {
    command: &'static str,
    #[serde(skip_serializing_if = "Option::is_none")]
    enabled: Option<bool>,
}

impl Control {
    pub fn encode(self) -> String {
        let (command, enabled) = match self {
            Control::Retry => ("retry", None),
            Control::StopWaiting => ("stop-waiting", None),
            Control::PhoneAccess(on) => ("phone-access", Some(on)),
            Control::Stop => ("stop", None),
        };
        serde_json::to_string(&Wire { command, enabled }).expect("a command is plain data")
    }
}

/// A running `agent-heavy supervise` and the app's end of its lifeline.
pub struct Supervise {
    child: Option<Child>,
    commands: Option<ChildStdin>,
    /// Closing this ends every helper; it stays open exactly as long as the app lives.
    lifeline: Option<File>,
}

impl Supervise {
    /// Checks the build, then starts `supervise` with the lifeline. Status lines arrive on the
    /// returned channel, already decoded; a line that does not decode arrives as an error string.
    /// `env` adds variables for the child, such as a private state directory in tests.
    pub fn start(
        client: &Client,
        env: &[(String, String)],
    ) -> Result<(Self, async_channel::Receiver<Result<Line, String>>), SupervisorError> {
        let on_disk = client
            .build_on_disk()
            .map_err(|e| SupervisorError(format!("Cannot check the installed build: {e}")))?;
        if buildinfo::compare(buildinfo::embedded(), on_disk) == Pinned::Changed {
            return Err(SupervisorError(
                "Agent Queue was updated. Restart to finish the update.".into(),
            ));
        }
        let (read, write) = lifeline_pipe()
            .map_err(|e| SupervisorError(format!("Cannot create the lifeline: {e}")))?;
        let read_fd = std::os::fd::AsRawFd::as_raw_fd(&read);
        let mut command = Command::new(client.executable());
        command
            .arg("supervise")
            .envs(env.iter().map(|(k, v)| (k, v)))
            .env(LIFELINE_ENV, LIFELINE_FD.to_string());
        command
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::inherit());
        // SAFETY: the closure runs between fork and exec and calls only dup2 and fcntl, which are async-signal-safe.
        unsafe {
            command.pre_exec(move || {
                if read_fd == LIFELINE_FD {
                    let flags = libc::fcntl(LIFELINE_FD, libc::F_GETFD);
                    if flags < 0
                        || libc::fcntl(LIFELINE_FD, libc::F_SETFD, flags & !libc::FD_CLOEXEC) < 0
                    {
                        return Err(std::io::Error::last_os_error());
                    }
                } else if libc::dup2(read_fd, LIFELINE_FD) < 0 {
                    return Err(std::io::Error::last_os_error());
                }
                Ok(())
            });
        }
        let mut child = command.spawn().map_err(|e| {
            SupervisorError(format!(
                "Could not start {} supervise: {e}",
                client.executable().display()
            ))
        })?;
        drop(read);
        let stdout = child
            .stdout
            .take()
            .ok_or_else(|| SupervisorError("supervise has no status channel".into()))?;
        let commands = child.stdin.take();
        let (sender, receiver) = async_channel::unbounded();
        thread::spawn(move || {
            for line in BufReader::new(stdout).lines() {
                let item = match line {
                    Ok(text) => decode_line(&text),
                    Err(e) => Err(format!(
                        "The helper supervisor's status channel failed: {e}"
                    )),
                };
                if sender.send_blocking(item).is_err() {
                    break;
                }
            }
        });
        Ok((
            Self {
                child: Some(child),
                commands,
                lifeline: Some(write),
            },
            receiver,
        ))
    }

    pub fn pid(&self) -> u32 {
        self.child.as_ref().map_or(0, Child::id)
    }

    pub fn send(&mut self, control: Control) -> Result<(), SupervisorError> {
        let pipe = self
            .commands
            .as_mut()
            .ok_or_else(|| SupervisorError("The helper supervisor is no longer running.".into()))?;
        writeln!(pipe, "{}", control.encode())
            .and_then(|()| pipe.flush())
            .map_err(|e| SupervisorError(format!("Could not send {control:?}: {e}")))
    }

    /// Quit: asks for the graceful stop, waits for it, and ends the child if it does not finish.
    /// Queue jobs are not helpers and keep running.
    pub fn stop(mut self) {
        let _ = self.send(Control::Stop);
        self.commands = None;
        if let Some(mut child) = self.child.take() {
            if !matches!(child.wait_timeout(STOP_GRACE), Ok(Some(_))) {
                let _ = child.kill();
                let _ = child.wait();
            }
        }
        self.lifeline = None;
    }
}

impl Drop for Supervise {
    /// A dropped supervisor, as after a crash, closes the lifeline and the command channel: `supervise`
    /// then stops every helper by itself. The child is reaped on a thread, so it never lingers as a zombie.
    fn drop(&mut self) {
        self.commands = None;
        self.lifeline = None;
        if let Some(mut child) = self.child.take() {
            thread::spawn(move || {
                let _ = child.wait();
            });
        }
    }
}

/// A pipe whose read end goes to the child and whose write end the app keeps. Both are close-on-exec,
/// so only the descriptor the child maps to 3 crosses `exec`.
fn lifeline_pipe() -> std::io::Result<(OwnedFd, File)> {
    let mut fds = [0 as libc::c_int; 2];
    // SAFETY: fds has room for the two descriptors pipe2 writes.
    if unsafe { libc::pipe2(fds.as_mut_ptr(), libc::O_CLOEXEC) } < 0 {
        return Err(std::io::Error::last_os_error());
    }
    // SAFETY: pipe2 returned two descriptors that nothing else owns.
    Ok(unsafe { (OwnedFd::from_raw_fd(fds[0]), File::from_raw_fd(fds[1])) })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn status_lines_decode_strictly() {
        assert_eq!(
            decode_line(r#"{"type":"helper","helper":"queue","phase":"running","pid":42}"#)
                .unwrap(),
            Line::Helper {
                helper: HelperName::Queue,
                phase: Phase::Running,
                pid: Some(42),
                reason: None
            }
        );
        assert_eq!(decode_line(r#"{"type":"stopped"}"#).unwrap(), Line::Stopped);
        assert!(decode_line(r#"{"type":"startup","state":"failed","message":"x"}"#).is_ok());
        for bad in [
            r#"{"type":"helper","helper":"queue","phase":"running","surprise":1}"#,
            r#"{"type":"helper","helper":"nobody","phase":"running"}"#,
            r#"{"type":"helper","helper":"queue","phase":"napping"}"#,
            r#"{"type":"unknown"}"#,
            "not json",
        ] {
            assert!(decode_line(bad).is_err(), "{bad}");
        }
    }

    #[test]
    fn startup_words_come_from_the_status_channel() {
        let mut state = State::default();
        state.apply(&decode_line(r#"{"type":"startup","state":"starting"}"#).unwrap());
        assert_eq!(state.status_line().as_deref(), Some("Starting…"));
        state.apply(
            &decode_line(
                r#"{"type":"startup","state":"failed","message":"Cannot start the queue."}"#,
            )
            .unwrap(),
        );
        assert_eq!(
            state.status_line().as_deref(),
            Some("Cannot start the queue.")
        );
        assert!(state.failed());
        state.apply(&decode_line(r#"{"type":"startup","state":"ready"}"#).unwrap());
        assert_eq!(state.status_line(), None);
        state.apply(
            &decode_line(r#"{"type":"helper","helper":"remote","phase":"stopping"}"#).unwrap(),
        );
        assert!(state.stopping());
    }

    #[test]
    fn commands_encode_as_the_protocol_names_them() {
        assert_eq!(Control::Retry.encode(), r#"{"command":"retry"}"#);
        assert_eq!(
            Control::StopWaiting.encode(),
            r#"{"command":"stop-waiting"}"#
        );
        assert_eq!(
            Control::PhoneAccess(true).encode(),
            r#"{"command":"phone-access","enabled":true}"#
        );
        assert_eq!(Control::Stop.encode(), r#"{"command":"stop"}"#);
    }
}
