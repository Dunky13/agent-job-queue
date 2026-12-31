//! Ask agent without a display: the strict readers against the fixtures Go's `TestAssistContractGolden` writes, what each suggestion
//! means and which operation Apply runs, the session's rules, and the harness (argv, standard input, directory, environment, limits,
//! process group) against stand-in scripts. The dialog itself is `tests/gtk/assist.rs`.

use agent_queue::assist::{
    self, Applied, Backend, Outcome, Phase, Reply, Session, parse_answer, parse_prepared,
};
use agent_queue::client::{Client, ClientError};
use agent_queue::harness::{self, Failure, Run, Stopper};
use serde_json::{Value, json};
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::sync::OnceLock;
use std::time::{Duration, Instant};

#[path = "support/pidfd.rs"]
mod pidfd;

/// How long a killed process may take to be gone: a failure of the kill shows as this bound, never as a retry.
const GONE_WITHIN: Duration = Duration::from_secs(10);

fn fixture(name: &str) -> Vec<u8> {
    let path = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../native/tests/fixtures")
        .join(name);
    std::fs::read(&path).unwrap_or_else(|e| panic!("{}: {e}", path.display()))
}

fn value(name: &str) -> Value {
    serde_json::from_slice(&fixture(name)).expect("fixture is JSON")
}

fn prepared() -> assist::Prepared {
    parse_prepared(&fixture("assist-prepared.json")).expect("assist-prepared.json")
}

fn answer() -> assist::Answer {
    parse_answer(&fixture("assist-result.json")).expect("assist-result.json")
}

fn suggestion<'a>(answer: &'a assist::Answer, kind: &str) -> &'a assist::Suggestion {
    answer
        .suggestions
        .iter()
        .find(|s| s.kind.word() == kind)
        .unwrap_or_else(|| panic!("no {kind} suggestion"))
}

// ---- the contract -------------------------------------------------------------------------------------------------------------

#[test]
fn go_s_prepared_report_parses_with_its_words_unchanged() {
    let p = prepared();
    assert_eq!(p.command[0], "/usr/local/bin/claude");
    assert!(p.preset);
    assert_eq!(p.runner_name(), "Claude Code");
    assert_eq!(p.runners.len(), 2);
    assert_eq!(p.machine.limit, Some(3));
    assert_eq!(
        (p.machine.headroom_memory, p.machine.headroom_cpu),
        (20, 10)
    );
    assert!(p.prompt.starts_with("You are helping tune Agent Queue"));
    assert_eq!(p.groups["g2"].project, "acme-secret-project");
    assert_eq!(p.revision, 1);
}

#[test]
fn go_s_answer_parses_with_every_kind() {
    let a = answer();
    let kinds: Vec<&str> = a.suggestions.iter().map(|s| s.kind.word()).collect();
    assert_eq!(
        kinds,
        [
            "merge", "split", "label", "limit", "headroom", "note", "pin"
        ]
    );
    // The harness's words stay as it wrote them: markup is not interpreted anywhere.
    assert_eq!(suggestion(&a, "note").title, "<b>Browser</b>");
}

#[test]
fn a_field_go_adds_or_drops_is_refused() {
    for (name, parse) in [
        (
            "assist-prepared.json",
            (|b: &[u8]| parse_prepared(b).map(|_| ())) as fn(&[u8]) -> Result<(), ClientError>,
        ),
        ("assist-result.json", |b| parse_answer(b).map(|_| ())),
    ] {
        let mut added = value(name);
        added["surprise"] = json!(true);
        assert!(parse(added.to_string().as_bytes()).is_err(), "{name} +");
        let mut dropped = value(name);
        let first = dropped.as_object().unwrap().keys().next().unwrap().clone();
        dropped.as_object_mut().unwrap().remove(&first);
        assert!(
            parse(dropped.to_string().as_bytes()).is_err(),
            "{name} -{first}"
        );
    }
    let mut nested = value("assist-result.json");
    nested["suggestions"][0]["surprise"] = json!(1);
    assert!(parse_answer(nested.to_string().as_bytes()).is_err());
    let mut machine = value("assist-prepared.json");
    machine["machine"]["surprise"] = json!(1);
    assert!(parse_prepared(machine.to_string().as_bytes()).is_err());
}

#[test]
fn an_answer_that_cannot_be_true_is_refused() {
    let mut version = value("assist-result.json");
    version["version"] = json!(2);
    assert!(parse_answer(version.to_string().as_bytes()).is_err());
    let mut relative = value("assist-prepared.json");
    relative["command"][0] = json!("claude");
    assert!(parse_prepared(relative.to_string().as_bytes()).is_err());
    let mut unlisted = value("assist-prepared.json");
    unlisted["runner"] = json!("gemini");
    assert!(parse_prepared(unlisted.to_string().as_bytes()).is_err());
    let mut empty = value("assist-prepared.json");
    empty["prompt"] = json!("");
    assert!(parse_prepared(empty.to_string().as_bytes()).is_err());
}

#[test]
fn go_may_send_no_mapping_as_null() {
    // Go marshals a nil map as null, which means none.
    let mut none = value("assist-prepared.json");
    none["features"] = Value::Null;
    none["workloads"] = Value::Null;
    none["groups"] = Value::Null;
    let p = parse_prepared(none.to_string().as_bytes()).expect("null maps are empty maps");
    assert!(p.groups.is_empty() && p.features.is_empty() && p.workloads.is_empty());
}

// ---- what a suggestion means --------------------------------------------------------------------------------------------------

#[test]
fn each_effect_is_written_from_the_report_not_from_the_harness() {
    let (p, a) = (prepared(), answer());
    let effect = |kind| p.effect(suggestion(&a, kind)).expect(kind);
    assert_eq!(
        effect("merge"),
        "Merge ‘label-LABELSECRET’ (other-private-repo) into ‘go test ./... AWS_SECRET_ACCESS_KEY=ENVSECRET’ (acme-secret-project)"
    );
    assert_eq!(
        effect("split"),
        "Split ‘pnpm build --password hunter2’ out of ‘label-LABELSECRET’ (other-private-repo)"
    );
    assert_eq!(
        effect("label"),
        "Rename ‘deploy --token=sk-ARGVSECRET /Volumes/alice/private/repo’ (acme-secret-project) to ‘Go tests’"
    );
    assert_eq!(effect("limit"), "Limit 3 → 2");
    assert_eq!(
        effect("headroom"),
        "Headroom memory 20% → 25%, CPU 10% → 15%"
    );
    // A pseudonymised script maps back to the real one through Go's table.
    assert_eq!(
        effect("pin"),
        "Pin script:deploy-alice-prod as significant for ‘label-LABELSECRET’ (other-private-repo)"
    );
    assert!(p.effect(suggestion(&a, "note")).is_err());
}

#[test]
fn an_id_the_report_did_not_hold_cannot_be_applied() {
    let p = prepared();
    let mut a = value("assist-result.json");
    a["suggestions"][0]["groups"] = json!(["g1", "g9"]);
    a["suggestions"][1]["workload"] = json!("w2");
    let a = parse_answer(a.to_string().as_bytes()).unwrap();
    for index in [0, 1] {
        let s = &a.suggestions[index];
        assert!(p.effect(s).is_err(), "{:?}", s.kind);
        assert!(p.commands(s, 1).is_err(), "{:?}", s.kind);
        assert!(p.confirmation(s).is_none(), "{:?}", s.kind);
    }
}

fn args(command: &agent_queue::client::Command) -> Vec<&str> {
    command.arguments.iter().map(String::as_str).collect()
}

fn input(command: &agent_queue::client::Command) -> Value {
    serde_json::from_slice(command.input.as_deref().expect("a payload")).expect("JSON")
}

#[test]
fn each_kind_runs_the_operation_the_app_already_has() {
    let (p, a) = (prepared(), answer());
    let (g1, g2, g3) = (&p.groups["g1"].id, &p.groups["g2"].id, &p.groups["g3"].id);
    let one = |kind| {
        let mut commands = p.commands(suggestion(&a, kind), 7).expect(kind);
        assert_eq!(commands.len(), 1, "{kind}");
        commands.remove(0)
    };
    let merge = one("merge");
    assert_eq!(args(&merge), ["profiles", "merge", g1, "--json"]);
    assert_eq!(input(&merge), json!({"revision": 7, "targetId": g2}));
    assert!(merge.structured_errors);
    let split = one("split");
    assert_eq!(args(&split), ["profiles", "split", g1, "--json"]);
    assert_eq!(
        input(&split),
        json!({"revision": 7, "family": p.workloads["w1"].family})
    );
    // Edit replaces the floors too, so it keeps the ones the report saw (null: none).
    let label = one("label");
    assert_eq!(args(&label), ["profiles", "edit", g3, "--json"]);
    assert_eq!(
        input(&label),
        json!({"revision": 7, "label": "Go tests", "memoryFloorBytes": null, "cpuFloorCores": null})
    );
    let pin = one("pin");
    assert_eq!(args(&pin), ["profiles", "significance", g1, "--json"]);
    assert_eq!(
        input(&pin),
        json!({"revision": 7, "feature": "script:deploy-alice-prod", "pin": "significant"})
    );
    assert_eq!(args(&one("limit")), ["limit", "2", "--json"]);
    let both = p.commands(suggestion(&a, "headroom"), 7).unwrap();
    assert_eq!(
        both.iter().map(args).collect::<Vec<_>>(),
        [
            vec!["settings", "set", "headroom.memory", "25", "--json"],
            vec!["settings", "set", "headroom.cpu", "15", "--json"]
        ]
    );
    assert!(p.commands(suggestion(&a, "note"), 7).is_err());
}

#[test]
fn only_merge_and_split_ask_first() {
    let (p, a) = (prepared(), answer());
    let merge = p.confirmation(suggestion(&a, "merge")).expect("merge asks");
    assert_eq!(merge.title, "Share learning?");
    assert_eq!(merge.action, "Share learning");
    assert!(merge.message.contains("‘label-LABELSECRET’'s job families"));
    let split = p.confirmation(suggestion(&a, "split")).expect("split asks");
    assert_eq!(split.title, "Ungroup this workload?");
    for kind in ["label", "limit", "headroom", "pin", "note"] {
        assert!(p.confirmation(suggestion(&a, kind)).is_none(), "{kind}");
    }
}

// ---- the session ----------------------------------------------------------------------------------------------------------------

fn ready() -> Session {
    let mut session = Session::default();
    let ask = session.begin_prepare(None);
    assert!(session.finish_prepare(ask.epoch, Ok(prepared())));
    session
}

#[test]
fn nothing_is_sent_before_send_and_each_send_is_one_click() {
    let mut session = Session::default();
    assert!(session.begin_send().is_none(), "nothing prepared yet");
    let ask = session.begin_prepare(None);
    assert_eq!(session.phase, Phase::Preparing);
    assert!(
        session.begin_send().is_none(),
        "the report is still being built"
    );
    assert!(session.finish_prepare(ask.epoch, Ok(prepared())));
    assert_eq!(session.phase, Phase::Idle);
    let run = session.begin_send().expect("Send");
    assert_eq!(session.phase, Phase::Running);
    // Exactly the shown command and text.
    let p = prepared();
    assert_eq!(
        (run.command, run.prompt),
        (p.command, p.prompt.into_bytes())
    );
    assert!(
        session.begin_send().is_none(),
        "no second run while one is on its way"
    );
}

#[test]
fn a_slower_earlier_report_is_ignored() {
    let mut session = Session::default();
    let first = session.begin_prepare(None);
    let second = session.set_include_names(true);
    assert!(second.names && second.epoch > first.epoch);
    assert!(!session.finish_prepare(first.epoch, Ok(prepared())));
    assert!(session.prepared.is_none());
    assert!(session.finish_prepare(second.epoch, Ok(prepared())));
    session.close();
    let third = session.begin_prepare(None);
    session.close();
    assert!(!session.finish_prepare(third.epoch, Ok(prepared())));
}

#[test]
fn a_failed_report_shows_why_and_offers_no_send() {
    let mut session = Session::default();
    let ask = session.begin_prepare(None);
    session.finish_prepare(ask.epoch, Err("No harness can answer Ask agent".into()));
    assert!(!session.can_send());
    assert_eq!(
        session.error.as_deref(),
        Some("No harness can answer Ask agent")
    );
}

#[test]
fn an_invalid_answer_applies_nothing_and_shows_its_start_as_text() {
    let mut session = ready();
    session.begin_send().unwrap();
    session.finish_send(Reply::Invalid {
        message: "The answer is not valid suggestions".into(),
        raw: "not json".into(),
    });
    assert!(session.answer.is_none() && session.begin_apply(0).is_none());
    assert_eq!(session.raw.as_deref(), Some("not json"));
    // The next Send starts clean.
    session.begin_send().unwrap();
    assert!(session.raw.is_none() && session.error.is_none());
}

#[test]
fn each_suggestion_applies_once_and_learning_revisions_follow_the_sheet_s_own_changes() {
    let mut session = ready();
    session.begin_send().unwrap();
    session.finish_send(Reply::Answer(answer()));
    assert_eq!(session.revision(), 1, "the report's revision");
    let (commands, revision) = session.begin_apply(0).expect("merge");
    assert_eq!((commands.len(), revision), (1, 1));
    assert!(session.begin_apply(1).is_none(), "one at a time");
    session.finish_apply(
        0,
        Applied {
            outcome: Ok(()),
            revision: 2,
            unread: false,
        },
    );
    assert!(session.applied(0));
    assert!(session.begin_apply(0).is_none(), "applied once");
    let (_, revision) = session.begin_apply(1).expect("split");
    assert_eq!(revision, 2);
    session.finish_apply(
        1,
        Applied {
            outcome: Err("The learning data changed".into()),
            revision: 2,
            unread: false,
        },
    );
    assert_eq!(
        session.outcomes[&1],
        Outcome::Failed("The learning data changed".into())
    );
    assert!(
        session.begin_apply(1).is_some(),
        "a refusal can be tried again"
    );
    // A note has nothing to apply, and says so.
    let mut session = ready();
    session.begin_send().unwrap();
    session.finish_send(Reply::Answer(answer()));
    assert!(session.begin_apply(5).is_none());
    assert!(matches!(session.outcomes[&5], Outcome::Failed(_)));
}

#[test]
fn a_stop_leaves_no_error_behind() {
    let mut session = ready();
    session.begin_send().unwrap();
    session.finish_send(Reply::Stopped);
    assert!(session.error.is_none() && session.answer.is_none());
    assert!(session.can_send());
}

// ---- the harness ------------------------------------------------------------------------------------------------------------------

/// Every stand-in is written once, before any test spawns a child: a fork copies every open file, so a child forked while a script
/// is still open for writing holds that handle until it execs, and Linux refuses to execute the script meanwhile ("Text file
/// busy"). Every test calls `scripts()` first.
struct Scripts {
    dir: PathBuf,
}

impl Scripts {
    fn path(&self, name: &str) -> String {
        self.dir.join(name).to_string_lossy().into_owned()
    }
}

static SCRIPTS_DIR: OnceLock<PathBuf> = OnceLock::new();

/// Removes the stand-ins when the test process exits (libtest has no teardown of its own).
extern "C" fn remove_scripts() {
    if let Some(dir) = SCRIPTS_DIR.get() {
        let _ = std::fs::remove_dir_all(dir);
    }
}

fn scripts() -> &'static Scripts {
    static SCRIPTS: OnceLock<Scripts> = OnceLock::new();
    SCRIPTS.get_or_init(|| {
        let dir = std::env::temp_dir().join(format!("agent-queue-assist-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        SCRIPTS_DIR.set(dir.clone()).unwrap();
        // SAFETY: `remove_scripts` is a plain `extern "C" fn` that only removes a directory.
        unsafe {
            libc::atexit(remove_scripts);
        }
        let d = dir.to_string_lossy().into_owned();
        // What Go answers a learning change with: the group after it, as Learning reads it, at the revision named.
        for revision in [8, 12] {
            let mut detail: Value = serde_json::from_slice(
                &std::fs::read(
                    Path::new(env!("CARGO_MANIFEST_DIR"))
                        .join("../native/tests/fixtures/learning-detail.json"),
                )
                .unwrap(),
            )
            .unwrap();
            detail["revision"] = json!(revision);
            std::fs::write(dir.join(format!("detail-{revision}")), detail.to_string()).unwrap();
        }
        let mut drifted: Value = serde_json::from_slice(&std::fs::read(dir.join("detail-8")).unwrap()).unwrap();
        drifted["added"] = json!(true);
        drifted["profile"]["tool"] = json!("a-tool-added-later");
        std::fs::write(dir.join("detail-8-drifted"), drifted.to_string()).unwrap();
        let all: &[(&str, String)] = &[
            // The harness: echoes its prompt, shows where it runs, what it was given, and how it was started.
            ("echo", "cat".into()),
            ("where", "pwd\nls -ld .\nls -A | wc -l".into()),
            ("names", "env | cut -d= -f1 | sort".into()),
            ("home", "printf %s \"$HOME\"; printf ' '; printf %s \"$PATH\"".into()),
            ("fail", "echo boom >&2\nexit 3".into()),
            (
                "noisy",
                "head -c 5000 /dev/zero | tr '\\0' x >&2\necho END >&2\nexit 1".into(),
            ),
            ("flood", "head -c 1100000 /dev/zero".into()),
            ("hang", "sleep 60".into()),
            // A grandchild that holds the pipes open, in the harness's process group.
            (
                "orphan",
                format!(
                    "sleep 3600 &\necho $! > '{d}/orphan-grandchild'\necho $$ > '{d}/orphan-leader'\ntouch '{d}/orphan-ready'\nsleep 3600"
                ),
            ),
            // Running once `running` exists: the leader and a grandchild in its group have written their pids.
            (
                "started",
                format!(
                    "echo $$ > '{d}/stop-leader'\npwd > '{d}/stop-cwd'\nsleep 3600 &\necho $! > '{d}/stop-grandchild'\ntouch '{d}/running'\nwait"
                ),
            ),
            (
                "answer",
                r#"printf '{"version":1,"summary":"ok","suggestions":[]}'"#.into(),
            ),
            ("garbage", "printf 'not json at all'".into()),
            // Go's side: `assist parse FILE --json` prints the file back; the file's mode and name are recorded.
            (
                "go-parse",
                format!(
                    "[ \"$1 $2 $4\" = \"assist parse --json\" ] || exit 9\nls -l \"$3\" | cut -c1-10 > '{d}/answer-mode'\necho \"$3\" > '{d}/answer-path'\ncat \"$3\""
                ),
            ),
            // Go's decoding that waits to be released, so a Stop can come while it runs.
            (
                "go-parse-held",
                format!(
                    "touch '{d}/parsing'\nwhile [ ! -f '{d}/proceed' ]; do :; done\ncat \"$3\""
                ),
            ),
            // Go's learning changes: the revision after the change, and what it was given.
            (
                "go-profiles",
                format!(
                    "echo \"$*\" > '{d}/profiles-argv'\ncat > '{d}/profiles-stdin'\ncat '{d}/detail-8'"
                ),
            ),
            (
                "go-profiles-jump",
                format!("cat >/dev/null\ncat '{d}/detail-12'"),
            ),
            ("go-profiles-drifted", format!("cat >/dev/null\ncat '{d}/detail-8-drifted'")),
            ("go-profiles-no-revision", "cat >/dev/null\necho '{\"profile\":{}}'".into()),
            ("go-profiles-not-json", "cat >/dev/null\necho 'done'".into()),
            (
                "go-profiles-revision-only",
                "cat >/dev/null\necho '{\"revision\":8}'".into(),
            ),
            (
                "go-stale",
                "cat >/dev/null\necho '{\"error\":\"The learning data changed since it was loaded. Reload and try again.\"}'\nexit 1".into(),
            ),
            (
                "go-settings",
                format!("echo \"$*\" >> '{d}/settings-argv'\necho '{{\"message\":\"saved\"}}'"),
            ),
        ];
        for (name, body) in all {
            let path = dir.join(name);
            std::fs::write(&path, format!("#!/bin/sh\n{body}\n")).unwrap();
            std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o755)).unwrap();
        }
        Scripts { dir }
    })
}

fn run_script(name: &str, prompt: &str) -> Result<Vec<u8>, Failure> {
    let path = scripts().path(name);
    run_command(&[path.as_str()], prompt, harness::TIMEOUT)
}

fn run_command(command: &[&str], prompt: &str, timeout: Duration) -> Result<Vec<u8>, Failure> {
    let run = Run {
        command: command.iter().map(|s| s.to_string()).collect(),
        prompt: prompt.as_bytes().to_vec(),
    };
    let environment = vec![
        ("HOME".to_string(), "/home-of-the-test".to_string()),
        ("PATH".to_string(), "/usr/bin:/bin".to_string()),
    ];
    harness::run(&run, timeout, &environment, &Stopper::default())
}

fn environment() -> Vec<(String, String)> {
    vec![("PATH".to_string(), "/usr/bin:/bin".to_string())]
}

/// Waits for a file a stand-in writes, and fails loudly if it never does (instead of hanging the job).
fn await_file(path: &Path) {
    let deadline = Instant::now() + Duration::from_secs(60);
    while !path.exists() {
        assert!(
            Instant::now() < deadline,
            "{} never appeared",
            path.display()
        );
        std::thread::yield_now();
    }
}

fn pid_in(name: &str) -> i32 {
    std::fs::read_to_string(scripts().dir.join(name))
        .unwrap_or_else(|e| panic!("{name}: {e}"))
        .trim()
        .parse()
        .unwrap()
}

fn text(result: Result<Vec<u8>, Failure>) -> String {
    String::from_utf8(result.expect("the harness answered")).unwrap()
}

#[test]
fn the_prompt_goes_to_standard_input_exactly() {
    let prompt = "line one\n\u{2018}quoted\u{2019} and ünïcode\n".repeat(3_000);
    assert_eq!(text(run_script("echo", &prompt)), prompt);
}

#[test]
fn the_harness_runs_in_an_empty_private_directory_that_is_removed_afterwards() {
    let out = text(run_script("where", ""));
    let mut lines = out.lines();
    let (directory, listing, entries) = (
        lines.next().unwrap(),
        lines.next().unwrap(),
        lines.next().unwrap().trim(),
    );
    assert!(listing.starts_with("drwx------"), "{listing}");
    assert_eq!(entries, "0");
    assert!(directory.contains("agent-assist."), "{directory}");
    assert!(!Path::new(directory).exists(), "removed afterwards");
}

#[test]
fn the_environment_is_the_allowlist_and_the_path_is_made() {
    let all = |name: &str| match name {
        "HOME" => Some("/h".to_string()),
        "USER" => Some("u".to_string()),
        "LOGNAME" => Some("u".to_string()),
        "TMPDIR" => Some("/t".to_string()),
        "LANG" => Some("C".to_string()),
        _ => Some("must not pass".to_string()),
    };
    let environment = harness::child_environment(all, "/opt/tools/bin/claude");
    let names: Vec<&str> = environment.iter().map(|(k, _)| k.as_str()).collect();
    assert_eq!(names, ["HOME", "USER", "LOGNAME", "TMPDIR", "LANG", "PATH"]);
    assert_eq!(
        environment.last().unwrap().1,
        "/opt/tools/bin:/usr/bin:/bin:/usr/sbin:/sbin"
    );
    // A variable that is not set is not invented.
    let none = harness::child_environment(|_| None, "/x/claude");
    assert_eq!(
        none,
        [(
            "PATH".to_string(),
            "/x:/usr/bin:/bin:/usr/sbin:/sbin".to_string()
        )]
    );
    // And nothing else reaches the process: the child has exactly what it was given.
    let out = text(run_script("names", ""));
    for name in out.lines() {
        assert!(
            ["HOME", "PATH", "PWD", "SHLVL", "_", "OLDPWD"].contains(&name),
            "unexpected variable {name}"
        );
    }
    assert_eq!(
        text(run_script("home", "")),
        "/home-of-the-test /usr/bin:/bin"
    );
}

#[test]
fn no_shell_reads_the_arguments() {
    let hostile = "a; echo injected > /nonexistent/x && echo $(id) `id`";
    let out = text(run_command(&["/bin/echo", hostile], "", harness::TIMEOUT));
    assert_eq!(out.trim_end(), hostile);
    assert!(matches!(
        run_command(&["sh", "-c", "true"], "", harness::TIMEOUT),
        Err(Failure::Message(m)) if m.contains("absolute path")
    ));
    assert!(matches!(
        run_command(&[], "", harness::TIMEOUT),
        Err(Failure::Message(_))
    ));
}

#[test]
fn a_command_line_is_shown_so_a_shell_reads_it_back_to_the_same_argv() {
    let shown = harness::display(&[
        "/usr/local/bin/claude".into(),
        "-p".into(),
        "--tools".into(),
        String::new(),
        "it's $HOME".into(),
        "a b".into(),
    ]);
    assert_eq!(
        shown,
        r"/usr/local/bin/claude -p --tools '' 'it'\''s $HOME' 'a b'"
    );
}

#[test]
fn a_failing_harness_says_why_with_the_end_of_its_error_output() {
    let Err(Failure::Message(message)) = run_script("fail", "") else {
        panic!("expected a failure");
    };
    assert_eq!(message, "The harness failed (status 3).\nboom");
    let Err(Failure::Message(message)) = run_script("noisy", "") else {
        panic!("expected a failure");
    };
    // The last 2 KiB only.
    assert!(
        message.ends_with("END"),
        "{}",
        &message[message.len() - 20..]
    );
    assert!(message.len() < 2_048 + 60, "{}", message.len());
}

#[test]
fn more_than_a_mebibyte_stops_the_harness() {
    let Err(Failure::Message(message)) = run_script("flood", "") else {
        panic!("expected a failure");
    };
    assert_eq!(
        message,
        "The harness answer exceeds the 1 MiB limit and was stopped."
    );
}

#[test]
fn a_timeout_kills_the_whole_process_group() {
    let path = scripts().path("orphan");
    // The deadline is the one thing a timeout test cannot do without; the stand-in writes its pids as its first commands. The run
    // is on its own thread so that a deadline that never fires fails the test, instead of waiting out the stand-in's hour.
    let _ = std::fs::remove_file(scripts().dir.join("orphan-ready"));
    let (done, result) = std::sync::mpsc::channel();
    std::thread::spawn(move || {
        let _ = done.send(run_command(&[path.as_str()], "", Duration::from_secs(2)));
    });
    // The processes are watched from the moment they are known to be ours, before the deadline kills them.
    await_file(&scripts().dir.join("orphan-ready"));
    let watched = (
        pidfd::watch(pid_in("orphan-leader")),
        pidfd::watch(pid_in("orphan-grandchild")),
    );
    let result = result
        .recv_timeout(Duration::from_secs(60))
        .expect("the deadline never ended the run");
    let Err(Failure::Message(message)) = result else {
        panic!("expected a timeout");
    };
    assert_eq!(
        message,
        "The harness did not answer within 2 seconds and was stopped."
    );
    // The grandchild held the pipes open and is in the harness's group: the kill took it too.
    assert!(watched.1.gone(GONE_WITHIN), "the grandchild lives");
    assert!(watched.0.gone(GONE_WITHIN), "the leader lives");
}

#[test]
fn stop_kills_a_running_harness_and_its_group_and_refuses_one_not_yet_started() {
    let path = scripts().path("started");
    let marker = scripts().dir.join("running");
    let _ = std::fs::remove_file(&marker);
    let stopper = Stopper::default();
    let run = Run {
        command: vec![path],
        prompt: Vec::new(),
    };
    let runner = {
        let stopper = stopper.clone();
        // The deadline is only a fail-safe: if the kill did not work the run ends at it, with its message and not as stopped.
        std::thread::spawn(move || {
            harness::run(&run, Duration::from_secs(120), &environment(), &stopper)
        })
    };
    // It is running once it has written its pids; waiting on the file, not on the clock.
    await_file(&marker);
    let watched = (
        pidfd::watch(pid_in("stop-leader")),
        pidfd::watch(pid_in("stop-grandchild")),
    );
    // The app's Quit stops a run this way: it returns once the run has cleaned up, so the working directory is gone already.
    let cwd = std::fs::read_to_string(scripts().dir.join("stop-cwd")).unwrap();
    assert!(Path::new(cwd.trim()).exists(), "the harness runs in {cwd}");
    stopper.stop_and_wait(Duration::from_secs(60));
    assert!(
        !Path::new(cwd.trim()).exists(),
        "Stop left the harness's working directory"
    );
    assert_eq!(runner.join().unwrap().unwrap_err(), Failure::Stopped);
    // The flag alone would say Stopped: the processes must really be gone. The kill is certain but not instant, and the child is not
    // ours to reap, so its exit is waited for (bounded) and not read off the moment the run returned.
    assert!(watched.0.gone(GONE_WITHIN), "the harness lives");
    assert!(watched.1.gone(GONE_WITHIN), "its child lives");
    // A Stop that comes before the run refuses it.
    let again = Run {
        command: vec![scripts().path("echo")],
        prompt: Vec::new(),
    };
    assert_eq!(
        harness::run(&again, harness::TIMEOUT, &environment(), &stopper).unwrap_err(),
        Failure::Stopped
    );
}

// ---- Go and the harness together ----------------------------------------------------------------------------------------------

fn go(script: &str) -> Backend {
    Backend::Live(Client::new(scripts().path(script)))
}

fn ask(go_script: &str, harness_script: &str) -> Reply {
    let (backend, h) = (go(go_script), scripts().path(harness_script));
    let run = Run {
        command: vec![h],
        prompt: b"the report".to_vec(),
    };
    backend.ask(&run, harness::TIMEOUT, &Stopper::default())
}

#[test]
fn the_answer_goes_to_go_in_a_private_file_and_comes_back_as_suggestions() {
    let Reply::Answer(answer) = ask("go-parse", "answer") else {
        panic!("expected suggestions");
    };
    assert_eq!(
        (answer.summary.as_str(), answer.suggestions.len()),
        ("ok", 0)
    );
    let mode = std::fs::read_to_string(scripts().dir.join("answer-mode")).unwrap();
    assert_eq!(mode.trim(), "-rw-------");
    let file = std::fs::read_to_string(scripts().dir.join("answer-path")).unwrap();
    assert!(
        !Path::new(file.trim()).exists(),
        "the answer file is removed"
    );
}

#[test]
fn an_answer_go_refuses_is_shown_as_text_and_applies_nothing() {
    let Reply::Invalid { message, raw } = ask("go-parse", "garbage") else {
        panic!("expected an invalid answer");
    };
    assert!(message.starts_with(assist::copy::INVALID), "{message}");
    assert_eq!(raw, "not json at all");
    let Reply::Failed(message) = ask("go-parse", "fail") else {
        panic!("expected a failure");
    };
    assert!(message.starts_with("The harness failed"));
}

#[test]
fn a_recorded_backend_answers_and_applies_nothing() {
    let backend = Backend::Recorded {
        prepared: fixture("assist-prepared.json"),
        answer: fixture("assist-result.json"),
    };
    assert_eq!(backend.prepare(None, false).unwrap().runner, "claude");
    let run = Run {
        command: vec!["/nonexistent".into()],
        prompt: Vec::new(),
    };
    let Reply::Answer(answer) = backend.ask(&run, harness::TIMEOUT, &Stopper::default()) else {
        panic!("expected the recorded answer");
    };
    assert_eq!(answer.suggestions.len(), 7);
    let p = prepared();
    let commands = p.commands(&answer.suggestions[3], 1).unwrap();
    let applied = backend.apply(&commands, 1);
    assert_eq!(applied.outcome, Err(assist::copy::RECORDED.to_string()));
}

#[test]
fn a_learning_change_sends_the_json_on_stdin_and_follows_the_revision_only_by_one() {
    let (p, a) = (prepared(), answer());
    let merge = p.commands(suggestion(&a, "merge"), 7).unwrap();
    let applied = go("go-profiles").apply(&merge, 7);
    assert_eq!(applied.outcome, Ok(()));
    assert_eq!(applied.revision, 8, "exactly its own change");
    let argv = std::fs::read_to_string(scripts().dir.join("profiles-argv")).unwrap();
    assert_eq!(
        argv.trim(),
        format!("profiles merge {} --json", p.groups["g1"].id)
    );
    let sent: Value =
        serde_json::from_slice(&std::fs::read(scripts().dir.join("profiles-stdin")).unwrap())
            .unwrap();
    assert_eq!(sent, json!({"revision": 7, "targetId": p.groups["g2"].id}));
    // Learning changed elsewhere meanwhile (the revision jumped): later suggestions keep the old revision and refuse as stale.
    let jumped = go("go-profiles-jump").apply(&merge, 7);
    assert_eq!((jumped.outcome, jumped.revision), (Ok(()), 7));
}

/// A change Go accepted is applied whatever else its answer holds: only the revision that proves the outcome is read.
#[test]
fn a_change_go_accepted_is_never_reported_failed_for_a_field_the_app_does_not_need() {
    let (p, a) = (prepared(), answer());
    let merge = p.commands(suggestion(&a, "merge"), 7).unwrap();
    // The whole group with a field this app does not know and a tool word it does not know: applied, and the revision follows.
    let drifted = go("go-profiles-drifted").apply(&merge, 7);
    assert_eq!(
        (drifted.outcome, drifted.revision, drifted.unread),
        (Ok(()), 8, false)
    );
    // Only the revision, which is what proves it.
    let proof = go("go-profiles-revision-only").apply(&merge, 7);
    assert_eq!(
        (proof.outcome, proof.revision, proof.unread),
        (Ok(()), 8, false)
    );
    // No revision at all, or not JSON: still applied, with a note to look at Learning; the revision stays, so a later learning
    // suggestion is refused by Go as stale, which is right.
    for script in ["go-profiles-no-revision", "go-profiles-not-json"] {
        let unread = go(script).apply(&merge, 7);
        assert_eq!(
            (unread.outcome, unread.revision, unread.unread),
            (Ok(()), 7, true),
            "{script}"
        );
    }
    let mut session = ready();
    session.begin_send().expect("send");
    session.finish_send(Reply::Answer(answer()));
    session.begin_apply(0).expect("merge");
    session.finish_apply(0, go("go-profiles-not-json").apply(&merge, 7));
    assert_eq!(session.outcomes[&0], Outcome::AppliedUnread);
    assert!(session.applied(0), "it is not offered again");
}

#[test]
fn a_refused_change_says_it_in_go_s_words_and_keeps_the_revision() {
    let (p, a) = (prepared(), answer());
    let merge = p.commands(suggestion(&a, "merge"), 7).unwrap();
    let applied = go("go-stale").apply(&merge, 7);
    assert_eq!(
        applied.outcome,
        Err("The learning data changed since it was loaded. Reload and try again.".to_string())
    );
    assert_eq!(applied.revision, 7);
}

#[test]
fn headroom_runs_each_setting_in_turn() {
    let (p, a) = (prepared(), answer());
    let commands = p.commands(suggestion(&a, "headroom"), 1).unwrap();
    assert_eq!(go("go-settings").apply(&commands, 1).outcome, Ok(()));
    let calls = std::fs::read_to_string(scripts().dir.join("settings-argv")).unwrap();
    assert_eq!(
        calls.lines().collect::<Vec<_>>(),
        [
            "settings set headroom.memory 25 --json",
            "settings set headroom.cpu 15 --json"
        ]
    );
}

#[test]
fn sizes_are_said_the_way_a_file_manager_says_them() {
    assert_eq!(assist::size(0), "0 bytes");
    assert_eq!(assist::size(999), "999 bytes");
    assert_eq!(assist::size(12_345), "12.3 kB");
    assert_eq!(assist::size(1_500_000), "1.5 MB");
}

#[test]
fn stop_while_go_decodes_the_answer_drops_it() {
    let backend = go("go-parse-held");
    let run = Run {
        command: vec![scripts().path("answer")],
        prompt: b"the report".to_vec(),
    };
    let marker = scripts().dir.join("parsing");
    let _ = std::fs::remove_file(&marker);
    let stopper = Stopper::default();
    let asking = {
        let stopper = stopper.clone();
        std::thread::spawn(move || backend.ask(&run, harness::TIMEOUT, &stopper))
    };
    await_file(&marker);
    stopper.stop();
    std::fs::write(scripts().dir.join("proceed"), "").unwrap();
    assert!(matches!(asking.join().unwrap(), Reply::Stopped));
}

#[test]
fn a_kind_go_does_not_name_is_refused() {
    let mut unknown = value("assist-result.json");
    unknown["suggestions"][0]["kind"] = json!("rewrite");
    assert!(parse_answer(unknown.to_string().as_bytes()).is_err());
}

#[test]
fn a_nullable_field_go_always_writes_is_required() {
    for path in [
        &["machine", "brake"][..],
        &["machine", "limit"],
        &["groups", "g1", "cpuFloorCores"],
        &["groups", "g1", "memoryFloorBytes"],
    ] {
        let mut missing = value("assist-prepared.json");
        let (last, parents) = path.split_last().unwrap();
        let mut at = &mut missing;
        for key in parents {
            at = &mut at[*key];
        }
        assert!(
            at.as_object_mut().unwrap().remove(*last).is_some(),
            "{path:?}"
        );
        assert!(
            parse_prepared(missing.to_string().as_bytes()).is_err(),
            "{path:?} may not be missing"
        );
    }
}
