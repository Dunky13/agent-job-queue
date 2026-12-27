//! Background mode: with no window shown and no tray host (stock GNOME) nothing on screen shows a failure or an attention
//! state, so the app sends a notification when one appears (spec section 2, "Notifications"). Go decides what is a failure and
//! what needs attention (`queue.mark` and `queue.drainError`, and the job's `countsAsFailure`); this only decides when one is
//! new, and keeps each notification's id stable so it can be replaced, withdrawn or told apart.
//!
//! `Watch` is the decision with no desktop in it, and `Background` is what follows the window and the tray host and talks to a
//! `Sink` (the application, or a recorder in the tests).

use crate::model::{Job, Mark, Snapshot};
use crate::pages::Page;
use adw::prelude::*;
use gtk::{gio, glib};
use std::cell::{Cell, RefCell};
use std::collections::BTreeSet;
use std::rc::Rc;

/// What the notification says.
#[derive(Debug, PartialEq, Eq)]
pub struct Notice {
    pub title: String,
    pub body: String,
}

/// The `app.` action a failure's notification runs: the Queue page with that job's detail open (`instance::Request::Job`).
pub const OPEN_JOB: &str = "app.open-job";
/// The `app.` action the attention notification runs: the named page (`instance::Request::Page`).
pub const OPEN_PAGE: &str = "app.open-page";

/// The attention notification's id. One per queue: it is withdrawn on its own when the state clears.
pub const ATTENTION_ID: &str = "queue-attention";
/// The one notification for a burst of failures, and the most failures a poll names one by one.
pub const FAILURES_ID: &str = "jobs-failed";
const NAMED: usize = 3;
/// The Mac's words for the count (`MenuBarPanel`, `notifications.failedRecently` in `ui-copy.json`).
pub const FAILED_RECENTLY: &str = "{} failed recently";

/// A failed job's notification id: stable, so the same job is never told twice.
pub fn failure_id(job: i64) -> String {
    format!("job-failed-{job}")
}

/// What a notification's default action shows.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Opens {
    Job(i64),
    Page(Page),
}

impl Opens {
    /// In the request log's words.
    pub fn said(self) -> String {
        match self {
            Opens::Job(id) => format!("job {id}"),
            Opens::Page(page) => format!("page {}", page.title()),
        }
    }
}

/// One notification to send. Never `Urgent`: that priority goes through the desktop's do-not-disturb, and a failure or a drain
/// waiting for a person is not worth that. GLib 2.80's freedesktop backend (`urgency_from_priority`, gfdonotificationbackend.c,
/// the one an unsandboxed app uses outside GNOME Shell, KDE included: the portal backend is chosen only inside a sandbox) sends `Normal` and `High` both as urgency normal and only `Urgent` as critical,
/// so there they look alike; the portal and GTK backends pass `High` on, and what a desktop does with it is its own.
#[derive(Debug, PartialEq, Eq)]
pub struct Alert {
    pub id: String,
    pub notice: Notice,
    pub priority: gio::NotificationPriority,
    pub opens: Opens,
}

impl Alert {
    pub fn notification(&self) -> gio::Notification {
        let notification = gio::Notification::new(&self.notice.title);
        notification.set_body(Some(&self.notice.body));
        notification.set_priority(self.priority);
        match self.opens {
            Opens::Job(id) => {
                notification.set_default_action_and_target_value(OPEN_JOB, Some(&id.to_variant()))
            }
            Opens::Page(page) => notification
                .set_default_action_and_target_value(OPEN_PAGE, Some(&page.title().to_variant())),
        }
        notification
    }
}

#[derive(Debug, PartialEq, Eq)]
pub enum Step {
    Send(Alert),
    Withdraw(String),
}

/// What is new in each reading of the queue, and what is on the desktop because of it.
#[derive(Default)]
pub struct Watch {
    /// The jobs Go says count as a failure that were already there: `None` before the first reading, which only records what
    /// was already true. shortcut: ids are kept for the session (a few bytes each), not pruned.
    seen: Option<BTreeSet<i64>>,
    attention: bool,
    /// The ids on the desktop now, so a window or a tray host that appears can take them back.
    shown: BTreeSet<String>,
}

impl Watch {
    /// The steps for a new reading. `background` is whether nothing else on screen shows the queue: the failures and the
    /// attention state that appear then are sent, each once. In any other mode they are recorded and nothing is sent, so a
    /// failure seen in the window is not told again when the window is closed.
    pub fn reading(&mut self, next: &Snapshot, background: bool) -> Vec<Step> {
        let mut steps = Vec::new();
        let first = self.seen.is_none();
        let seen = self.seen.get_or_insert_default();
        // Go says which jobs are their command's own failure (`countsAsFailure`: the same answer as `queue.recentFailures`, which
        // leaves a kill or a stop out although the job's tone is critical), so a cancel is recorded and never told.
        let new: Vec<&Job> = next
            .jobs
            .iter()
            .filter(|job| job.counts_as_failure)
            .filter(|job| seen.insert(job.id))
            .collect();
        if background && !first && !new.is_empty() {
            let alerts = if new.len() > NAMED {
                vec![Alert {
                    id: FAILURES_ID.into(),
                    notice: Notice {
                        title: "Agent Queue".into(),
                        body: FAILED_RECENTLY.replace("{}", &new.len().to_string()),
                    },
                    priority: gio::NotificationPriority::Normal,
                    opens: Opens::Page(Page::Queue),
                }]
            } else {
                new.iter()
                    .map(|job| Alert {
                        id: failure_id(job.id),
                        notice: Notice {
                            title: job.title.clone(),
                            body: job.status_word.clone(),
                        },
                        priority: gio::NotificationPriority::Normal,
                        opens: Opens::Job(job.id),
                    })
                    .collect()
            };
            for alert in alerts {
                self.shown.insert(alert.id.clone());
                steps.push(Step::Send(alert));
            }
        }
        let attention = next.queue.mark == Mark::Attention;
        if attention && !self.attention && background {
            self.shown.insert(ATTENTION_ID.into());
            steps.push(Step::Send(Alert {
                id: ATTENTION_ID.into(),
                notice: Notice {
                    title: next.queue.status_word.clone(),
                    // What is wrong, in Go's words; the counts are the fallback.
                    body: next
                        .queue
                        .drain_error
                        .clone()
                        .unwrap_or_else(|| next.queue.active_text.clone()),
                },
                priority: gio::NotificationPriority::High,
                opens: Opens::Page(Page::Queue),
            }));
        } else if !attention && self.shown.remove(ATTENTION_ID) {
            steps.push(Step::Withdraw(ATTENTION_ID.into()));
        }
        self.attention = attention;
        steps
    }

    /// A window or a tray host now shows the queue, or the app is ending: what was sent is taken back.
    pub fn covered(&mut self) -> Vec<Step> {
        std::mem::take(&mut self.shown)
            .into_iter()
            .map(Step::Withdraw)
            .collect()
    }
}

/// Where notifications go: the application, or a recorder.
pub trait Sink {
    fn send(&self, alert: &Alert);
    fn withdraw(&self, id: &str);
}

/// Follows the window and the tray host, and sends what `Watch` decides.
pub struct Background {
    watch: RefCell<Watch>,
    tray_up: Cell<bool>,
    /// The launch will show the window, which `serve` does once the app has started: a reading that comes before it is not a
    /// reading of background mode.
    window_expected: Cell<bool>,
    /// The app is quitting: nothing more is sent.
    ended: Cell<bool>,
    window: glib::WeakRef<gtk::Window>,
    sink: Box<dyn Sink>,
}

impl Background {
    pub fn new(window: &gtk::Window, window_expected: bool, sink: impl Sink + 'static) -> Rc<Self> {
        let this = Rc::new(Self {
            watch: RefCell::default(),
            tray_up: Cell::new(false),
            window_expected: Cell::new(window_expected),
            ended: Cell::new(false),
            window: window.downgrade(),
            sink: Box::new(sink),
        });
        let weak = Rc::downgrade(&this);
        window.connect_visible_notify(move |window| {
            if let (true, Some(this)) = (window.is_visible(), weak.upgrade()) {
                this.window_expected.set(false);
                this.covered();
            }
        });
        this
    }

    /// No window is shown and no tray host holds the icon. A host that has not answered yet is not holding it: the
    /// notification a login launch sends before the desktop is on the bus is taken back when it is (`tray`).
    /// A minimized window counts as shown: GTK does not say whether anyone is looking at it.
    pub fn is_background(&self) -> bool {
        !self.tray_up.get()
            && !self.window_expected.get()
            && !self.window.upgrade().is_some_and(|w| w.is_visible())
    }

    pub fn reading(&self, next: &Snapshot) {
        if self.ended.get() {
            return;
        }
        let steps = self.watch.borrow_mut().reading(next, self.is_background());
        self.run(steps);
    }

    /// The tray host is there (`true`) or gone.
    pub fn tray(&self, up: bool) {
        self.tray_up.set(up);
        if up {
            self.covered();
        }
    }

    /// Takes back everything that is still on the desktop (the app is quitting: nothing would withdraw it later).
    pub fn withdraw_all(&self) {
        self.ended.set(true);
        self.covered();
    }

    fn covered(&self) {
        let steps = self.watch.borrow_mut().covered();
        self.run(steps);
    }

    fn run(&self, steps: Vec<Step>) {
        for step in steps {
            match step {
                Step::Send(alert) => self.sink.send(&alert),
                Step::Withdraw(id) => self.sink.withdraw(&id),
            }
        }
    }
}

/// The one notification a login launch with no tray host sends: nothing else shows that the app runs (ADR 0016).
pub fn background_started() -> Notice {
    Notice {
        title: "Agent Queue".into(),
        body: "Agent Queue is running in the background. Open it from your apps to see the queue or quit.".into(),
    }
}

/// The notification's id: apart from the failure and attention ones, so it can be withdrawn on its own.
pub const BACKGROUND_ID: &str = "background";

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum BackgroundAction {
    Send,
    Withdraw,
}

/// The login launch's notification follows the tray host: sent while there is none, once per session (ADR 0016), and withdrawn
/// when a host appears, so a launch that only beat the desktop to the bus does not leave a notice behind about an icon that is
/// there. A host that leaves later (a restarted shell) is not announced again.
pub struct BackgroundNotice {
    /// A login launch (`--background`) is the only one that says it.
    enabled: bool,
    sent: bool,
    shown: bool,
}

impl BackgroundNotice {
    pub fn new(background: bool) -> Self {
        Self {
            enabled: background,
            sent: false,
            shown: false,
        }
    }

    /// What to do now that the host is `up` or gone.
    pub fn host_changed(&mut self, up: bool) -> Option<BackgroundAction> {
        match (self.enabled, up) {
            (true, false) if !self.sent => {
                self.sent = true;
                self.shown = true;
                Some(BackgroundAction::Send)
            }
            (true, true) if self.shown => {
                self.shown = false;
                Some(BackgroundAction::Withdraw)
            }
            _ => None,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::client::parse_status;
    use serde_json::{Value, json};

    /// The recorded status with finished jobs added in Go's shapes: a failure (exit 7, "Failed (exit 7)", counts as a failure)
    /// and a cancel (exit 143, "Stopped (exit 143)": critical in tone, as Go gives it, and not a failure), and the attention
    /// state with the reason Go gives for it. Go's count is the number of failures, all of them within the hour.
    fn snapshot(failed: &[i64], cancelled: &[i64], attention: bool) -> Snapshot {
        let path = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../native/tests/fixtures/queue.json");
        let mut value: Value = serde_json::from_slice(&std::fs::read(path).unwrap()).unwrap();
        let template = value["jobs"][3].clone();
        assert_eq!(template["tone"], "critical", "the recorded failed job");
        assert_eq!(template["countsAsFailure"], true);
        for id in failed.iter().chain(cancelled) {
            let mut job = template.clone();
            job["id"] = json!(id);
            job["title"] = json!(format!("Job {id}"));
            if cancelled.contains(id) {
                job["exitCode"] = json!(143);
                job["statusWord"] = json!("Stopped (exit 143)");
                job["countsAsFailure"] = json!(false);
            }
            value["jobs"].as_array_mut().unwrap().push(job);
        }
        value["queue"]["recentFailures"] = json!(failed.len());
        if attention {
            value["queue"]["mark"] = json!("attention");
            value["queue"]["statusWord"] = json!("Drain needs attention");
            value["queue"]["tone"] = json!("critical");
            value["queue"]["drainError"] =
                json!("Invalid drain file; run agent-heavy undrain to remove it");
        }
        parse_status(&serde_json::to_vec(&value).unwrap()).unwrap()
    }

    fn sent(steps: &[Step]) -> Vec<(&str, &str, &str)> {
        steps
            .iter()
            .filter_map(|step| match step {
                Step::Send(alert) => Some((
                    alert.id.as_str(),
                    alert.notice.title.as_str(),
                    alert.notice.body.as_str(),
                )),
                Step::Withdraw(_) => None,
            })
            .collect()
    }

    #[test]
    fn a_failure_is_told_once_per_job_and_never_on_the_reading_that_first_shows_it() {
        let mut watch = Watch::default();
        // The first reading records what was already true, failures included.
        assert!(watch.reading(&snapshot(&[10], &[], false), true).is_empty());
        assert!(watch.reading(&snapshot(&[10], &[], false), true).is_empty());
        let steps = watch.reading(&snapshot(&[10, 11], &[], false), true);
        assert_eq!(
            sent(&steps),
            [("job-failed-11", "Job 11", "Failed (exit 7)")]
        );
        let Step::Send(alert) = &steps[0] else {
            panic!("a send")
        };
        assert_eq!(alert.opens, Opens::Job(11));
        assert_eq!(alert.priority, gio::NotificationPriority::Normal);
        // The next poll, and the one after a job leaves the list, tell nothing.
        assert!(
            watch
                .reading(&snapshot(&[10, 11], &[], false), true)
                .is_empty()
        );
        assert!(watch.reading(&snapshot(&[11], &[], false), true).is_empty());
        assert!(
            watch
                .reading(&snapshot(&[10, 11], &[], false), true)
                .is_empty()
        );
    }

    #[test]
    fn a_failure_seen_with_a_window_or_a_tray_is_not_told_when_they_go() {
        let mut watch = Watch::default();
        assert!(watch.reading(&snapshot(&[], &[], false), false).is_empty());
        assert!(
            watch
                .reading(&snapshot(&[10], &[], false), false)
                .is_empty()
        );
        assert!(watch.reading(&snapshot(&[10], &[], false), true).is_empty());
    }

    // Go's tone is critical for a cancel too, and its count of an hour's failures stays above none after a real one: neither
    // may make a cancel a notification. Only the job's own `countsAsFailure` says which is which.
    #[test]
    fn a_cancel_is_never_told_even_in_the_hour_after_a_reported_failure() {
        let mut watch = Watch::default();
        assert!(watch.reading(&snapshot(&[], &[], false), true).is_empty());
        let steps = watch.reading(&snapshot(&[10], &[], false), true);
        assert_eq!(sent(&steps).len(), 1, "the real failure is told");
        // Twenty minutes later a person cancels a job: Go's count is still 1, the cancel's tone is critical.
        let after = snapshot(&[10], &[11], false);
        assert_eq!(after.queue.recent_failures, 1);
        assert!(watch.reading(&after, true).is_empty());
        // Four cancels in one poll are no burst either.
        assert!(
            watch
                .reading(&snapshot(&[10], &[11, 12, 13, 14, 15], false), true)
                .is_empty()
        );
        // And a real failure among them is named by itself.
        let mixed = watch.reading(&snapshot(&[10, 16], &[11, 12, 13, 14, 15, 17], false), true);
        assert_eq!(
            sent(&mixed),
            [("job-failed-16", "Job 16", "Failed (exit 7)")]
        );
    }

    #[test]
    fn a_burst_is_one_notification_with_the_macs_count() {
        let mut watch = Watch::default();
        watch.reading(&snapshot(&[], &[], false), true);
        let steps = watch.reading(&snapshot(&[10, 11, 12, 13], &[], false), true);
        assert_eq!(
            sent(&steps),
            [(FAILURES_ID, "Agent Queue", "4 failed recently")]
        );
        // Every job of the burst is recorded: none is told later by itself.
        assert!(
            watch
                .reading(&snapshot(&[10, 11, 12, 13], &[], false), true)
                .is_empty()
        );
    }

    #[test]
    fn attention_is_told_once_per_entry_with_what_is_wrong_and_withdrawn_when_it_clears() {
        let mut watch = Watch::default();
        assert!(watch.reading(&snapshot(&[], &[], false), true).is_empty());
        let steps = watch.reading(&snapshot(&[], &[], true), true);
        assert_eq!(
            sent(&steps),
            [(
                ATTENTION_ID,
                "Drain needs attention",
                "Invalid drain file; run agent-heavy undrain to remove it"
            )]
        );
        let Step::Send(alert) = &steps[0] else {
            panic!("a send")
        };
        assert_eq!(alert.opens, Opens::Page(Page::Queue));
        assert_eq!(alert.priority, gio::NotificationPriority::High);
        assert!(watch.reading(&snapshot(&[], &[], true), true).is_empty());
        assert_eq!(
            watch.reading(&snapshot(&[], &[], false), true),
            [Step::Withdraw(ATTENTION_ID.into())]
        );
        assert!(watch.reading(&snapshot(&[], &[], false), true).is_empty());
        // Entering it again is another entry.
        assert_eq!(watch.reading(&snapshot(&[], &[], true), true).len(), 1);
    }

    #[test]
    fn attention_a_launch_starts_with_is_told_and_one_seen_in_a_window_is_not() {
        let mut watch = Watch::default();
        assert_eq!(watch.reading(&snapshot(&[], &[], true), true).len(), 1);
        let mut watch = Watch::default();
        assert!(watch.reading(&snapshot(&[], &[], true), false).is_empty());
        // Closing the window does not make it a new entry, and clearing it has nothing to withdraw.
        assert!(watch.reading(&snapshot(&[], &[], true), true).is_empty());
        assert!(watch.reading(&snapshot(&[], &[], false), true).is_empty());
    }

    #[test]
    fn a_window_or_a_tray_takes_back_what_was_sent_and_only_that() {
        let mut watch = Watch::default();
        watch.reading(&snapshot(&[], &[], false), true);
        watch.reading(&snapshot(&[10], &[], true), true);
        let mut taken: Vec<_> = watch
            .covered()
            .into_iter()
            .map(|step| match step {
                Step::Withdraw(id) => id,
                Step::Send(_) => panic!("covering sends nothing"),
            })
            .collect();
        taken.sort();
        assert_eq!(taken, ["job-failed-10", ATTENTION_ID]);
        assert!(watch.covered().is_empty(), "nothing is taken back twice");
        // The state that stays is not told again, and clearing it has nothing left to withdraw.
        assert!(watch.reading(&snapshot(&[10], &[], true), true).is_empty());
        assert!(watch.reading(&snapshot(&[10], &[], false), true).is_empty());
    }

    #[test]
    fn an_alert_builds_its_notification() {
        // GNotification has no getters; this is only that the builder takes what it is given.
        for opens in [Opens::Job(7), Opens::Page(Page::Queue)] {
            Alert {
                id: "x".into(),
                notice: Notice {
                    title: "t".into(),
                    body: "b".into(),
                },
                priority: gio::NotificationPriority::High,
                opens,
            }
            .notification();
        }
    }

    #[test]
    fn the_notice_is_sent_while_no_host_is_there_once_per_session_and_withdrawn_when_one_comes() {
        let mut notice = BackgroundNotice::new(true);
        assert_eq!(
            notice.host_changed(true),
            None,
            "a host at the start says nothing"
        );
        assert_eq!(notice.host_changed(false), Some(BackgroundAction::Send));
        assert_eq!(notice.host_changed(false), None, "once");
        assert_eq!(notice.host_changed(true), Some(BackgroundAction::Withdraw));
        assert_eq!(notice.host_changed(true), None);
        // A host that leaves later (a restarted shell) does not bring it back: once per session.
        assert_eq!(notice.host_changed(false), None);
        assert_eq!(notice.host_changed(true), None);
        let mut ordinary = BackgroundNotice::new(false);
        assert_eq!(
            [ordinary.host_changed(false), ordinary.host_changed(true)],
            [None, None]
        );
    }

    #[test]
    fn the_words_are_the_decisions() {
        assert!(
            background_started()
                .body
                .starts_with("Agent Queue is running in the background.")
        );
    }
}
