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
use crate::client::{Client, ClientError};
use crate::setup::{self, Found, Outcome, Reinstall, Report};
use serde::{Deserialize, Serialize};
use std::collections::BTreeMap;
use std::fmt;
use std::fs::File;
use std::io::{BufRead, BufReader, Read, Write};
use std::os::fd::{FromRawFd, OwnedFd, RawFd};
use std::os::unix::process::CommandExt;
use std::process::{Child, ChildStdin, ChildStdout, Command, Stdio};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, mpsc};
use std::thread;
use std::time::{Duration, Instant};
use wait_timeout::ChildExt;

/// The descriptor `supervise` reads its lifeline from, and the variable that names it.
const LIFELINE_FD: RawFd = 3;
const LIFELINE_ENV: &str = "AGENT_QUEUE_LIFELINE";
/// How long a graceful stop may take before the child is ended: Go forces its helpers after
/// eight seconds and gives up two seconds later.
pub const STOP_GRACE: Duration = Duration::from_secs(12);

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
    Stopped {},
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
            Line::Stopped {} => self.stopped = true,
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

    /// A helper is finishing before it is forced.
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

/// The longest status line read; the Mac caps it at 64 KiB too.
const LINE_LIMIT: usize = 65_536;

/// The Mac's sentences for the app's own startup failures (`AgentSupervisor.swift`), without paths.
pub const UNREADABLE_BUILD: &str =
    "The build of the helpers on disk cannot be read, so they were not started. Trying again.";
pub const STOPPED_UNEXPECTEDLY: &str =
    "Agent Queue's helpers stopped unexpectedly. Restarting them.";

pub fn changed_build(on_disk: u32, own: u32) -> String {
    format!(
        "The helpers on disk are build {on_disk} but this app is build {own}. Quit and reopen Agent Queue so the update can finish."
    )
}

fn could_not_start(error: &std::io::Error) -> String {
    format!(
        "Agent Queue could not start its helpers (error {}).",
        error.raw_os_error().unwrap_or(libc::EIO)
    )
}

/// What the build check before a launch decides (ADR 0014, decision 8).
#[derive(Debug, PartialEq, Eq)]
pub enum Gate {
    Launch,
    /// The build on disk could not be read right now: try again at the throttle's pace. `reinstall` says the program itself is
    /// what is wrong (missing, or not answering), which only the package manager repairs.
    Unreadable {
        cause: String,
        reinstall: bool,
    },
    /// An update replaced the files: never launch; Quit and reopen, or Retry, tries again.
    Changed {
        on_disk: u32,
        own: u32,
    },
}

impl Gate {
    pub fn of(own: u32, on_disk: Result<u32, ClientError>) -> Self {
        match on_disk {
            Err(error) => Gate::Unreadable {
                // Only a file that is missing or cannot be run, or one that answers outside the contract, is a damaged install.
                reinstall: matches!(error, ClientError::Missing(_) | ClientError::Contract(_)),
                cause: setup::cause(&error),
            },
            Ok(on_disk) if buildinfo::compare(own, on_disk) == Pinned::Changed => {
                Gate::Changed { on_disk, own }
            }
            Ok(_) => Gate::Launch,
        }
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
    /// Starts `supervise` with the lifeline and returns its status channel. The build check is the
    /// caller's (`Gate`), before every attempt. `env` adds variables for the child, such as a private
    /// state directory in tests.
    pub fn spawn(
        client: &Client,
        env: &[(String, String)],
    ) -> std::io::Result<(Self, ChildStdout)> {
        let (read, write) = lifeline_pipe()?;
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
        let mut child = command.spawn()?;
        drop(read);
        let stdout = child
            .stdout
            .take()
            .ok_or_else(|| std::io::Error::other("supervise has no status channel"))?;
        let commands = child.stdin.take();
        Ok((
            Self {
                child: Some(child),
                commands,
                lifeline: Some(write),
            },
            stdout,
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

    /// Closes only the lifeline, as a crash or a SIGKILL of the app does, leaving the command channel
    /// open so that nothing but the lifeline can be what stops `supervise`.
    pub fn close_lifeline(&mut self) {
        self.lifeline = None;
    }

    /// Waits for `supervise` to exit, which also reaps it, and says whether it did within `limit`.
    pub fn wait_exit(&mut self, limit: Duration) -> bool {
        self.child
            .as_mut()
            .is_some_and(|child| matches!(child.wait_timeout(limit), Ok(Some(_))))
    }

    /// Quit: asks for the graceful stop, waits for it, and ends the child if it does not finish.
    /// Queue jobs are not helpers and keep running.
    pub fn stop(mut self) {
        let _ = self.send(Control::Stop);
        self.end(STOP_GRACE);
    }

    /// Closes the command channel and gives the child `limit` to exit before it is ended.
    fn end(mut self, limit: Duration) {
        self.commands = None;
        if let Some(mut child) = self.child.take()
            && !matches!(child.wait_timeout(limit), Ok(Some(_)))
        {
            let _ = child.kill();
            let _ = child.wait();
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

/// Reads one status line of at most `LINE_LIMIT` bytes. A longer line is discarded through its newline
/// and reported, so one hostile line neither fills memory nor ends the channel.
pub fn read_line(reader: &mut impl BufRead) -> std::io::Result<Option<Result<String, String>>> {
    let mut buffer = Vec::new();
    if reader
        .by_ref()
        .take(LINE_LIMIT as u64 + 1)
        .read_until(b'\n', &mut buffer)?
        == 0
    {
        return Ok(None);
    }
    if buffer.last() != Some(&b'\n') && buffer.len() > LINE_LIMIT {
        let mut skipped = Vec::new();
        loop {
            skipped.clear();
            let count = reader.by_ref().take(8192).read_until(b'\n', &mut skipped)?;
            if count == 0 || skipped.last() == Some(&b'\n') {
                break;
            }
        }
        return Ok(Some(Err(format!(
            "The helper supervisor sent a status line over {} KiB.",
            LINE_LIMIT / 1024
        ))));
    }
    if buffer.last() == Some(&b'\n') {
        buffer.pop();
    }
    Ok(Some(String::from_utf8(buffer).map_err(|_| {
        "The helper supervisor sent a status line that is not UTF-8.".to_string()
    })))
}

// ---- The manager: starts supervise, relaunches it, and keeps the app's view of it. ----

#[derive(Clone)]
pub struct Settings {
    pub client: Client,
    pub env: Vec<(String, String)>,
    /// The least time between two starts of `supervise`, as the Mac's ten seconds.
    pub throttle: Duration,
    /// How long a stopping `supervise` is waited for before it is ended: `STOP_GRACE`.
    pub grace: Duration,
    pub own_build: u32,
}

/// What the tray and the window show of the supervisor.
#[derive(Debug, Clone, PartialEq, Eq, Default)]
pub struct View {
    pub status: Option<String>,
    pub can_retry: bool,
    pub can_stop_waiting: bool,
}

impl View {
    /// The failure to tell now, if any, remembering what was told in `reported`. A failure is told once per
    /// text: "Starting…" between two crashes of a loop does not make the same failure news again, and only a
    /// healthy view (no status, no Retry) lets it be told again.
    pub fn failure_to_tell(&self, reported: &mut Option<String>) -> Option<String> {
        let failure = self.status.clone().filter(|_| self.can_retry);
        match failure {
            None if self.status.is_none() => {
                *reported = None;
                None
            }
            Some(text) if reported.as_ref() != Some(&text) => {
                *reported = Some(text.clone());
                Some(text)
            }
            _ => None,
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Update {
    View(View),
    /// An `error` line: a command `supervise` refused.
    Error(String),
    /// What the last question to Go found, when it is news or the person asked: the setup page renders it.
    Setup(Found),
    /// Quit finished: helpers are stopped and nothing will launch again.
    Stopped,
}

enum Msg {
    Control(Control),
    /// The setup page asks again (Check again, `--setup`).
    CheckSetup,
    /// A question asked with the helpers up has its answer: (the `supervise` it was asked under, outcome, ask again if refused).
    Answered(u64, Outcome, bool),
    Quit,
    Line(u64, Result<Line, String>),
    Exited(u64),
}

#[derive(Clone)]
pub struct Handle {
    messages: mpsc::Sender<Msg>,
    /// Set before Quit is sent, so a launch that is mid-check when Quit arrives still sees it.
    quitting: Arc<AtomicBool>,
    /// A check is queued and not yet begun: asking again meanwhile adds nothing, so one question is never asked twice at once.
    check_queued: Arc<AtomicBool>,
}

impl Handle {
    pub fn retry(&self) {
        let _ = self.messages.send(Msg::Control(Control::Retry));
    }
    pub fn stop_waiting(&self) {
        let _ = self.messages.send(Msg::Control(Control::StopWaiting));
    }
    /// Asks the setup question now and publishes the answer as an `Update::Setup`, even when it is the one already shown.
    /// With the helpers down this is the launch attempt itself; with them up, only the question.
    pub fn check_setup(&self) {
        if !self.check_queued.swap(true, Ordering::SeqCst) {
            let _ = self.messages.send(Msg::CheckSetup);
        }
    }
    pub fn phone_access(&self, enabled: bool) {
        let _ = self
            .messages
            .send(Msg::Control(Control::PhoneAccess(enabled)));
    }
    /// Stops the helpers and ends the manager; `Update::Stopped` follows and nothing launches after
    /// this call. False when the manager is already gone, so no `Stopped` will come and the caller
    /// must end the app itself.
    pub fn quit(&self) -> bool {
        self.quitting.store(true, Ordering::SeqCst);
        self.messages.send(Msg::Quit).is_ok()
    }
}

struct Manager {
    settings: Settings,
    updates: async_channel::Sender<Update>,
    inbox: mpsc::Receiver<Msg>,
    outbox: mpsc::Sender<Msg>,
    quitting: Arc<AtomicBool>,
    running: Option<Supervise>,
    generation: u64,
    last_start: Option<Instant>,
    /// When the next launch is due; None while one runs or none is wanted.
    due: Option<Instant>,
    wanted: bool,
    /// An app-side failure (build, spawn, unexpected exit); it outranks the status channel's startup line.
    failure: Option<String>,
    state: State,
    last_view: Option<View>,
    /// The refusal line of a question asked with the helpers up (the helpers' own status lines must not wipe it).
    setup_line: Option<String>,
    /// What the setup page was last told, and whether the person asked for an answer that is still to come.
    last_setup: Option<Outcome>,
    /// How many refusals in a row, whatever their reasons: the second makes a refusal stand.
    refusals: u32,
    asked: bool,
    /// A question is on its way on its own thread (asked with the helpers up): one at a time. A launch attempt asks on the manager's
    /// thread and does not look at it; the two can overlap for a moment after a crash, which only repeats a read.
    questioning: bool,
    /// While helpers run, a refusal is asked again at the throttle until it clears: when.
    recheck: Option<Instant>,
    check_queued: Arc<AtomicBool>,
    /// Quit was asked for and `supervise` is stopping: when the app stops waiting for it.
    closing: Option<Instant>,
}

/// Starts the manager on its own thread. Every blocking step (the build check, reading the status
/// channel, the graceful stop) happens there, so the window's main loop never waits on one.
pub fn start(
    settings: Settings,
    updates: async_channel::Sender<Update>,
) -> (Handle, thread::JoinHandle<()>) {
    let (outbox, inbox) = mpsc::channel();
    let quitting = Arc::new(AtomicBool::new(false));
    let check_queued = Arc::new(AtomicBool::new(false));
    let handle = Handle {
        messages: outbox.clone(),
        quitting: quitting.clone(),
        check_queued: check_queued.clone(),
    };
    let mut manager = Manager {
        closing: None,
        settings,
        updates,
        inbox,
        outbox,
        quitting,
        running: None,
        generation: 0,
        last_start: None,
        due: Some(Instant::now()),
        wanted: true,
        failure: None,
        state: State::default(),
        last_view: None,
        setup_line: None,
        last_setup: None,
        refusals: 0,
        asked: false,
        questioning: false,
        recheck: None,
        check_queued,
    };
    let thread = thread::spawn(move || manager.run());
    (handle, thread)
}

/// Answers for a question's thread even if it dies: a panic still ends in an answer, so asking never stops working.
struct Answering {
    outbox: mpsc::Sender<Msg>,
    generation: u64,
    sent: bool,
}

impl Drop for Answering {
    fn drop(&mut self) {
        if !self.sent {
            let _ = self.outbox.send(Msg::Answered(
                self.generation,
                Outcome::Needs(Report::unavailable(
                    "Setup's question stopped unexpectedly.",
                    Reinstall::No,
                )),
                true,
            ));
        }
    }
}

/// The question of every attempt and every check, with the helpers up or down: the build check first (a mismatch is told as one, and
/// the old app never runs a newer build's `setup`), then Go's `setup next`, with `agent-heavy setup` when it says `install`. It
/// launches nothing. The flag says whether a refusal is asked again at the throttle (a mismatch is not: it waits for a restart).
fn ask(settings: &Settings, cancel: &AtomicBool) -> (Outcome, bool) {
    match Gate::of(settings.own_build, settings.client.build_on_disk()) {
        Gate::Unreadable { cause, reinstall } => (
            Outcome::Needs(
                Report::unavailable(
                    UNREADABLE_BUILD,
                    if reinstall {
                        Reinstall::Yes
                    } else {
                        Reinstall::No
                    },
                )
                .with_cause(cause),
            ),
            true,
        ),
        Gate::Changed { on_disk, own } => (
            Outcome::Needs(Report::unavailable(
                changed_build(on_disk, own),
                Reinstall::IfItStays,
            )),
            false,
        ),
        Gate::Launch => (setup::check(&settings.client, &settings.env, cancel), true),
    }
}

impl Manager {
    fn run(&mut self) {
        loop {
            // The manager holds a sender itself (`outbox`), so its inbox never disconnects. It wakes for the next launch while no
            // `supervise` runs, and for the next question about a refusal while one does.
            let wake = if self.closing.is_some() {
                self.closing
            } else if self.running.is_none() {
                self.due.filter(|_| self.wanted)
            } else {
                self.recheck
            };
            let message = match wake {
                Some(at) => self
                    .inbox
                    .recv_timeout(at.saturating_duration_since(Instant::now()))
                    .ok(),
                None => Some(
                    self.inbox
                        .recv()
                        .expect("the manager holds a sender of its own inbox"),
                ),
            };
            match message {
                None if self.closing.is_some() => return self.closed(),
                None if self.running.is_none() => self.attempt(),
                None => self.recheck_setup(),
                Some(Msg::Quit) => {
                    self.wanted = false;
                    self.due = None;
                    // The status is read until `supervise` is gone: only now does it accept **Stop waiting**.
                    let asked = self
                        .running
                        .as_mut()
                        .is_some_and(|running| running.send(Control::Stop).is_ok());
                    if !asked {
                        return self.closed();
                    }
                    self.closing = Some(Instant::now() + self.settings.grace);
                }
                Some(Msg::Control(control)) => self.control(control),
                // Nothing is asked or launched once Quit is under way.
                Some(Msg::CheckSetup | Msg::Answered(..)) if self.closing.is_some() => {}
                Some(Msg::CheckSetup) => self.check_setup(),
                Some(Msg::Answered(generation, outcome, again)) => {
                    self.answered(generation, outcome, again)
                }
                Some(Msg::Line(generation, line)) if generation == self.generation => {
                    self.line(line);
                    if self.closing.is_some() && self.state.stopped {
                        return self.closed();
                    }
                }
                Some(Msg::Exited(generation)) if generation == self.generation => {
                    if self.closing.is_some() {
                        return self.closed();
                    }
                    self.exited()
                }
                Some(_) => {}
            }
        }
    }

    /// Ends what is left of `supervise` within the stop's grace and says the manager is done.
    fn closed(&mut self) {
        if let Some(running) = self.running.take() {
            let left = self.closing.map_or(Duration::ZERO, |at| {
                at.saturating_duration_since(Instant::now())
            });
            running.end(left);
        }
        let _ = self.updates.send_blocking(Update::Stopped);
    }

    fn control(&mut self, control: Control) {
        if let Some(running) = self.running.as_mut() {
            if let Err(error) = running.send(control) {
                eprintln!("agent-queue: {error}");
            }
        } else if control == Control::Retry {
            // An app-side failure has no `supervise` to ask: Retry tries the launch now.
            self.wanted = true;
            self.due = Some(Instant::now());
        }
    }

    fn line(&mut self, line: Result<Line, String>) {
        match line {
            Ok(Line::Error { message }) => {
                eprintln!("agent-queue: the helper supervisor refused a command: {message}");
                let _ = self.updates.send_blocking(Update::Error(message));
            }
            Ok(line) => {
                self.failure = None;
                self.state.apply(&line);
                self.publish();
            }
            Err(text) => {
                eprintln!("agent-queue: {text}");
                let _ = self.updates.send_blocking(Update::Error(text));
            }
        }
    }

    fn exited(&mut self) {
        // Dropping reaps the child. Its helpers ended with it, so it is relaunched after the throttle,
        // measured from its own start.
        self.running = None;
        self.state = State::default();
        self.setup_line = None;
        if self.wanted {
            // The helpers' own failure, as on main: the line only. It is no answer to a setup question, so it is neither a
            // refusal to count nor something the setup page says; the attempt that follows asks again.
            self.failure = Some(STOPPED_UNEXPECTEDLY.to_string());
            self.schedule();
        }
        self.publish();
    }

    /// The next launch is due a throttle after the previous start.
    fn schedule(&mut self) {
        self.due = Some(
            self.last_start
                .map_or_else(Instant::now, |start| start + self.settings.throttle),
        );
    }

    /// One attempt to start the helpers: the build check, then Go's question, then `supervise`. Every exit of it has exactly one
    /// outcome, which `settle` tells the startup line and the setup page alike.
    fn attempt(&mut self) {
        self.due = None;
        self.recheck = None;
        let (outcome, again) = ask(&self.settings, &self.quitting);
        // The check can take seconds, and Quit can arrive meanwhile: nothing launches after it.
        if self.quitting.load(Ordering::SeqCst) {
            return;
        }
        if !again {
            // A real mismatch waits for the update to finish: Retry, or the next launch, tries again.
            self.wanted = false;
        }
        match outcome {
            Outcome::Needs(_) => {
                self.settle(outcome);
                if again {
                    // The throttle runs from the end of a check that was slow, as it did on main for a build that could not be read.
                    self.last_start = Some(Instant::now());
                    self.schedule();
                }
            }
            // Cleared: the outcome of the attempt is whether the helpers start. The throttle runs from the start, not from the checks
            // before it, which a loaded host can make slow.
            Outcome::Clear => {
                self.last_start = Some(Instant::now());
                match self.launch() {
                    Ok(()) => {
                        self.settle(Outcome::Clear);
                    }
                    Err(error) => {
                        self.settle(Outcome::Needs(Report::unavailable(
                            could_not_start(&error),
                            Reinstall::No,
                        )));
                        self.schedule();
                    }
                }
            }
        }
        self.publish();
    }

    /// Starts `supervise`.
    fn launch(&mut self) -> std::io::Result<()> {
        let (supervise, stdout) = Supervise::spawn(&self.settings.client, &self.settings.env)?;
        self.generation += 1;
        // The failure stays up until the new `supervise` says its first line, so a crash loop is
        // one failure shown repeatedly and not a failure and a healthy view alternating.
        self.state = State::default();
        self.running = Some(supervise);
        let (generation, outbox) = (self.generation, self.outbox.clone());
        thread::spawn(move || {
            let mut reader = BufReader::new(stdout);
            while let Ok(Some(text)) = read_line(&mut reader) {
                let line = text.and_then(|text| decode_line(&text));
                if outbox.send(Msg::Line(generation, line)).is_err() {
                    return;
                }
            }
            let _ = outbox.send(Msg::Exited(generation));
        });
        Ok(())
    }

    /// The setup page's question. With the helpers down the launch attempt is the question, made now and not at the throttle.
    /// With them up the question runs on a thread of its own (it can be slow), so Quit, Retry and the status lines are served
    /// meanwhile, and a refusal is asked again at the throttle until it clears.
    fn check_setup(&mut self) {
        self.check_queued.store(false, Ordering::SeqCst);
        self.asked = true;
        if self.running.is_none() && !self.quitting.load(Ordering::SeqCst) {
            self.wanted = true;
            self.due = Some(Instant::now());
            return;
        }
        self.start_question();
    }

    fn recheck_setup(&mut self) {
        self.recheck = None;
        self.start_question();
    }

    /// One question at a time: while one is on its way, its answer serves a person who asks meanwhile too.
    fn start_question(&mut self) {
        if self.questioning || self.quitting.load(Ordering::SeqCst) {
            return;
        }
        self.questioning = true;
        let (settings, quitting, outbox, generation) = (
            self.settings.clone(),
            self.quitting.clone(),
            self.outbox.clone(),
            self.generation,
        );
        let answer = Answering {
            outbox: outbox.clone(),
            generation,
            sent: false,
        };
        // If no thread can be had, the closure is dropped with `answer` inside it, and that drop is the one answer (a refusal that is
        // asked again), the same as for a thread that dies.
        let _ = thread::Builder::new().spawn(move || {
            let mut answer = answer;
            let (outcome, again) = ask(&settings, &quitting);
            answer.sent = true;
            let _ = answer
                .outbox
                .send(Msg::Answered(generation, outcome, again));
        });
    }

    fn answered(&mut self, generation: u64, outcome: Outcome, again: bool) {
        self.questioning = false;
        // Under another `supervise`, or none, this answer is old and is dropped. An attempt that comes after it asks for itself, but one
        // that came before it has gone by: a person waiting is asked for again, so Check again is never left on "Checking…".
        if generation != self.generation
            || self.running.is_none()
            || self.quitting.load(Ordering::SeqCst)
        {
            if self.asked && self.running.is_some() && !self.quitting.load(Ordering::SeqCst) {
                self.start_question();
            }
            return;
        }
        if self.settle(outcome) && again {
            self.recheck = Some(Instant::now() + self.settings.throttle);
        }
        self.publish();
    }

    /// The one outcome of an attempt or a question. The startup line and the setup page both read it, so neither can say what the
    /// other does not: a refusal is the line (with the helpers up, in place of their ordinary line, never over their failure) and a refusal for the page; a clear outcome takes a
    /// refusal that was told with the helpers up away. True when it is a refusal.
    fn settle(&mut self, outcome: Outcome) -> bool {
        let refused = match &outcome {
            Outcome::Needs(report) => {
                if self.running.is_some() {
                    self.setup_line = Some(report.status_line());
                } else {
                    self.failure = Some(report.status_line());
                }
                true
            }
            Outcome::Clear => {
                self.setup_line = None;
                false
            }
        };
        self.publish_setup(outcome);
        refused
    }

    /// Tells the setup page what was found. The refusals are counted here, in a row and whatever their reasons: the second makes
    /// one stand (`standing`, which opens the page). A result is told when it changes, when a refusal first stands, or when the
    /// person is waiting for it; further sightings of the same result are not told.
    fn publish_setup(&mut self, outcome: Outcome) {
        let asked = std::mem::take(&mut self.asked);
        let refused = matches!(outcome, Outcome::Needs(_));
        self.refusals = if refused { self.refusals + 1 } else { 0 };
        // A mismatch waits for a restart and is the update flow: it stands only for a person who asked.
        let mismatch = matches!(&outcome, Outcome::Needs(r) if r.reinstall == Reinstall::IfItStays);
        let standing = refused && self.refusals >= 2 && (!mismatch || asked);
        let news = self.last_setup.as_ref() != Some(&outcome) || (standing && self.refusals == 2);
        self.last_setup = Some(outcome.clone());
        if asked || news {
            let _ = self
                .updates
                .send_blocking(Update::Setup(Found { outcome, standing }));
        }
    }

    fn publish(&mut self) {
        let view = View {
            // Two facts: the helpers' own failure, and a refusal of setup. The helpers' failure is told when it is current, and never
            // with the refusal's words.
            status: self
                .failure
                .clone()
                .or_else(|| {
                    self.state
                        .failed()
                        .then(|| self.state.status_line())
                        .flatten()
                })
                .or_else(|| self.setup_line.clone())
                .or_else(|| self.state.status_line()),
            // Retry asks a running `supervise` only when it reported the failure; the app's own failure has
            // nothing to ask while a new `supervise` is starting.
            can_retry: (self.failure.is_some() && self.running.is_none()) || self.state.failed(),
            // Go refuses `stop-waiting` unless everything is stopping, which is Quit: a helper that finishes because
            // phone access was turned off is not waited for by anyone.
            can_stop_waiting: self.closing.is_some() && self.state.stopping(),
        };
        if self.last_view.as_ref() != Some(&view) {
            self.last_view = Some(view.clone());
            let _ = self.updates.send_blocking(Update::View(view));
        }
    }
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
        assert_eq!(
            decode_line(r#"{"type":"stopped"}"#).unwrap(),
            Line::Stopped {}
        );
        assert!(decode_line(r#"{"type":"startup","state":"failed","message":"x"}"#).is_ok());
        for bad in [
            r#"{"type":"helper","helper":"queue","phase":"running","surprise":1}"#,
            r#"{"type":"helper","helper":"nobody","phase":"running"}"#,
            r#"{"type":"helper","helper":"queue","phase":"napping"}"#,
            r#"{"type":"unknown"}"#,
            r#"{"type":"stopped","extra":1}"#,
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

    #[test]
    fn a_crash_loop_is_told_once_and_a_healthy_start_lets_it_be_told_again() {
        let view = |status: Option<&str>, can_retry| View {
            status: status.map(String::from),
            can_retry,
            can_stop_waiting: false,
        };
        let crash = view(Some(STOPPED_UNEXPECTEDLY), true);
        let mut reported = None;
        assert_eq!(
            crash.failure_to_tell(&mut reported).as_deref(),
            Some(STOPPED_UNEXPECTEDLY)
        );
        assert_eq!(
            view(Some("Starting…"), false).failure_to_tell(&mut reported),
            None
        );
        assert_eq!(
            crash.failure_to_tell(&mut reported),
            None,
            "the same failure after Starting… is not news"
        );
        assert_eq!(view(None, false).failure_to_tell(&mut reported), None);
        assert_eq!(
            crash.failure_to_tell(&mut reported).as_deref(),
            Some(STOPPED_UNEXPECTEDLY),
            "after a healthy view it is"
        );
    }

    #[test]
    fn the_build_gate_decides_before_every_launch() {
        let unreadable = || Err(ClientError::Contract("x".into()));
        assert_eq!(Gate::of(7, Ok(7)), Gate::Launch);
        assert_eq!(
            Gate::of(0, Ok(9)),
            Gate::Launch,
            "an untracked app never compares"
        );
        assert_eq!(Gate::of(7, Ok(8)), Gate::Changed { on_disk: 8, own: 7 });
        assert_eq!(
            Gate::of(7, unreadable()),
            Gate::Unreadable {
                cause: ClientError::Contract("x".into()).to_string(),
                reinstall: true
            }
        );
        // Only a file that is missing or cannot be run is a damaged install: a slow one, a start that failed for a passing reason and
        // a process that was killed are failed attempts.
        for passing in [
            ClientError::Deadline(Duration::from_secs(8)),
            ClientError::Unavailable("Could not start x: Resource temporarily unavailable".into()),
            ClientError::Failed("killed".into()),
        ] {
            assert!(matches!(
                Gate::of(7, Err(passing)),
                Gate::Unreadable {
                    reinstall: false,
                    ..
                }
            ));
        }
        assert!(matches!(
            Gate::of(7, Err(ClientError::Missing("gone".into()))),
            Gate::Unreadable {
                reinstall: true,
                ..
            }
        ));
        assert_eq!(
            Gate::of(7, Err(ClientError::Deadline(Duration::from_secs(8)))),
            Gate::Unreadable {
                cause: "It did not answer within 8 seconds.".into(),
                reinstall: false
            }
        );
    }

    #[test]
    fn startup_sentences_are_the_macs_and_name_no_path() {
        for text in [
            UNREADABLE_BUILD,
            STOPPED_UNEXPECTEDLY,
            &changed_build(8, 7),
            &could_not_start(&std::io::Error::from_raw_os_error(2)),
        ] {
            assert!(!text.contains('/'), "{text}");
        }
        assert_eq!(
            could_not_start(&std::io::Error::from_raw_os_error(2)),
            "Agent Queue could not start its helpers (error 2)."
        );
    }

    #[test]
    fn a_status_line_over_the_limit_is_discarded_and_the_next_one_still_reads() {
        let mut input = Vec::new();
        input.extend(std::iter::repeat_n(b'x', LINE_LIMIT + 10));
        input.extend(b"\n{\"type\":\"stopped\"}\n");
        let mut reader = std::io::Cursor::new(input);
        assert!(read_line(&mut reader).unwrap().unwrap().is_err());
        assert_eq!(
            read_line(&mut reader).unwrap().unwrap().unwrap(),
            r#"{"type":"stopped"}"#
        );
        assert!(read_line(&mut reader).unwrap().is_none());
    }
}
