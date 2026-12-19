//! The seam for the app's helper supervisor. `agent-heavy supervise` owns the daemon, scheduler and
//! phone-access helpers, and the app holds its end of a lifeline (ADR 0014, decision 8). That
//! protocol (the lifeline on fd 3, the JSON status lines on standard output, build pinning) lands
//! with WP6b. Until then nothing starts a helper: the app shows the queue from `agent-heavy status`
//! and says plainly that it does not supervise.

use std::fmt;

/// What the shell asks of the supervisor. The WP6b child implements it; the window and the tray
/// depend only on this.
pub trait Supervisor {
    /// Starts `supervise` and holds the lifeline for as long as the app lives.
    fn start(&mut self) -> Result<(), SupervisorError>;
    /// The line the tray and the setup notification show while helpers start or fail.
    fn status_line(&self) -> Option<String>;
}

#[derive(Debug, PartialEq, Eq)]
pub struct SupervisorError(pub String);

impl fmt::Display for SupervisorError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.0)
    }
}

/// Stands in until the supervise protocol is wired. It never starts a process.
#[derive(Default)]
pub struct NotWired;

impl Supervisor for NotWired {
    fn start(&mut self) -> Result<(), SupervisorError> {
        Err(SupervisorError(
            "Helper supervision is not wired yet; the app reads the queue only.".into(),
        ))
    }

    fn status_line(&self) -> Option<String> {
        None
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_stand_in_refuses_instead_of_pretending() {
        let mut supervisor = NotWired;
        assert!(supervisor.start().is_err());
        assert_eq!(supervisor.status_line(), None);
    }
}
