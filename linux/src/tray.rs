//! The StatusNotifierItem tray through ksni (ADR 0013, D2). The icon is the mark in the state Go
//! reports (`queue.mark`), and the menu carries the panel's summary: counts, the top jobs,
//! **Open window**, Settings…, the quit explanation and **Quit**. With no tray host, which is stock
//! GNOME, `spawn` fails and the app runs in background mode with notifications instead.

use crate::model::Snapshot;
use ksni::menu::{MenuItem, StandardItem};
use ksni::{Category, Status, Tray};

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
    pub mark: String,
    pub status_word: String,
    pub active_text: String,
    /// Running jobs first, then waiting ones: "<title> · <status word>".
    pub jobs: Vec<String>,
    /// The helper supervisor's startup line ("Starting…" or the failure), from its status channel.
    pub startup: Option<String>,
    /// A failed start offers **Retry**; a helper that is finishing offers **Stop waiting**.
    pub can_retry: bool,
    pub can_stop_waiting: bool,
}

impl Summary {
    pub fn of(snapshot: &Snapshot) -> Self {
        let listed = |list: &'static str| snapshot.jobs.iter().filter(move |job| job.list == list);
        Self {
            mark: snapshot.queue.mark.clone(),
            status_word: snapshot.queue.status_word.clone(),
            active_text: snapshot.queue.active_text.clone(),
            jobs: listed("running")
                .chain(listed("waiting"))
                .take(TOP_JOBS)
                .map(|job| format!("{} · {}", job.title, job.status_word))
                .collect(),
            ..Self::default()
        }
    }
}

pub struct AgentTray {
    pub events: async_channel::Sender<Event>,
    pub summary: Summary,
    /// Where the symbolic mark icons are, for a desktop that has no installed copy.
    pub icon_dir: String,
}

impl AgentTray {
    fn send(&self, event: Event) {
        // The window loop ends only with the app, so a closed channel has nothing left to tell.
        let _ = self.events.send_blocking(event);
    }
}

/// The icon name for a mark state; the files are `design/mark/<state>.svg`.
pub fn icon_name(mark: &str) -> String {
    format!("agent-queue-{mark}-symbolic")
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
        if self.summary.mark == "attention" {
            Status::NeedsAttention
        } else {
            Status::Active
        }
    }

    fn icon_name(&self) -> String {
        icon_name(if self.summary.mark.is_empty() {
            "idle"
        } else {
            &self.summary.mark
        })
    }

    fn icon_theme_path(&self) -> String {
        self.icon_dir.clone()
    }

    /// Primary click opens the window.
    fn activate(&mut self, _x: i32, _y: i32) {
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
                activate: Box::new(move |tray: &mut Self| tray.send(event)),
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
        items.push(action("Settings…", Event::Settings));
        items.push(MenuItem::Separator);
        items.push(label(crate::QUIT_EXPLANATION));
        items.push(action("Quit", Event::Quit));
        items
    }
}

/// Writes the five symbolic mark icons where the tray can find them, and returns the directory.
/// The files are the generator's `design/mark/*.svg`, embedded at build time.
pub fn install_icons() -> std::io::Result<String> {
    const ICONS: [(&str, &str); 5] = [
        ("idle", include_str!("../../design/mark/idle.svg")),
        ("running", include_str!("../../design/mark/running.svg")),
        ("paused", include_str!("../../design/mark/paused.svg")),
        ("draining", include_str!("../../design/mark/draining.svg")),
        ("attention", include_str!("../../design/mark/attention.svg")),
    ];
    let runtime = std::env::var_os("XDG_RUNTIME_DIR").map_or_else(std::env::temp_dir, Into::into);
    let root = runtime.join("agent-queue-icons");
    let dir = root.join("hicolor/scalable/status");
    std::fs::create_dir_all(&dir)?;
    for (state, svg) in ICONS {
        std::fs::write(dir.join(format!("{}.svg", icon_name(state))), svg)?;
    }
    Ok(root.to_string_lossy().into_owned())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn icon_names_follow_the_mark_state() {
        assert_eq!(icon_name("attention"), "agent-queue-attention-symbolic");
    }
}
