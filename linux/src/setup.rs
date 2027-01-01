//! Setup before `supervise` (ADR 0014, decision 6): the app asks Go what is left to do and does it. Go
//! decides and the app only runs `agent-heavy setup` when Go says `install`. Every other answer is shown, not decided:
//! a refusal becomes a `Report` that the tray's startup line and the setup page (`setup_page.rs`) both render, and the
//! next attempt asks again, so a refusal clears by itself once its cause is gone.
//!
//! What this file adds to Go's answer is only presentation: the words of a check that could not answer (Go was never
//! reached), and the package manager's reinstall command for the one case where the person has to repair the files
//! Go itself lives in.

use crate::client::{Client, ClientError, Command, Controller};
use serde::Deserialize;
use std::sync::atomic::{AtomicBool, Ordering};
use std::time::Duration;

/// The bound on a question and on `setup`, as before: setup is quick on Linux (a record write and a lock check), but a loaded host
/// or a slow file system can take a while, and a host that starts today must still start. Quit ends a question sooner.
pub const DEADLINE: Duration = Duration::from_secs(60);
/// `install` is answered with a fresh question after each run, so a loop is a bug and ends.
const STEPS: usize = 4;

#[derive(Debug, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "lowercase")]
enum Action {
    None,
    Install,
    Repair,
    Wait,
    Ask,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct Next {
    schema_version: u32,
    action: Action,
    reason: Option<String>,
    #[allow(dead_code)]
    repair: Option<Repair>,
    issues: Option<Vec<Issue>>,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct Repair {
    #[allow(dead_code)]
    action: String,
    #[allow(dead_code)]
    job_id: Option<i64>,
}

/// One requirement, as Go words it (the macOS schema).
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Issue {
    pub id: String,
    pub title: String,
    pub detail: String,
    pub path: Option<String>,
    pub actions: Vec<Recovery>,
    pub jobs: Option<Vec<Job>>,
}

/// What Go offers for a requirement. `reveal` is the one this app can do on Linux.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Recovery {
    pub id: String,
    pub title: String,
    #[allow(dead_code)]
    pub destructive: bool,
}

#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Job {
    pub id: i64,
    pub label: String,
    pub status: String,
}

/// Why setup is not done: Go asked for time, Go asked for a decision, or the question never got an answer.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Kind {
    Waiting,
    Attention,
    Unavailable,
}

/// Whether the package manager's reinstall is what the page offers.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Reinstall {
    No,
    /// The program cannot be found or run: only a reinstall repairs it.
    Yes,
    /// The build on disk is not the app's: reopening the app is first, a reinstall is for a mismatch that stays.
    IfItStays,
}

/// A refusal to start the helpers, with what the person needs to see. Every attempt and every question has exactly one outcome,
/// and the startup line and the setup page both read it.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Report {
    pub kind: Kind,
    /// Go's reason, or this app's words for a check that could not answer: the startup line.
    pub reason: String,
    /// What the system said, for the page under the reason (the line stays short).
    pub cause: String,
    pub issues: Vec<Issue>,
    pub reinstall: Reinstall,
}

impl Report {
    pub fn unavailable(reason: impl Into<String>, reinstall: Reinstall) -> Self {
        Self {
            kind: Kind::Unavailable,
            reason: reason.into(),
            cause: String::new(),
            issues: Vec::new(),
            reinstall,
        }
    }

    pub fn with_cause(mut self, cause: impl Into<String>) -> Self {
        self.cause = cause.into();
        self
    }

    /// The text the page shows under its headline when there are no requirements to show.
    pub fn page_text(&self) -> String {
        if self.cause.is_empty() {
            self.reason.clone()
        } else {
            format!("{} {}", self.reason, self.cause)
        }
    }

    /// The startup line the tray and the notification carry. These are the words the app has always used.
    pub fn status_line(&self) -> String {
        match self.kind {
            Kind::Waiting => format!("Setup is waiting: {}", self.reason),
            Kind::Attention => format!("Setup needs attention: {}", self.reason),
            Kind::Unavailable => self.reason.clone(),
        }
    }
}

/// What a check found: nothing in the way, or a refusal.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Outcome {
    Clear,
    Needs(Report),
}

/// What the supervisor tells the page about a check. It counts the asks, so the page does not have to be told each one:
/// `standing` is a refusal that has now been found on two asks in a row (a holder that was only exiting is gone by then).
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Found {
    pub outcome: Outcome,
    pub standing: bool,
}

fn command(arguments: &[&str], timeout: Duration) -> Command {
    Command {
        controller: Controller::Heavy,
        arguments: arguments.iter().map(|a| (*a).to_string()).collect(),
        input: None,
        timeout,
        structured_errors: false,
    }
}

fn parse(bytes: &[u8]) -> Result<Next, String> {
    let next: Next = serde_json::from_slice(bytes)
        .map_err(|e| format!("Setup answered with a response this app does not understand: {e}"))?;
    if next.schema_version != 1 {
        return Err(format!(
            "Setup answered with schema version {}, which this app does not understand.",
            next.schema_version
        ));
    }
    Ok(next)
}

/// What an answer of Go's means for the page, without running anything (`install` is the caller's to run).
fn judge(next: Next) -> Option<Outcome> {
    let reason = next.reason.unwrap_or_default();
    let issues = next.issues.unwrap_or_default();
    let kind = match next.action {
        Action::None => return Some(Outcome::Clear),
        Action::Install => return None,
        Action::Wait => Kind::Waiting,
        Action::Ask | Action::Repair => Kind::Attention,
    };
    Some(Outcome::Needs(Report {
        kind,
        reason,
        cause: String::new(),
        issues,
        reinstall: Reinstall::No,
    }))
}

/// Reads a recorded answer of `setup next` (a capture or a test): what it would show, with `install` read as nothing in the way.
pub fn recorded(bytes: &[u8]) -> Result<Outcome, String> {
    let next = parse(bytes)?;
    Ok(judge(next).unwrap_or(Outcome::Clear))
}

/// What a failed call says, in this page's words: the queue's deadline sentence is about a queue change, which this is not.
pub fn cause(error: &ClientError) -> String {
    match error {
        ClientError::Deadline(limit) => {
            format!("It did not answer within {} seconds.", limit.as_secs())
        }
        other => other.to_string(),
    }
}

fn failed(error: ClientError, prefix: &str) -> Outcome {
    // Only a file that is missing or cannot be run is the package's to repair; a start that failed for a passing reason, a
    // deadline or Go's own refusal is a failed attempt that is asked again.
    let reinstall = if matches!(error, ClientError::Missing(_)) {
        Reinstall::Yes
    } else {
        Reinstall::No
    };
    let text = match &error {
        ClientError::Failed(text) => format!("{prefix}{text}"),
        other => cause(other),
    };
    Outcome::Needs(Report::unavailable(text, reinstall))
}

/// Asks Go and does what it says until none is left, as before every start of `supervise`. A refusal is a `Report`. Quit ends
/// the question in flight: `cancel` is the flag Quit sets.
pub fn check(client: &Client, env: &[(String, String)], cancel: &AtomicBool) -> Outcome {
    for _ in 0..STEPS {
        if cancel.load(Ordering::SeqCst) {
            break;
        }
        let out = match client.run_cancellable(
            &command(&["setup", "next", "--json"], DEADLINE),
            env,
            cancel,
        ) {
            Ok(out) => out,
            Err(error) => return failed(error, "Setup failed: "),
        };
        let next = match parse(&out) {
            Ok(next) => next,
            Err(text) => return Outcome::Needs(Report::unavailable(text, Reinstall::Yes)),
        };
        match judge(next) {
            Some(outcome) => return outcome,
            None => {
                // Not cancellable: ending `setup` half way is not what Quit is for, and main let it finish.
                if let Err(error) = client.run_with(&command(&["setup"], DEADLINE), env) {
                    return failed(error, "Setup failed: ");
                }
            }
        }
    }
    Outcome::Needs(Report::unavailable(
        "Setup did not finish after repeated tries.",
        Reinstall::No,
    ))
}

/// The package manager that owns this app's files, which decides the words of the one recovery the app has to name itself.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Packager {
    Apt,
    Dnf,
    Pacman,
}

impl Packager {
    /// From the text of os-release: its `ID` and `ID_LIKE` name the family. Nothing else is looked at.
    pub fn from_os_release(text: &str) -> Option<Self> {
        let mut families = Vec::new();
        for line in text.lines() {
            if let Some((key, value)) = line.split_once('=')
                && matches!(key.trim(), "ID" | "ID_LIKE")
            {
                families.extend(
                    value
                        .trim()
                        .trim_matches(['"', '\''])
                        .split_whitespace()
                        .map(str::to_ascii_lowercase),
                );
            }
        }
        let has = |names: &[&str]| families.iter().any(|f| names.contains(&f.as_str()));
        if has(&["debian", "ubuntu"]) {
            Some(Self::Apt)
        } else if has(&["fedora", "rhel", "centos"]) {
            Some(Self::Dnf)
        } else if has(&["arch"]) {
            Some(Self::Pacman)
        } else {
            None
        }
    }

    /// This system's, from `/etc/os-release` (or `/usr/lib/os-release`, where the first is missing).
    pub fn this_system() -> Option<Self> {
        let text = ["/etc/os-release", "/usr/lib/os-release"]
            .into_iter()
            .find_map(|path| std::fs::read_to_string(path).ok())?;
        Self::for_system(
            std::path::Path::new("/run/ostree-booted").exists() || usr_is_read_only(),
            &text,
        )
    }

    /// An image-based system (Silverblue, Kinoite, SteamOS: a read-only `/usr`) cannot reinstall with these commands, whatever its
    /// `ID` says: none, so the page gives the sentence alone.
    pub fn for_system(read_only_usr: bool, os_release: &str) -> Option<Self> {
        if read_only_usr {
            return None;
        }
        Self::from_os_release(os_release)
    }
}

/// Whether `/usr` is mounted read-only, or this is an ostree image (`/run/ostree-booted`), where the package manager changes nothing.
fn usr_is_read_only() -> bool {
    let Ok(path) = std::ffi::CString::new("/usr") else {
        return false;
    };
    let mut stat = std::mem::MaybeUninit::<libc::statvfs>::zeroed();
    // SAFETY: `path` is a valid C string and `stat` has room for the one struct statvfs writes.
    let read = unsafe { libc::statvfs(path.as_ptr(), stat.as_mut_ptr()) };
    // SAFETY: statvfs returned 0, so it filled the struct.
    read == 0 && unsafe { stat.assume_init() }.f_flag & libc::ST_RDONLY != 0
}

/// The sentence and the command that reinstall Agent Queue with the package manager in use. Without one, only the sentence.
pub fn reinstall(packager: Option<Packager>) -> (&'static str, Option<&'static str>) {
    match packager {
        Some(Packager::Apt) => (
            "Reinstall Agent Queue with apt. A package you installed from a file is installed from that file again instead.",
            Some("sudo apt install --reinstall agent-queue"),
        ),
        Some(Packager::Dnf) => (
            "Reinstall Agent Queue with dnf. A package you installed from a file is installed from that file again instead.",
            Some("sudo dnf reinstall agent-queue"),
        ),
        Some(Packager::Pacman) => (
            "Install the AUR package agent-queue-bin again, with your AUR helper (yay is shown as an example).",
            Some("yay -S agent-queue-bin"),
        ),
        None => ("Install Agent Queue again with your package manager.", None),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn outcome(json: &str) -> Outcome {
        recorded(json.as_bytes()).unwrap()
    }

    #[test]
    fn answers_decode_strictly() {
        let none = parse(br#"{"schemaVersion":1,"action":"none"}"#).unwrap();
        assert_eq!(none.action, Action::None);
        let install =
            parse(br#"{"schemaVersion":1,"action":"install","reason":"Setting up this version"}"#)
                .unwrap();
        assert_eq!(install.action, Action::Install);
        assert!(parse(br#"{"schemaVersion":2,"action":"none"}"#).is_err());
        assert!(parse(br#"{"schemaVersion":1,"action":"later"}"#).is_err());
        assert!(parse(br#"{"schemaVersion":1,"action":"none","extra":1}"#).is_err());
        // An issue, a recovery and a job each refuse a field they do not know.
        for bad in [
            r#"{"schemaVersion":1,"action":"ask","issues":[{"id":"a","title":"t","detail":"d","actions":[],"extra":1}]}"#,
            r#"{"schemaVersion":1,"action":"ask","issues":[{"id":"a","title":"t","detail":"d","actions":[{"id":"x","title":"t","destructive":false,"extra":1}]}]}"#,
            r#"{"schemaVersion":1,"action":"wait","issues":[{"id":"a","title":"t","detail":"d","actions":[],"jobs":[{"id":1,"label":"l","status":"s","extra":1}]}]}"#,
            r#"{"schemaVersion":1,"action":"ask","issues":[{"id":"a","title":"t","detail":"d"}]}"#,
        ] {
            assert!(parse(bad.as_bytes()).is_err(), "{bad}");
        }
    }

    /// The four answers an installed Linux account can get, as Go writes them (`TestSetupNextLinuxContractGolden`).
    #[test]
    fn gos_linux_answers_are_what_the_page_shows() {
        let read = |name: &str| {
            std::fs::read(
                std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
                    .join("../native/tests/fixtures")
                    .join(name),
            )
            .unwrap()
        };
        assert_eq!(
            recorded(&read("setup-next-linux-none.json")).unwrap(),
            Outcome::Clear
        );
        // `install` is run, not shown: asked again afterwards.
        assert_eq!(
            parse(&read("setup-next-linux-install.json"))
                .unwrap()
                .action,
            Action::Install
        );
        let Outcome::Needs(record) = recorded(&read("setup-next-linux-record.json")).unwrap()
        else {
            panic!("a bad record is a requirement")
        };
        assert_eq!(record.kind, Kind::Attention);
        assert_eq!(record.issues.len(), 1);
        assert_eq!(record.issues[0].id, "paths-record");
        assert!(
            record.issues[0]
                .path
                .as_deref()
                .unwrap()
                .ends_with("/paths.json")
        );
        assert_eq!(record.issues[0].actions[0].id, "reveal");
        assert!(record.status_line().starts_with("Setup needs attention: "));
        let Outcome::Needs(holder) = recorded(&read("setup-next-linux-holder.json")).unwrap()
        else {
            panic!("a holder is a requirement")
        };
        assert_eq!(holder.issues[0].id, "queue-holder");
        assert!(holder.issues[0].actions.is_empty());
        assert!(holder.issues[0].detail.contains("pgrep -a agent-"));
        assert!(holder.reinstall == Reinstall::No && record.reinstall == Reinstall::No);
    }

    #[test]
    fn each_answer_has_one_meaning() {
        assert_eq!(
            outcome(r#"{"schemaVersion":1,"action":"none"}"#),
            Outcome::Clear
        );
        let Outcome::Needs(wait) =
            outcome(r#"{"schemaVersion":1,"action":"wait","reason":"Jobs are running"}"#)
        else {
            panic!()
        };
        assert_eq!(wait.kind, Kind::Waiting);
        assert_eq!(wait.status_line(), "Setup is waiting: Jobs are running");
        // A repair is the Mac's step; Linux has nothing to run for it, so it is shown as a requirement, never run.
        let Outcome::Needs(repair) = outcome(
            r#"{"schemaVersion":1,"action":"repair","reason":"Repairing: x","repair":{"action":"x"}}"#,
        ) else {
            panic!()
        };
        assert_eq!(repair.kind, Kind::Attention);
        assert_eq!(repair.status_line(), "Setup needs attention: Repairing: x");
    }

    #[test]
    fn a_check_that_could_not_answer_keeps_its_old_words() {
        let unavailable = failed(
            ClientError::Missing("Could not start the program: No such file".into()),
            "Setup failed: ",
        );
        let Outcome::Needs(report) = unavailable else {
            panic!()
        };
        assert_eq!(report.kind, Kind::Unavailable);
        assert_eq!(
            report.reinstall,
            Reinstall::Yes,
            "a missing program is the package's to repair"
        );
        assert!(report.status_line().starts_with("Could not start"));
        // A start that failed for a passing reason is retried, not a damaged install.
        let Outcome::Needs(busy) = failed(
            ClientError::Unavailable("Could not start x: Resource temporarily unavailable".into()),
            "",
        ) else {
            panic!()
        };
        assert_eq!(busy.reinstall, Reinstall::No);
        let Outcome::Needs(refused) = failed(ClientError::Failed("no".into()), "Setup failed: ")
        else {
            panic!()
        };
        assert_eq!(refused.status_line(), "Setup failed: no");
        assert_eq!(
            refused.reinstall,
            Reinstall::No,
            "Go's own refusal is not a damaged install"
        );
        let Outcome::Needs(slow) = failed(ClientError::Deadline(DEADLINE), "") else {
            panic!()
        };
        assert_eq!(slow.reinstall, Reinstall::No);
        assert_eq!(slow.reason, "It did not answer within 60 seconds.");
    }

    #[test]
    fn the_package_manager_comes_from_the_os_family() {
        let os = |text: &str| Packager::from_os_release(text);
        assert_eq!(os("ID=debian\nVERSION_ID=\"13\"\n"), Some(Packager::Apt));
        assert_eq!(os("ID=ubuntu\nID_LIKE=debian\n"), Some(Packager::Apt));
        assert_eq!(
            os("ID=linuxmint\nID_LIKE=\"ubuntu debian\"\n"),
            Some(Packager::Apt)
        );
        assert_eq!(os("ID=fedora\n"), Some(Packager::Dnf));
        assert_eq!(
            os("ID=almalinux\nID_LIKE=\"rhel centos fedora\"\n"),
            Some(Packager::Dnf)
        );
        assert_eq!(os("ID=arch\n"), Some(Packager::Pacman));
        assert_eq!(os("ID=endeavouros\nID_LIKE=arch\n"), Some(Packager::Pacman));
        assert_eq!(os("ID=nixos\n"), None);
        // Silverblue says `ID=fedora` and cannot reinstall with dnf.
        assert_eq!(
            Packager::for_system(false, "ID=fedora\n"),
            Some(Packager::Dnf)
        );
        assert_eq!(
            Packager::for_system(true, "ID=fedora\nVARIANT_ID=silverblue\n"),
            None
        );
        assert_eq!(
            os("PRETTY_NAME=\"Debian GNU/Linux\"\n"),
            None,
            "only ID and ID_LIKE count"
        );
        assert_eq!(
            reinstall(Some(Packager::Apt)).1,
            Some("sudo apt install --reinstall agent-queue")
        );
        assert_eq!(
            reinstall(Some(Packager::Dnf)).1,
            Some("sudo dnf reinstall agent-queue")
        );
        assert!(
            reinstall(Some(Packager::Pacman))
                .1
                .unwrap()
                .contains("agent-queue-bin")
        );
        assert_eq!(reinstall(None).1, None);
    }
}
