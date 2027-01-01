//! Agent Queue for the Linux desktop: GTK 4 and libadwaita over the Go backend.
//! Shells render and Go decides (ADR 0014): every word, tone, mark and action state comes from
//! `agent-heavy status --json`.

pub mod agents;
pub mod assist;
pub mod assist_dialog;
pub mod autostart;
pub mod buildinfo;
pub mod capture;
pub mod client;
pub mod commands;
pub mod desktop;
pub mod detail;
pub mod general;
pub mod harness;
pub mod icons;
pub mod instance;
pub mod learning;
pub mod learning_change;
pub mod learning_page;
pub mod model;
pub mod notify;
pub mod overlay;
pub mod pages;
pub mod permissions;
pub mod phone;
pub mod report;
pub mod rows;
pub mod scheduling;
pub mod setup;
pub mod setup_page;
pub mod style;
pub mod supervisor;
pub mod system;
pub mod tray;
pub mod ui;
pub mod updates;
pub mod window_state;
pub mod words;

/// The application id, the desktop file name and the D-Bus name (ADR 0016).
pub const APP_ID: &str = "io.went.AgentQueue";

/// What the tray menu and the notification explain about quitting; the macOS words.
pub const QUIT_EXPLANATION: &str =
    "Quitting stops the queue. Running jobs continue; the queue reopens paused if any were active.";

#[cfg(test)]
mod tests {
    /// The desktop file is not D-Bus activatable, on purpose (spec section 4.1). A D-Bus activation could carry this app's
    /// launch options only through a parallel mapping (desktop-file `Actions=`, one per option) and a service file that each
    /// package would have to install; `--background` must not activate anything at all; a second launch already reaches the
    /// running app through `GApplication`'s uniqueness; and the app is running whenever it sends a notification.
    #[test]
    fn the_desktop_file_is_not_dbus_activatable() {
        let desktop = include_str!("../data/io.went.AgentQueue.desktop");
        assert!(
            !desktop
                .lines()
                .any(|line| line.starts_with("DBusActivatable"))
        );
    }

    /// The desktop file GNOME needs for notifications names this app: its file name is the application id
    /// and its `Exec` is the binary the crate builds (the packages install it in /usr/bin, ADR 0016).
    #[test]
    fn the_desktop_file_names_this_app() {
        let desktop = include_str!("../data/io.went.AgentQueue.desktop");
        assert!(
            desktop
                .lines()
                .any(|line| line == format!("Exec={}", env!("CARGO_PKG_NAME")))
        );
        assert!(
            std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
                .join("data")
                .join(format!("{}.desktop", crate::APP_ID))
                .is_file()
        );
    }
}
