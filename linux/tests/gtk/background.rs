//! The notifications row (WP10): in background mode, with no window shown and no tray host, a failed job and the attention state
//! reach the person as a notification, once each, and are taken back when something else shows them. The readings are the
//! recorded status (`queue.json`, with failed and cancelled jobs added in the shapes Go gives them) and Go's own attention state (`status-variants.json`,
//! `invalidDrainFile`); the notifications are what a recording sink is given, so nothing here reaches a desktop.

use super::{fixture, pump, settle_first_layout};
use adw::prelude::*;
use agent_queue::client::parse_status;
use agent_queue::commands;
use agent_queue::model::Snapshot;
use agent_queue::notify::{self, Alert, Background, Sink};
use agent_queue::pages::Page;
use agent_queue::ui::{Shell, Source};
use serde_json::{Value, json};
use std::cell::RefCell;
use std::path::Path;
use std::rc::Rc;

/// What the app was asked to send or withdraw, one line each.
#[derive(Clone, Default)]
struct Recorder(Rc<RefCell<Vec<String>>>);

impl Sink for Recorder {
    fn send(&self, alert: &Alert) {
        self.0.borrow_mut().push(format!(
            "send {} | {} | {} | {:?} | opens {}",
            alert.id,
            alert.notice.title,
            alert.notice.body,
            alert.priority,
            alert.opens.said()
        ));
    }

    fn withdraw(&self, id: &str) {
        self.0.borrow_mut().push(format!("withdraw {id}"));
    }
}

impl Recorder {
    fn take(&self) -> Vec<String> {
        std::mem::take(&mut *self.0.borrow_mut())
    }
}

fn variants() -> Value {
    serde_json::from_slice(
        &std::fs::read(
            Path::new(env!("CARGO_MANIFEST_DIR"))
                .join("../native/tests/fixtures/status-variants.json"),
        )
        .expect("status-variants.json"),
    )
    .expect("status-variants.json parses")
}

/// The recorded status with finished jobs added as Go gives them (copies of the recorded failed job): a failure, which counts as
/// one, and a cancel, which ends with exit 143, is critical in tone like a failure, reads "Stopped (exit 143)" and does not.
/// Go's count of recent failures is the number of failures, all of them within the hour.
fn jobs(failed: &[(i64, &str)], cancelled: &[(i64, &str)]) -> Snapshot {
    let mut value: Value = serde_json::from_slice(&fixture()).unwrap();
    let template = value["jobs"]
        .as_array()
        .unwrap()
        .iter()
        .find(|job| job["list"] == "finished" && job["tone"] == "critical")
        .expect("the recorded failed job")
        .clone();
    assert_eq!(template["countsAsFailure"], true);
    for (id, title) in failed.iter().chain(cancelled) {
        let mut job = template.clone();
        job["id"] = json!(id);
        job["title"] = json!(title);
        if cancelled.iter().any(|(cancelled, _)| cancelled == id) {
            job["exitCode"] = json!(143);
            job["statusWord"] = json!("Stopped (exit 143)");
            job["countsAsFailure"] = json!(false);
        }
        value["jobs"].as_array_mut().unwrap().push(job);
    }
    value["queue"]["recentFailures"] = json!(failed.len());
    parse_status(&serde_json::to_vec(&value).unwrap()).unwrap()
}

/// Go's own attention state: a drain file the queue cannot trust.
fn attention() -> Snapshot {
    parse_status(&serde_json::to_vec(&variants()["invalidDrainFile"]).unwrap()).unwrap()
}

const DRAIN_ERROR: &str = "Invalid drain file; run agent-heavy undrain to remove it";

pub fn background_notifications(app: &adw::Application) {
    let warnings_before = super::gtk_warning_count();
    let shell = Shell::new(app, Source::Fixture(fixture(), None, None));
    shell.window.present();
    settle_first_layout(&shell);
    let recorded = Recorder::default();
    let background = Background::new(shell.window.upcast_ref(), false, recorded.clone());
    let hook = background.clone();
    *shell.on_reading.borrow_mut() = Some(Box::new(move |next| hook.reading(next)));
    let sent = |expected: &[&str], what: &str| {
        assert_eq!(recorded.take(), expected, "{what}");
    };
    let none = |what: &str| sent(&[], what);
    let nightly = (90, "Nightly build");
    let deploy = (91, "Deploy");

    // Window mode: the window shows the failure and the state, so nothing is sent for either.
    assert!(!background.is_background());
    shell.render(jobs(&[], &[]));
    shell.render(jobs(&[nightly], &[]));
    none("a failure while the window is shown");
    shell.render(attention());
    none("the attention state while the window is shown");
    shell.render(jobs(&[nightly], &[]));
    none("the attention state clearing has nothing to take back");

    // Background mode: the window is closed (it hides, the app keeps running) and no tray host answered.
    shell.window.set_visible(false);
    assert!(background.is_background());
    shell.render(jobs(&[nightly], &[]));
    none("a failure the window already showed is not told when it closes");
    shell.render(jobs(&[nightly, deploy], &[]));
    sent(
        &["send job-failed-91 | Deploy | Failed (exit 7) | Normal | opens job 91"],
        "a new failed job is told once, in Go's words, and never with a priority that passes do-not-disturb",
    );
    shell.render(jobs(&[nightly, deploy], &[]));
    none("the next poll");
    shell.render(attention());
    sent(
        &[&format!(
            "send queue-attention | Drain needs attention | {DRAIN_ERROR} | High | opens page Queue"
        )],
        "the attention state is told once on entry, with what is wrong",
    );
    shell.render(attention());
    none("the state that stays is not told again");
    shell.render(jobs(&[nightly, deploy], &[]));
    sent(
        &["withdraw queue-attention"],
        "the state clearing takes its notification back, and the failed job that came back is not told again",
    );
    shell.render(attention());
    assert_eq!(recorded.take().len(), 1, "entering it again is a new entry");
    shell.render(jobs(&[nightly, deploy], &[]));
    recorded.take();

    // A cancel within the hour after a reported failure: critical in tone, and Go's count is still above none because of the failure
    // already told. It is recorded and never told, alone or in a crowd.
    let cancelled = [
        (96, "Cancelled by hand"),
        (97, "b"),
        (98, "c"),
        (99, "d"),
        (100, "e"),
    ];
    shell.render(jobs(&[nightly, deploy], &cancelled[..1]));
    none("a cancel after a failure that was told");
    shell.render(jobs(&[nightly, deploy], &cancelled));
    none("five cancels are not a burst");

    // A burst of failures is one notification, with the Mac's count.
    let burst = [(92, "a"), (93, "b"), (94, "c"), (95, "d")];
    let failed: Vec<_> = [nightly, deploy].into_iter().chain(burst).collect();
    shell.render(jobs(&failed, &cancelled));
    sent(
        &["send jobs-failed | Agent Queue | 4 failed recently | Normal | opens page Queue"],
        "a burst of failures",
    );

    // The window comes back: what was sent for want of it is taken back, and what stays is not sent again.
    shell.window.present();
    pump();
    let mut taken = recorded.take();
    taken.sort();
    assert_eq!(
        taken,
        ["withdraw job-failed-91", "withdraw jobs-failed"],
        "the window takes back what was sent in its absence"
    );
    shell.window.set_visible(false);
    pump();
    none("closing the window sends nothing by itself");

    // A tray host that answers does the same, and while it is there nothing is sent.
    let backup = (101, "Backup");
    let restore = (102, "Restore");
    shell.render(jobs(&[backup], &[]));
    assert_eq!(recorded.take().len(), 1);
    background.tray(true);
    sent(&["withdraw job-failed-101"], "the tray host takes it back");
    assert!(!background.is_background());
    shell.render(jobs(&[backup, restore], &[]));
    none("a failure with a tray host");
    background.tray(false);
    assert!(
        background.is_background(),
        "a host that leaves is background again"
    );
    shell.render(jobs(&[backup, restore, (103, "Sync")], &[]));
    assert_eq!(
        recorded.take().len(),
        1,
        "a new failure with no host is told"
    );

    // A reading that failed is not a reading: a launch whose first read fails still seeds its record from the first full one,
    // so the failures already listed are not told as new when the backend comes up.
    let late = Shell::new(app, Source::Fixture(fixture(), None, None));
    let late_log = Recorder::default();
    let late_background = Background::new(late.window.upcast_ref(), false, late_log.clone());
    let late_hook = late_background.clone();
    *late.on_reading.borrow_mut() = Some(Box::new(move |next| late_hook.reading(next)));
    late.render_error("The queue is starting.");
    assert_eq!(late_log.take(), Vec::<String>::new());
    late.render(jobs(&[nightly, deploy], &[]));
    assert_eq!(
        late_log.take(),
        Vec::<String>::new(),
        "the first full reading seeds the record, the failures it lists are old"
    );
    late.render(jobs(&[nightly, deploy, backup], &[]));
    assert_eq!(late_log.take().len(), 1, "the next failure is told");
    // Quitting takes back what is on the desktop, and nothing is sent after it.
    late_background.withdraw_all();
    assert_eq!(late_log.take(), ["withdraw job-failed-101"]);
    late.render(jobs(&[nightly, deploy, backup, restore], &[]));
    assert_eq!(late_log.take(), Vec::<String>::new());

    // A launch that is about to show the window is not in background mode while the app starts: its first reading is not told.
    let starting = Shell::new(app, Source::Fixture(fixture(), None, None));
    let expecting = Recorder::default();
    let launch = Background::new(starting.window.upcast_ref(), true, expecting.clone());
    assert!(!launch.is_background());
    launch.reading(&attention());
    assert_eq!(expecting.take(), Vec::<String>::new());
    starting.window.present();
    starting.window.set_visible(false);
    assert!(
        launch.is_background(),
        "once the window has been shown, closing it is background mode"
    );

    // What a notification runs: the app's own actions show the job, or the page, in the window, and say so in the request log.
    let said: Rc<RefCell<Vec<String>>> = Rc::default();
    let (for_shell, for_said) = (shell.clone(), said.clone());
    commands::install(
        app,
        move || Some(for_shell.clone()),
        || {},
        move |line| for_said.borrow_mut().push(line.to_string()),
    );
    shell.window.present();
    shell.show(Page::Learning);
    app.activate_action("open-job", Some(&103_i64.to_variant()));
    pump();
    assert_eq!(shell.current_page(), Page::Queue.title());
    assert_eq!(
        shell.selected_job(),
        Some(103),
        "the failed job's detail is open"
    );
    shell.close_detail();
    shell.show(Page::Learning);
    app.activate_action("open-job", Some(&4242_i64.to_variant()));
    pump();
    assert_eq!(
        (shell.current_page(), shell.selected_job()),
        (Page::Queue.title().to_string(), None),
        "a job that is gone opens the Queue page and no detail"
    );
    shell.show(Page::Learning);
    app.activate_action("open-page", Some(&Page::Queue.title().to_variant()));
    pump();
    assert_eq!(shell.current_page(), Page::Queue.title());
    shell.show(Page::Learning);
    app.activate_action("open-page", Some(&"No such page".to_variant()));
    pump();
    assert_eq!(
        shell.current_page(),
        Page::Learning.title(),
        "a page that does not exist shows nothing"
    );
    assert_eq!(
        said.take(),
        ["job 103", "page Queue (job 4242 is gone)", "page Queue"],
        "each action that served a request said what it did"
    );
    // The actions a notification's default action names are the ones just run.
    assert_eq!(notify::OPEN_JOB, "app.open-job");
    assert_eq!(notify::OPEN_PAGE, "app.open-page");

    assert_eq!(
        super::gtk_warning_count(),
        warnings_before,
        "GTK, libadwaita or GLib warned during the background notification checks: {:?}",
        super::WARNED.lock().unwrap()
    );
}
