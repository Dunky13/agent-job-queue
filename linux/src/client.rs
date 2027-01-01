//! The CLI client: one `agent-heavy` invocation per request, the same argv, deadlines and bounds as
//! the macOS client (`native/Client/QueueClient.swift`). Nothing talks to the daemon directly.
//! Standard output and standard error are read apart here, so a warning on standard error can never
//! corrupt the JSON a read parses; a failure shows both.

use crate::agents::{self, Status};
use crate::model::{ActionResult, Advice, Failure, Settings, Snapshot};
use crate::phone;
use crate::updates::{self, Report};
use std::fmt;
use std::io::{Read, Write};
use std::path::{Path, PathBuf};
use std::process::{Child, Command as Process, ExitStatus, Stdio};
use std::sync::atomic::{AtomicBool, Ordering};
use std::thread;
use std::time::{Duration, Instant};
use wait_timeout::ChildExt;

/// The macOS client's bounds: 2 MiB of output, 16 KiB of input.
const OUTPUT_LIMIT: usize = 2_097_152;
const INPUT_LIMIT: usize = 16_384;

#[derive(Debug)]
pub enum ClientError {
    /// The controller is not installed or could not start.
    Unavailable(String),
    /// The controller's file is missing or cannot be run (not found, not permitted, not an executable): only a reinstall repairs it,
    /// unlike a start that failed for a reason that passes (no memory, no process slot, an interrupted call).
    Missing(String),
    /// The deadline passed; jobs continue independently.
    Deadline(Duration),
    /// The response exceeds the display limit.
    Overflow,
    /// The controller exited with a failure; the text is what it said.
    Failed(String),
    /// The controller answered with JSON this app does not understand.
    Contract(String),
    /// Go refused the password itself (`"kind": "password"`), in its own words; the one failure that is about the password field.
    PasswordRefused(String),
}

impl fmt::Display for ClientError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Self::Unavailable(why) | Self::Missing(why) => f.write_str(why),
            Self::Deadline(d) => write!(
                f,
                "The queue did not respond within {} seconds. Jobs continue independently. Refresh to check whether the change was applied.",
                d.as_secs()
            ),
            Self::Overflow => f.write_str("The queue response exceeds the 2 MB display limit."),
            Self::Failed(text) | Self::PasswordRefused(text) => f.write_str(text),
            Self::Contract(why) => write!(
                f,
                "The queue answered with a response this app does not understand: {why}"
            ),
        }
    }
}

impl std::error::Error for ClientError {}

/// The two controllers the app talks to (the Mac's `QueueClient.Controller`): both are installed side by side.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Controller {
    Heavy,
    Remote,
}

/// One controller invocation and its policy.
#[derive(Clone)]
pub struct Command {
    pub controller: Controller,
    pub arguments: Vec<String>,
    pub input: Option<Vec<u8>>,
    pub timeout: Duration,
    /// Decode `{"error": ...}` from a failed controller instead of showing its raw output.
    pub structured_errors: bool,
}

/// What `{:?}` shows of a command: never its input, which can be a password.
impl fmt::Debug for Command {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("Command")
            .field("controller", &self.controller)
            .field("arguments", &self.arguments)
            .field(
                "input",
                &self.input.as_ref().map(|i| format!("<{} bytes>", i.len())),
            )
            .field("timeout", &self.timeout)
            .field("structured_errors", &self.structured_errors)
            .finish()
    }
}

impl Command {
    fn new(arguments: &[&str], timeout_seconds: u64) -> Self {
        Self {
            controller: Controller::Heavy,
            arguments: arguments.iter().map(|a| (*a).to_string()).collect(),
            input: None,
            timeout: Duration::from_secs(timeout_seconds),
            structured_errors: false,
        }
    }

    fn remote(arguments: &[&str], input: Option<Vec<u8>>, timeout_seconds: u64) -> Self {
        Self {
            controller: Controller::Remote,
            input,
            // `agent-remote` refuses as `{"error": ...}`; the person reads the sentence.
            structured_errors: true,
            ..Self::new(arguments, timeout_seconds)
        }
    }

    /// Phone access as the service reports it: `agent-remote status --json`, a read of 8 seconds like the Mac's. With `check_firewall`
    /// Go asks the host firewall again first (the page opening, Refresh); a poll never does, so it runs no firewall tool.
    pub fn remote_status(check_firewall: bool) -> Self {
        if check_firewall {
            Self::remote(&["status", "--json", "--check-firewall"], None, 15)
        } else {
            Self::remote(&["status", "--json"], None, 8)
        }
    }

    /// `agent-remote enable|disable`, answering with the status after the change. 125 seconds, as the Mac's: the controller's own
    /// deadline is 120.
    pub fn remote_enabled(enabled: bool) -> Self {
        Self::remote(&[if enabled { "enable" } else { "disable" }], None, 125)
    }

    /// `agent-remote configure`, with the password as JSON on a private pipe: never an argument, a variable or a file.
    pub fn remote_configure(input: Vec<u8>) -> Self {
        Self::remote(&["configure"], Some(input), 125)
    }

    /// A snapshot read: 8 seconds.
    pub fn status() -> Self {
        Self::new(&["status", "--json"], 8)
    }

    /// The queue-length advice, a read like the status: 8 seconds.
    pub fn advice() -> Self {
        Self::new(&["advice", "--json"], 8)
    }

    /// The headroom and the range Go accepts for it, a read like the status: 8 seconds.
    pub fn settings() -> Self {
        Self::new(&["settings", "get"], 8)
    }

    /// One headroom, saved: `settings set headroom.memory|headroom.cpu PERCENT`, answering with the sentence to show.
    pub fn headroom(key: Headroom, percent: i64) -> Self {
        Self::new(
            &[
                "settings",
                "set",
                key.setting(),
                &percent.to_string(),
                "--json",
            ],
            25,
        )
    }

    /// The queue's own changes: `resume`, `undrain --keep-paused` (Stop draining leaves a pause alone),
    /// `drain --for Nm`, `limit N` and `scheduling MODE`, each answering with the sentence to show.
    pub fn queue_action(action: &QueueAction) -> Self {
        match action {
            QueueAction::Resume => Self::new(&["resume", "--json"], 25),
            QueueAction::Undrain => Self::new(&["undrain", "--keep-paused", "--json"], 25),
            QueueAction::Drain(minutes) => {
                Self::new(&["drain", "--for", &format!("{minutes}m"), "--json"], 25)
            }
            QueueAction::Limit(limit) => Self::new(&["limit", &limit.to_string(), "--json"], 25),
            QueueAction::Scheduling(mode) => Self::new(&["scheduling", mode, "--json"], 25),
        }
    }

    /// The agents' instruction files and whether the queue's section is in each: `agents status --json`. Not discardable, as on
    /// the Mac, so it keeps the 25-second default.
    pub fn agents_status() -> Self {
        Self::new(&["agents", "status", "--json"], 25)
    }

    /// `agents install|remove --runner ID --json`, answering with the status after the change.
    pub fn agents_change(action: &str, runner: &str) -> Self {
        Self::new(&["agents", action, "--runner", runner, "--json"], 25)
    }

    /// `agent-heavy update-check --json`: Go reads the signed feed and decides whether a newer build exists. With `installed_only` it
    /// reads this build's own version and number and touches no network (the page shows them as it opens), so it is a quick read;
    /// the check itself may wait for the network (Go's own deadline is 20 seconds).
    pub fn update_check(installed_only: bool) -> Self {
        if installed_only {
            Self::new(&["update-check", "--installed", "--json"], 8)
        } else {
            Self::new(&["update-check", "--json"], 30)
        }
    }

    /// `agent-heavy version --build`, the number the update check compares.
    pub fn build() -> Self {
        Self::new(&["version", "--build"], 8)
    }

    /// `assist prepare [--runner ID] [--names] --json`: Go builds the redacted report, the exact prompt and the command (Ask agent).
    pub fn assist_prepare(runner: Option<&str>, names: bool) -> Self {
        let mut arguments = vec!["assist".to_string(), "prepare".to_string()];
        if let Some(runner) = runner {
            arguments.extend(["--runner".to_string(), runner.to_string()]);
        }
        if names {
            arguments.push("--names".into());
        }
        arguments.push("--json".into());
        Self {
            arguments,
            ..Self::new(&[], 25)
        }
    }

    /// `assist parse FILE --json`: Go decodes the harness's answer, which the app wrote to a private file.
    pub fn assist_parse(path: &str) -> Self {
        Self::new(&["assist", "parse", path, "--json"], 25)
    }

    /// `profiles ARGS --json` as a read: Go answers a refusal as `{"error": ...}`, in its own words. 25 seconds, as the Mac's.
    pub fn profiles_read(arguments: Vec<String>) -> Self {
        let mut all = vec!["profiles".to_string()];
        all.extend(arguments);
        all.push("--json".into());
        Self {
            arguments: all,
            structured_errors: true,
            ..Self::new(&[], 25)
        }
    }

    /// `profiles merge|split|edit|significance ID --json` with the change as JSON on standard input, as Go reads it. Go answers
    /// a refusal (a stale revision) as `{"error": ...}`, in its own words.
    pub fn profiles_change(operation: &str, id: &str, payload: Vec<u8>) -> Self {
        Self {
            input: Some(payload),
            structured_errors: true,
            ..Self::new(&["profiles", operation, id, "--json"], 25)
        }
    }

    /// An accepted job change (`next`, `last`, `start`, `cancel`, `pause-job` or `resume-job`) answers with the sentence to show.
    pub fn job_action(action: &str, id: i64) -> Self {
        Self::jobs_action(action, &[id])
    }

    /// `next` and `last` take several IDs, which the queue moves as one block or not at all.
    pub fn jobs_action(action: &str, ids: &[i64]) -> Self {
        let ids: Vec<String> = ids.iter().map(i64::to_string).collect();
        let mut arguments = vec![action];
        arguments.extend(ids.iter().map(String::as_str));
        arguments.push("--json");
        Self::new(&arguments, 25)
    }
}

/// A change to the queue itself, not to one job. A mode is the value Go's choice carries, not a list the shell keeps.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum QueueAction {
    Resume,
    Undrain,
    Drain(i64),
    Limit(i64),
    Scheduling(String),
}

/// The two headroom settings Go keeps (`settings set` takes their names).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Headroom {
    Memory,
    Cpu,
}

impl Headroom {
    pub fn setting(self) -> &'static str {
        match self {
            Headroom::Memory => "headroom.memory",
            Headroom::Cpu => "headroom.cpu",
        }
    }
}

#[derive(Debug, Clone)]
pub struct Client {
    executable: PathBuf,
}

impl Client {
    pub fn new(executable: impl Into<PathBuf>) -> Self {
        Self {
            executable: executable.into(),
        }
    }

    /// The `agent-heavy` next to this app, where the packages install both (ADR 0016, `/usr/bin`). There
    /// is no search of `PATH`: the holder check names the packaged paths, so another file is not ours.
    /// A debug build, which only a developer or a test runs, also honors `AGENT_QUEUE_HEAVY`.
    pub fn locate() -> Result<Self, ClientError> {
        let named = if cfg!(debug_assertions) {
            std::env::var_os("AGENT_QUEUE_HEAVY").map(PathBuf::from)
        } else {
            None
        };
        let beside = std::env::current_exe()
            .ok()
            .and_then(|exe| exe.parent().map(|dir| dir.join("agent-heavy")));
        named
            .into_iter()
            .chain(beside)
            .find(|candidate| candidate.is_file())
            .map(Self::new)
            .ok_or_else(|| ClientError::Unavailable("agent-heavy is not installed next to Agent Queue. Install Agent Queue again with your package manager.".into()))
    }

    /// Where `locate` looks, found or not: the file beside the app. An app started without it still runs, so that it can show
    /// the window and the setup page that says what to do (`supervisor`'s build check reports it unreadable); it never runs it.
    pub fn expected() -> Self {
        Self::new(
            std::env::current_exe()
                .ok()
                .and_then(|exe| exe.parent().map(|dir| dir.join("agent-heavy")))
                .unwrap_or_else(|| PathBuf::from("/usr/bin/agent-heavy")),
        )
    }

    pub fn executable(&self) -> &Path {
        &self.executable
    }

    pub fn run(&self, command: &Command) -> Result<Vec<u8>, ClientError> {
        self.run_with(command, &[])
    }

    /// Like `run`, with variables added to the child's environment (a private state directory in tests).
    pub fn run_with(
        &self,
        command: &Command,
        env: &[(String, String)],
    ) -> Result<Vec<u8>, ClientError> {
        self.run_until(command, env, None)
    }

    /// Like `run_with`, and ends the child as soon as `cancel` is set (Quit): the answer is then `Unavailable`. The flag is
    /// looked at between short waits, so the end comes within `CANCEL_SLICE`, never after the whole deadline.
    pub fn run_cancellable(
        &self,
        command: &Command,
        env: &[(String, String)],
        cancel: &AtomicBool,
    ) -> Result<Vec<u8>, ClientError> {
        self.run_until(command, env, Some(cancel))
    }

    fn run_until(
        &self,
        command: &Command,
        env: &[(String, String)],
        cancel: Option<&AtomicBool>,
    ) -> Result<Vec<u8>, ClientError> {
        if command
            .input
            .as_ref()
            .is_some_and(|input| input.len() > INPUT_LIMIT)
        {
            return Err(ClientError::Unavailable(
                "Controller input exceeds the private-pipe limit.".into(),
            ));
        }
        let executable = match command.controller {
            Controller::Heavy => self.executable.clone(),
            // `agent-remote` is installed beside `agent-heavy`, and a test stand-in sits beside the stand-in it replaces.
            Controller::Remote => self.executable.with_file_name("agent-remote"),
        };
        let mut process = Process::new(&executable);
        process
            .args(&command.arguments)
            .envs(env.iter().map(|(k, v)| (k, v)));
        if command.controller == Controller::Remote && !cfg!(debug_assertions) {
            // A release build never lets a variable of the session send phone access to a test mode's directories: every
            // `AGENT_REMOTE_` variable and the installer's test signal go, by prefix, so no list here can drift from Go's. (Go also
            // refuses test mode in a published build.)
            for (name, _) in std::env::vars_os() {
                let name = name.to_string_lossy();
                if name.starts_with("AGENT_REMOTE_") || name == "AGENT_QUEUE_INSTALL_TEST_MODE" {
                    process.env_remove(&*name);
                }
            }
        }
        let mut child = process
            .stdin(if command.input.is_some() {
                Stdio::piped()
            } else {
                Stdio::null()
            })
            .stdout(Stdio::piped())
            .stderr(Stdio::piped())
            .spawn()
            .map_err(|e| {
                let text = format!("Could not start {}: {e}", executable.display());
                let gone = matches!(
                    e.kind(),
                    std::io::ErrorKind::NotFound
                        | std::io::ErrorKind::NotADirectory
                        | std::io::ErrorKind::PermissionDenied
                ) || e.raw_os_error() == Some(libc::ENOEXEC);
                if gone {
                    ClientError::Missing(text)
                } else {
                    ClientError::Unavailable(text)
                }
            })?;
        if let (Some(input), Some(mut pipe)) = (command.input.clone(), child.stdin.take()) {
            // A writer thread keeps a child that never reads from blocking the deadline.
            thread::spawn(move || pipe.write_all(&input));
        }
        let out = drain(child.stdout.take());
        let err = drain(child.stderr.take());
        let status = match wait(&mut child, command.timeout, cancel) {
            Ok(Waited::Exited(status)) => status,
            Ok(Waited::Deadline) => {
                return Err(stop(child, ClientError::Deadline(command.timeout)));
            }
            Ok(Waited::Cancelled) => {
                return Err(stop(
                    child,
                    ClientError::Unavailable("Cancelled: Agent Queue is quitting.".into()),
                ));
            }
            Err(e) => {
                return Err(stop(
                    child,
                    ClientError::Unavailable(format!("Could not wait for the controller: {e}")),
                ));
            }
        };
        let (out, out_overflow) = out.join().unwrap_or_default();
        let (err, _) = err.join().unwrap_or_default();
        if out_overflow {
            return Err(ClientError::Overflow);
        }
        if status.success() {
            return Ok(out);
        }
        // Go's own sentence is shown as Go wrote it: Go never echoes what it was given (a Go test pins that), and replacing letters in
        // it would garble the only feedback on a refused password. Raw output is not Go's: what a controller printed that is not its
        // JSON never carries the password it was given, whole or in part, and is scrubbed before it is cut.
        if command.structured_errors
            && let Ok(failure) = serde_json::from_slice::<Failure>(&out)
        {
            return Err(if failure.kind.as_deref() == Some("password") {
                ClientError::PasswordRefused(failure.error)
            } else {
                ClientError::Failed(failure.error)
            });
        }
        let secret = command
            .input
            .as_deref()
            .and_then(phone::password_in)
            .unwrap_or_default();
        let text = [out, err].concat();
        let text = phone::redact(&String::from_utf8_lossy(&text), &secret);
        let text: String = text.trim().chars().take(1_000).collect();
        Err(ClientError::Failed(if text.is_empty() {
            format!("Queue command failed ({status}).")
        } else {
            text
        }))
    }

    pub fn status(&self) -> Result<Snapshot, ClientError> {
        parse_status(&self.run(&Command::status())?)
    }

    /// The sentence to show after an accepted job change.
    pub fn job_action(&self, action: &str, id: i64) -> Result<String, ClientError> {
        self.jobs_action(action, &[id])
    }

    pub fn jobs_action(&self, action: &str, ids: &[i64]) -> Result<String, ClientError> {
        let out = self.run(&Command::jobs_action(action, ids))?;
        serde_json::from_slice::<ActionResult>(&out)
            .map(|result| result.message)
            .map_err(|e| ClientError::Contract(e.to_string()))
    }

    /// The queue-length advice.
    pub fn advice(&self) -> Result<Advice, ClientError> {
        parse_advice(&self.run(&Command::advice())?)
    }

    /// The sentence to show after an accepted change to the queue itself.
    pub fn queue_action(&self, action: &QueueAction) -> Result<String, ClientError> {
        let out = self.run(&Command::queue_action(action))?;
        serde_json::from_slice::<ActionResult>(&out)
            .map(|result| result.message)
            .map_err(|e| ClientError::Contract(e.to_string()))
    }

    /// The headroom and its allowed range.
    pub fn settings(&self) -> Result<Settings, ClientError> {
        parse_settings(&self.run(&Command::settings())?)
    }

    /// The sentence to show after a headroom was saved.
    pub fn set_headroom(&self, key: Headroom, percent: i64) -> Result<String, ClientError> {
        let out = self.run(&Command::headroom(key, percent))?;
        serde_json::from_slice::<ActionResult>(&out)
            .map(|result| result.message)
            .map_err(|e| ClientError::Contract(e.to_string()))
    }

    /// The agents Go manages and what each one's instruction file says.
    pub fn agents_status(&self) -> Result<Status, ClientError> {
        agents::parse(&self.run(&Command::agents_status())?)
    }

    /// Installs or removes the queue's instructions for one agent, answering with the status after the change.
    pub fn agents_change(&self, action: &str, runner: &str) -> Result<Status, ClientError> {
        agents::parse(&self.run(&Command::agents_change(action, runner))?)
    }

    /// What Go says of phone access: whether it is on and serving, the address, the certificate and the host firewall.
    pub fn phone_status(&self, check_firewall: bool) -> Result<phone::Status, ClientError> {
        phone::parse(&self.run(&Command::remote_status(check_firewall))?)
    }

    /// Turns phone access on or off, answering with the status after the change.
    pub fn phone_enabled(&self, enabled: bool) -> Result<phone::Status, ClientError> {
        phone::parse(&self.run(&Command::remote_enabled(enabled))?)
    }

    /// Saves the password (and with it the address and the certificate, which Go makes), answering with the status after.
    pub fn phone_configure(&self, password: &str) -> Result<phone::Status, ClientError> {
        let input = phone::configuration(password);
        phone::parse(&self.run(&Command::remote_configure(input))?)
    }

    /// What Go says of the installed build and, unless `installed_only`, of the newest one the signed feed names.
    pub fn update_check(&self, installed_only: bool) -> Result<Report, ClientError> {
        updates::parse(&self.run(&Command::update_check(installed_only))?)
    }

    /// The build of the `agent-heavy` on disk; 0 is an untracked build.
    pub fn build_on_disk(&self) -> Result<u32, ClientError> {
        let out = self.run(&Command::build())?;
        let text = String::from_utf8_lossy(&out);
        let text = text.trim();
        // An untracked controller prints 0, which is a build too: it never compares.
        if !text.is_empty() && text.bytes().all(|b| b.is_ascii_digit()) {
            text.parse()
                .map_err(|_| ClientError::Contract("version --build is out of range".into()))
        } else {
            Err(ClientError::Contract(
                "version --build did not print a number".into(),
            ))
        }
    }
}

/// Parses the headroom settings strictly; a range that runs backwards is not understood (the Mac refuses it too).
pub fn parse_settings(bytes: &[u8]) -> Result<Settings, ClientError> {
    let settings: Settings =
        serde_json::from_slice(bytes).map_err(|e| ClientError::Contract(e.to_string()))?;
    if settings.range.min > settings.range.max {
        return Err(ClientError::Contract(
            "The headroom range runs backwards".into(),
        ));
    }
    Ok(settings)
}

/// Parses the advice strictly, like the status.
pub fn parse_advice(bytes: &[u8]) -> Result<Advice, ClientError> {
    serde_json::from_slice(bytes).map_err(|e| ClientError::Contract(e.to_string()))
}

/// Parses one status reading strictly: an unknown or missing field is an error, not a guess.
pub fn parse_status(bytes: &[u8]) -> Result<Snapshot, ClientError> {
    let snapshot: Snapshot =
        serde_json::from_slice(bytes).map_err(|e| ClientError::Contract(e.to_string()))?;
    // A job id names one row; a second job with the same id would put one widget in two places.
    let mut seen = std::collections::HashSet::new();
    if let Some(job) = snapshot.jobs.iter().find(|job| !seen.insert(job.id)) {
        return Err(ClientError::Contract(format!(
            "job {} appears twice",
            job.id
        )));
    }
    Ok(snapshot)
}

/// How often a cancellable wait looks at its flag.
const CANCEL_SLICE: Duration = Duration::from_millis(100);

enum Waited {
    Exited(ExitStatus),
    Deadline,
    Cancelled,
}

/// Waits for the child up to `timeout`; with a flag, in slices, so setting it ends the wait at once.
fn wait(
    child: &mut Child,
    timeout: Duration,
    cancel: Option<&AtomicBool>,
) -> std::io::Result<Waited> {
    let Some(cancel) = cancel else {
        return Ok(child
            .wait_timeout(timeout)?
            .map_or(Waited::Deadline, Waited::Exited));
    };
    let started = Instant::now();
    loop {
        let left = timeout.saturating_sub(started.elapsed());
        if let Some(status) = child.wait_timeout(left.min(CANCEL_SLICE))? {
            return Ok(Waited::Exited(status));
        }
        if cancel.load(Ordering::SeqCst) {
            return Ok(Waited::Cancelled);
        }
        if left <= CANCEL_SLICE {
            return Ok(Waited::Deadline);
        }
    }
}

/// Reads a pipe to its end on its own thread, keeping at most the limit and draining the rest so
/// the child never blocks on a full pipe.
fn drain(pipe: Option<impl Read + Send + 'static>) -> thread::JoinHandle<(Vec<u8>, bool)> {
    thread::spawn(move || {
        let mut kept = Vec::new();
        let mut overflow = false;
        let Some(mut pipe) = pipe else {
            return (kept, overflow);
        };
        let mut buffer = [0_u8; 16_384];
        while let Ok(count) = pipe.read(&mut buffer) {
            if count == 0 {
                break;
            }
            if kept.len() + count > OUTPUT_LIMIT {
                overflow = true;
            } else if !overflow {
                kept.extend_from_slice(&buffer[..count]);
            }
        }
        (kept, overflow)
    })
}

/// Ends only this private controller child; queue jobs have their own owner and are never signalled.
fn stop(mut child: Child, error: ClientError) -> ClientError {
    let _ = child.kill();
    let _ = child.wait();
    error
}
