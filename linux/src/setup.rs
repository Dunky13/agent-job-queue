//! Setup before `supervise` (ADR 0014, decision 6): the app asks Go what is left to do and does it. Go
//! decides and the app only runs `agent-heavy setup` when Go says `install`; a wait or a question is
//! shown as the startup failure, and the next launch asks again.

use crate::client::{Client, ClientError, Command};
use serde::Deserialize;
use std::time::Duration;

/// Setup is quick on Linux (a record write and a lock check), but it can wait on the file system.
const DEADLINE: Duration = Duration::from_secs(60);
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
    #[allow(dead_code)]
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

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
struct Issue {
    #[allow(dead_code)]
    id: String,
    #[allow(dead_code)]
    title: String,
    #[allow(dead_code)]
    detail: String,
    #[allow(dead_code)]
    path: Option<String>,
    #[allow(dead_code)]
    actions: Vec<serde_json::Value>,
    #[allow(dead_code)]
    jobs: Option<Vec<serde_json::Value>>,
}

fn command(arguments: &[&str]) -> Command {
    Command {
        controller: crate::client::Controller::Heavy,
        arguments: arguments.iter().map(|a| (*a).to_string()).collect(),
        input: None,
        timeout: DEADLINE,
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

/// Runs setup until Go says none is left. An error is the text to show.
pub fn ensure(client: &Client, env: &[(String, String)]) -> Result<(), String> {
    for _ in 0..STEPS {
        let out = client
            .run_with(&command(&["setup", "next", "--json"]), env)
            .map_err(|e| e.to_string())?;
        let next = parse(&out)?;
        let reason = next.reason.unwrap_or_default();
        match next.action {
            Action::None => return Ok(()),
            Action::Install => match client.run_with(&command(&["setup"]), env) {
                Ok(_) => {}
                Err(ClientError::Failed(text)) => return Err(format!("Setup failed: {text}")),
                Err(other) => return Err(other.to_string()),
            },
            Action::Wait => return Err(format!("Setup is waiting: {reason}")),
            Action::Ask | Action::Repair => return Err(format!("Setup needs attention: {reason}")),
        }
    }
    Err("Setup did not finish after repeated tries.".into())
}

#[cfg(test)]
mod tests {
    use super::*;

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
    }
}
