//! The number words agree with `native/tests/fixtures/ui-copy.json`, the file the Mac and Windows tests read, and the
//! job row's detail line follows the Mac's `JobRowContent` for each kind of job in the shared queue fixture.

use agent_queue::client::parse_status;
use agent_queue::model::Tone;
use agent_queue::words::{self, Clock, Segment};
use serde_json::Value;
use std::path::Path;

fn fixture(name: &str) -> Vec<u8> {
    std::fs::read(
        Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../native/tests/fixtures")
            .join(name),
    )
    .unwrap_or_else(|e| panic!("{name}: {e}"))
}

fn copy() -> Value {
    serde_json::from_slice(&fixture("ui-copy.json")).expect("ui-copy.json")
}

#[test]
fn durations_cores_loads_and_the_fold_agree_with_the_shared_copy() {
    let copy = copy();
    for pair in copy["durations"].as_array().unwrap() {
        let (seconds, want) = (pair[0].as_f64().unwrap(), pair[1].as_str().unwrap());
        assert_eq!(words::duration(seconds), want, "duration of {seconds}");
    }
    for pair in copy["cores"].as_array().unwrap() {
        let (value, want) = (pair[0].as_f64().unwrap(), pair[1].as_str().unwrap());
        assert_eq!(words::cores(value), want, "cores {value}");
    }
    for triple in copy["cpuLoads"].as_array().unwrap() {
        let (busy, of, want) = (
            triple[0].as_f64().unwrap(),
            triple[1].as_i64().unwrap(),
            triple[2].as_str().unwrap(),
        );
        assert_eq!(words::cpu_load(busy, of), want, "load {busy}/{of}");
    }
    for pair in copy["moreWaiting"].as_array().unwrap() {
        let (hidden, want) = (pair[0].as_u64().unwrap(), pair[1].as_str().unwrap());
        assert_eq!(words::more_waiting(hidden as usize), want);
    }
    // The row's buttons are the shared copy's, in its order, and the fold's other word closes the list.
    let queue: Vec<&str> = copy["queue"]
        .as_array()
        .unwrap()
        .iter()
        .map(|v| v.as_str().unwrap())
        .collect();
    let mut buttons: Vec<&str> = agent_queue::rows::ROW_ACTIONS.iter().map(|a| a.1).collect();
    buttons.push(words::SHOW_FEWER);
    assert_eq!(queue, buttons);
    let rows = &copy["queueRows"];
    for (have, want) in agent_queue::rows::ROW_ACTIONS
        .iter()
        .zip(rows["actions"].as_array().unwrap())
    {
        assert_eq!(
            [have.0, have.1, have.2],
            [
                want[0].as_str().unwrap(),
                want[1].as_str().unwrap(),
                want[2].as_str().unwrap()
            ],
            "row action {}",
            have.0
        );
    }
    // The row's own buttons add Pause and Resume to the shared three and keep their order.
    let shared_in_row: Vec<_> = agent_queue::rows::ROW_BUTTONS
        .iter()
        .filter(|b| !matches!(b.0, "pause-job" | "resume-job"))
        .map(|b| [b.0, b.1, b.2])
        .collect();
    let shared_actions: Vec<_> = agent_queue::rows::ROW_ACTIONS
        .iter()
        .map(|a| [a.0, a.1, a.2])
        .collect();
    assert_eq!(shared_in_row, shared_actions);
    // Pause and Resume are the record's `jobState` words: command, label, accessible label and menu item.
    let job_state = rows["jobState"].as_array().unwrap();
    assert_eq!(job_state.len(), 2);
    for (entry, menu) in job_state.iter().zip([
        agent_queue::rows::PAUSE_MENU,
        agent_queue::rows::RESUME_MENU,
    ]) {
        let words: Vec<&str> = entry
            .as_array()
            .unwrap()
            .iter()
            .map(|word| word.as_str().unwrap())
            .collect();
        let button = agent_queue::rows::ROW_BUTTONS
            .iter()
            .find(|b| b.0 == words[0])
            .unwrap_or_else(|| panic!("no row button for {}", words[0]));
        assert_eq!(
            [button.0, button.1, button.2, menu],
            [words[0], words[1], words[2], words[3]]
        );
    }
    for top_app in copy["topApp"]
        .as_array()
        .expect("ui-copy.json has a topApp list")
    {
        let bytes = top_app["memoryBytes"].as_f64().unwrap();
        assert!(
            top_app["text"]
                .as_str()
                .unwrap()
                .ends_with(&words::gibibytes(bytes)),
            "{top_app}"
        );
    }
}

use agent_queue::words::parse_time as seconds;

fn text(line: &[Segment]) -> String {
    line.iter()
        .map(|s| s.text.as_str())
        .collect::<Vec<_>>()
        .join(" ")
}

/// The jobs of the shared `queue.json` with one job's elapsed tone replaced, as Go would publish it.
fn jobs_with_tone(id: i64, tone: Option<&str>) -> agent_queue::model::Snapshot {
    let mut value: Value = serde_json::from_slice(&fixture("queue.json")).unwrap();
    for job in value["jobs"].as_array_mut().unwrap() {
        if job["id"] == id {
            if let Some(tone) = tone {
                job["elapsedTone"] = tone.into();
            }
        }
    }
    parse_status(value.to_string().as_bytes()).expect("the edited fixture parses")
}

/// The detail line of each job of the shared fixture reads as the Mac's `JobRowContent` words it, in the cases
/// `ui-copy.json` lists. Go published the status-in-line flag and the elapsed tone the cases lean on.
#[test]
fn detail_lines_are_the_macs_for_the_shared_cases() {
    let cases = copy()["detailLines"].as_array().unwrap().clone();
    assert!(cases.len() >= 5);
    let finished = |_: f64| "finished T".to_string();
    for case in &cases {
        let id = case["id"].as_i64().unwrap();
        let snapshot = jobs_with_tone(id, case["elapsedTone"].as_str());
        let job = snapshot.jobs.iter().find(|j| j.id == id).expect("the job");
        let start = job.started_at.as_deref().and_then(seconds);
        let now = start.map_or(0.0, |s| s + case["elapsed"].as_f64().unwrap_or(0.0));
        let clock = Clock {
            now,
            parse: &seconds,
            finished: &finished,
        };
        let line = text(&words::detail_line(job, &clock));
        match case["prefix"].as_str() {
            Some(prefix) => assert!(line.starts_with(prefix), "job {id}: {line}"),
            None => assert_eq!(line, case["text"].as_str().unwrap(), "job {id}"),
        }
    }
}

/// A plain running job does not say Running again and a held lease says Leased: Go's flag, not the state, decides.
#[test]
fn the_status_word_follows_gos_flag() {
    let snapshot = jobs_with_tone(1, None);
    let plain = snapshot.jobs.iter().find(|j| j.id == 1).unwrap();
    let lease = snapshot.jobs.iter().find(|j| j.id == 4).unwrap();
    assert!(!plain.status_in_line && lease.status_in_line);
    let finished = |_: f64| String::new();
    let clock = Clock {
        now: seconds("2026-10-29T10:10:00Z").unwrap(),
        parse: &seconds,
        finished: &finished,
    };
    assert!(
        words::detail_line(plain, &clock)
            .iter()
            .all(|s| s.text != plain.status_word)
    );
    assert_eq!(words::detail_line(lease, &clock)[0].text, lease.status_word);
}

/// The elapsed segment is live (a screen reader's name leaves it out) and takes Go's tone.
#[test]
fn the_elapsed_segment_is_live_and_toned_by_go() {
    let snapshot = jobs_with_tone(1, Some("caution"));
    let job = snapshot.jobs.iter().find(|j| j.id == 1).unwrap();
    let finished = |_: f64| String::new();
    let clock = Clock {
        now: seconds(job.started_at.as_deref().unwrap()).unwrap() + 90.0,
        parse: &seconds,
        finished: &finished,
    };
    let line = words::detail_line(job, &clock);
    let live: Vec<&Segment> = line.iter().filter(|s| s.live).collect();
    assert_eq!(live.len(), 1, "one live segment");
    assert_eq!(live[0].tone, Some(Tone::Caution));
    assert!(live[0].text.contains("over ~1m"));
    let other = jobs_with_tone(1, Some("neutral"));
    let job = other.jobs.iter().find(|j| j.id == 1).unwrap();
    assert!(
        words::detail_line(job, &clock)
            .iter()
            .all(|s| s.tone != Some(Tone::Caution))
    );
}

fn utc() {
    static ONCE: std::sync::Once = std::sync::Once::new();
    // Before any local time is asked for; the cases in the shared copy are pinned to UTC and en-US.
    ONCE.call_once(|| unsafe { std::env::set_var("TZ", "UTC") });
}

/// The platform's own date spelling in the Mac's structure; the shared cases are the en-US ones.
#[test]
fn dates_follow_the_shared_cases() {
    utc();
    let copy = copy();
    for case in copy["dates"]["cases"].as_array().unwrap() {
        let at = seconds(case["at"].as_str().unwrap()).unwrap();
        let now = seconds(case["now"].as_str().unwrap()).unwrap();
        assert_eq!(
            words::finished_text_at(at, now, words::Style::EN_US),
            case["finished"].as_str().unwrap()
        );
        assert_eq!(
            words::detail_time(case["at"].as_str().unwrap(), words::Style::EN_US),
            case["detail"].as_str().unwrap()
        );
    }
}
