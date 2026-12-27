//! The CLI client against a stand-in `agent-heavy`: argv, deadlines, bounds and failures.

use agent_queue::client::{Client, ClientError, Command, Headroom, QueueAction};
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
    (
        "limit",
        "[ \"$*\" = \"limit 3 --json\" ] || exit 9\necho '{\"message\":\"Parallel job limit changed to 3.\"}'",
    ),
    (
        "scheduling",
        "[ \"$*\" = \"scheduling adaptive --json\" ] || exit 9\necho '{\"message\":\"Scheduling changed to Adaptive.\"}'",
    ),
    (
        "settings",
        concat!(
            "[ \"$*\" = \"settings get\" ] || exit 9\ncat '",
            env!("CARGO_MANIFEST_DIR"),
            "/../native/tests/fixtures/learning-settings.json'"
        ),
    ),
    (
        "headroom",
        "[ \"$*\" = \"settings set headroom.cpu 25 --json\" ] || exit 9\necho '{\"message\":\"CPU headroom saved. The next admission decision uses it.\"}'",
    ),
    (
        "refused",
        "echo 'cpu must be a whole percent from 5 to 50' >&2\nexit 1",
    ),
    (
        "agents",
        concat!(
            "[ \"$*\" = \"agents status --json\" ] || exit 9\ncat '",
            env!("CARGO_MANIFEST_DIR"),
            "/../native/tests/fixtures/agents-status-linux.json'"
        ),
    ),
    (
        "agents-install",
        concat!(
            "[ \"$*\" = \"agents install --runner claude --json\" ] || exit 9\ncat '",
            env!("CARGO_MANIFEST_DIR"),
            "/../native/tests/fixtures/agents-status-linux.json'"
        ),
    ),
    (
        "agents-refused",
        "echo 'Agent integration: Another agent integration update is running; try again when it finishes' >&2\nexit 1",
    ),
    (
        "update-installed",
        concat!(
            "[ \"$*\" = \"update-check --installed --json\" ] || exit 9\ncat '",
            env!("CARGO_MANIFEST_DIR"),
            "/../native/tests/fixtures/update-check-installed-linux.json'"
        ),
    ),
    (
        "update-check",
        concat!(
            "[ \"$*\" = \"update-check --json\" ] || exit 9\ncat '",
            env!("CARGO_MANIFEST_DIR"),
            "/../native/tests/fixtures/update-check-available-linux.json'"
        ),
    ),
    (
        "update-unreachable",
        "echo 'agent-heavy: The update feed could not be reached' >&2\nexit 125",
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

#[test]
fn the_limit_and_the_mode_are_the_macs_commands() {
    assert_eq!(
        controller("limit")
            .queue_action(&QueueAction::Limit(3))
            .unwrap(),
        "Parallel job limit changed to 3."
    );
    assert_eq!(
        controller("scheduling")
            .queue_action(&QueueAction::Scheduling("adaptive".into()))
            .unwrap(),
        "Scheduling changed to Adaptive."
    );
}

#[test]
fn the_headroom_is_read_and_saved_through_settings() {
    let settings = controller("settings").settings().unwrap();
    assert_eq!((settings.headroom_memory, settings.headroom_cpu), (10, 10));
    assert_eq!((settings.range.min, settings.range.max), (5, 50));
    assert_eq!(
        controller("headroom")
            .set_headroom(Headroom::Cpu, 25)
            .unwrap(),
        "CPU headroom saved. The next admission decision uses it."
    );
    // What Go refuses is shown in Go's words, not a guess.
    match controller("refused").set_headroom(Headroom::Cpu, 99) {
        Err(ClientError::Failed(text)) => {
            assert_eq!(text, "cpu must be a whole percent from 5 to 50")
        }
        other => panic!("{other:?}"),
    }
}

#[test]
fn the_agents_are_read_and_changed_through_the_macs_commands() {
    let status = controller("agents").agents_status().unwrap();
    assert_eq!(
        status
            .runners
            .iter()
            .map(|r| r.id.as_str())
            .collect::<Vec<_>>(),
        ["codex", "claude", "gemini"]
    );
    // The argv is the Mac's: `agents install --runner ID --json`, and the answer is the status after the change.
    assert_eq!(
        controller("agents-install")
            .agents_change("install", "claude")
            .unwrap()
            .runners
            .len(),
        3
    );
    // A command that does not match the stand-in's script exits 9: the argv really is what it expects.
    assert!(controller("agents-install").agents_status().is_err());
    // What Go refuses is shown in Go's words, as the Mac shows them.
    match controller("agents-refused").agents_change("install", "codex") {
        Err(ClientError::Failed(text)) => assert_eq!(
            text,
            "Agent integration: Another agent integration update is running; try again when it finishes"
        ),
        other => panic!("{other:?}"),
    }
    // An answer this app does not understand is a contract error, not an empty list.
    assert!(matches!(
        controller("contract").agents_status(),
        Err(ClientError::Contract(_))
    ));
}

/// The update check is `agent-heavy update-check [--installed] --json`: the installed side with no network, the check with it.
/// Go's refusal (a feed that cannot be read or verified) is shown in Go's words and never as a state.
#[test]
fn the_update_check_asks_go_and_shows_its_answer_or_its_refusal() {
    use agent_queue::updates::Kind;
    let installed = controller("update-installed").update_check(true).unwrap();
    assert_eq!(
        (installed.state, installed.build),
        (Kind::Unchecked, Some(6))
    );
    let checked = controller("update-check").update_check(false).unwrap();
    assert_eq!(checked.state, Kind::Available);
    assert_eq!(checked.latest.unwrap().build, 7);
    // The argv is exactly Go's: each stand-in exits 9 for the other command.
    assert!(controller("update-check").update_check(true).is_err());
    assert!(controller("update-installed").update_check(false).is_err());
    match controller("update-unreachable").update_check(false) {
        Err(ClientError::Failed(text)) => {
            assert_eq!(text, "agent-heavy: The update feed could not be reached")
        }
        other => panic!("{other:?}"),
    }
    assert!(matches!(
        controller("contract").update_check(false),
        Err(ClientError::Contract(_))
    ));
}
