//! The StatusNotifierItem tray through ksni (ADR 0013, D2). The icon is the mark in the state Go
//! reports (`queue.mark`), or attention by the Mac's rule, and the menu carries the panel's summary: counts, the
//! pressure notes, Resume and Stop draining, the running jobs, the waiting and failed counts,
//! **Open window**, Settings…, the quit explanation and **Quit**. With no tray host, which is stock
//! GNOME, the app runs in background mode with notifications instead. The host is followed, not asked once
//! (ADR 0016): a login launch can start before the desktop's watcher is on the bus, so the tray is built to
//! wait for it (`spawn`), and each change of the host is told on `host` (`true` when one is there).

use crate::model::{List, Mark, Snapshot};
use crate::notify::FAILED_RECENTLY;
use crate::system::copy::controls::{ERROR, RESUME, UNDRAIN};
use crate::words;
use ksni::blocking::TrayMethods;
use ksni::menu::{MenuItem, StandardItem};
use ksni::{Category, Error, Status, ToolTip, Tray};
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};

/// What the tray asks of the window.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Event {
    OpenWindow,
    Settings,
    /// A running job of the menu: its detail.
    Job(i64),
    /// A pressure note: the System page.
    System,
    /// "N failed recently": the Queue page at Finished.
    Failed,
    Resume,
    Undrain,
    Retry,
    StopWaiting,
    Quit,
}

/// How many running jobs the menu lists, as the Mac's panel does.
const RUNNING_LIMIT: usize = 5;

/// A queue action the menu offers, with Go's label state.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Offered {
    pub label: &'static str,
    pub enabled: bool,
}

/// What one reading of the queue says, in Go's words.
#[derive(Debug, Default, Clone, PartialEq, Eq)]
pub struct Reading {
    pub mark: Mark,
    pub status_word: String,
    pub active_text: String,
    pub running: i64,
    pub waiting: i64,
    /// Running jobs: their id and "<title> · <status word>".
    pub jobs: Vec<(i64, String)>,
    /// The running jobs past the menu's limit.
    pub more_running: usize,
    /// The waiting jobs on the list, as the Mac's panel counts them.
    pub queued: usize,
    pub failed: i64,
    /// The scheduler's pressure notes: over the headroom, the swap brake.
    pub notes: Vec<String>,
    pub paused_text: Option<String>,
    /// The drain banner's words: until when, or why the drain cannot be trusted.
    pub draining: Option<String>,
    pub resume: Option<Offered>,
    pub undrain: Option<Offered>,
    /// The drain file cannot be trusted, which keeps intake closed until someone removes it.
    pub drain_untrusted: bool,
}

/// The words the tray shows.
#[derive(Debug, Default, Clone, PartialEq, Eq)]
pub struct Summary {
    /// The last good reading.
    pub reading: Reading,
    /// The latest read failed: what `reading` holds is old.
    pub unreadable: bool,
    /// "Agent Queue 0.1.0 · build 7 is available", once a check says so. A line only: the package manager installs.
    pub update: Option<String>,
    /// The helper supervisor's startup line ("Starting…" or the failure), from its status channel.
    pub startup: Option<String>,
    /// A failed start offers **Retry**; a helper that is finishing offers **Stop waiting**.
    pub can_retry: bool,
    pub can_stop_waiting: bool,
}

impl Reading {
    pub fn of(snapshot: &Snapshot) -> Self {
        let listed = |list: List| snapshot.jobs.iter().filter(move |job| job.list == list);
        let queue = &snapshot.queue;
        let actions = queue.actions.as_ref();
        let offered = |action: Option<&crate::model::Action>, label| {
            action
                .filter(|action| action.visible)
                .map(|action| Offered {
                    label,
                    enabled: action.enabled,
                })
        };
        Self {
            mark: queue.mark,
            status_word: queue.status_word.clone(),
            active_text: queue.active_text.clone(),
            running: queue.running,
            waiting: queue.waiting,
            jobs: listed(List::Running)
                .take(RUNNING_LIMIT)
                .map(|job| {
                    (
                        job.id,
                        format!("{} · {}", words::name(job), job.status_word),
                    )
                })
                .collect(),
            more_running: listed(List::Running).count().saturating_sub(RUNNING_LIMIT),
            queued: listed(List::Waiting).count(),
            failed: queue.recent_failures,
            notes: snapshot
                .scheduler
                .iter()
                .flat_map(|scheduler| scheduler.notes.iter())
                .map(|note| note.text.clone())
                .collect(),
            paused_text: queue.paused_text.clone(),
            draining: actions.filter(|a| a.undrain.visible).map(|actions| {
                words::drain_banner(
                    queue.drain_until.as_deref(),
                    queue.drain_error.as_deref(),
                    &actions.drain.effect,
                    gtk::glib::real_time() as f64 / 1_000_000.0,
                    words::Style::platform(),
                )
            }),
            resume: offered(actions.map(|a| &a.resume), RESUME[2]),
            undrain: offered(
                actions.map(|a| &a.undrain),
                UNDRAIN[if queue.drain_error.is_some() { 2 } else { 0 }],
            ),
            drain_untrusted: queue.drain_error.is_some(),
        }
    }
}

impl Summary {
    /// A read that failed and a start that failed are the shell's own attention; otherwise Go chooses.
    fn mark(&self) -> Mark {
        if self.unreadable || self.can_retry {
            Mark::Attention
        } else {
            self.reading.mark
        }
    }

    /// The icon: the attention mark also while the computer runs over the headroom or the swap brake holds, as the Mac's.
    pub fn icon(&self) -> Mark {
        if !self.unreadable && !self.reading.notes.is_empty() {
            Mark::Attention
        } else {
            self.mark()
        }
    }

    /// The tooltip, in the words of the Mac's status item.
    pub fn label(&self) -> String {
        if let Some(startup) = &self.startup {
            return format!("Agent Queue, {startup}");
        }
        let reading = &self.reading;
        let state = match self.mark() {
            Mark::Paused | Mark::Draining => {
                format!("{}, ", reading.status_word.to_lowercase())
            }
            Mark::Attention if reading.drain_untrusted && !self.unreadable => {
                format!("{}, ", reading.status_word.to_lowercase())
            }
            _ => String::new(),
        };
        let mut label = format!(
            "Agent Queue, {state}{} running, {} waiting",
            reading.running, reading.waiting
        );
        if self.unreadable {
            label.push_str(", queue unavailable");
        } else {
            for note in &reading.notes {
                label.push_str(", ");
                label.push_str(&note.to_lowercase());
            }
        }
        label
    }
}

pub struct AgentTray {
    events: async_channel::Sender<Event>,
    pub summary: Summary,
    /// Where the symbolic mark icons are, for a desktop that has no installed copy.
    icon_dir: String,
    /// Told each time a tray host appears (`true`: a StatusNotifierWatcher with a registered host) or goes away (`false`).
    host: async_channel::Sender<bool>,
    /// There is no tray host right now (no watcher, or a watcher with no registered host, at the start or since).
    down: Arc<AtomicBool>,
}

/// Starts the tray service and says whether the host was there at the start. The watcher missing then is not a failure: at
/// login the app can come up before the desktop does, so the service waits for the watcher and tells `host` when it arrives,
/// as it does when it leaves.
pub fn spawn(tray: AgentTray) -> Result<(ksni::blocking::Handle<AgentTray>, bool), ksni::Error> {
    let down = tray.down.clone();
    let handle = tray.assume_sni_available(true).spawn()?;
    Ok((handle, !down.load(Ordering::Acquire)))
}

impl AgentTray {
    pub fn new(
        events: async_channel::Sender<Event>,
        icon_dir: String,
        host: async_channel::Sender<bool>,
    ) -> Self {
        Self {
            events,
            summary: Summary::default(),
            icon_dir,
            host,
            down: Arc::default(),
        }
    }

    fn send(&self, event: Event) {
        // The window loop ends only with the app, so a closed channel has nothing left to tell.
        let _ = self.events.send_blocking(event);
    }
}

/// The icon name for a mark state; the files are `design/mark/<state>.svg`.
pub fn icon_name(mark: Mark) -> String {
    format!("agent-queue-{}-symbolic", mark.name())
}

impl Tray for AgentTray {
    fn id(&self) -> String {
        crate::APP_ID.into()
    }

    fn title(&self) -> String {
        "Agent Queue".into()
    }

    fn category(&self) -> Category {
        Category::ApplicationStatus
    }

    fn status(&self) -> Status {
        // Pressure changes only the picture, as on the Mac: a host may blink or highlight what asks for attention.
        if self.summary.mark() == Mark::Attention {
            Status::NeedsAttention
        } else {
            Status::Active
        }
    }

    fn icon_name(&self) -> String {
        icon_name(self.summary.icon())
    }

    fn tool_tip(&self) -> ToolTip {
        ToolTip {
            title: self.summary.label(),
            ..Default::default()
        }
    }

    fn icon_theme_path(&self) -> String {
        self.icon_dir.clone()
    }

    fn tray_available(&self) {
        self.down.store(false, Ordering::Release);
        let _ = self.host.send_blocking(true);
    }

    fn tray_unavailable(&self, _reason: Error) -> bool {
        self.down.store(true, Ordering::Release);
        let _ = self.host.send_blocking(false);
        // Keep the service: the watcher, or a host on it, may come back (a restarted shell, a late login).
        true
    }

    /// Primary click opens the window.
    fn activate(&mut self, _x: i32, _y: i32, _xdg_token: Option<String>) {
        self.send(Event::OpenWindow);
    }

    fn menu(&self) -> Vec<MenuItem<Self>> {
        // A menu label reads "_" as the mark of a mnemonic: job titles and Go's words keep theirs.
        let item = |text: &str, enabled: bool, event: Option<Event>| -> MenuItem<Self> {
            StandardItem {
                label: text.replace('_', "__"),
                enabled,
                activate: Box::new(move |tray: &mut Self, _xdg_token| {
                    if let Some(event) = event {
                        tray.send(event);
                    }
                }),
                ..Default::default()
            }
            .into()
        };
        let label = |text: &str| item(text, false, None);
        let action = |text: &str, event: Event| item(text, true, Some(event));
        let summary = &self.summary;
        let reading = &summary.reading;
        let mut items = Vec::new();
        if let Some(startup) = &summary.startup {
            items.push(label(startup));
            if summary.can_retry {
                items.push(action("Retry", Event::Retry));
            }
            items.push(MenuItem::Separator);
        }
        if summary.can_stop_waiting {
            items.push(action("Stop waiting", Event::StopWaiting));
            items.push(MenuItem::Separator);
        }
        if summary.unreadable {
            // With a reading still shown below it the connection broke; with none the queue never answered.
            let first = reading.status_word.is_empty();
            items.push(label(ERROR[if first { 0 } else { 1 }]));
        }
        if !reading.status_word.is_empty() {
            items.push(label(&format!(
                "{} · {}",
                reading.status_word, reading.active_text
            )));
        }
        items.extend(reading.notes.iter().map(|note| action(note, Event::System)));
        items.extend(reading.paused_text.as_deref().map(label));
        items.extend(reading.draining.as_deref().map(label));
        for (offered, event) in [
            (&reading.resume, Event::Resume),
            (&reading.undrain, Event::Undrain),
        ] {
            if let Some(offered) = offered {
                let enabled = offered.enabled && !summary.unreadable;
                items.push(item(offered.label, enabled, Some(event)));
            }
        }
        items.extend(
            reading
                .jobs
                .iter()
                .map(|(id, job)| action(job, Event::Job(*id))),
        );
        if reading.more_running > 0 {
            items.push(label(&format!("{} more running", reading.more_running)));
        }
        if reading.queued > 0 {
            let waiting = if reading.queued == 1 {
                "1 job waiting".to_string()
            } else {
                format!("{} jobs waiting", reading.queued)
            };
            items.push(action(&waiting, Event::OpenWindow));
        }
        if reading.failed > 0 {
            let failed = FAILED_RECENTLY.replace("{}", &reading.failed.to_string());
            items.push(action(&failed, Event::Failed));
        }
        items.push(MenuItem::Separator);
        items.push(action("Open window", Event::OpenWindow));
        items.extend(summary.update.as_deref().map(label));
        items.push(action("Settings…", Event::Settings));
        items.push(MenuItem::Separator);
        items.push(label(crate::QUIT_EXPLANATION));
        items.push(action("Quit", Event::Quit));
        items
    }
}

/// Writes the five symbolic mark icons where the tray can find them, flat in a directory only this user
/// can enter, and returns it. Without `XDG_RUNTIME_DIR` there is no private place for them, so none
/// are written and the tray uses the icon names the packages install (ADR 0016).
pub fn install_icons() -> std::io::Result<String> {
    use std::os::unix::fs::DirBuilderExt;
    const ICONS: [(Mark, &str); 5] = [
        (Mark::Idle, include_str!("../../design/mark/idle.svg")),
        (Mark::Running, include_str!("../../design/mark/running.svg")),
        (Mark::Paused, include_str!("../../design/mark/paused.svg")),
        (
            Mark::Draining,
            include_str!("../../design/mark/draining.svg"),
        ),
        (
            Mark::Attention,
            include_str!("../../design/mark/attention.svg"),
        ),
    ];
    let runtime = std::env::var_os("XDG_RUNTIME_DIR")
        .ok_or_else(|| std::io::Error::other("XDG_RUNTIME_DIR is not set"))?;
    let dir = std::path::Path::new(&runtime).join("agent-queue-icons");
    std::fs::DirBuilder::new()
        .recursive(true)
        .mode(0o700)
        .create(&dir)?;
    for (mark, svg) in ICONS {
        std::fs::write(dir.join(format!("{}.svg", icon_name(mark))), svg)?;
    }
    Ok(dir.to_string_lossy().into_owned())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn summary() -> Summary {
        let snapshot =
            crate::client::parse_status(include_bytes!("../../native/tests/fixtures/queue.json"))
                .expect("the fixture");
        Summary {
            reading: Reading::of(&snapshot),
            ..Summary::default()
        }
    }

    #[test]
    fn the_icon_and_the_tooltip_follow_the_macs_rule() {
        let mut said = summary();
        assert_eq!(said.icon(), Mark::Attention, "over the headroom");
        assert_eq!(
            said.label(),
            "Agent Queue, 2 running, 1 waiting, over headroom, swap brake"
        );
        said.reading.notes.clear();
        assert_eq!(said.icon(), Mark::Running);
        said.reading.mark = Mark::Paused;
        said.reading.status_word = "Paused".into();
        assert_eq!(said.label(), "Agent Queue, paused, 2 running, 1 waiting");
        said.reading.notes = vec!["Swap brake".into()];
        said.unreadable = true;
        assert_eq!(said.icon(), Mark::Attention);
        assert_eq!(
            said.label(),
            "Agent Queue, 2 running, 1 waiting, queue unavailable"
        );
        let failed = Summary {
            startup: Some("Cannot start the queue.".into()),
            can_retry: true,
            ..summary()
        };
        assert_eq!(failed.icon(), Mark::Attention);
        assert_eq!(failed.label(), "Agent Queue, Cannot start the queue.");
    }

    #[test]
    fn icon_names_follow_the_mark_state() {
        assert_eq!(icon_name(Mark::Attention), "agent-queue-attention-symbolic");
    }
}
