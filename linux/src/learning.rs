//! Learning: what Go says of the learned workload groups (the Mac's `AgentLearning.swift` and `LearningSection.swift`). Go
//! decides everything (ADR 0014): `agent-heavy profiles list|show --json` publishes the groups, their confidence word and tone,
//! the estimate, the limits and the refusals; the shell spells numbers and lays the page out. This file is everything that is not
//! drawing: Go's answers read strictly (an unknown field, a missing field, an unknown kind or a duplicate is refused, never guessed),
//! the commands, and the Mac's words. It is tested without a display; `learning_page.rs` draws it.

use crate::client::{Client, ClientError, Command};
use crate::model::{Confidence, PredictionSource, Tone};
use crate::words;
use serde::Deserialize;
use std::collections::HashSet;

/// The tools the Tool filter offers, in the Mac's order (`LearningFilter.tools`); Go's vocabulary, so a group with another tool is
/// refused, not shown.
pub const TOOLS: [&str; 14] = [
    "go",
    "javascript",
    "python",
    "swift",
    "cargo",
    "make",
    "gmake",
    "just",
    "docker",
    "gradle",
    "maven",
    "xcode",
    "shell",
    "other",
];

/// The operations a group can have (Go's `profileOperations`).
pub const OPERATIONS: [&str; 12] = [
    "tests",
    "browser-tests",
    "native-tests",
    "race-tests",
    "full-tests",
    "build",
    "lint",
    "typecheck",
    "dependencies",
    "benchmark",
    "checks",
    "other",
];

/// The confidences the Confidence filter offers, in the Mac's order.
pub const CONFIDENCES: [&str; 4] = ["high", "medium", "low", "unknown"];

/// The Mac's server-side bound on `projects`.
pub const MAX_PROJECTS: usize = 500;

/// The page size of the group list (the Mac's `pageSize`).
pub const PAGE_SIZE: i64 = 50;

/// The Mac's words (`native/Learning`, the shared `learning` and `learningPage` lists in `ui-copy.json`), in this platform's words
/// where they name the machine (`words::platform`). `{}` is where a number or a name goes.
pub mod copy {
    pub const SEARCH: &str = "Search groups, workloads and projects";
    pub const SEARCH_HELP: &str = "Press Return to search.";
    pub const SIGNIFICANT: &str = "Significant";
    pub const SIGNIFICANT_HELP: &str =
        "Only groups where a parameter, such as a flag or a scope, changes the cost";
    pub const SIGNIFICANT_NAME: &str = "Only groups with significant parameters";
    pub const ANY_PROJECT: &str = "Any project";
    pub const ANY_TOOL: &str = "Any tool";
    pub const ANY_CONFIDENCE: &str = "Any confidence";
    pub const PROJECT_FILTER: &str = "Project filter";
    pub const TOOL_FILTER: &str = "Tool filter";
    pub const CONFIDENCE_FILTER: &str = "Confidence filter";
    pub const NO_MATCH: [&str; 2] = [
        "No matching groups",
        "Clear a filter or the search to see more groups.",
    ];
    pub const NOTHING: [&str; 2] = [
        "Nothing learned yet",
        "Learning fills as jobs run through the queue with resource monitoring on.",
    ];
    pub const NO_WORKLOADS: &str = "No learned workloads";
    pub const PREVIOUS_PAGE: &str = "Previous page";
    pub const NEXT_PAGE: &str = "Next page";
    pub const LOADING_GROUP: &str = "Loading group…";
    pub const LOADING: &str = "Loading learned workloads…";
    pub const UNAVAILABLE: [&str; 2] = ["Group unavailable", "Reload the group to try again."];
    pub const CLOSE: &str = "Close";
    pub const SHOW_GROUP: &str = "Show this group";
    pub const SIGNIFICANT_PARAMETER: &str = "Significant parameter {}";
    pub const SIGNIFICANT_TAG_HELP: &str =
        "This parameter changes the cost, so jobs with and without it are estimated apart";
    pub const WORKLOADS_VARIANTS: &str = "{} · {}";

    pub const ESTIMATE: &str = "Estimate on this Mac";
    pub const NO_ESTIMATE: &str =
        "No estimate until this Mac is identified. Nothing is invented meanwhile.";
    pub const MINIMUMS: &str = "Your minimums: RAM {} · CPU {}";
    pub const AUTOMATIC: &str = "automatic";
    pub const RUNS: &str = "Runs";
    pub const SUCCESSFUL: &str = "Successful";
    pub const INCOMPLETE: &str = "Incomplete or failed";
    pub const PEAK_MEMORY: &str = "Peak memory";
    pub const PEAK_CPU: &str = "Peak CPU";
    pub const LAST_RUN: &str = "Last run";
    pub const PARAMETERS: &str = "Parameters";
    pub const PARAMETERS_HELP: &str = "A significant parameter, such as a flag or a test scope, changes the cost, so jobs with and without it are estimated separately. Pin one to keep it separate before the runs show it; ignore one to keep a single estimate.";
    pub const NO_PARAMETERS: &str =
        "None yet. One counts once 8 runs with it and 8 without differ by half again or more.";
    pub const PINNED: &str = "Pinned as significant";
    pub const IGNORED: &str = "Ignored";
    pub const IS_SIGNIFICANT: &str = "Significant";
    pub const NOT_SIGNIFICANT: &str = "Not significant";
    pub const WORKLOADS: &str = "Workloads";
    pub const FIND_WORKLOAD: &str = "Find a workload in this group";
    pub const PREVIOUS_WORKLOADS: &str = "Previous workloads";
    pub const NEXT_WORKLOADS: &str = "Next workloads";
    pub const NO_WORKLOAD_MATCH: &str = "No workload matches this search.";
    pub const VARIANTS: &str = "Variants";
    pub const RECENT_RUNS: &str = "Recent runs";
    pub const NO_RUNS: &str = "No retained runs.";
    pub const SUCCEEDED: &str = "Succeeded";
    pub const TRUNCATED: &str = "Showing a bounded selection of retained {}.";
    pub const WORKLOAD_UNNAMED: &str = "Workload {}";
    pub const RELOAD: &str = "Reload Group";
    pub const RELOAD_HELP: &str = "Discard unsaved edits and read the group again";

    pub const CLEAR: &str = "Clear";
    pub const MERGE_BUTTON: &str = "Merge…";
    pub const MERGE: &str = "Merge";
    pub const KEEP: &str = "Keep";
    pub const ADD_TO_MERGE: &str = "Add to merge selection";
    pub const REMOVE_FROM_MERGE: &str = "Remove from merge selection";
    pub const KEPT: &str = " (kept)";
    pub const MOVES_WITH_GROUP: &str = " (moves with its group)";
    pub const SPLIT_OUT: &str = "Split into its own group";
    pub const SPLIT_TITLE: &str = "Split this workload out?";
    pub const SPLIT: &str = "Split";
    pub const CORRECTIONS: &str = "Corrections";
    pub const NAME: &str = "Name";
    pub const MINIMUM_RAM: &str = "Minimum RAM";
    pub const MINIMUM_CPU: &str = "Minimum CPU";
    pub const MINIMUMS_NOTE: &str =
        "Minimums only raise the learned reservation. Leave a field blank for automatic.";
    pub const SAVE: &str = "Save Corrections";
    /// Linux only: a group asked for while a change is being made (a click, a job's link) is not opened, and says so.
    pub const OPEN_WHEN_DONE: &str =
        "A change is being made. Open the group again when it has finished.";
    /// Linux only: what a confirmed question says when the page cannot act on it yet; it never closes without saying why.
    pub const BUSY: &str = "Agent Queue is still reading. Confirm again when it has finished.";
    /// Linux only: a number typed with a separator and three digits after it could be a thousand or a fraction.
    pub const AMBIGUOUS_NUMBER: &str = "‘{}’ could mean a thousand or a fraction. Write a thousand as {}, and the fraction with another digit, as {}.";
    pub const RESET_BUTTON: &str = "Reset Measurements…";
    pub const RESET_TITLE: &str = "Reset measured runs?";
    pub const RESET: &str = "Reset";

    // The changes: confirmations, the selection and what a failed change says. The Mac's words, but for the ones marked Linux.
    pub const MERGE_TITLE: &str = "Merge {}?";
    pub const MERGE_EFFECT: &str = "Everything else selected moves into ‘{}’ with its history, keeping that name and the highest minimums. Future runs share one estimate. Active jobs continue.";
    /// Linux: Ctrl+click is the Mac's Command-click.
    pub const MERGE_NEEDS_TARGET: &str =
        "Add the group to keep to the selection first: use its add button or Ctrl+click it.";
    pub const SPLIT_BODY: &str = "Move ‘{}’ to its own group with all of its variants and runs. It stays out of automatic grouping, and active jobs continue.";
    pub const RESET_BODY: &str = "Remove this group's measured runs and return it to cautious first-run estimates. Its name, grouping and minimums stay, and active jobs continue.";
    pub const TO_MERGE: &str = "To merge: ";
    pub const GROUP: &str = "Group";
    pub const WORKLOAD: &str = "Workload";
    pub const BACK: &str = "Back to {}";
    pub const CANCEL: &str = "Cancel";
    pub const PIN: &str = "Pin";
    pub const IGNORE: &str = "Ignore";
    pub const UNPIN: &str = "Unpin";
    pub const STOP_IGNORING: &str = "Stop Ignoring";
    pub const PIN_HELP: &str = "Always estimate jobs with this parameter separately";
    pub const IGNORE_HELP: &str = "Never estimate jobs with this parameter separately";
    pub const UNPIN_HELP: &str = "Let the measured runs decide again";
    pub const SHOW_GROUP_ITEM: &str = "Show Group";
    pub const ADD_ITEM: &str = "Add to Merge Selection";
    pub const REMOVE_ITEM: &str = "Remove from Merge Selection";
    pub const MERGE_INTO_ITEM: &str = "Merge Selection into This Group…";
    pub const SPLIT_ITEM: &str = "Split into Its Own Group…";
    pub const RAM_UNIT: &str = "RAM unit";
    pub const CONFIRM_FAILED: &str = "Could not confirm the correction. {} Reload to check whether it was applied before retrying. Your edits are preserved.";
    pub const REFRESH_FAILED: &str = "The correction was saved, but the list could not refresh. {}";
    /// Linux: what a recording says to a change, and the line under the list that says how a merge starts (the Mac's names
    /// Command-click and dragging; dragging is not ported).
    pub const RECORDED: &str = "A recorded status cannot change what is learned.";
    pub const MERGE_HINT: &str = "Ctrl+click or add groups to the selection to merge them.";

    /// What the Mac says when Go answers for another group than the one asked for.
    pub const OTHER_WORKLOAD: &str =
        "Controller returned a different workload. Reload before trying again.";
    /// What a failed read says before Go's own words.
    pub const LOAD_FAILED: &str = "Could not load learned workloads. {}";
    pub const GROUP_FAILED: &str = "Could not load this workload. {}";
    /// What a group changing under a member search says, and a backend that answers with another page than was asked for.
    pub const MEMBERS_CHANGED: &str =
        "This group changed. Reload it to review the latest members; your draft is preserved.";
    pub const MEMBERS_WRONG_PAGE: &str = "The backend did not return the requested member page. Update the app and reload the group.";

    /// Every word of the shared `learning` list that this page shows, for the words test: the list is the Mac's labels, and each
    /// one is here or in `CHANGES`.
    pub const SHARED: [&str; 58] = [
        SEARCH,
        SIGNIFICANT,
        ANY_PROJECT,
        ANY_TOOL,
        ANY_CONFIDENCE,
        NO_MATCH[0],
        NO_MATCH[1],
        NOTHING[0],
        NOTHING[1],
        NO_WORKLOADS,
        PREVIOUS_PAGE,
        NEXT_PAGE,
        LOADING_GROUP,
        UNAVAILABLE[0],
        UNAVAILABLE[1],
        ESTIMATE,
        NO_ESTIMATE,
        RUNS,
        SUCCESSFUL,
        INCOMPLETE,
        PEAK_MEMORY,
        PEAK_CPU,
        LAST_RUN,
        PARAMETERS,
        NO_PARAMETERS,
        PINNED,
        IGNORED,
        NOT_SIGNIFICANT,
        WORKLOADS,
        FIND_WORKLOAD,
        PREVIOUS_WORKLOADS,
        NEXT_WORKLOADS,
        NO_WORKLOAD_MATCH,
        VARIANTS,
        RECENT_RUNS,
        NO_RUNS,
        RELOAD,
        "cores",
        CLEAR,
        MERGE_BUTTON,
        MERGE,
        KEEP,
        ADD_TO_MERGE,
        REMOVE_FROM_MERGE,
        KEPT,
        MOVES_WITH_GROUP,
        SPLIT_OUT,
        SPLIT_TITLE,
        SPLIT,
        CORRECTIONS,
        NAME,
        MINIMUM_RAM,
        MINIMUM_CPU,
        MINIMUMS_NOTE,
        SAVE,
        RESET_BUTTON,
        RESET_TITLE,
        RESET,
    ];
}

// ---- Go's answers, read strictly -----------------------------------------------------------------------------------

/// A field Go publishes as null until there is something to say: null is accepted, a missing field is not (serde would read a
/// missing `Option` as null, which hides a field Go dropped).
fn present<'de, D, T>(deserializer: D) -> Result<Option<T>, D::Error>
where
    D: serde::Deserializer<'de>,
    T: Deserialize<'de>,
{
    Option::<T>::deserialize(deserializer)
}

/// What Go refuses a group with: a word outside its vocabulary.
fn contract(why: impl Into<String>) -> ClientError {
    ClientError::Contract(why.into())
}

/// One workload group (`wire.Profile`). Every field is required; the three that are null until there is something to say are
/// options.
#[derive(Debug, Clone, PartialEq, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Profile {
    pub confidence: Confidence,
    /// The confidence as a word, and its tone: Go words and tones it.
    pub confidence_text: String,
    pub confidence_tone: Tone,
    #[serde(deserialize_with = "present")]
    pub cpu_floor_cores: Option<f64>,
    pub id: String,
    pub incomplete_count: i64,
    pub label: String,
    #[serde(deserialize_with = "present")]
    pub last_run_at: Option<f64>,
    pub member_count: i64,
    #[serde(deserialize_with = "present")]
    pub memory_floor_bytes: Option<i64>,
    pub operation: String,
    pub peak_cpu_cores: f64,
    pub peak_memory_bytes: i64,
    pub project: String,
    pub significant_features: Vec<String>,
    pub success_count: i64,
    pub tool: String,
    pub variant_count: i64,
}

impl Profile {
    fn check(&self) -> Result<(), ClientError> {
        if !TOOLS.contains(&self.tool.as_str()) {
            return Err(contract(format!("unknown tool {:?}", self.tool)));
        }
        if !OPERATIONS.contains(&self.operation.as_str()) {
            return Err(contract(format!("unknown operation {:?}", self.operation)));
        }
        if self.id.is_empty() {
            return Err(contract("a group has no id"));
        }
        Ok(())
    }

    /// The tags under a group's name: its project, tool and operation, each when it has one.
    pub fn tags(&self) -> Vec<String> {
        [
            self.project.clone(),
            tool_name(&self.tool),
            self.operation.clone(),
        ]
        .into_iter()
        .filter(|tag| !tag.is_empty())
        .collect()
    }
}

/// The limits and refusals the screens apply before they send a change, in Go's words (`wire.LearningRules`).
#[derive(Debug, Clone, PartialEq, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Rules {
    pub cpu_invalid: String,
    pub cpu_number_invalid: String,
    pub draft_unsaved: String,
    pub label_invalid: String,
    pub max_cpu_cores: i64,
    pub max_label_length: i64,
    pub max_memory_bytes: i64,
    pub max_search_length: i64,
    pub max_selection: i64,
    pub memory_invalid: String,
    pub memory_number_invalid: String,
    pub need_destination: String,
    pub need_other: String,
    pub search_invalid: String,
    pub selection_changed: String,
    pub selection_stale: String,
    pub too_many: String,
    pub workload_changed: String,
}

/// One page of groups (`wire.Catalog`).
#[derive(Debug, Clone, PartialEq, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Catalog {
    #[serde(deserialize_with = "present")]
    pub controller_applied_revision: Option<i64>,
    pub controller_status: String,
    /// Whether the controller has applied the learning, in the controller's words.
    pub controller_text: String,
    pub limit: i64,
    pub offset: i64,
    pub profiles: Vec<Profile>,
    /// Every project, whatever the page or the filters.
    pub projects: Vec<String>,
    pub revision: i64,
    pub rules: Rules,
    pub total: i64,
}

#[derive(Debug, Clone, PartialEq, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Measurements {
    pub incomplete_count: i64,
    #[serde(deserialize_with = "present")]
    pub last_run_at: Option<f64>,
    pub peak_cpu_cores: f64,
    pub peak_memory_bytes: i64,
    pub success_count: i64,
    pub variant_count: i64,
}

/// One workload (a job family) of a group.
#[derive(Debug, Clone, PartialEq, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Member {
    pub executable: String,
    pub family: String,
    pub features: Vec<String>,
    pub label: String,
    pub measurements: Measurements,
    pub operation: String,
    pub project: String,
    pub tool: String,
}

#[derive(Debug, Clone, PartialEq, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct MemberPage {
    pub limit: i64,
    pub offset: i64,
    pub query: String,
    pub total: i64,
}

#[derive(Debug, Clone, PartialEq, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Variant {
    pub family: String,
    pub id: String,
    pub incomplete_count: i64,
    #[serde(deserialize_with = "present")]
    pub last_run_at: Option<f64>,
    pub peak_cpu_cores: f64,
    pub peak_memory_bytes: i64,
    pub success_count: i64,
}

#[derive(Debug, Clone, PartialEq, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Run {
    pub cpu_cores: f64,
    pub cpu_seconds: f64,
    pub duration_seconds: f64,
    pub family: String,
    pub features: Vec<String>,
    pub id: String,
    pub machine: String,
    pub memory_bytes: i64,
    pub sampled_at: f64,
    pub success: bool,
    pub variant: String,
}

/// The metric a difference is about; Go publishes exactly these three.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Metric {
    Memory,
    Cpu,
    Duration,
}

#[derive(Debug, Clone, PartialEq, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Difference {
    pub median: f64,
    pub metric: Metric,
    pub other_median: f64,
    pub other_runs: i64,
    pub ratio: f64,
    pub runs: i64,
}

/// How the operator pinned a parameter.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Pin {
    Significant,
    Ignored,
}

/// A parameter of a group that changes the cost, or that the operator pinned.
#[derive(Debug, Clone, PartialEq, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Significance {
    pub differences: Vec<Difference>,
    pub feature: String,
    pub one_workload: bool,
    #[serde(deserialize_with = "present")]
    pub pinned: Option<Pin>,
    pub significant: bool,
}

/// The estimate for a group on this machine (`wire.GroupPrediction`).
#[derive(Debug, Clone, PartialEq, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Prediction {
    pub confidence: Confidence,
    pub cpu_cores: f64,
    #[serde(deserialize_with = "present")]
    pub duration_seconds: Option<f64>,
    pub family_samples: i64,
    pub memory_bytes: i64,
    pub samples: i64,
    pub source: PredictionSource,
}

/// Which lists of a detail hold fewer rows than exist.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Truncated {
    pub members: bool,
    pub runs: bool,
    pub variants: bool,
}

/// One group with a page of its workloads, its variants and its recent runs (`wire.Detail`).
#[derive(Debug, Clone, PartialEq, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Detail {
    #[serde(deserialize_with = "present")]
    pub controller_applied_revision: Option<i64>,
    pub controller_status: String,
    pub controller_text: String,
    /// Set only when one workload was inspected.
    #[serde(default)]
    pub inspected_family: Option<String>,
    pub member_page: MemberPage,
    pub members: Vec<Member>,
    /// Set only on the result of a change: the sentence to show once it applied.
    #[serde(default)]
    pub message: Option<String>,
    #[serde(deserialize_with = "present")]
    pub prediction: Option<Prediction>,
    #[serde(deserialize_with = "present")]
    pub prediction_machine: Option<String>,
    pub profile: Profile,
    pub revision: i64,
    pub rules: Rules,
    pub runs: Vec<Run>,
    pub significance: Vec<Significance>,
    pub truncated: Truncated,
    pub variants: Vec<Variant>,
}

fn unique<'a>(what: &str, ids: impl Iterator<Item = &'a str>) -> Result<(), ClientError> {
    let mut seen = HashSet::new();
    for id in ids {
        if !seen.insert(id) {
            return Err(contract(format!("{what} {id:?} appears twice")));
        }
    }
    Ok(())
}

/// Reads a page of groups as Go publishes it.
pub fn parse_catalog(bytes: &[u8]) -> Result<Catalog, ClientError> {
    let catalog: Catalog =
        serde_json::from_slice(bytes).map_err(|e| ClientError::Contract(e.to_string()))?;
    if catalog.projects.len() > MAX_PROJECTS {
        return Err(contract("too many project names"));
    }
    if catalog.offset < 0 || catalog.total < 0 || catalog.limit <= 0 {
        return Err(contract("the page is not a page"));
    }
    for profile in &catalog.profiles {
        profile.check()?;
    }
    unique("group", catalog.profiles.iter().map(|p| p.id.as_str()))?;
    Ok(catalog)
}

/// The revision a change's answer proves it reached, read strictly and nothing else of the answer: Ask agent needs no more, and
/// a change Go accepted must not be reported as failed for a field it does not use. `None` when the answer has no integer revision.
pub fn outcome_revision(bytes: &[u8]) -> Option<i64> {
    serde_json::from_slice::<serde_json::Value>(bytes)
        .ok()?
        .get("revision")?
        .as_i64()
        .filter(|revision| *revision >= 0)
}

/// Reads one group as Go publishes it.
pub fn parse_detail(bytes: &[u8]) -> Result<Detail, ClientError> {
    let detail: Detail =
        serde_json::from_slice(bytes).map_err(|e| ClientError::Contract(e.to_string()))?;
    detail.profile.check()?;
    for member in &detail.members {
        if !TOOLS.contains(&member.tool.as_str())
            || !OPERATIONS.contains(&member.operation.as_str())
        {
            return Err(contract(format!(
                "workload {:?} has an unknown kind",
                member.family
            )));
        }
    }
    unique("workload", detail.members.iter().map(|m| m.family.as_str()))?;
    unique("variant", detail.variants.iter().map(|v| v.id.as_str()))?;
    unique("run", detail.runs.iter().map(|r| r.id.as_str()))?;
    unique(
        "parameter",
        detail.significance.iter().map(|s| s.feature.as_str()),
    )?;
    Ok(detail)
}

// ---- The commands --------------------------------------------------------------------------------------------------

/// The list's filters. Each maps to a `profiles list` option; none or false means any.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct Filter {
    pub project: Option<String>,
    pub tool: Option<String>,
    pub confidence: Option<String>,
    pub significant: bool,
}

impl Filter {
    pub fn is_empty(&self) -> bool {
        *self == Self::default()
    }
}

impl Command {
    /// `profiles list --offset N --limit N --query Q [filters] --json`: one page of groups, as the Mac asks for it.
    pub fn profiles_list(offset: i64, limit: i64, query: &str, filter: &Filter) -> Self {
        let mut arguments = vec![
            "list".to_string(),
            "--offset".into(),
            offset.max(0).to_string(),
            "--limit".into(),
            limit.to_string(),
            "--query".into(),
            query.into(),
        ];
        for (flag, value) in [
            ("--project", &filter.project),
            ("--tool", &filter.tool),
            ("--confidence", &filter.confidence),
        ] {
            if let Some(value) = value {
                arguments.extend([flag.to_string(), value.clone()]);
            }
        }
        if filter.significant {
            arguments.push("--significant".into());
        }
        Self::profiles_read(arguments)
    }

    /// `profiles show ID [--members-query Q --members-offset N] --json`: one group, and with a member search, that page of its workloads.
    pub fn profiles_show(id: &str, members: Option<(&str, i64)>) -> Self {
        let mut arguments = vec!["show".to_string(), id.into()];
        if let Some((query, offset)) = members {
            arguments.extend([
                "--members-query".to_string(),
                query.into(),
                "--members-offset".into(),
                offset.max(0).to_string(),
            ]);
        }
        Self::profiles_read(arguments)
    }
}

/// Where the page gets its answers: Go, or a recording for the captures and the tests.
#[derive(Clone)]
pub enum Backend {
    Live(Client),
    /// What `profiles list` and `profiles show` printed. Nothing is asked of Go and nothing changes.
    Recorded {
        catalog: Vec<u8>,
        detail: Vec<u8>,
    },
}

impl Backend {
    pub fn catalog(
        &self,
        offset: i64,
        query: &str,
        filter: &Filter,
    ) -> Result<Catalog, ClientError> {
        match self {
            Self::Live(client) => {
                let read = |offset| {
                    parse_catalog(
                        &client.run(&Command::profiles_list(offset, PAGE_SIZE, query, filter))?,
                    )
                };
                let page = read(offset)?;
                // A merge can shrink the list below this page: the last page that exists is shown.
                if page.total > 0 && page.offset >= page.total {
                    return read((page.total - 1) / PAGE_SIZE * PAGE_SIZE);
                }
                Ok(page)
            }
            Self::Recorded { catalog, .. } => parse_catalog(catalog),
        }
    }

    pub fn detail(&self, id: &str, members: Option<(&str, i64)>) -> Result<Detail, ClientError> {
        match self {
            Self::Live(client) => {
                let detail = parse_detail(&client.run(&Command::profiles_show(id, members))?)?;
                // Go answers for the group asked for; a recording answers whatever it recorded.
                if detail.profile.id == id {
                    Ok(detail)
                } else {
                    Err(contract(copy::OTHER_WORKLOAD))
                }
            }
            Self::Recorded { detail, .. } => parse_detail(detail),
        }
    }
}

impl Backend {
    /// Sends one change with the revision it was made on, and reads Go's answer: the group after the change. A change made
    /// elsewhere since is refused by Go in its own words, never overwritten.
    pub fn change(&self, change: &crate::learning_change::Change) -> Result<Detail, ClientError> {
        match self {
            Self::Live(client) => parse_detail(&client.run(&Command::profiles_change(
                change.operation,
                &change.id,
                change.payload.clone(),
            ))?),
            Self::Recorded { .. } => Err(ClientError::Unavailable(copy::RECORDED.into())),
        }
    }
}

// ---- Words ---------------------------------------------------------------------------------------------------------

/// "Go", "JavaScript", "GNU make": a tool tag as the filter and the chips show it (the Mac's `learningToolName`).
pub fn tool_name(tool: &str) -> String {
    match tool {
        "javascript" => "JavaScript".into(),
        "gmake" => "GNU make".into(),
        _ => capitalized(tool),
    }
}

/// The first letter in capitals, as the Mac's `capitalized` on a single word.
pub fn capitalized(word: &str) -> String {
    let mut letters = word.chars();
    letters
        .next()
        .map(|first| first.to_uppercase().chain(letters).collect())
        .unwrap_or_default()
}

/// A confidence as the Confidence filter lists it (the Mac's `capitalized`).
pub fn confidence_name(confidence: &str) -> String {
    capitalized(confidence)
}

/// "1,234": the count with the English thousands separator, as the Mac's `formatted()` writes it.
pub fn grouped(count: i64) -> String {
    let digits = count.unsigned_abs().to_string();
    let mut out = String::new();
    for (index, digit) in digits.chars().enumerate() {
        if index > 0 && (digits.len() - index) % 3 == 0 {
            out.push(',');
        }
        out.push(digit);
    }
    if count < 0 {
        out.insert(0, '-');
    }
    out
}

/// "1 run", "3 runs" (the Mac's `learningPlural`).
pub fn plural(count: i64, word: &str) -> String {
    format!(
        "{} {word}{}",
        grouped(count),
        if count == 1 { "" } else { "s" }
    )
}

/// A decimal number as text with the English thousands separator in its whole part: "1000.5" is "1,000.5".
fn group_decimal(text: &str) -> String {
    let (whole, rest) = text.find('.').map_or((text, ""), |i| text.split_at(i));
    let whole = whole
        .parse::<i64>()
        .map_or_else(|_| whole.to_string(), grouped);
    format!("{whole}{rest}")
}

/// The abbreviated date and the shortened time, "Dec 20, 2026 at 3:04 PM" (the Mac's `learningDate`), in the platform's style.
pub fn date(timestamp: f64, style: words::Style) -> String {
    stamp(timestamp, true, style)
}

fn stamp(timestamp: f64, with_time: bool, style: words::Style) -> String {
    match gtk::glib::DateTime::from_unix_local(timestamp as i64) {
        Ok(time) if with_time => format!("{} at {}", style.date(&time), style.short_time(&time)),
        Ok(time) => style.date(&time),
        Err(_) => String::new(),
    }
}

/// A group's line under its name: "4 runs · 2 incomplete · peak 1 GiB · 1 CPU core · last run Dec 20, 2026".
pub fn group_line(profile: &Profile, style: words::Style) -> String {
    let mut line = format!(
        "{} · {} incomplete · peak {} · {}",
        plural(profile.success_count, "run"),
        profile.incomplete_count,
        words::gibibytes(profile.peak_memory_bytes as f64),
        words::cores(profile.peak_cpu_cores)
    );
    if let Some(last) = profile.last_run_at {
        line.push_str(&format!(" · last run {}", stamp(last, false, style)));
    }
    line
}

/// "1–50 of 120", or "No learned workloads".
pub fn page_label(catalog: &Catalog) -> String {
    if catalog.total <= 0 || catalog.profiles.is_empty() {
        return copy::NO_WORKLOADS.into();
    }
    let count = i64::try_from(catalog.profiles.len()).unwrap_or(0);
    format!(
        "{}–{} of {}",
        catalog.offset + 1,
        catalog.offset + count,
        catalog.total
    )
}

/// What a group's estimate rests on (the Mac's `learningEstimateBasis`): its confidence, and the successful runs of the last 30 days
/// on this machine when Go counted them.
pub fn estimate_basis(confidence: Confidence, family_samples: Option<i64>) -> String {
    let name = capitalized(match confidence {
        Confidence::Unknown => "unknown",
        Confidence::Low => "low",
        Confidence::Medium => "medium",
        Confidence::High => "high",
    });
    let runs = family_samples.map_or_else(String::new, |samples| {
        format!(
            ", from {} on this Mac in the last 30 days",
            plural(samples, "successful run")
        )
    });
    words::platform(&format!(
        "{name} confidence{runs}. A workload new to the group borrows this estimate."
    ))
}

/// The estimate line: "4 GiB · 3.5 CPU cores · about 1m 40s".
pub fn estimate_line(prediction: &Prediction) -> String {
    let mut line = format!(
        "{} · {}",
        words::gibibytes(prediction.memory_bytes as f64),
        words::cores(prediction.cpu_cores)
    );
    if let Some(seconds) = prediction.duration_seconds {
        line.push_str(&format!(" · about {}", words::duration(seconds)));
    }
    line
}

/// One phrase for a parameter's state (the Mac's `learningFindingWord`).
pub fn finding_word(finding: &Significance) -> &'static str {
    match finding.pinned {
        Some(Pin::Significant) => copy::PINNED,
        Some(Pin::Ignored) => copy::IGNORED,
        None if finding.significant => copy::IS_SIGNIFICANT,
        None => copy::NOT_SIGNIFICANT,
    }
}

/// A factor with at most one decimal, ties to even as the Mac's `.number.precision(.fractionLength(0...1))`: "8", "1.5".
fn factor(value: f64) -> String {
    group_decimal(&((value * 10.0).round_ties_even() / 10.0).to_string())
}

/// One sentence on what a parameter does to the cost (the Mac's `learningFinding`).
pub fn finding(finding: &Significance) -> String {
    let mut sentence = match finding.differences.first().filter(|d| d.ratio > 0.0) {
        Some(difference) => {
            let metric = match difference.metric {
                Metric::Memory => "memory",
                Metric::Cpu => "CPU",
                Metric::Duration => "time",
            };
            let (amount, direction) = if difference.ratio >= 1.0 {
                (difference.ratio, "more")
            } else {
                (1.0 / difference.ratio, "less")
            };
            format!(
                "Runs with it use {}× {direction} {metric} than runs without it ({} against {} runs).",
                factor(amount),
                difference.runs,
                difference.other_runs
            )
        }
        None if finding.significant => "Kept apart by your pin.".to_string(),
        None => "Not enough difference measured to keep it apart.".to_string(),
    };
    match finding.pinned {
        Some(Pin::Ignored) => sentence.push_str(" Ignored by you, so estimates borrow across it."),
        Some(Pin::Significant) if !finding.differences.is_empty() => {
            sentence.push_str(" Pinned by you.");
        }
        _ => {}
    }
    if finding.one_workload {
        sentence.push_str(" Only one workload has it.");
    }
    sentence
}

/// A memory minimum: "512 MiB", "4 GiB", "300 bytes" (the Mac's `learningMemoryFloor`).
pub fn memory_floor(bytes: i64) -> String {
    const MIB: i64 = 1_048_576;
    if bytes < MIB {
        return format!("{} bytes", grouped(bytes));
    }
    if bytes < 1_073_741_824 {
        let mebibytes = (bytes as f64 / MIB as f64 * 100.0).round() / 100.0;
        return format!("{} MiB", group_decimal(&mebibytes.to_string()));
    }
    words::gibibytes(bytes as f64)
}

/// A CPU minimum: "2.0 CPU cores", "1.0 CPU core" (the Mac's `learningCPUFloor`, which spells a double as Swift does).
pub fn cpu_floor(value: f64) -> String {
    format!(
        "{value:?} CPU {}",
        if value == 1.0 { "core" } else { "cores" }
    )
}

/// The name of a workload a run or a variant belongs to: its label, or "Workload" and the start of its identity.
pub fn member_label(detail: &Detail, family: &str) -> String {
    detail
        .members
        .iter()
        .find(|member| member.family == family)
        .map_or_else(
            || copy::WORKLOAD_UNNAMED.replace("{}", &family.chars().take(12).collect::<String>()),
            |member| member.label.clone(),
        )
}

/// "A variant's line": "Go tests · 2 successful · 1 incomplete · 1 GiB · 1 CPU core".
pub fn variant_line(detail: &Detail, variant: &Variant) -> String {
    format!(
        "{} · {} successful · {} incomplete · {} · {}",
        member_label(detail, &variant.family),
        variant.success_count,
        variant.incomplete_count,
        words::gibibytes(variant.peak_memory_bytes as f64),
        words::cores(variant.peak_cpu_cores)
    )
}

/// A recent run's two lines.
pub fn run_lines(detail: &Detail, run: &Run, style: words::Style) -> (String, String) {
    (
        format!(
            "{} · {} · {}",
            member_label(detail, &run.family),
            date(run.sampled_at, style),
            if run.success {
                copy::SUCCEEDED
            } else {
                copy::INCOMPLETE
            }
        ),
        format!(
            "{} · {} · {}",
            words::gibibytes(run.memory_bytes as f64),
            words::cores(run.cpu_cores),
            words::duration(run.duration_seconds)
        ),
    )
}

/// A workload's measurement line in the group's list of workloads.
pub fn member_line(member: &Member) -> String {
    format!(
        "{} · peak {} · {}",
        plural(member.measurements.success_count, "run"),
        words::gibibytes(member.measurements.peak_memory_bytes as f64),
        words::cores(member.measurements.peak_cpu_cores)
    )
}

/// A search as Go reads it: Go normalises to NFC and echoes that, so the page asks for it and compares like with like (the Mac's
/// string comparison is canonical).
pub fn search_text(text: &str) -> String {
    gtk::glib::normalize(text.trim(), gtk::glib::NormalizeMode::DefaultCompose).to_string()
}

/// A workload count of a group, "4 workloads" (the Workloads heading's trailing words).
pub fn workloads_count(detail: &Detail) -> String {
    plural(detail.member_page.total.max(0), "workload")
}

/// Whether a search the person typed is one Go would take: its bound and no control characters (the Mac checks the member
/// search this way with Go's own limit and sentence).
pub fn search_is_valid(query: &str, rules: &Rules) -> bool {
    i64::try_from(query.chars().count()).is_ok_and(|n| n <= rules.max_search_length)
        && !query.chars().any(char::is_control)
}
