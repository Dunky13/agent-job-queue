//! The JSON `agent-heavy status --json` prints, mirrored from `internal/wire/status.go` and
//! `policy.go`. Every struct refuses unknown fields and every field without a Go `omitempty` is
//! required, so a changed contract fails visibly instead of rendering half a queue.
//! Words, tones, marks and action state are Go's (ADR 0014); nothing here derives them.

use serde::Deserialize;
use std::collections::BTreeMap;

/// How a shell colors a word (ADR 0014); Go publishes exactly these four.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Tone {
    Neutral,
    Positive,
    Caution,
    Critical,
}

impl Tone {
    pub fn name(self) -> &'static str {
        match self {
            Tone::Neutral => "neutral",
            Tone::Positive => "positive",
            Tone::Caution => "caution",
            Tone::Critical => "critical",
        }
    }
}

/// The queue's icon state; it names `design/mark/<state>.svg`.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Mark {
    #[default]
    Idle,
    Running,
    Paused,
    Draining,
    Attention,
}

impl Mark {
    pub fn name(self) -> &'static str {
        match self {
            Mark::Idle => "idle",
            Mark::Running => "running",
            Mark::Paused => "paused",
            Mark::Draining => "draining",
            Mark::Attention => "attention",
        }
    }
}

/// Which of the three lists a job belongs to.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum List {
    Running,
    Waiting,
    Finished,
}

/// The glyph a surface draws for a job.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Icon {
    Running,
    Paused,
    Waiting,
    Failed,
    Succeeded,
    Stopped,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum SchedulingMode {
    Adaptive,
    Fixed,
}

impl SchedulingMode {
    /// The value Go's scheduling choices and `agent-heavy scheduling` carry.
    pub fn name(self) -> &'static str {
        match self {
            Self::Adaptive => "adaptive",
            Self::Fixed => "fixed",
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Confidence {
    Unknown,
    Low,
    Medium,
    High,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum PredictionSource {
    Prior,
    Variant,
    Family,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Resource {
    Memory,
    Cpu,
    Both,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum HogCategory {
    Containers,
    Simulators,
    Agents,
    Browsers,
    Ides,
    Other,
    Queue,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Kind {
    Command,
    Lease,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Snapshot {
    pub jobs: Vec<Job>,
    #[serde(default)]
    pub lanes: Option<Vec<Lane>>,
    #[serde(default)]
    pub plugins: Option<Vec<Plugin>>,
    pub queue: Queue,
    #[serde(default)]
    pub scheduler: Option<Scheduler>,
    pub updated_at: String,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Queue {
    #[serde(default)]
    pub actions: Option<QueueActions>,
    pub active_text: String,
    #[serde(default)]
    pub drain_error: Option<String>,
    #[serde(default)]
    pub drain_until: Option<String>,
    pub legacy_occupied: bool,
    pub limit: Option<i64>,
    pub mark: Mark,
    pub paused_by_restart: bool,
    #[serde(default)]
    pub paused_text: Option<String>,
    pub recent_failures: i64,
    pub running: i64,
    /// Go's open state name for the queue; the shell shows `status_word` and the `mark`.
    pub status: String,
    pub status_word: String,
    pub tone: Tone,
    pub waiting: i64,
}

/// A command or a lease. The lease keys are present only on a lease.
#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Job {
    pub actions: JobActions,
    pub branch: String,
    pub can_cancel: bool,
    pub can_reorder: bool,
    pub can_start: bool,
    /// The command line as submitted; absent for a lease and for a job from before commands were recorded.
    #[serde(default)]
    pub command: Option<String>,
    /// Go's answer to whether the job is its command's own failure, as `queue.recent_failures` counts it (a kill or a stop is
    /// not one, whatever its tone): what a notification of a failure is told for.
    pub counts_as_failure: bool,
    pub directory: String,
    /// Go's tone for a running job's elapsed time: caution once it passes its estimate.
    pub elapsed_tone: Tone,
    pub executable: String,
    pub exit_code: Option<i64>,
    pub finished_at: Option<String>,
    pub icon: Icon,
    pub id: i64,
    #[serde(default)]
    pub kind: Option<Kind>,
    #[serde(default)]
    pub lane: Option<String>,
    pub list: List,
    pub log_path: String,
    /// The daemon's own wording, open-ended; the shell shows `status_word` and never reads this.
    pub phase: String,
    pub phase_text: String,
    pub priority: i64,
    pub project: String,
    pub queue_position: Option<i64>,
    #[serde(default)]
    pub resources: Option<Resources>,
    pub started_at: Option<String>,
    /// The daemon's state name (queued, running, done, held, ...): Go's open vocabulary, which the shell
    /// does not interpret (words, tones and actions are Go's).
    pub state: String,
    /// Whether the row's detail line names the status word (Go's rule: not for a plain running job).
    pub status_in_line: bool,
    pub status_word: String,
    pub submitted_at: Option<String>,
    pub tags: Vec<Tag>,
    pub title: String,
    pub tone: Tone,
    pub wait_detail: String,
    pub wait_inline: bool,
    #[serde(default)]
    pub expires_at: Option<String>,
    #[serde(default)]
    pub granted_at: Option<String>,
    #[serde(default)]
    pub label: Option<String>,
    #[serde(default)]
    pub meta: Option<BTreeMap<String, String>>,
    #[serde(default)]
    pub owner_alive: Option<bool>,
    #[serde(default)]
    pub owner_pid: Option<i64>,
    #[serde(default)]
    pub position: Option<i64>,
    #[serde(default)]
    pub queued_at: Option<String>,
    #[serde(default)]
    pub reason: Option<String>,
    #[serde(default)]
    pub renewed_at: Option<String>,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Tag {
    pub accent: bool,
    pub text: String,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Confirm {
    pub action: String,
    pub body: String,
    pub decline: String,
    pub title: String,
}

/// One control: `visible` says whether to show it, `enabled` whether it may be used.
#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Action {
    #[serde(default)]
    pub confirm: Option<Confirm>,
    pub enabled: bool,
    #[serde(default)]
    pub reason: Option<String>,
    pub visible: bool,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct JobActions {
    pub cancel: Action,
    pub last: Action,
    pub next: Action,
    #[serde(rename = "openLog")]
    pub open_log: Action,
    pub pause: Action,
    pub resume: Action,
    pub start: Action,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Choice<T> {
    pub enabled: bool,
    pub label: String,
    pub value: T,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct ChoiceAction<T> {
    pub choices: Vec<Choice<T>>,
    #[serde(default)]
    pub confirm: Option<Confirm>,
    pub enabled: bool,
    #[serde(default)]
    pub reason: Option<String>,
    pub visible: bool,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct DrainAction {
    pub choices: Vec<Choice<i64>>,
    #[serde(default)]
    pub confirm: Option<Confirm>,
    /// A sentence for the drain choice, shown as it is.
    pub effect: String,
    pub enabled: bool,
    #[serde(default)]
    pub reason: Option<String>,
    pub visible: bool,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct QueueActions {
    pub drain: DrainAction,
    pub limit: ChoiceAction<i64>,
    pub resume: Action,
    pub scheduling: ChoiceAction<String>,
    pub undrain: Action,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Resources {
    pub decision: Option<Decision>,
    #[serde(default)]
    pub learning: Option<Learning>,
    pub observed: Option<Observation>,
    pub prediction: Prediction,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Decision {
    pub allowed: bool,
    pub reason: String,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Learning {
    #[serde(default)]
    pub features: Option<Vec<String>>,
    pub id: String,
    pub label: String,
    #[serde(default)]
    pub operation: Option<String>,
    pub reason: String,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Observation {
    pub complete: bool,
    pub cpu_cores: f64,
    pub cpu_seconds: f64,
    pub duration_seconds: f64,
    pub memory_bytes: f64,
    pub peak_memory_bytes: f64,
    pub samples: f64,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Prediction {
    pub confidence: Confidence,
    pub cpu_cores: f64,
    pub duration_seconds: Option<f64>,
    #[serde(default)]
    pub family_samples: Option<f64>,
    pub memory_bytes: f64,
    pub samples: f64,
    pub source: PredictionSource,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Scheduler {
    pub available: bool,
    pub brake: Option<Brake>,
    #[serde(default)]
    pub brake_state: Option<BrakeState>,
    pub floor_over_headroom: bool,
    #[serde(default)]
    pub headroom: Option<Headroom>,
    #[serde(default)]
    pub hogs: Option<Vec<Hog>>,
    pub host: Option<Host>,
    pub mode: SchedulingMode,
    pub notes: Vec<Note>,
    #[serde(default)]
    pub over_headroom: Option<Resource>,
    #[serde(default)]
    pub over_headroom_text: Option<String>,
    #[serde(default)]
    pub over_headroom_values: Option<OverHeadroomValues>,
    #[serde(default)]
    pub pressure: Option<Pressure>,
    pub reason: String,
    pub summary: String,
    pub updated_at: Option<String>,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Brake {
    pub engaged: bool,
    pub reason: String,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct BrakeState {
    pub detail: String,
    pub tone: Tone,
    pub word: String,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Pressure {
    pub tone: Tone,
    pub word: String,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct OverHeadroomValues {
    pub cpu_idle_share: f64,
    pub memory_free_bytes: f64,
    pub memory_free_share: f64,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Headroom {
    pub cpu_label: String,
    pub cpu_share: f64,
    pub memory_label: String,
    pub memory_share: f64,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Note {
    pub detail: String,
    pub text: String,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Hog {
    pub category: HogCategory,
    pub cpu_cores: f64,
    pub memory_bytes: f64,
    pub name: String,
    pub processes: i64,
    #[serde(default)]
    pub suggestion: Option<String>,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Host {
    pub available_memory_bytes: f64,
    #[serde(default)]
    pub complete: Option<bool>,
    pub cpu_busy_cores: f64,
    pub cpu_cores: f64,
    pub disk_free_bytes: f64,
    pub machine: String,
    /// The host's own word (normal, warning, ...); Go publishes the shown `pressure` beside it.
    pub memory_pressure: String,
    pub sampled_at: f64,
    pub swap_in_bytes_per_second: f64,
    pub swap_out_bytes_per_second: f64,
    pub swap_used_bytes: f64,
    pub total_memory_bytes: f64,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Lane {
    pub concurrency: Option<i64>,
    pub held: i64,
    pub label: String,
    pub name: String,
    pub plugin: Option<String>,
    pub priority: i64,
    #[serde(default)]
    pub removed: Option<bool>,
    pub running: i64,
    pub shares_limit: bool,
    pub waiting: i64,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Plugin {
    pub error: Option<String>,
    pub lanes: Vec<String>,
    pub loaded: bool,
    pub name: String,
    pub warning: Option<String>,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum AdviceAction {
    Keep,
    Raise,
    Lower,
}

/// What `agent-heavy advice --json` prints: whether the parallel limit should change, over the last 7 days at the current
/// limit. Go words it (`word`, `tone`, `reason`, `hint`); nothing applies it.
#[derive(Debug, Clone, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Advice {
    pub action: AdviceAction,
    pub hint: String,
    pub limit: Option<i64>,
    pub other_apps_pressure: bool,
    pub reason: String,
    pub signals: AdviceSignals,
    pub tone: Tone,
    pub word: String,
}

#[derive(Debug, Clone, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct AdviceSignals {
    pub finished_jobs: i64,
    pub full_share: f64,
    pub kills: i64,
    pub minutes_at_limit: i64,
    pub other_pressure_share: f64,
    pub queue_kills: i64,
    pub queue_pressure_share: f64,
    pub wait_seconds: f64,
}

/// What `agent-heavy settings get` prints: the headroom kept free when Adaptive adds jobs, and the whole percents Go accepts for
/// it with the sentences that name and refuse them.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Settings {
    #[serde(rename = "headroom.cpu")]
    pub headroom_cpu: i64,
    #[serde(rename = "headroom.memory")]
    pub headroom_memory: i64,
    #[serde(rename = "headroomRange")]
    pub range: HeadroomRange,
}

#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct HeadroomRange {
    pub cpu_error: String,
    pub max: i64,
    pub memory_error: String,
    pub min: i64,
    pub text: String,
}

/// What an action command prints with `--json`.
#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct ActionResult {
    pub message: String,
}

/// The structured error `{"error": ...}` a failed command prints with `--json`.
#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Failure {
    pub error: String,
    /// `agent-remote configure` says `"password"` when it is the password it refuses, and nothing else says anything.
    #[serde(default)]
    pub kind: Option<String>,
}
