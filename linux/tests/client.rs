//! The CLI client against a stand-in `agent-heavy`: argv, deadlines, bounds and failures.

use agent_queue::client::{Client, ClientError, Command};
use std::os::unix::fs::PermissionsExt;
use std::sync::OnceLock;
use std::time::Duration;

/// Every stand-in is written once, before any test spawns a child of any kind. A fork copies every
/// open file, so a child forked while a script is still open for writing holds that write handle
/// until it execs, and Linux refuses to execute the script meanwhile ("Text file busy"). That
/// includes the child of a test that never uses a stand-in, so every `Client` comes from `client`,
/// which writes them first.
const SCRIPTS: &[(&str, &str)] = &[
    (
        "status",
        concat!(
            "[ \"$*\" = \"status --json\" ] || exit 9\ncat '",
            env!("CARGO_MANIFEST_DIR"),
            "/../native/tests/fixtures/queue.json'"
        ),
    ),
    (
        "action",
        "[ \"$*\" = \"cancel 7 --json\" ] || exit 9\necho '{\"message\":\"Job #7 cancelled.\"}'",
    ),
    ("fail", "echo 'queue is closed' >&2\nexit 3"),
    (
        "structured",
        "echo '{\"error\":\"No such group.\"}'\nexit 1",
    ),
    ("contract", "echo '{\"jobs\":[]}'"),
    ("deadline", "sleep 30"),
    ("overflow", "head -c 3000000 /dev/zero | tr '\\0' 'x'"),
    ("build", "echo 412"),
    ("nobuild", "echo 0"),
];

fn scripts() -> &'static std::path::Path {
    static DIR: OnceLock<std::path::PathBuf> = OnceLock::new();
    DIR.get_or_init(|| {
        let dir = std::env::temp_dir().join(format!(
            "agent-queue-client-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .map_or(0, |d| d.as_nanos())
        ));
        for (name, script) in SCRIPTS {
            let scripts = dir.join(name);
            std::fs::create_dir_all(&scripts).unwrap();
            let path = scripts.join("agent-heavy");
            std::fs::write(&path, format!("#!/bin/sh\n{script}\n")).unwrap();
            std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o755)).unwrap();
        }
        dir
    })
}

/// The only way a test makes a `Client`, so none can run a child before the scripts are written.
fn client(executable: impl Into<std::path::PathBuf>) -> Client {
    scripts();
    Client::new(executable)
}

fn controller(name: &str) -> Client {
    client(scripts().join(name).join("agent-heavy"))
}

#[test]
fn status_runs_status_json_and_parses_the_fixture() {
    let client = controller("status");
    let snapshot = client.status().expect("status");
    assert_eq!(snapshot.queue.status_word, "Running");
}

#[test]
fn a_job_action_asks_for_the_sentence_to_show() {
    let client = controller("action");
    assert_eq!(client.job_action("cancel", 7).unwrap(), "Job #7 cancelled.");
}

#[test]
fn a_failure_shows_what_the_controller_said_on_either_stream() {
    let client = controller("fail");
    match client.status() {
        Err(ClientError::Failed(text)) => assert_eq!(text, "queue is closed"),
        other => panic!("{other:?}"),
    }
}

#[test]
fn a_structured_error_shows_its_sentence() {
    let client = controller("structured");
    let mut command = Command::status();
    command.structured_errors = true;
    match client.run(&command) {
        Err(ClientError::Failed(text)) => assert_eq!(text, "No such group."),
        other => panic!("{other:?}"),
    }
}

#[test]
fn a_status_this_app_does_not_understand_fails_visibly() {
    let client = controller("contract");
    match client.status() {
        Err(ClientError::Contract(_)) => {}
        other => panic!("{other:?}"),
    }
}

#[test]
fn the_deadline_ends_the_child_and_says_jobs_continue() {
    let client = controller("deadline");
    let mut command = Command::status();
    command.timeout = Duration::from_secs(1);
    match client.run(&command) {
        Err(error @ ClientError::Deadline(_)) => {
            assert!(error.to_string().contains("Jobs continue independently"))
        }
        other => panic!("{other:?}"),
    }
}

#[test]
fn output_past_two_megabytes_is_refused() {
    let client = controller("overflow");
    match client.run(&Command::status()) {
        Err(ClientError::Overflow) => {}
        other => panic!("{other:?}"),
    }
}

#[test]
fn the_build_on_disk_is_a_positive_number() {
    assert_eq!(controller("build").build_on_disk().unwrap(), 412);
    assert_eq!(controller("nobuild").build_on_disk().unwrap(), 0);
}

#[test]
fn a_missing_controller_says_so() {
    match client("/nonexistent/agent-heavy").status() {
        Err(ClientError::Unavailable(_)) => {}
        other => panic!("{other:?}"),
    }
}
