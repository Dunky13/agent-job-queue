//! Ask agent: the Mac's `AssistStore` and `AssistApply` (`native/Assist/Assist.swift`; ADR 0007, spec section 8). Go decides
//! (ADR 0014): `agent-heavy assist prepare` builds the redacted report, the exact prompt and the command, `assist parse` decodes
//! the harness's answer, and every suggestion is applied through an operation the app already calls (`profiles ...`, `limit`,
//! `settings set`). The shell shows what Go prepared, starts the harness itself only after the operator's click (`harness.rs`),
//! and keeps nothing: the answer lives in the sheet for that run. This file is everything that is not drawing, so it is tested
//! without a display; `assist_dialog.rs` draws it.

use crate::client::{Client, ClientError, Command, Headroom, QueueAction};
use crate::harness::{self, Failure, Run, Stopper};
use crate::model::Brake;
use serde::{Deserialize, Serialize};
use std::collections::HashMap;
use std::io::Write;
use std::os::unix::fs::OpenOptionsExt;
use std::time::Duration;

/// The Mac's words (`native/Assist/Assist.swift`); the rest are this platform's own and wait for the owner's review (the
/// handoff lists them).
pub mod copy {
    pub const TITLE: &str = "Ask agent";
    pub const HELP: &str =
        "Send a redacted report to your agent harness and review its suggestions";
    pub const INTRO: &str = "Your harness reads this report and suggests changes. Nothing changes until you apply a suggestion.";
    pub const SEND: &str = "Send";
    pub const STOP: &str = "Stop";
    pub const HARNESS: &str = "Harness";
    pub const COMMAND: &str = "Command";
    pub const CUSTOM: &str =
        "This is a custom command. It runs with your account's permissions and could change files.";
    pub const INCLUDE_NAMES: &str = "Include names";
    pub const NAMES_SENT: &str =
        "Project names, group labels and workload titles are sent as they are.";
    pub const NAMES_HIDDEN: &str = "Projects, groups and workloads are sent as project-1, group-3 and workload-7. Arguments, paths and environment are never sent.";
    pub const SUGGESTIONS: &str = "Suggestions";
    pub const NONE: &str = "No suggestions.";
    pub const APPLY: &str = "Apply";
    pub const APPLIED: &str = "Applied.";
    pub const BUILDING: &str = "Building the report…";
    pub const INVALID: &str = "The answer is not valid suggestions, so nothing can be applied.";
    pub const RECORDED: &str = "A recorded status cannot change the queue.";
    pub const STOPPED: &str = "Ask agent stopped unexpectedly.";
    /// Linux only: Go accepted the change but answered in words this app could not read.
    pub const APPLIED_UNREAD: &str =
        "Applied. Go's answer was not understood, so open Learning to see it.";

    /// Linux only. The Mac's sheet has no picture-in-words for the raw answer or the list of reasons, and a sheet needs a name.
    pub const RAW: &str = "The start of the answer";
    pub const REPORT: &str = "The text sent to the harness";

    pub fn exact(size: &str) -> String {
        format!("Exact text to send ({size})")
    }
    pub fn waiting(runner: &str) -> String {
        format!("Waiting for {runner}…")
    }
    pub fn source(runner: &str) -> String {
        format!("Source: {runner}")
    }
}

/// "1.2 kB", as the file manager says a size.
pub fn size(bytes: usize) -> String {
    match bytes {
        0..=999 => format!("{bytes} bytes"),
        1_000..=999_999 => format!("{:.1} kB", bytes as f64 / 1_000.0),
        _ => format!("{:.1} MB", bytes as f64 / 1_000_000.0),
    }
}

/// A nullable field Go always writes: `null` is a value, a missing key is a contract error (serde's `Option` would take it as none).
fn required<'de, D, T>(deserializer: D) -> Result<Option<T>, D::Error>
where
    D: serde::Deserializer<'de>,
    T: Deserialize<'de>,
{
    Option::<T>::deserialize(deserializer)
}

fn null_as_empty<'de, D, T>(deserializer: D) -> Result<HashMap<String, T>, D::Error>
where
    D: serde::Deserializer<'de>,
    T: Deserialize<'de>,
{
    Ok(Option::<HashMap<String, T>>::deserialize(deserializer)?.unwrap_or_default())
}

/// The settings Apply would change, as the report saw them (`wire.AssistMachine`).
#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Machine {
    #[serde(deserialize_with = "required")]
    pub brake: Option<Brake>,
    pub cpu_cores: f64,
    pub floor_over_headroom: bool,
    #[serde(rename = "headroomCpuPercent")]
    pub headroom_cpu: i64,
    #[serde(rename = "headroomMemoryPercent")]
    pub headroom_memory: i64,
    #[serde(deserialize_with = "required")]
    pub limit: Option<i64>,
    pub memory_bytes: i64,
    pub mode: String,
    pub running: i64,
    pub waiting: i64,
}

/// A runner that can answer Ask agent.
#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Runner {
    pub id: String,
    pub name: String,
}

/// The real group behind a short id, its real label and project, and the floors a label change must keep.
#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Target {
    #[serde(deserialize_with = "required")]
    pub cpu_floor_cores: Option<f64>,
    pub id: String,
    pub label: String,
    #[serde(deserialize_with = "required")]
    pub memory_floor_bytes: Option<i64>,
    pub project: String,
}

/// The real workload behind a short id and its group's short id.
#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct WorkItem {
    pub family: String,
    pub group: String,
    pub label: String,
}

/// What one Ask agent sends and how its short ids map back (`wire.AssistPrepared`). The mapping never leaves the computer
/// outside the prompt.
#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Prepared {
    pub command: Vec<String>,
    /// The real script and flag features behind the report's pseudonyms.
    #[serde(deserialize_with = "null_as_empty")]
    pub features: HashMap<String, String>,
    #[serde(deserialize_with = "null_as_empty")]
    pub groups: HashMap<String, Target>,
    pub machine: Machine,
    pub preset: bool,
    pub prompt: String,
    pub revision: i64,
    pub runner: String,
    pub runners: Vec<Runner>,
    #[serde(deserialize_with = "null_as_empty")]
    pub workloads: HashMap<String, WorkItem>,
}

/// The closed set of suggestion kinds (spec section 8.4); a kind Go does not name is a contract error, not a note.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Kind {
    Merge,
    Split,
    Label,
    Limit,
    Headroom,
    Pin,
    Note,
}

impl Kind {
    pub fn word(self) -> &'static str {
        match self {
            Self::Merge => "merge",
            Self::Split => "split",
            Self::Label => "label",
            Self::Limit => "limit",
            Self::Headroom => "headroom",
            Self::Pin => "pin",
            Self::Note => "note",
        }
    }
}

/// One suggested change; each kind carries exactly its own fields (`wire.AssistSuggestion`).
#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Suggestion {
    #[serde(default)]
    pub cpu_percent: Option<i64>,
    #[serde(default)]
    pub feature: Option<String>,
    #[serde(default)]
    pub groups: Vec<String>,
    pub kind: Kind,
    #[serde(default)]
    pub label: Option<String>,
    #[serde(default)]
    pub limit: Option<i64>,
    #[serde(default)]
    pub memory_percent: Option<i64>,
    #[serde(default)]
    pub pin: Option<String>,
    pub rationale: String,
    pub title: String,
    #[serde(default)]
    pub workload: Option<String>,
}

/// A harness's answer as `assist parse` decoded it (`wire.AssistResult`).
#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Answer {
    pub suggestions: Vec<Suggestion>,
    pub summary: String,
    pub version: i64,
}

/// Parses `assist prepare` strictly, and refuses a command that is not an absolute path or a runner it does not list.
pub fn parse_prepared(bytes: &[u8]) -> Result<Prepared, ClientError> {
    let prepared: Prepared =
        serde_json::from_slice(bytes).map_err(|e| ClientError::Contract(e.to_string()))?;
    let contract = |why: &str| Err(ClientError::Contract(why.into()));
    if !prepared
        .command
        .first()
        .is_some_and(|executable| executable.starts_with('/'))
    {
        return contract(
            "assist prepare named a command that does not start with an absolute path",
        );
    }
    if prepared.prompt.is_empty() {
        return contract("assist prepare gave no text to send");
    }
    if !prepared.runners.iter().any(|r| r.id == prepared.runner) {
        return contract("assist prepare chose a runner it does not list");
    }
    Ok(prepared)
}

/// Parses `assist parse` strictly.
pub fn parse_answer(bytes: &[u8]) -> Result<Answer, ClientError> {
    let answer: Answer =
        serde_json::from_slice(bytes).map_err(|e| ClientError::Contract(e.to_string()))?;
    if answer.version != 1 {
        return Err(ClientError::Contract(format!(
            "assist parse answered version {}",
            answer.version
        )));
    }
    Ok(answer)
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
struct Merge<'a> {
    revision: i64,
    target_id: &'a str,
}

#[derive(Serialize)]
struct Split<'a> {
    revision: i64,
    family: &'a str,
}

/// Edit replaces the floors too, so it keeps the ones the report saw; a missing floor is an explicit null.
#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
struct Edit<'a> {
    revision: i64,
    label: &'a str,
    memory_floor_bytes: Option<i64>,
    cpu_floor_cores: Option<f64>,
}

#[derive(Serialize)]
struct Pin<'a> {
    revision: i64,
    feature: &'a str,
    pin: &'a str,
}

fn name(target: &Target) -> String {
    if target.project.is_empty() {
        format!("‘{}’", target.label)
    } else {
        format!("‘{}’ ({})", target.label, target.project)
    }
}

/// The confirmation Learning asks for the same change: title, message and the accept button.
pub struct Confirmation {
    pub title: &'static str,
    pub message: String,
    pub action: &'static str,
}

impl Prepared {
    /// The harness's name, as the runners name it.
    pub fn runner_name(&self) -> &str {
        self.runners
            .iter()
            .find(|r| r.id == self.runner)
            .map_or("the harness", |r| r.name.as_str())
    }

    fn group(&self, suggestion: &Suggestion, index: usize) -> Result<&Target, String> {
        suggestion
            .groups
            .get(index)
            .and_then(|short| self.groups.get(short))
            .ok_or_else(|| "This suggestion names a group the report did not include.".into())
    }

    fn workload(&self, suggestion: &Suggestion) -> Result<&WorkItem, String> {
        suggestion
            .workload
            .as_ref()
            .and_then(|short| self.workloads.get(short))
            .filter(|item| Some(&item.group) == suggestion.groups.first())
            .ok_or_else(|| "This suggestion names a workload that is not in that group.".into())
    }

    fn pin<'a>(&'a self, suggestion: &'a Suggestion) -> Result<(&'a str, &'a str), String> {
        let (Some(feature), Some(pin)) = (suggestion.feature.as_deref(), suggestion.pin.as_deref())
        else {
            return Err("This suggestion has no parameter to pin.".into());
        };
        if !matches!(pin, "significant" | "ignored") {
            return Err("This suggestion has no parameter to pin.".into());
        }
        Ok((
            self.features.get(feature).map_or(feature, String::as_str),
            pin,
        ))
    }

    /// What Apply changes, in real names and values from the report, never the harness's own words. A note, or a short id the
    /// report did not hold, is an error and has no Apply.
    pub fn effect(&self, suggestion: &Suggestion) -> Result<String, String> {
        match suggestion.kind {
            Kind::Merge => Ok(format!(
                "Merge {} into {}",
                name(self.group(suggestion, 0)?),
                name(self.group(suggestion, 1)?)
            )),
            Kind::Split => {
                let target = self.group(suggestion, 0)?;
                Ok(format!(
                    "Split ‘{}’ out of {}",
                    self.workload(suggestion)?.label,
                    name(target)
                ))
            }
            Kind::Label => {
                let target = self.group(suggestion, 0)?;
                let label = suggestion
                    .label
                    .as_ref()
                    .ok_or("This suggestion has no name.")?;
                Ok(format!("Rename {} to ‘{label}’", name(target)))
            }
            Kind::Pin => {
                let target = self.group(suggestion, 0)?;
                let (feature, pin) = self.pin(suggestion)?;
                Ok(format!("Pin {feature} as {pin} for {}", name(target)))
            }
            Kind::Limit => {
                let limit = suggestion.limit.ok_or("This suggestion has no limit.")?;
                let now = self
                    .machine
                    .limit
                    .map_or("none".to_string(), |l| l.to_string());
                Ok(format!("Limit {now} → {limit}"))
            }
            Kind::Headroom => {
                let parts: Vec<String> = [
                    suggestion
                        .memory_percent
                        .map(|p| format!("memory {}% → {p}%", self.machine.headroom_memory)),
                    suggestion
                        .cpu_percent
                        .map(|p| format!("CPU {}% → {p}%", self.machine.headroom_cpu)),
                ]
                .into_iter()
                .flatten()
                .collect();
                if parts.is_empty() {
                    return Err("This suggestion has no headroom.".into());
                }
                Ok(format!("Headroom {}", parts.join(", ")))
            }
            Kind::Note => Err("A note is for reading; there is nothing to apply.".into()),
        }
    }

    /// The question Learning asks for the same change; none for the kinds Learning applies directly.
    pub fn confirmation(&self, suggestion: &Suggestion) -> Option<Confirmation> {
        match suggestion.kind {
            Kind::Merge => {
                let (from, into) = (
                    self.group(suggestion, 0).ok()?,
                    self.group(suggestion, 1).ok()?,
                );
                Some(Confirmation {
                    title: "Share learning?",
                    message: format!(
                        "Move ‘{}’'s job families into ‘{}’. Their future predictions will share conservative learning. Commands and exact-variant success counts stay independent.",
                        from.label, into.label
                    ),
                    action: "Share learning",
                })
            }
            Kind::Split => {
                let item = self.workload(suggestion).ok()?;
                Some(Confirmation {
                    title: "Ungroup this workload?",
                    message: format!(
                        "Move ‘{}’ to its own group with all of its variants and measurements. It will stay excluded from automatic grouping. Active jobs continue.",
                        item.label
                    ),
                    action: "Ungroup workload",
                })
            }
            _ => None,
        }
    }

    /// The existing operations one suggestion maps to, learning changes carrying `revision` so a change made elsewhere since the
    /// report refuses as stale.
    pub fn commands(&self, suggestion: &Suggestion, revision: i64) -> Result<Vec<Command>, String> {
        Ok(match suggestion.kind {
            Kind::Merge => {
                let (from, into) = (self.group(suggestion, 0)?, self.group(suggestion, 1)?);
                let payload = Merge {
                    revision,
                    target_id: &into.id,
                };
                vec![Command::profiles_change("merge", &from.id, json(&payload)?)]
            }
            Kind::Split => {
                let target = self.group(suggestion, 0)?;
                let item = self.workload(suggestion)?;
                let payload = Split {
                    revision,
                    family: &item.family,
                };
                vec![Command::profiles_change(
                    "split",
                    &target.id,
                    json(&payload)?,
                )]
            }
            Kind::Label => {
                let target = self.group(suggestion, 0)?;
                let label = suggestion
                    .label
                    .as_ref()
                    .ok_or("This suggestion has no name.")?;
                let payload = Edit {
                    revision,
                    label,
                    memory_floor_bytes: target.memory_floor_bytes,
                    cpu_floor_cores: target.cpu_floor_cores,
                };
                vec![Command::profiles_change(
                    "edit",
                    &target.id,
                    json(&payload)?,
                )]
            }
            Kind::Pin => {
                let target = self.group(suggestion, 0)?;
                let (feature, pin) = self.pin(suggestion)?;
                let payload = Pin {
                    revision,
                    feature,
                    pin,
                };
                vec![Command::profiles_change(
                    "significance",
                    &target.id,
                    json(&payload)?,
                )]
            }
            Kind::Limit => {
                let limit = suggestion.limit.ok_or("This suggestion has no limit.")?;
                vec![Command::queue_action(&QueueAction::Limit(limit))]
            }
            Kind::Headroom => {
                let commands: Vec<Command> = [
                    suggestion
                        .memory_percent
                        .map(|p| Command::headroom(Headroom::Memory, p)),
                    suggestion
                        .cpu_percent
                        .map(|p| Command::headroom(Headroom::Cpu, p)),
                ]
                .into_iter()
                .flatten()
                .collect();
                if commands.is_empty() {
                    return Err("This suggestion has no headroom.".into());
                }
                commands
            }
            Kind::Note => return Err("A note is for reading; there is nothing to apply.".into()),
        })
    }
}

fn json(value: &impl Serialize) -> Result<Vec<u8>, String> {
    serde_json::to_vec(value).map_err(|e| e.to_string())
}

/// What one Send gave back.
#[derive(Debug)]
pub enum Reply {
    /// The operator stopped it.
    Stopped,
    /// The harness did not answer: its failure, as the operator should read it.
    Failed(String),
    /// The harness answered with something that is not suggestions: Go's reason, and the start of the answer as plain text.
    Invalid {
        message: String,
        raw: String,
    },
    Answer(Answer),
}

/// What an Apply did: nothing went wrong, or the sentence that says what did, and the learning revision after it.
#[derive(Debug)]
pub struct Applied {
    pub outcome: Result<(), String>,
    pub revision: i64,
    /// Go accepted the change, but its answer was not one this app could read: it is applied, and Learning shows it.
    pub unread: bool,
}

/// Where Ask agent gets its answers: Go and the harness, or a recording for the captures and the tests.
#[derive(Clone)]
pub enum Backend {
    Live(Client),
    /// What `assist prepare` printed and what `assist parse` printed for the harness's answer. Nothing runs and nothing applies.
    Recorded {
        prepared: Vec<u8>,
        answer: Vec<u8>,
    },
}

impl Backend {
    /// `assist prepare`: the report, the exact text and the command, for this runner or the first one Go finds.
    pub fn prepare(&self, runner: Option<&str>, names: bool) -> Result<Prepared, ClientError> {
        match self {
            Self::Live(client) => {
                parse_prepared(&client.run(&Command::assist_prepare(runner, names))?)
            }
            Self::Recorded { prepared, .. } => parse_prepared(prepared),
        }
    }

    /// Runs the harness with exactly the text and command shown, then has Go decode its answer.
    pub fn ask(&self, run: &Run, timeout: Duration, stopper: &Stopper) -> Reply {
        let client = match self {
            Self::Live(client) => client,
            Self::Recorded { answer, .. } => {
                return parse_answer(answer)
                    .map_or_else(|e| Reply::Failed(e.to_string()), Reply::Answer);
            }
        };
        let executable = run.command.first().map_or("", String::as_str);
        let environment = harness::process_environment(executable);
        let output = match harness::run(run, timeout, &environment, stopper) {
            Ok(output) => output,
            Err(Failure::Stopped) => return Reply::Stopped,
            Err(Failure::Message(message)) => return Reply::Failed(message),
        };
        // Stop also ends this step: Go's decoding is local and short, so it is not interrupted, but an answer that arrives after Stop
        // is dropped and never shown.
        if stopper.stopped() {
            return Reply::Stopped;
        }
        let parsed = parse_through_go(client, &output);
        if stopper.stopped() {
            return Reply::Stopped;
        }
        match parsed {
            Ok(answer) => Reply::Answer(answer),
            Err(error) => Reply::Invalid {
                message: format!("{} {error}", copy::INVALID),
                raw: String::from_utf8_lossy(&output[..output.len().min(2_048)]).into_owned(),
            },
        }
    }

    /// Runs each command of one suggestion in turn. Each learning change adds one revision; any other step means learning
    /// changed elsewhere, so later suggestions keep the old revision and are refused as stale.
    pub fn apply(&self, commands: &[Command], revision: i64) -> Applied {
        let Self::Live(client) = self else {
            return Applied {
                outcome: Err(copy::RECORDED.into()),
                revision,
                unread: false,
            };
        };
        let (mut revision, mut unread) = (revision, false);
        for command in commands {
            match client.run(command) {
                Ok(response) => {
                    // Go exited 0, so the change is applied. A learning change answers with the group after it; the one thing read
                    // from the answer is the revision that proves the outcome, strictly. An answer without it is still an applied
                    // change: it only withholds the revision step (so a later suggestion is refused as stale, which is right) and says
                    // to look at Learning.
                    if command.arguments.first().is_some_and(|a| a == "profiles") {
                        match crate::learning::outcome_revision(&response) {
                            Some(next) if next == revision + 1 => revision = next,
                            Some(_) => {}
                            None => unread = true,
                        }
                    }
                }
                Err(error) => {
                    return Applied {
                        outcome: Err(error.to_string()),
                        revision,
                        unread,
                    };
                }
            }
        }
        Applied {
            outcome: Ok(()),
            revision,
            unread,
        }
    }
}

/// Writes the harness's answer to a private file and has Go decode it (`assist parse FILE --json`); the file is removed.
fn parse_through_go(client: &Client, output: &[u8]) -> Result<Answer, ClientError> {
    let directory = harness::Private::new().map_err(ClientError::Unavailable)?;
    let file = directory.path().join("answer.txt");
    let unavailable = |e: std::io::Error| ClientError::Unavailable(e.to_string());
    std::fs::OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(0o600)
        .open(&file)
        .and_then(|mut handle| handle.write_all(output))
        .map_err(unavailable)?;
    let path = file.to_string_lossy();
    parse_answer(&client.run(&Command::assist_parse(&path))?)
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Phase {
    Idle,
    Preparing,
    Running,
    Applying,
}

/// What Apply did to one suggestion.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Outcome {
    Applied,
    AppliedUnread,
    Failed(String),
}

/// A `prepare` to ask Go for: the epoch it belongs to, so a slower earlier one is ignored.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Prepare {
    pub epoch: u64,
    pub runner: Option<String>,
    pub names: bool,
}

/// Everything the sheet shows for one run of Ask agent (the Mac's `AssistStore`). Nothing here is kept after the sheet closes.
#[derive(Debug)]
pub struct Session {
    pub phase: Phase,
    pub prepared: Option<Prepared>,
    pub include_names: bool,
    pub answer: Option<Answer>,
    pub error: Option<String>,
    /// The start of an answer that failed validation, shown as plain text.
    pub raw: Option<String>,
    pub outcomes: HashMap<usize, Outcome>,
    /// Changes whenever the answers shown change (a new answer, or none), so the sheet redraws its list only then.
    pub serial: u64,
    /// The learning revision Apply sends: the report's, advanced only by this sheet's own changes.
    revision: i64,
    epoch: u64,
}

impl Default for Session {
    fn default() -> Self {
        Self {
            phase: Phase::Idle,
            prepared: None,
            include_names: false,
            answer: None,
            error: None,
            raw: None,
            outcomes: HashMap::new(),
            serial: 0,
            revision: 0,
            epoch: 0,
        }
    }
}

impl Session {
    pub fn runner_name(&self) -> &str {
        self.prepared
            .as_ref()
            .map_or("the harness", Prepared::runner_name)
    }

    pub fn revision(&self) -> i64 {
        self.revision
    }

    /// Asks for a new report: the sheet opening, another harness, or the names toggled.
    pub fn begin_prepare(&mut self, runner: Option<String>) -> Prepare {
        self.epoch += 1;
        self.phase = Phase::Preparing;
        self.error = None;
        Prepare {
            epoch: self.epoch,
            runner,
            names: self.include_names,
        }
    }

    /// The names toggled: the report is built again, for the runner already chosen.
    pub fn set_include_names(&mut self, include: bool) -> Prepare {
        self.include_names = include;
        let runner = self.prepared.as_ref().map(|p| p.runner.clone());
        self.begin_prepare(runner)
    }

    /// Takes Go's answer to a `prepare`; false when a newer one was asked for meanwhile (or the sheet closed), which it ignores.
    pub fn finish_prepare(&mut self, epoch: u64, result: Result<Prepared, String>) -> bool {
        if epoch != self.epoch {
            return false;
        }
        match result {
            Ok(prepared) => {
                self.prepared = Some(prepared);
                self.clear_result();
            }
            Err(error) => {
                self.prepared = None;
                self.error = Some(error);
            }
        }
        self.phase = Phase::Idle;
        true
    }

    /// The sheet closed: nothing that is still on its way may change it.
    pub fn close(&mut self) {
        self.epoch += 1;
    }

    pub fn can_send(&self) -> bool {
        self.phase == Phase::Idle && self.prepared.is_some()
    }

    /// The operator clicked Send: the run to make, with exactly the shown text and command. Nothing is sent before this.
    pub fn begin_send(&mut self) -> Option<Run> {
        if !self.can_send() {
            return None;
        }
        self.clear_result();
        self.phase = Phase::Running;
        self.prepared.as_ref().map(|p| Run {
            command: p.command.clone(),
            prompt: p.prompt.clone().into_bytes(),
        })
    }

    pub fn finish_send(&mut self, reply: Reply) {
        self.phase = Phase::Idle;
        match reply {
            Reply::Stopped => {}
            Reply::Failed(message) => self.error = Some(message),
            Reply::Invalid { message, raw } => {
                self.error = Some(message);
                self.raw = Some(raw);
            }
            Reply::Answer(answer) => {
                self.serial += 1;
                self.answer = Some(answer);
                self.revision = self.prepared.as_ref().map_or(0, |p| p.revision);
            }
        }
    }

    pub fn applied(&self, index: usize) -> bool {
        matches!(
            self.outcomes.get(&index),
            Some(Outcome::Applied | Outcome::AppliedUnread)
        )
    }

    /// The commands one click on Apply runs, or `None` when it cannot start (busy, already applied, or the suggestion maps to
    /// nothing, which then says why).
    pub fn begin_apply(&mut self, index: usize) -> Option<(Vec<Command>, i64)> {
        if self.phase != Phase::Idle || self.applied(index) {
            return None;
        }
        let (prepared, suggestion) = (
            self.prepared.as_ref()?,
            self.answer.as_ref()?.suggestions.get(index)?,
        );
        match prepared.commands(suggestion, self.revision) {
            Ok(commands) => {
                self.phase = Phase::Applying;
                Some((commands, self.revision))
            }
            Err(why) => {
                self.outcomes.insert(index, Outcome::Failed(why));
                None
            }
        }
    }

    pub fn finish_apply(&mut self, index: usize, applied: Applied) {
        self.phase = Phase::Idle;
        self.revision = applied.revision;
        self.outcomes.insert(
            index,
            match applied.outcome {
                Ok(()) if applied.unread => Outcome::AppliedUnread,
                Ok(()) => Outcome::Applied,
                Err(why) => Outcome::Failed(why),
            },
        );
    }

    fn clear_result(&mut self) {
        self.serial += 1;
        self.answer = None;
        self.raw = None;
        self.outcomes.clear();
        self.error = None;
    }
}
