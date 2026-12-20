//! The number words agree with `native/tests/fixtures/ui-copy.json`, the file the Mac and Windows tests read, and the
//! job row's detail line follows the Mac's `JobRowContent` for each kind of job in the shared queue fixture.

use agent_queue::client::parse_status;
use agent_queue::model::{List, Tone};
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
    // The row actions and the fold's other word are the shared copy's, in its order.
    let queue: Vec<&str> = copy["queue"]
        .as_array()
        .unwrap()
        .iter()
        .map(|v| v.as_str().unwrap())
        .collect();
    assert_eq!(
        queue,
        ["Run next", "Start now", "Cancel", words::SHOW_FEWER]
    );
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

#[test]
fn detail_lines_say_what_the_mac_says() {
    let snapshot = parse_status(&fixture("queue.json")).expect("fixture");
    let finished = |_: f64| "finished T".to_string();
    for job in &snapshot.jobs {
        // Ten minutes after the job started, or after the snapshot for jobs without a start.
        let start = job.started_at.as_deref().and_then(seconds);
        let now = start.map_or(0.0, |s| s + 600.0);
        let clock = Clock {
            now,
            parse: &seconds,
            finished: &finished,
        };
        let line = words::detail_line(job, &clock);
        match job.list {
            List::Running => {
                let line_text = text(&line);
                assert!(
                    line_text.contains("10m"),
                    "a running job shows its elapsed time: {line_text}"
                );
                // A plain running job does not say Running again; any other state says its word.
                assert_eq!(
                    line.first().is_some_and(|s| s.text == job.status_word),
                    job.state != "running",
                    "{}",
                    job.id
                );
            }
            List::Waiting => {
                assert_eq!(line[0].text, job.status_word);
                assert_eq!(line[0].tone, Some(job.tone));
                assert!(text(&line).contains(&job.wait_detail));
            }
            List::Finished => {
                assert_eq!(line[0].text, job.status_word);
                if job.finished_at.is_some() {
                    assert!(text(&line).ends_with("· finished T"), "{}", text(&line));
                }
            }
        }
    }
}

#[test]
fn a_job_over_its_estimate_says_so_in_the_caution_tone() {
    let snapshot = parse_status(&fixture("queue.json")).expect("fixture");
    let job = snapshot
        .jobs
        .iter()
        .find(|j| {
            j.list == List::Running
                && j.started_at.is_some()
                && j.resources
                    .as_ref()
                    .and_then(|r| r.prediction.duration_seconds)
                    .is_some()
        })
        .expect("a running job with an estimate in the fixture");
    let expected = job
        .resources
        .as_ref()
        .and_then(|r| r.prediction.duration_seconds)
        .unwrap();
    let start = seconds(job.started_at.as_deref().unwrap()).unwrap();
    let finished = |_: f64| String::new();
    let under = Clock {
        now: start + expected / 2.0,
        parse: &seconds,
        finished: &finished,
    };
    let over = Clock {
        now: start + expected + 120.0,
        parse: &seconds,
        finished: &finished,
    };
    let under_line = words::detail_line(job, &under);
    assert!(text(&under_line).contains(&format!("of ~{}", words::duration(expected))));
    assert!(under_line.iter().all(|s| s.tone != Some(Tone::Caution)));
    let over_line = words::detail_line(job, &over);
    let segment = over_line
        .iter()
        .find(|s| s.text.contains("over ~"))
        .expect("the over-estimate segment");
    assert_eq!(segment.tone, Some(Tone::Caution));
    assert_eq!(
        segment.text,
        format!(
            "{}, over ~{}",
            words::duration(expected + 120.0),
            words::duration(expected)
        )
    );
}
