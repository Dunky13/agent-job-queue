//! The CLI client against a stand-in `agent-heavy`: argv, deadlines, bounds and failures.

use agent_queue::client::{Client, ClientError, Command};
use std::os::unix::fs::PermissionsExt;
use std::path::PathBuf;
use std::time::Duration;

fn controller(name: &str, script: &str) -> Client {
    let dir =
        std::env::temp_dir().join(format!("agent-queue-client-{}-{name}", std::process::id()));
    std::fs::create_dir_all(&dir).unwrap();
    let path: PathBuf = dir.join("agent-heavy");
    std::fs::write(&path, format!("#!/bin/sh\n{script}\n")).unwrap();
    std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o755)).unwrap();
    Client::new(path)
}

#[test]
fn status_runs_status_json_and_parses_the_fixture() {
    let fixture = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../native/tests/fixtures/queue.json");
    let client = controller(
        "status",
        &format!(
            "[ \"$*\" = \"status --json\" ] || exit 9\ncat '{}'",
            fixture.display()
        ),
    );
    let snapshot = client.status().expect("status");
    assert_eq!(snapshot.queue.status_word, "Running");
}

#[test]
fn a_job_action_asks_for_the_sentence_to_show() {
    let client = controller(
        "action",
        "[ \"$*\" = \"cancel 7 --json\" ] || exit 9\necho '{\"message\":\"Job #7 cancelled.\"}'",
    );
    assert_eq!(client.job_action("cancel", 7).unwrap(), "Job #7 cancelled.");
}

#[test]
fn a_failure_shows_what_the_controller_said_on_either_stream() {
    let client = controller("fail", "echo 'queue is closed' >&2\nexit 3");
    match client.status() {
        Err(ClientError::Failed(text)) => assert_eq!(text, "queue is closed"),
        other => panic!("{other:?}"),
    }
}

#[test]
fn a_structured_error_shows_its_sentence() {
    let client = controller(
        "structured",
        "echo '{\"error\":\"No such group.\"}'\nexit 1",
    );
    let mut command = Command::status();
    command.structured_errors = true;
    match client.run(&command) {
        Err(ClientError::Failed(text)) => assert_eq!(text, "No such group."),
        other => panic!("{other:?}"),
    }
}

#[test]
fn a_status_this_app_does_not_understand_fails_visibly() {
    let client = controller("contract", "echo '{\"jobs\":[]}'");
    assert!(matches!(client.status(), Err(ClientError::Contract(_))));
}

#[test]
fn the_deadline_ends_the_child_and_says_jobs_continue() {
    let client = controller("deadline", "sleep 30");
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
    let client = controller("overflow", "head -c 3000000 /dev/zero | tr '\\0' 'x'");
    assert!(matches!(
        client.run(&Command::status()),
        Err(ClientError::Overflow)
    ));
}

#[test]
fn the_build_on_disk_is_a_positive_number() {
    assert_eq!(
        controller("build", "echo 412").build_on_disk().unwrap(),
        412
    );
    assert!(controller("nobuild", "echo 0").build_on_disk().is_err());
}

#[test]
fn a_missing_controller_says_so() {
    assert!(matches!(
        Client::new("/nonexistent/agent-heavy").status(),
        Err(ClientError::Unavailable(_))
    ));
}
