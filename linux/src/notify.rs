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

/// The notification's id: apart from the failure notices (`queue-state`), so it can be withdrawn on its own.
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
