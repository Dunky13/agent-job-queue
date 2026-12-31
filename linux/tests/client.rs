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
    ("inside", "echo inside > \"$(dirname \"$0\")/at\"\nsleep 30"),
    ("overflow", "head -c 3000000 /dev/zero | tr '\\0' 'x'"),
    ("build", "echo 412"),
    ("nobuild", "echo 0"),
];

/// Stand-ins for `agent-remote`, which sits beside the `agent-heavy` the client was made with: the argv and what is on standard input must be
/// exactly the Mac's, and each answer is Go's own fixture.
const REMOTE_SCRIPTS: &[(&str, &str)] = &[
    (
        "remote-status",
        concat!(
            "[ \"$*\" = \"status --json\" ] || exit 9\ncat '",
            env!("CARGO_MANIFEST_DIR"),
            "/../native/tests/fixtures/remote-status-ready-linux.json'"
        ),
    ),
    (
        "remote-status-checked",
        concat!(
            "[ \"$*\" = \"status --json --check-firewall\" ] || exit 9\ncat '",
            env!("CARGO_MANIFEST_DIR"),
            "/../native/tests/fixtures/remote-status-ready-linux.json'"
        ),
    ),
    // A controller that fails with text that is not JSON and echoes the password, so that it straddles the cut at 1000.
    (
        "remote-echo",
        "cat >/dev/null\nhead -c 995 /dev/zero | tr '\\0' 'x' >&2\necho ' correct horse and more' >&2\nexit 1",
    ),
    (
        "remote-enable",
        concat!(
            "[ \"$*\" = \"enable\" ] || exit 9\ncat '",
            env!("CARGO_MANIFEST_DIR"),
            "/../native/tests/fixtures/remote-status-ready-linux.json'"
        ),
    ),
    (
        "remote-disable",
        concat!(
            "[ \"$*\" = \"disable\" ] || exit 9\ncat '",
            env!("CARGO_MANIFEST_DIR"),
            "/../native/tests/fixtures/remote-status-saved-linux.json'"
        ),
    ),
    (
        "remote-configure",
        concat!(
            "[ \"$*\" = \"configure\" ] || exit 9\ninput=$(cat)\n[ \"$input\" = '{\"password\":\"correct horse\"}' ] || exit 8\ncat '",
            env!("CARGO_MANIFEST_DIR"),
            "/../native/tests/fixtures/remote-status-saved-linux.json'"
        ),
    ),
    (
        "remote-refused",
        "echo '{\"error\":\"Use at least 4 characters. No special characters required.\",\"kind\":\"password\"}'\nexit 125",
    ),
    // A Go failure that is not about the password: the controller's lock, a failed enable.
    (
        "remote-locked",
        "echo '{\"error\":\"Remote service registry is busy\"}'\nexit 125",
    ),
    ("remote-contract", "echo '{\"jobs\":[]}'"),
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
        let write = |name: &str, program: &str, script: &str| {
            let scripts = dir.join(name);
            std::fs::create_dir_all(&scripts).unwrap();
            let path = scripts.join(program);
            std::fs::write(&path, format!("#!/bin/sh\n{script}\n")).unwrap();
            std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o755)).unwrap();
        };
        for (name, script) in SCRIPTS {
            write(name, "agent-heavy", script);
        }
        for (name, script) in REMOTE_SCRIPTS {
            // The client is made with the `agent-heavy` beside it; phone access must never run that one.
            write(name, "agent-heavy", "exit 9");
            write(name, "agent-remote", script);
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
fn quit_ends_a_question_that_is_in_flight() {
    // The stand-in says it is inside the question, then would run for thirty seconds: only the flag can end it before that, and
    // the answer says so (a deadline would be a different error).
    let dir = scripts().join("inside");
    let at = std::ffi::CString::new(dir.join("at").to_str().unwrap()).unwrap();
    let _ = std::fs::remove_file(dir.join("at"));
    // SAFETY: the path is a valid C string and mkfifo only creates the file.
    assert_eq!(unsafe { libc::mkfifo(at.as_ptr(), 0o600) }, 0);
    let client = controller("inside");
    let cancel = std::sync::Arc::new(std::sync::atomic::AtomicBool::new(false));
    let asked = {
        let cancel = cancel.clone();
        std::thread::spawn(move || {
            let mut command = Command::status();
            command.timeout = Duration::from_secs(30);
            client.run_cancellable(&command, &[], &cancel)
        })
    };
    // The stand-in writes when it is inside; a stand-in that never arrives fails after a minute instead of hanging.
    let (arrived, line) = std::sync::mpsc::channel();
    let at = dir.join("at");
    std::thread::spawn(move || {
        let mut line = String::new();
        let _ = std::io::BufRead::read_line(
            &mut std::io::BufReader::new(std::fs::File::open(at).unwrap()),
            &mut line,
        );
        let _ = arrived.send(line);
    });
    let line = line
        .recv_timeout(Duration::from_secs(60))
        .expect("gave up waiting for the stand-in to be inside the question");
    assert_eq!(line.trim(), "inside");
    cancel.store(true, std::sync::atomic::Ordering::SeqCst);
    match asked.join().unwrap() {
        Err(ClientError::Unavailable(text)) => assert!(text.contains("Cancelled"), "{text}"),
        other => panic!("{other:?}"),
    }
    // A flag that is never set changes nothing about an ordinary read.
    let status = controller("status");
    let quiet = std::sync::atomic::AtomicBool::new(false);
    let out = status
        .run_cancellable(&Command::status(), &[], &quiet)
        .unwrap();
    assert!(!out.is_empty());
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

/// Phone access is `agent-remote status --json`, `enable`, `disable` and `configure` with the password as JSON on standard input, the
/// Mac's commands, and the answer after each is Go's status. A refusal is shown in Go's words, not as the JSON it came in.
#[test]
fn phone_access_is_read_and_changed_through_the_macs_commands() {
    let status = controller("remote-status").phone_status(false).unwrap();
    assert!(status.enabled && status.running);
    assert_eq!(status.url, "https://192.168.1.20:8443/");
    assert!(
        status
            .firewall
            .is_some_and(|firewall| firewall.commands.len() == 2)
    );
    assert!(
        controller("remote-enable")
            .phone_enabled(true)
            .unwrap()
            .enabled
    );
    assert!(
        !controller("remote-disable")
            .phone_enabled(false)
            .unwrap()
            .enabled
    );
    // The password reaches the controller on standard input only, as JSON, and never in the argv.
    let saved = controller("remote-configure")
        .phone_configure("correct horse")
        .unwrap();
    assert!(saved.configured && !saved.enabled);
    // Each stand-in exits 9 or 8 for any other argv or input: the commands really are these.
    assert!(controller("remote-enable").phone_status(false).is_err());
    assert!(controller("remote-status").phone_enabled(true).is_err());
    assert!(
        controller("remote-configure")
            .phone_configure("wrong")
            .is_err()
    );
    match controller("remote-refused").phone_configure("abc") {
        Err(ClientError::PasswordRefused(text)) => {
            assert_eq!(
                text,
                "Use at least 4 characters. No special characters required."
            )
        }
        other => panic!("{other:?}"),
    }
    assert!(matches!(
        controller("remote-contract").phone_status(false),
        Err(ClientError::Contract(_))
    ));
}

/// Phone access never runs `agent-heavy`, and a controller that is not installed is told, not guessed.
#[test]
fn phone_access_runs_the_remote_controller_beside_the_heavy_one() {
    // The heavy stand-in of this directory exits 9 for everything; the remote one answers.
    assert!(controller("remote-status").status().is_err());
    assert!(controller("remote-status").phone_status(false).is_ok());
    // No `agent-remote` beside this `agent-heavy`.
    match controller("status").phone_status(false) {
        Err(ClientError::Unavailable(text)) => assert!(text.contains("agent-remote"), "{text}"),
        other => panic!("{other:?}"),
    }
}

/// The page asks the host firewall again only when it is opened or refreshed: that read is `status --json --check-firewall`, and a
/// poll is `status --json`, which Go answers from what it kept.
#[test]
fn only_an_opened_page_asks_the_firewall_again() {
    assert!(
        controller("remote-status-checked")
            .phone_status(true)
            .is_ok()
    );
    assert!(
        controller("remote-status-checked")
            .phone_status(false)
            .is_err()
    );
    assert!(controller("remote-status").phone_status(true).is_err());
}

/// A password is never shown, whole or cut: not in a failure that is not Go's JSON, whichever way the output is cut, and not in a
/// `Debug` of the command that carries it.
#[test]
fn a_password_is_not_in_what_a_failure_or_a_debug_shows() {
    match controller("remote-echo").phone_configure("correct horse") {
        Err(ClientError::Failed(text)) => {
            assert!(!text.contains("corr") && !text.contains("hors"), "{text}");
            assert!(text.chars().count() <= 1_000);
        }
        other => panic!("{other:?}"),
    }
    let command = Command::remote_configure(agent_queue::phone::configuration("correct horse"));
    let shown = format!("{command:?}");
    assert!(
        !shown.contains("correct") && shown.contains("bytes"),
        "{shown}"
    );
}

/// Go's own sentence is shown as Go wrote it, whatever the password was: Go never echoes it, so nothing in the sentence is the
/// password, and replacing its letters would garble the only feedback on a refused password.
#[test]
fn go_s_refusal_is_shown_whole_whatever_the_password() {
    let go = "Use at least 4 characters. No special characters required.";
    for password in [
        "a",
        "e",
        "ab",
        "characters",
        "least 4 char",
        "My port is 8443",
    ] {
        match controller("remote-refused").phone_configure(password) {
            Err(ClientError::PasswordRefused(text)) => assert_eq!(text, go, "{password}"),
            other => panic!("{other:?}"),
        }
    }
}

/// Only Go's refusal of the password is about the password: another structured failure of Go's is told in its words and is not.
#[test]
fn only_a_password_refusal_is_about_the_password() {
    match controller("remote-locked").phone_configure("correct horse") {
        Err(ClientError::Failed(text)) => assert_eq!(text, "Remote service registry is busy"),
        other => panic!("{other:?}"),
    }
    assert!(matches!(
        controller("remote-locked").phone_enabled(true),
        Err(ClientError::Failed(_))
    ));
    assert!(matches!(
        controller("remote-echo").phone_configure("correct horse"),
        Err(ClientError::Failed(_))
    ));
}
