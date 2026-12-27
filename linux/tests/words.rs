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
        if job["id"] == id
            && let Some(tone) = tone
        {
            job["elapsedTone"] = tone.into();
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

/// The System page's words in the Rust source are the shared copy's, so a change to the Mac's words reaches the Linux page
/// through one file; the Mac's own words are checked against its Swift source by Go's `TestQueueCopyIsTheMacsWords`.
#[test]
fn the_system_copy_is_the_shared_copy() {
    use agent_queue::system::copy as shown;
    let copy = copy();
    let page = &copy["systemPage"];
    let text = |value: &Value| value.as_str().unwrap().to_string();
    let pair = |value: &Value| [text(&value[0]), text(&value[1])];
    assert_eq!(
        shown::UNAVAILABLE.map(String::from),
        [
            text(&page["unavailable"][0]),
            text(&page["unavailable"][1]),
            text(&page["unavailable"][2])
        ]
    );
    for (have, want) in [
        (shown::RESOURCES, "resources"),
        (shown::MEMORY, "memory"),
        (shown::CPU, "cpu"),
        (shown::MEMORY_LEGEND, "memoryLegend"),
        (shown::CPU_LEGEND, "cpuLegend"),
        (shown::SWAP_LINE, "swapLine"),
        (shown::COLLECTING, "collecting"),
        (shown::HOST_UNAVAILABLE, "hostUnavailable"),
        (shown::SCHEDULER_NOW, "schedulerNow"),
        (shown::SWAP_BRAKE, "swapBrake"),
        (shown::OVER_HEADROOM_LINK, "overHeadroomLink"),
    ] {
        assert_eq!(have, page[want].as_str().unwrap(), "{want}");
    }
    let hogs = &page["hogs"];
    assert_eq!(shown::HOGS_TITLE, hogs["title"].as_str().unwrap());
    assert_eq!(shown::HOGS_SUBTITLE, hogs["subtitle"].as_str().unwrap());
    assert_eq!(shown::HOGS_NONE.map(String::from), pair(&hogs["none"]));
    assert_eq!(
        shown::HOGS_UNNAMED.map(String::from),
        pair(&hogs["unnamed"])
    );
    assert_eq!(shown::HOG_DETAIL, hogs["detail"].as_str().unwrap());
    assert_eq!(shown::PROCESS.map(String::from), pair(&hogs["process"]));
    // Every category Go publishes has its chip, the Mac's.
    use agent_queue::model::HogCategory::*;
    for (category, id) in [
        (Containers, "containers"),
        (Simulators, "simulators"),
        (Agents, "agents"),
        (Browsers, "browsers"),
        (Ides, "ides"),
        (Queue, "queue"),
        (Other, "other"),
    ] {
        assert_eq!(
            shown::category(category),
            hogs["categories"][id].as_str().unwrap(),
            "{id}"
        );
    }
    let advice = &page["advice"];
    for (have, want) in [
        (shown::ADVICE_TITLE, "title"),
        (shown::ADVICE_SUBTITLE, "subtitle"),
        (shown::ADVICE_SIGNALS, "signals"),
        (shown::KILL, "kill"),
        (shown::ADVICE_OTHER_APPS, "otherApps"),
        (shown::ADVICE_ONLY, "only"),
        (shown::ADVICE_LINK, "link"),
        (shown::ADVICE_READING, "reading"),
        (shown::ADVICE_NONE, "none"),
    ] {
        assert_eq!(have, advice[want].as_str().unwrap(), "advice {want}");
    }
    let controls = &copy["queueControls"];
    use shown::controls as c;
    let list =
        |value: &Value| -> Vec<String> { value.as_array().unwrap().iter().map(text).collect() };
    assert_eq!(
        c::RESUME.map(String::from).to_vec(),
        list(&controls["resume"])
    );
    assert_eq!(
        c::UNDRAIN.map(String::from).to_vec(),
        list(&controls["undrain"])
    );
    assert_eq!(
        c::DRAIN.map(String::from).to_vec(),
        list(&controls["drain"])
    );
    assert_eq!(
        c::DRAIN_BANNER.map(String::from).to_vec(),
        list(&controls["drainBanner"])
    );
    assert_eq!(
        c::ERROR.map(String::from).to_vec(),
        list(&controls["error"])
    );
    assert_eq!(
        c::FOOTER.map(String::from).to_vec(),
        list(&controls["footer"])
    );
    assert_eq!(c::LEGACY, controls["legacy"].as_str().unwrap());
    assert_eq!(
        c::NOTES.map(String::from).to_vec(),
        list(&controls["notes"])
    );
    assert_eq!(
        c::UNREADABLE.map(String::from).to_vec(),
        list(&controls["unreadable"])
    );
    let meters = &controls["meters"];
    assert_eq!(shown::HOST_FREE, meters["free"].as_str().unwrap());
    assert_eq!(shown::HOST_PRESSURE, meters["pressure"].as_str().unwrap());
    assert_eq!(
        shown::METERS_UNAVAILABLE,
        meters["unavailable"].as_str().unwrap()
    );
}

/// The platform rule is the shared copy's pairs, in order, and Go's words say the same for the same sentence.
#[test]
fn platform_words_are_the_shared_pairs() {
    let pairs: Vec<(String, String)> = copy()["platformWords"]
        .as_array()
        .unwrap()
        .iter()
        .map(|p| {
            (
                p[0].as_str().unwrap().to_string(),
                p[1].as_str().unwrap().to_string(),
            )
        })
        .collect();
    let have: Vec<(String, String)> = words::PLATFORM_WORDS
        .iter()
        .map(|(a, b)| (a.to_string(), b.to_string()))
        .collect();
    assert_eq!(have, pairs);
    assert_eq!(
        words::platform("The Mac is short, but this Mac and the Mac's apps."),
        "The computer is short, but this computer and the computer's apps."
    );
    for text in [
        "Listed while the Mac is short of memory or CPU",
        "The Mac has room, so no app is named.",
        "The Mac is short, but no one app is large enough to name.",
        "The pressure came from other apps, not the queue. The apps using the most are below while the Mac is short.",
    ] {
        assert!(!words::platform(text).contains("Mac"), "{text}");
    }
}

#[test]
fn the_numbers_of_the_system_page_are_spelled_as_the_macs() {
    use agent_queue::model::OverHeadroomValues;
    assert_eq!(words::percent(0.0), "0%");
    assert_eq!(words::percent(0.075), "8%");
    assert_eq!(words::percent(0.09375), "9%");
    assert_eq!(words::percent(1.0), "100%");
    assert_eq!(words::plural(1, "kill", "kills"), "1 kill");
    assert_eq!(words::plural(0, "kill", "kills"), "0 kills");
    assert_eq!(words::plural(5, "process", "processes"), "5 processes");
    assert_eq!(
        words::fill("{} and {}.", &["a".into(), "b".into()]),
        "a and b."
    );
    assert_eq!(words::fill("none", &[]), "none");
    // The notice the shared Swift test fills, with the same numbers.
    let template = "Over headroom: 2 queue jobs are running and {memoryFree} of memory is free ({memoryFreeShare}), and {cpuIdleShare} of the CPU is idle.";
    let values = OverHeadroomValues {
        cpu_idle_share: 0.25,
        memory_free_bytes: 1_610_612_736.0,
        memory_free_share: 0.09375,
    };
    assert_eq!(
        words::over_headroom_notice(template, Some(&values)),
        "Over headroom: 2 queue jobs are running and 1.5 GiB of memory is free (9%), and 25% of the CPU is idle."
    );
    assert_eq!(words::over_headroom_notice(template, None), template);
}

/// The Scheduling page's and the Queue pickers' words are the shared copy's, and the Mac's own sentences are in this
/// platform's words (the file's `schedulingPage`; `TestQueueCopyIsTheMacsWords` checks each against the Mac's source).
#[test]
fn the_scheduling_copy_is_the_shared_copy() {
    use agent_queue::scheduling::copy as shown;
    let page = &copy()["schedulingPage"];
    let string = |value: &Value| value.as_str().unwrap().to_string();
    let list =
        |key: &str| -> Vec<String> { page[key].as_array().unwrap().iter().map(string).collect() };
    for (have, key) in [
        (shown::PARALLEL.to_vec(), "parallel"),
        (shown::MODE.to_vec(), "mode"),
        (shown::HEADROOM.to_vec(), "headroom"),
        (shown::READ_FAILED.to_vec(), "readFailed"),
        (shown::PICKERS.to_vec(), "pickers"),
    ] {
        assert_eq!(
            have.iter().map(|s| s.to_string()).collect::<Vec<_>>(),
            list(key),
            "{key}"
        );
    }
    for (have, key) in [
        (shown::HEADROOM_CAPTION, "headroomCaption"),
        (shown::READING, "reading"),
        (shown::UNREADABLE, "unreadable"),
        (shown::HEADROOM_NAME, "headroomName"),
        (shown::HEADROOM_VALUE, "headroomValue"),
        (shown::SAVE_FAILED, "saveFailed"),
        (shown::LIMIT_RANGE, "limitRange"),
    ] {
        assert_eq!(have, page[key].as_str().unwrap(), "{key}");
    }
    // The Mac's sentence about the machine says "the computer" here, and no Mac word is left anywhere on the page.
    assert_eq!(
        words::platform(shown::PARALLEL[3]),
        "That many jobs may always run, whatever the computer has free. Lowering it lets active jobs finish."
    );
    for text in shown::PARALLEL
        .iter()
        .chain(&shown::MODE)
        .chain(&shown::PICKERS)
    {
        assert!(!words::platform(text).contains("Mac"), "{text}");
    }
    // The old flat list the Windows tests read says the same words.
    let system: Vec<String> = copy()["system"]
        .as_array()
        .unwrap()
        .iter()
        .map(string)
        .collect();
    for text in shown::PARALLEL
        .iter()
        .chain(&shown::MODE)
        .chain(&shown::HEADROOM)
    {
        assert!(system.iter().any(|s| s == text), "{text}");
    }
}

/// The Login group's words are the shared copy's, and the Linux-only sentences about an entry another tool changed say no
/// word the Mac's source has.
#[test]
fn the_login_copy_is_the_shared_copy() {
    use agent_queue::general::copy as shown;
    let page = &copy()["loginPage"];
    for (have, key) in [
        (shown::TITLE, "title"),
        (shown::SWITCH, "switch"),
        (shown::ENABLED, "enabled"),
        (shown::NOT_REGISTERED, "notRegistered"),
        (shown::NOT_FOUND, "notFound"),
        (shown::READING, "reading"),
        (shown::CAPTION, "caption"),
        (shown::CHANGE_FAILED, "changeFailed"),
    ] {
        assert_eq!(have, page[key].as_str().unwrap(), "{key}");
    }
    for text in [
        shown::TURNED_OFF,
        shown::BROKEN,
        shown::NO_PROGRAM,
        shown::UNREADABLE,
    ] {
        assert!(
            !text.contains("Mac") && !text.contains('\u{2014}'),
            "{text}"
        );
    }
}

/// The login item's words follow the state, and a copy that cannot write an entry is never told to turn the switch back on.
#[test]
fn the_login_words_follow_the_state() {
    use agent_queue::autostart::{State, Status};
    use agent_queue::general::{copy, state_words};
    let state = |status, can_enable| State { status, can_enable };
    assert_eq!(state_words(None), copy::READING);
    assert_eq!(
        state_words(Some(&state(Status::Enabled, true))),
        copy::ENABLED
    );
    assert_eq!(
        state_words(Some(&state(Status::NotRegistered, true))),
        copy::NOT_REGISTERED
    );
    assert_eq!(
        state_words(Some(&state(Status::TurnedOff, true))),
        copy::TURNED_OFF
    );
    assert_eq!(
        state_words(Some(&state(Status::Broken("/x/agent-queue".into()), true))),
        "The login entry for Agent Queue starts /x/agent-queue, which cannot be found. Turn the switch off and on to write it again."
    );
    assert_eq!(
        state_words(Some(&state(Status::Broken(String::new()), true))),
        copy::NO_PROGRAM
    );
    // Not installed: the Mac's sentence for every state a switch would mend, and none says "turn the switch".
    for status in [
        Status::NotRegistered,
        Status::TurnedOff,
        Status::Broken("/x/agent-queue".into()),
        Status::Broken(String::new()),
    ] {
        let words = state_words(Some(&state(status.clone(), false)));
        assert_eq!(words, copy::NOT_FOUND, "{status:?}");
        assert!(!words.contains("switch"), "{status:?}");
    }
}

/// The Agents page's words are the shared copy's, the platform's subtitle is the Mac's with Linux in it, and the words only
/// this platform has (the Copy button) say nothing of the Mac and use no em dash.
#[test]
fn the_agents_copy_is_the_shared_copy() {
    use agent_queue::agents::{self, copy as shown};
    let page = &copy()["agentsPage"];
    let text = |value: &Value| value.as_str().unwrap().to_string();
    for (have, key) in [
        (shown::TITLE, "title"),
        (shown::ACCOUNT, "account"),
        (shown::CHECKING, "checking"),
        (shown::UPDATING, "updating"),
        (shown::PATH_UNAVAILABLE, "pathUnavailable"),
        (shown::CAPTION, "caption"),
        (shown::SAVED, "saved"),
        (shown::RETRY, "retry"),
        (shown::UNEXPECTED, "unexpected"),
    ] {
        assert_eq!(have, page[key].as_str().unwrap(), "{key}");
    }
    assert_eq!(
        [shown::INSTALLED, shown::NOT_INSTALLED].map(String::from),
        [text(&page["state"][0]), text(&page["state"][1])]
    );
    assert_eq!(
        [shown::OTHER_TITLE, shown::OTHER_TEXT, shown::DISCLOSURE].map(String::from),
        [
            text(&page["other"][0]),
            text(&page["other"][1]),
            text(&page["other"][2])
        ]
    );
    // The registry file the Mac's text names is the one the shell replaces with Go's.
    assert!(shown::OTHER_TEXT.contains(shown::REGISTRY));
    assert_eq!(agents::account(), "For this Linux account");
    assert!(!agents::account().contains("macOS"));
    for text in [shown::COPY, shown::COPIED, agent_queue::ui::COMMAND_COPIED] {
        assert!(
            !text.contains("Mac") && !text.contains('\u{2014}'),
            "{text}"
        );
    }
}

/// The commands keep the names the Mac's main menu gives them (`QueueAppAction`, `makeMainMenu`), and the keys are Ctrl for
/// Command.
#[test]
fn the_command_names_are_the_shared_copy() {
    use agent_queue::commands::{COMMANDS, copy as shown};
    let names = &copy()["commands"];
    for (have, key) in [
        (shown::OPEN_WINDOW, "openWindow"),
        (shown::SETTINGS, "settings"),
        (shown::ABOUT, "about"),
        (shown::QUIT, "quit"),
        (shown::CLOSE, "close"),
        (shown::REFRESH, "refresh"),
        (shown::DONE, "done"),
    ] {
        assert_eq!(have, names[key].as_str().unwrap(), "{key}");
    }
    // Every shared name is a command of this app, and every key is Ctrl or a bare key, never the Mac's Command.
    for command in &COMMANDS {
        for accel in command.accels {
            assert!(
                !accel.contains("Meta") && !accel.contains("Super"),
                "{accel}"
            );
        }
    }
    assert_eq!(names.as_object().unwrap().len(), 7);
}

/// The count a burst of failures is told with is the Mac's menu bar panel's ("3 failed recently"), in the shared copy.
#[test]
fn the_failure_count_is_the_shared_copy() {
    assert_eq!(
        agent_queue::notify::FAILED_RECENTLY,
        copy()["backgroundNotifications"]["failedRecently"]
            .as_str()
            .unwrap()
    );
}

/// The About and updates page's Mac words are the shared copy's (`aboutPage`); the words only this platform has (Sparkle says them
/// on the Mac) name no Mac and use no em dash, and the package manager is how the new build comes (ADR 0016).
#[test]
fn the_about_copy_is_the_shared_copy() {
    use agent_queue::updates::copy as shown;
    let page = &copy()["aboutPage"];
    let text = |key: &str| page[key].as_str().unwrap().to_string();
    for (have, key) in [
        (shown::ABOUT, "title"),
        (shown::VERSION, "version"),
        (shown::UNKNOWN_VERSION, "unknownVersion"),
        (shown::UNTRACKED_BUILD, "untrackedBuild"),
        (shown::BUILD, "build"),
        (shown::UNTRACKED_SUFFIX, "untrackedSuffix"),
        (shown::NO_PUBLISHED_BUILD, "noBuildNumber"),
        (shown::UPDATES, "updates"),
        (shown::UNTRACKED_REASON, "untrackedReason"),
        (shown::RELEASES, "releases"),
        (shown::CHECK, "check"),
        (shown::AVAILABLE_TITLE, "available"),
    ] {
        assert_eq!(have, text(key), "{key}");
    }
    for own in [
        shown::NOTIFICATION_BODY,
        shown::AVAILABLE_LINE,
        shown::UP_TO_DATE,
        shown::CHECKING,
        shown::READING,
        shown::FAILED,
        shown::AUTOMATIC,
        shown::AUTOMATIC_NOTE,
        shown::SAVE_FAILED,
        shown::UNEXPECTED,
    ] {
        assert!(!own.contains("Mac") && !own.contains('\u{2014}'), "{own}");
    }
    assert!(
        shown::AVAILABLE_LINE.contains("package manager")
            && shown::NOTIFICATION_BODY.contains("package manager")
    );
    // The notification names the build as the page does: the Mac's title with the version and the build.
    assert_eq!(
        shown::AVAILABLE_LINE,
        format!("{}. {}", shown::AVAILABLE_TITLE, shown::NOTIFICATION_BODY)
    );
}

/// The Phone access page's Mac words are the shared copy's (`phonePage`); the first step and the button beside it are this platform's
/// (the Mac shares the certificate with a share sheet and shows it in Finder), and the words only this platform has name no Mac,
/// use no em dash and promise nothing the platform cannot do.
#[test]
fn the_phone_copy_is_the_shared_copy() {
    use agent_queue::phone::copy as shown;
    let page = &copy()["phonePage"];
    let text = |value: &Value| value.as_str().unwrap().to_string();
    for (have, key) in [
        (shown::ACCESS, "access"),
        (shown::ALLOW, "allow"),
        (shown::SET_PASSWORD, "setPassword"),
        (shown::SIGN_IN, "signIn"),
        (shown::USERNAME, "username"),
        (shown::NEW_PASSWORD, "newPassword"),
        (shown::HINT, "hint"),
        (shown::NO_SPECIAL, "noSpecial"),
        (shown::UPDATE, "update"),
        (shown::SAVE_ENABLE, "saveEnable"),
        (shown::CONNECT, "connect"),
        (shown::NO_ADDRESS, "noAddress"),
        (shown::COPY_ADDRESS, "copyAddress"),
        (shown::OPEN, "open"),
        (shown::VPN, "vpn"),
    ] {
        assert_eq!(have, page[key].as_str().unwrap(), "{key}");
    }
    // The state words, in the Mac's order of precedence.
    assert_eq!(
        [
            shown::ATTENTION,
            shown::APPLYING,
            shown::LOADING,
            shown::UNAVAILABLE,
            shown::RUNNING,
            shown::WAITING,
            shown::OFF
        ]
        .map(String::from),
        std::array::from_fn::<_, 7, _>(|i| text(&page["status"][i]))
    );
    assert_eq!(
        [
            shown::ENABLED,
            shown::DISABLED,
            shown::SAVED_ENABLED,
            shown::UPDATED
        ]
        .map(String::from),
        std::array::from_fn::<_, 4, _>(|i| text(&page["notices"][i]))
    );
    for (index, (title, explanation)) in shown::STEPS.iter().enumerate() {
        assert_eq!(*title, page["steps"][index][0].as_str().unwrap());
        assert_eq!(*explanation, page["steps"][index][1].as_str().unwrap());
    }
    // The Mac's first step names its Share and Finder buttons; this platform's names the one button it has.
    let mac_first = page["steps"][0][1].as_str().unwrap();
    assert!(mac_first.contains(page["share"].as_str().unwrap()));
    assert!(mac_first.contains(page["showInFinder"].as_str().unwrap()));
    assert!(shown::FIRST_STEP.contains(shown::SHOW));
    assert_eq!(
        shown::SHOW,
        "Show in Files",
        "the spec's word for file reveal"
    );
    assert!(
        shown::PASSWORD_NOTE.starts_with(&shown::HINT.to_string())
            && shown::PASSWORD_NOTE.ends_with(shown::NO_SPECIAL),
        "the entry takes no placeholder, so the Mac's two words are one note"
    );
    for own in [
        shown::SHOW,
        shown::FIRST_STEP,
        shown::PASSWORD_NOTE,
        shown::ADDRESS,
        shown::ADDRESS_COPIED,
        shown::COPY_COMMAND,
        shown::COMMAND_COPIED,
        shown::FIREWALL,
        shown::UNEXPECTED,
        shown::RECORDED,
        shown::READER_STOPPED,
        shown::CHANGE_STOPPED,
    ] {
        assert!(
            !own.contains("Mac") && !own.contains("Finder") && !own.contains('\u{2014}'),
            "{own}"
        );
    }
    assert_eq!(shown::COMMAND_COPIED, agent_queue::ui::COMMAND_COPIED);
}

/// The Permissions page keeps the Mac's card title; every other word is this platform's, names no Mac, and uses no em dash.
#[test]
fn the_permissions_copy_names_no_mac() {
    use agent_queue::permissions::copy as shown;
    assert_eq!(
        shown::TITLE,
        copy()["permissionsPage"]["title"].as_str().unwrap()
    );
    for own in [
        shown::NOTIFICATIONS,
        shown::TRAY,
        shown::BACKGROUND,
        shown::NOTIFICATIONS_UP,
        shown::NOTIFICATIONS_DOWN,
        shown::TRAY_UP,
        shown::TRAY_DOWN_GNOME,
        shown::TRAY_DOWN,
        shown::BACKGROUND_TRAY,
        shown::BACKGROUND_NONE,
        shown::OPEN_NOTIFICATIONS,
        shown::OPEN_EXTENSION,
        shown::OPEN_FAILED,
        shown::NO_SETTINGS,
    ] {
        assert!(!own.contains("Mac") && !own.contains('\u{2014}'), "{own}");
    }
    // ADR 0016's extension, and the package that carries it.
    assert_eq!(
        shown::EXTENSION_URL,
        "https://extensions.gnome.org/extension/615/appindicator-support/"
    );
    assert!(shown::TRAY_DOWN_GNOME.contains("gnome-shell-extension-appindicator"));
}
