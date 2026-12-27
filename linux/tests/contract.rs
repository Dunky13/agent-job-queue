//! Contract tests: the strict parser against the same fixtures the Swift app and the dashboard
//! test with (`native/tests/fixtures`, which Go's `TestStatusContractGolden` pins to the real
//! output). A field Go adds or drops must break this test, not render half a queue.

use agent_queue::client::{parse_settings, parse_status};
use agent_queue::model::{List, Tone};
use serde_json::Value;
use std::path::Path;

fn fixture(name: &str) -> Value {
    let path = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../native/tests/fixtures")
        .join(name);
    serde_json::from_slice(
        &std::fs::read(&path).unwrap_or_else(|e| panic!("{}: {e}", path.display())),
    )
    .expect("fixture is JSON")
}

fn parse(value: &Value) -> Result<agent_queue::model::Snapshot, String> {
    parse_status(value.to_string().as_bytes()).map_err(|e| e.to_string())
}

#[test]
fn the_queue_fixture_parses_with_go_words_unchanged() {
    let snapshot = parse(&fixture("queue.json")).expect("queue.json");
    let first = &snapshot.jobs[0];
    assert_eq!(
        (first.status_word.as_str(), first.tone, first.list),
        ("Running", Tone::Positive, List::Running)
    );
    assert!(first.actions.cancel.visible && first.actions.cancel.enabled);
    assert_eq!(
        first
            .actions
            .cancel
            .confirm
            .as_ref()
            .map(|c| c.title.as_str()),
        Some("Cancel this job?")
    );
    assert!(!first.actions.start.visible);
    assert_eq!(
        first.actions.start.reason.as_deref(),
        Some(
            "This job cannot be started from its current state. Return to the queue to see its latest status."
        )
    );
    assert!(!snapshot.queue.status_word.is_empty() && !snapshot.queue.active_text.is_empty());
}

#[test]
fn every_status_variant_parses() {
    let variants = fixture("status-variants.json");
    let variants = variants.as_object().expect("variants are an object");
    assert!(variants.len() >= 11);
    for (name, snapshot) in variants {
        parse(snapshot).unwrap_or_else(|e| panic!("{name}: {e}"));
    }
}

#[test]
fn a_field_go_adds_is_refused() {
    let mut value = fixture("queue.json");
    value["queue"]["surprise"] = Value::Bool(true);
    assert!(parse(&value).unwrap_err().contains("surprise"));
    let mut value = fixture("queue.json");
    value["jobs"][0]["actions"]["cancel"]["surprise"] = Value::Bool(true);
    assert!(parse(&value).is_err());
}

#[test]
fn a_field_go_drops_is_refused() {
    let mut value = fixture("queue.json");
    value["jobs"][0]
        .as_object_mut()
        .unwrap()
        .remove("statusWord");
    assert!(parse(&value).unwrap_err().contains("statusWord"));
    let mut value = fixture("queue.json");
    value["queue"].as_object_mut().unwrap().remove("mark");
    assert!(parse(&value).unwrap_err().contains("mark"));
}

#[test]
fn text_that_is_not_status_is_refused() {
    assert!(parse_status(b"not json").is_err());
    assert!(parse_status(b"{}").is_err());
}

#[test]
fn a_value_outside_a_closed_vocabulary_is_a_visible_contract_error() {
    for (path, value) in [
        (vec!["queue", "tone"], "blue"),
        (vec!["queue", "mark"], "sparkling"),
        (vec!["jobs", "0", "list"], "elsewhere"),
        (vec!["jobs", "0", "tone"], "loud"),
        (vec!["jobs", "0", "icon"], "smiling"),
        (vec!["scheduler", "mode"], "reckless"),
        (
            vec!["jobs", "0", "resources", "prediction", "confidence"],
            "certain",
        ),
    ] {
        let mut snapshot = fixture("queue.json");
        let mut node = &mut snapshot;
        for key in &path {
            node = match key.parse::<usize>() {
                Ok(index) => &mut node[index],
                Err(_) => &mut node[*key],
            };
        }
        *node = Value::String(value.into());
        let error = parse(&snapshot).expect_err(&format!("{path:?} = {value}"));
        assert!(error.contains(value), "{path:?}: {error}");
    }
}

#[test]
fn two_jobs_with_one_id_are_a_contract_error() {
    let mut value = fixture("queue.json");
    let first = value["jobs"][0].clone();
    value["jobs"].as_array_mut().unwrap().push(first);
    assert!(parse(&value).unwrap_err().contains("appears twice"));
}

/// Go's status for a Linux host (`status-linux.json`, pinned by `TestStatusContractGolden`): it parses like every other, its
/// words are the platform's, and its hogs come from the Linux table.
#[test]
fn the_linux_status_parses_and_names_no_mac() {
    let value = fixture("status-linux.json");
    let snapshot = parse(&value).expect("status-linux.json");
    let scheduler = snapshot.scheduler.as_ref().expect("a scheduler");
    let text = value["scheduler"].to_string();
    for word in ["Mac", "macOS", "Docker Desktop", "xcrun", ".app"] {
        assert!(
            !text.contains(word),
            "the Linux scheduler says {word}: {text}"
        );
    }
    assert_eq!(
        scheduler.brake_state.as_ref().map(|s| s.detail.as_str()),
        Some("Paused extra jobs: the computer is swapping")
    );
    let hogs = scheduler.hogs.as_ref().expect("hogs");
    assert_eq!(
        hogs.iter().map(|h| h.name.as_str()).collect::<Vec<_>>(),
        ["Containers and VMs", "Firefox", "rhythmbox"]
    );
    assert_eq!(
        scheduler.pressure.as_ref().map(|p| p.word.as_str()),
        Some("Pressure high")
    );
}

/// The headroom Go prints (`learning-settings.json`, written by Go's `TestLearningContractGolden`): the values, the range and
/// the sentences that name and refuse it come from Go, and a field Go adds, drops or turns around is an error.
#[test]
fn the_settings_fixture_parses_with_gos_range_and_sentences() {
    let value = fixture("learning-settings.json");
    let settings = parse_settings(value.to_string().as_bytes()).expect("learning-settings.json");
    assert_eq!((settings.headroom_memory, settings.headroom_cpu), (10, 10));
    assert_eq!(
        (
            settings.range.min,
            settings.range.max,
            settings.range.text.as_str()
        ),
        (5, 50, "From 5 to 50 percent.")
    );
    assert_eq!(
        settings.range.memory_error,
        "Memory headroom is a whole percent from 5 to 50."
    );
    assert_eq!(
        settings.range.cpu_error,
        "CPU headroom is a whole percent from 5 to 50."
    );
    let broken = |edit: &dyn Fn(&mut Value)| {
        let mut value = value.clone();
        edit(&mut value);
        parse_settings(value.to_string().as_bytes())
            .unwrap_err()
            .to_string()
    };
    assert!(broken(&|v| v["extra"] = Value::Null).contains("extra"));
    assert!(
        broken(&|v| {
            v.as_object_mut().unwrap().remove("headroom.cpu");
        })
        .contains("headroom.cpu")
    );
    assert!(broken(&|v| v["headroomRange"]["min"] = Value::from(60)).contains("backwards"));
    assert!(broken(&|v| v["headroom.memory"] = Value::from("ten")).contains("invalid type"));
}

/// What `agent-heavy agents status --json` prints on Linux (`agents-status-linux.json`, written by Go's
/// `TestIntegrationContractGolden`): Go's agents, their files, the reason one cannot be changed and the registry file. A field
/// Go adds or drops is an error, and so is a list the Mac refuses.
#[test]
fn the_agents_fixtures_parse_with_gos_paths_and_reasons() {
    use agent_queue::agents::parse;
    let value = fixture("agents-status-linux.json");
    let status = parse(value.to_string().as_bytes()).expect("agents-status-linux.json");
    let ids: Vec<_> = status.runners.iter().map(|r| r.id.as_str()).collect();
    assert_eq!(ids, ["codex", "claude", "gemini"]);
    // Linux's own words: the packaged command, the account's files, the registry in the XDG configuration directory.
    assert!(
        status
            .instruction
            .contains("/usr/bin/agent-heavy run --label")
    );
    assert_eq!(
        status.registry.as_deref(),
        Some("/srv/queue-account/.config/agent-heavy/runners.json")
    );
    let [codex, claude, gemini] = &status.runners[..] else {
        panic!("three agents")
    };
    assert!(codex.configured && codex.error.is_none());
    assert_eq!(
        codex.path.as_deref(),
        Some("/srv/queue-account/.codex/AGENTS.md")
    );
    assert!(!claude.configured);
    assert_eq!(
        claude.error.as_deref(),
        Some("Instructions must not be group/world-writable")
    );
    assert_eq!(
        gemini.path.as_deref(),
        Some("/srv/queue-account/.gemini/GEMINI.md")
    );
    let broken = |edit: &dyn Fn(&mut Value)| {
        let mut value = value.clone();
        edit(&mut value);
        parse(value.to_string().as_bytes()).unwrap_err().to_string()
    };
    assert!(broken(&|v| v["extra"] = Value::Null).contains("extra"));
    assert!(
        broken(&|v| v["runners"][0]["configured"] = Value::from("yes")).contains("invalid type")
    );
    assert!(broken(&|v| v["runners"] = Value::Array(vec![])).contains("unexpected runner list"));
    assert!(
        broken(&|v| v["runners"][1]["id"] = Value::from("codex"))
            .contains("unexpected runner list")
    );

    // A registry Go cannot load keeps the built-in rows and adds its own row with the reserved id.
    let status = parse(
        fixture("agents-status-registry-error-linux.json")
            .to_string()
            .as_bytes(),
    )
    .expect("agents-status-registry-error-linux.json");
    let last = status.runners.last().unwrap();
    assert_eq!(
        (last.id.as_str(), last.name.as_str()),
        ("runners.json", "Runner registry")
    );
    assert!(
        last.error
            .as_deref()
            .is_some_and(|e| e.contains("runners.json"))
    );
}

/// What `agent-heavy update-check --json` prints (`update-check-*-linux.json`, written by Go's `TestUpdateCheckContractGolden`):
/// each state parses with the fields it needs, and a field out of place, a state that does not fit its fields or a link that does not
/// lead to the project's releases is refused.
#[test]
fn the_update_check_fixtures_parse_and_a_state_that_does_not_fit_is_refused() {
    use agent_queue::updates::{Kind, parse};
    for (name, state, build, latest) in [
        (
            "update-check-available-linux.json",
            Kind::Available,
            Some(6),
            Some(7),
        ),
        (
            "update-check-current-linux.json",
            Kind::Current,
            Some(7),
            Some(7),
        ),
        (
            "update-check-installed-linux.json",
            Kind::Unchecked,
            Some(6),
            None,
        ),
        (
            "update-check-untracked-linux.json",
            Kind::Untracked,
            None,
            None,
        ),
        (
            "update-check-untracked-build-linux.json",
            Kind::Untracked,
            Some(6),
            None,
        ),
    ] {
        let report =
            parse(fixture(name).to_string().as_bytes()).unwrap_or_else(|e| panic!("{name}: {e}"));
        assert_eq!(
            (report.state, report.build, report.latest.map(|l| l.build)),
            (state, build, latest),
            "{name}"
        );
    }
    let broken = |change: &dyn Fn(&mut Value)| {
        let mut value = fixture("update-check-available-linux.json");
        change(&mut value);
        parse(value.to_string().as_bytes()).is_err()
    };
    assert!(
        broken(&|v| v["state"] = Value::from("current")),
        "current but older than the feed"
    );
    assert!(
        broken(&|v| v["latest"]["build"] = Value::from(6)),
        "available but not newer"
    );
    assert!(broken(
        &|v| v["latest"]["releaseUrl"] = Value::from("https://example.invalid/x")
    ));
    assert!(broken(&|v| v["build"] = Value::from("6")));
    assert!(broken(&|v| v["extra"] = Value::from(1)));
    assert!(broken(&|v| v["schemaVersion"] = Value::from(2)));
    assert!(broken(&|v| v["state"] = Value::from("soon")));
}

/// What `agent-remote status --json` prints (`remote-status-*-linux.json`, written by Go's `TestStatusContractGolden`): the state
/// of each situation the page shows, and the host firewall's advice. A field Go adds, drops or retypes is an error.
#[test]
fn the_phone_status_fixtures_parse_and_say_what_go_says() {
    use agent_queue::phone::{Busy, View, parse, state_word};
    let word = |name: &str| {
        let status =
            parse(fixture(name).to_string().as_bytes()).unwrap_or_else(|e| panic!("{name}: {e}"));
        let error = status.error.clone();
        state_word(&View {
            status: Some(&status),
            busy: Busy::No,
            error: error.as_deref(),
            notice: None,
            pending: None,
            error_about_password: false,
            error_event: 0,
            notice_event: 0,
        })
        .0
    };
    assert_eq!(word("remote-status-off-linux.json"), "Off");
    assert_eq!(word("remote-status-saved-linux.json"), "Off");
    assert_eq!(
        word("remote-status-ready-linux.json"),
        "Available over HTTPS on your home LAN"
    );
    assert_eq!(
        word("remote-status-attention-linux.json"),
        "Needs attention"
    );
    let ready = parse(
        fixture("remote-status-ready-linux.json")
            .to_string()
            .as_bytes(),
    )
    .unwrap();
    let firewall = ready.firewall.expect("the host firewall's advice");
    assert!(firewall.message.contains("port 8443"));
    assert!(firewall.commands[0].starts_with("sudo firewall-cmd --zone=home"));
    assert!(ready.certificate_path.ends_with("/root.crt"));
    for name in [
        "remote-status-off-linux.json",
        "remote-status-saved-linux.json",
        "remote-status-ready-linux.json",
        "remote-status-attention-linux.json",
    ] {
        let value = fixture(name);
        let broken = |edit: &dyn Fn(&mut Value)| {
            let mut value = value.clone();
            edit(&mut value);
            parse(value.to_string().as_bytes()).is_err()
        };
        assert!(
            broken(&|v| v["surprise"] = Value::Bool(true)),
            "{name}: a field Go adds"
        );
        assert!(
            broken(&|v| {
                v.as_object_mut().unwrap().remove("port");
            }),
            "{name}: a field Go drops"
        );
        assert!(
            broken(&|v| v["port"] = Value::String("8443".into())),
            "{name}: a retyped field"
        );
        assert!(
            broken(&|v| v["authAdmission"]["burst_size"] = Value::from(1)),
            "{name}: a field in the limits"
        );
    }
}
