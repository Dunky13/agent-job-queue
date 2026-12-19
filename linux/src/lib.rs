//! Agent Queue for the Linux desktop: GTK 4 and libadwaita over the Go backend.
//! Shells render and Go decides (ADR 0014): every word, tone, mark and action state comes from
//! `agent-heavy status --json`.

pub mod buildinfo;
pub mod client;
pub mod model;
pub mod notify;
pub mod pages;
pub mod style;
pub mod supervisor;
pub mod tray;
pub mod ui;

/// The application id, the desktop file name and the D-Bus name (ADR 0016).
pub const APP_ID: &str = "io.went.AgentQueue";

/// What the tray menu and the notification explain about quitting; the macOS words.
pub const QUIT_EXPLANATION: &str =
    "Quitting stops the queue. Running jobs continue; the queue reopens paused if any were active.";
