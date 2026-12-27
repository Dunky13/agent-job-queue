//! The notifications row (WP10): in background mode, with no window shown and no tray host, a failed job and the attention state
//! reach the person as a notification, once each, and are taken back when something else shows them. The readings are the
//! recorded status (`queue.json`, with a failed job added as Go marks one) and Go's own attention state (`status-variants.json`,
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

/// The recorded status with the named jobs added as finished and failed (a copy of the recorded failed job, with their id and
/// title), and Go's count of recent failures.
fn failing(failed: &[(i64, &str)], recent: i64) -> Snapshot {
    let mut value: Value = serde_json::from_slice(&fixture()).unwrap();
    let template = value["jobs"]
        .as_array()
        .unwrap()
        .iter()
        .find(|job| job["list"] == "finished" && job["tone"] == "critical")
        .expect("the recorded failed job")
        .clone();
    for (id, title) in failed {
        let mut job = template.clone();
        job["id"] = json!(id);
        job["title"] = json!(title);
        value["jobs"].as_array_mut().unwrap().push(job);
    }
    value["queue"]["recentFailures"] = json!(recent);
    parse_status(&serde_json::to_vec(&value).unwrap()).unwrap()
}

/// Go's own attention state: a drain file the queue cannot trust.
fn attention() -> Snapshot {
    parse_status(&serde_json::to_vec(&variants()["invalidDrainFile"]).unwrap()).unwrap()
}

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

    // Window mode: the window shows the failure and the state, so nothing is sent for either.
    assert!(!background.is_background());
    shell.render(failing(&[], 0));
    shell.render(failing(&[(90, "Nightly build")], 1));
    none("a failure while the window is shown");
    shell.render(attention());
    none("the attention state while the window is shown");
    shell.render(failing(&[(90, "Nightly build")], 1));
    none("the attention state clearing has nothing to take back");

    // Background mode: the window is closed (it hides, the app keeps running) and no tray host answered.
    shell.window.set_visible(false);
    assert!(background.is_background());
    shell.render(failing(&[(90, "Nightly build")], 1));
    none("a failure the window already showed is not told when it closes");
    shell.render(failing(&[(90, "Nightly build"), (91, "Deploy")], 2));
    sent(
        &["send job-failed-91 | Deploy | Failed (exit 7) | Normal | opens job 91"],
        "a new failed job is told once, in Go's words, and never with a priority that passes do-not-disturb",
    );
    shell.render(failing(&[(90, "Nightly build"), (91, "Deploy")], 2));
    none("the next poll");
    shell.render(attention());
    sent(
        &[
            "send queue-attention | Drain needs attention | 0 running · 0 waiting | High | opens page Queue",
        ],
        "the attention state is told once on entry",
    );
    shell.render(attention());
    none("the state that stays is not told again");
    shell.render(failing(&[(90, "Nightly build"), (91, "Deploy")], 2));
    sent(
        &["withdraw queue-attention"],
        "the state clearing takes its notification back, and the failed job that came back is not told again",
    );
    shell.render(attention());
    assert_eq!(recorded.take().len(), 1, "entering it again is a new entry");
    shell.render(failing(&[(90, "Nightly build"), (91, "Deploy")], 2));
    recorded.take();

    // A burst is one notification, with the Mac's count.
    shell.render(failing(
        &[
            (90, "Nightly build"),
            (91, "Deploy"),
            (92, "a"),
            (93, "b"),
            (94, "c"),
            (95, "d"),
        ],
        6,
    ));
    sent(
        &["send jobs-failed | Agent Queue | 6 failed recently | Normal | opens page Queue"],
        "a burst of failures",
    );

    // A kill is a failed job to Go's tone but not to its count: recorded, not told.
    shell.render(failing(
        &[
            (90, "Nightly build"),
            (91, "Deploy"),
            (92, "a"),
            (93, "b"),
            (94, "c"),
            (95, "d"),
            (96, "Cancelled by hand"),
        ],
        0,
    ));
    none("a job Go does not count as failed");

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
    shell.render(failing(&[(97, "Backup")], 1));
    assert_eq!(recorded.take().len(), 1);
    background.tray(true);
    sent(&["withdraw job-failed-97"], "the tray host takes it back");
    assert!(!background.is_background());
    shell.render(failing(&[(97, "Backup"), (98, "Restore")], 2));
    none("a failure with a tray host");
    background.tray(false);
    assert!(
        background.is_background(),
        "a host that leaves is background again"
    );
    shell.render(failing(&[(97, "Backup"), (98, "Restore"), (99, "Sync")], 3));
    assert_eq!(
        recorded.take().len(),
        1,
        "a new failure with no host is told"
    );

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

    // What a notification runs: the app's own actions show the job, or the page, in the window.
    let for_shell = shell.clone();
    commands::install(app, move || Some(for_shell.clone()), || {});
    shell.window.present();
    shell.show(Page::Learning);
    app.activate_action("open-job", Some(&99_i64.to_variant()));
    pump();
    assert_eq!(shell.current_page(), Page::Queue.title());
    assert_eq!(
        shell.selected_job(),
        Some(99),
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
    // The actions a notification's default action names are the ones just run.
    assert_eq!(notify::OPEN_JOB, "app.open-job");
    assert_eq!(notify::OPEN_PAGE, "app.open-page");
    for name in ["open-job", "open-page"] {
        assert!(app.lookup_action(name).is_some(), "app.{name}");
    }

    assert_eq!(
        super::gtk_warning_count(),
        warnings_before,
        "GTK, libadwaita or GLib warned during the background notification checks: {:?}",
        super::WARNED.lock().unwrap()
    );
}
