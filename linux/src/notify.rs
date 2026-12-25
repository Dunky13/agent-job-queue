//! Background mode: with no tray host (stock GNOME) nothing on screen shows a failure or an
//! attention state, so the app sends a notification when one appears (spec section 2).
//! The words are Go's; this only decides when the state is new.

use crate::model::{Mark, Snapshot};

/// What the notification says.
#[derive(Debug, PartialEq, Eq)]
pub struct Notice {
    pub title: String,
    pub body: String,
}

/// A notice when the queue newly needs attention or a job newly failed since `previous`.
/// The first reading never notifies: it only records what was already true.
pub fn notice(previous: Option<&Snapshot>, next: &Snapshot) -> Option<Notice> {
    let previous = previous?;
    let attention = next.queue.mark == Mark::Attention && previous.queue.mark != Mark::Attention;
    let failed = next.queue.recent_failures > previous.queue.recent_failures;
    (attention || failed).then(|| Notice {
        title: "Agent Queue".into(),
        body: format!("{} · {}", next.queue.status_word, next.queue.active_text),
    })
}

/// The one notification a login launch with no tray host sends: nothing else shows that the app runs (ADR 0016).
pub fn background_started() -> Notice {
    Notice {
        title: "Agent Queue".into(),
        body: "Agent Queue is running in the background. Open it from your apps to see the queue or quit.".into(),
    }
}
