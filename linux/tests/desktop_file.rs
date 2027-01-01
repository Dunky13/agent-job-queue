//! The desktop file the packages install is what the desktop identifies the app by (name, icon, and which windows are its own).

use std::path::Path;

fn entry(key: &str) -> Option<String> {
    let text = std::fs::read_to_string(
        Path::new(env!("CARGO_MANIFEST_DIR")).join("data/io.went.AgentQueue.desktop"),
    )
    .expect("the desktop file");
    text.lines()
        .find_map(|line| line.strip_prefix(&format!("{key}=")).map(str::to_string))
}

#[test]
fn the_desktop_file_names_the_app_and_its_icon_as_the_application_id() {
    assert_eq!(entry("Icon").as_deref(), Some(agent_queue::APP_ID));
    assert_eq!(entry("Exec").as_deref(), Some(env!("CARGO_PKG_NAME")));
    assert_eq!(entry("StartupNotify").as_deref(), Some("true"));
}

/// On X11 the window's class is the program's name, the package's (GTK takes it from argv[0]); a panel or a dock matches a window
/// to a launcher by it and by `StartupWMClass`, and the desktop file's own name (the application id) is not that class. Found
/// on Openbox and Xvfb, where the window was `WM_CLASS = "agent-queue"` with no launcher to belong to. (KDE on X11 matches the
/// same way.)
#[test]
fn the_desktop_file_names_the_window_class_x11_gives_the_app() {
    assert_eq!(
        entry("StartupWMClass").as_deref(),
        Some(env!("CARGO_PKG_NAME"))
    );
}
