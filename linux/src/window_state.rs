//! The main window's size, and whether it was maximized, kept across restarts in the app's own state, as the Mac keeps its
//! window's frame. Its place is not kept: GTK 4 has no call that places a window (a Wayland client may not, and the X11 one
//! was removed), so the window manager decides it.

use adw::prelude::*;
use serde::{Deserialize, Serialize};
use std::path::PathBuf;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct WindowState {
    pub width: i32,
    pub height: i32,
    pub maximized: bool,
}

/// The state file is a few dozen bytes; more than this is not ours.
const LIMIT: u64 = 256;

/// `$XDG_STATE_HOME/agent-queue/window.json`. A store with no path keeps nothing, as a capture or a test does.
#[derive(Debug, Clone, Default)]
pub struct Store {
    path: Option<PathBuf>,
}

impl Store {
    pub fn none() -> Self {
        Self::default()
    }

    pub fn at(path: PathBuf) -> Self {
        Self { path: Some(path) }
    }

    pub fn for_this_user() -> Self {
        Self::at(crate::updates::app_state_directory().join("window.json"))
    }

    /// Nothing for a missing, unreadable or unrecognised file, or a size that is none: the window opens as it does the
    /// first time.
    pub fn load(&self) -> Option<WindowState> {
        let bytes = crate::updates::read_bounded(self.path.as_ref()?, LIMIT)?;
        serde_json::from_slice(&bytes)
            .ok()
            .filter(|state: &WindowState| state.width > 0 && state.height > 0)
    }

    pub fn save(&self, state: WindowState) -> Result<(), String> {
        let Some(path) = &self.path else {
            return Ok(());
        };
        let body = serde_json::to_vec(&state).map_err(|e| e.to_string())?;
        let directory = path.parent().ok_or("the state file has no directory")?;
        crate::autostart::write_atomically(directory, path, &body).map_err(|e| e.to_string())
    }
}

/// Opens `window` as it was last left.
pub fn restore(window: &impl IsA<gtk::Window>, state: WindowState) {
    window.set_default_size(state.width, state.height);
    window.set_maximized(state.maximized);
}

/// What to keep of `window`: GTK holds the unmaximized size in the default size while it is maximized.
pub fn of(window: &impl IsA<gtk::Window>) -> WindowState {
    WindowState {
        width: window.default_width(),
        height: window.default_height(),
        maximized: window.is_maximized(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::PermissionsExt;

    #[test]
    fn a_state_is_kept_privately_and_anything_else_is_none() {
        let directory =
            std::env::temp_dir().join(format!("agent-queue-state-{}", std::process::id()));
        let path = directory.join("window.json");
        let store = Store::at(path.clone());
        assert_eq!(store.load(), None);
        let state = WindowState {
            width: 1200,
            height: 800,
            maximized: true,
        };
        store.save(state).expect("saved");
        assert_eq!(store.load(), Some(state));
        assert_eq!(
            std::fs::metadata(&path).unwrap().permissions().mode() & 0o777,
            0o600
        );
        for bad in [
            r#"{"width":0,"height":800,"maximized":false}"#,
            "{}",
            "not json",
        ] {
            std::fs::write(&path, bad).unwrap();
            assert_eq!(store.load(), None, "{bad}");
        }
        std::fs::remove_dir_all(directory).unwrap();
    }
}
