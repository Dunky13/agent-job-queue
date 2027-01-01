//! The StatusNotifierItem tray through ksni (ADR 0013, D2). The icon is the mark in the state Go
//! reports (`queue.mark`), and the menu carries the panel's summary: counts, the top jobs,
//! **Open window**, Settings…, the quit explanation and **Quit**. With no tray host, which is stock
//! GNOME, the app runs in background mode with notifications instead. The host is followed, not asked once
//! (ADR 0016): a login launch can start before the desktop's watcher is on the bus, so the tray is built to
//! wait for it (`spawn`), and each change of the host is told on `host` (`true` when one is there).

use crate::model::{List, Mark, Snapshot};
use ksni::blocking::TrayMethods;
use ksni::menu::{MenuItem, StandardItem};
use ksni::{Category, Error, Status, Tray};
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};

/// What the tray asks of the window.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Event {
    OpenWindow,
    Settings,
    Retry,
    StopWaiting,
    Quit,
}

/// How many jobs the menu lists, as the panel does.
const TOP_JOBS: usize = 3;

/// The words the tray shows, all from Go's status.
#[derive(Debug, Default, Clone, PartialEq, Eq)]
pub struct Summary {
    pub mark: Mark,
    pub status_word: String,
    pub active_text: String,
    /// Running jobs first, then waiting ones: "<title> · <status word>".
    pub jobs: Vec<String>,
    /// "Agent Queue 0.1.0 · build 7 is available", once a check says so. A line only: the package manager installs.
    pub update: Option<String>,
    /// The helper supervisor's startup line ("Starting…" or the failure), from its status channel.
    pub startup: Option<String>,
    /// A failed start offers **Retry**; a helper that is finishing offers **Stop waiting**.
    pub can_retry: bool,
    pub can_stop_waiting: bool,
}

impl Summary {
    pub fn of(snapshot: &Snapshot) -> Self {
        let listed = |list: List| snapshot.jobs.iter().filter(move |job| job.list == list);
        Self {
            mark: snapshot.queue.mark,
            status_word: snapshot.queue.status_word.clone(),
            active_text: snapshot.queue.active_text.clone(),
            jobs: listed(List::Running)
                .chain(listed(List::Waiting))
                .take(TOP_JOBS)
                .map(|job| format!("{} · {}", job.title, job.status_word))
                .collect(),
            ..Self::default()
        }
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
        if self.summary.mark == Mark::Attention {
            Status::NeedsAttention
        } else {
            Status::Active
        }
    }

    fn icon_name(&self) -> String {
        icon_name(self.summary.mark)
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
        let label = |text: &str| -> MenuItem<Self> {
            StandardItem {
                label: text.into(),
                enabled: false,
                ..Default::default()
            }
            .into()
        };
        let action = |text: &str, event: Event| -> MenuItem<Self> {
            StandardItem {
                label: text.into(),
                activate: Box::new(move |tray: &mut Self, _xdg_token| tray.send(event)),
                ..Default::default()
            }
            .into()
        };
        let mut items = Vec::new();
        if let Some(startup) = &self.summary.startup {
            items.push(label(startup));
            if self.summary.can_retry {
                items.push(action("Retry", Event::Retry));
            }
            items.push(MenuItem::Separator);
        }
        if self.summary.can_stop_waiting {
            items.push(action("Stop waiting", Event::StopWaiting));
            items.push(MenuItem::Separator);
        }
        if !self.summary.status_word.is_empty() {
            items.push(label(&format!(
                "{} · {}",
                self.summary.status_word, self.summary.active_text
            )));
        }
        items.extend(self.summary.jobs.iter().map(|job| label(job)));
        items.push(MenuItem::Separator);
        items.push(action("Open window", Event::OpenWindow));
        items.extend(self.summary.update.as_deref().map(label));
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

    #[test]
    fn icon_names_follow_the_mark_state() {
        assert_eq!(icon_name(Mark::Attention), "agent-queue-attention-symbolic");
    }
}
