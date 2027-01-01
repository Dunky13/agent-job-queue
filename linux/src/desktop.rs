//! What the Queue page asks of the desktop: open a file in its default application, show it in the file manager, and copy
//! text to the clipboard (the Mac's `QueueDesktopRequest`). Opening and revealing go through `GtkFileLauncher`, which uses
//! the OpenURI portal when the app is sandboxed and, when it is not, the system's own handlers (`FileManager1.ShowItems` over D-Bus to show a file); the
//! clipboard is GTK's. The latest 64 KB of a job's log is read here too (`QueueClient.logTail`).

use gtk::prelude::*;
use gtk::{gio, glib};
use std::io::{Read, Seek, SeekFrom};
use std::path::{Path, PathBuf};

/// One request to the desktop.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Request {
    Open(PathBuf),
    Reveal(PathBuf),
    /// An address in the default browser (a release page Go named).
    OpenUri(String),
    Copy(String),
}

/// How a request is carried out; the window installs the real one, a test installs a recorder.
pub type Handler = Box<dyn Fn(Request)>;

/// The most of a log the detail shows.
pub const TAIL_BYTES: u64 = 65_536;

/// Carries out `request` for `parent`'s window and display. `failed` is told in words when it cannot.
pub fn perform(parent: &gtk::Window, request: Request, failed: impl Fn(String) + 'static) {
    match request {
        Request::Open(path) => launch(parent, &path, false, failed),
        Request::Reveal(path) => launch(parent, &path, true, failed),
        Request::OpenUri(uri) => open_uri(parent, &uri, {
            let named = uri.clone();
            move |result| {
                if let Err(why) = result {
                    failed(format!("Cannot open {named}: {why}"));
                }
            }
        }),
        Request::Copy(text) => parent.clipboard().set_text(&text),
    }
}

/// Opens `uri` in the default browser and tells `done` how it went, with the reason alone when it did not.
pub fn open_uri(parent: &gtk::Window, uri: &str, done: impl FnOnce(Result<(), String>) + 'static) {
    gtk::UriLauncher::new(uri).launch(Some(parent), gio::Cancellable::NONE, move |result| {
        done(result.map_err(|error| error.message().to_string()));
    });
}

fn launch(parent: &gtk::Window, path: &Path, reveal: bool, failed: impl Fn(String) + 'static) {
    let launcher = gtk::FileLauncher::new(Some(&gio::File::for_path(path)));
    let shown = path.display().to_string();
    let done = move |result: Result<(), glib::Error>| {
        if let Err(error) = result {
            failed(format!("Cannot open {shown}: {}", error.message()));
        }
    };
    if reveal {
        launcher.open_containing_folder(Some(parent), gio::Cancellable::NONE, done);
    } else {
        launcher.launch(Some(parent), gio::Cancellable::NONE, done);
    }
}

/// The latest 64 KB of a log, as the Mac reads it: the words say so when the start is cut off, and an empty log says
/// it has no output yet.
pub fn log_tail(path: &Path) -> std::io::Result<String> {
    let mut file = std::fs::File::open(path)?;
    let length = file.seek(SeekFrom::End(0))?;
    let start = length.saturating_sub(TAIL_BYTES);
    file.seek(SeekFrom::Start(start))?;
    let mut bytes = Vec::new();
    file.take(TAIL_BYTES).read_to_end(&mut bytes)?;
    let text = String::from_utf8_lossy(&bytes);
    Ok(if start > 0 {
        format!("[Showing the latest 64 KB]\n\n{text}")
    } else if text.is_empty() {
        "No output yet.".to_string()
    } else {
        text.into_owned()
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    fn file(bytes: &[u8]) -> (tempdir::Dir, PathBuf) {
        let dir = tempdir::Dir::new();
        let path = dir.0.join("log");
        std::fs::write(&path, bytes).unwrap();
        (dir, path)
    }

    /// A scratch directory removed on drop, without a new dependency.
    mod tempdir {
        pub struct Dir(pub std::path::PathBuf);
        impl Dir {
            pub fn new() -> Self {
                let path = std::env::temp_dir().join(format!(
                    "agent-queue-tail-{}-{:?}",
                    std::process::id(),
                    std::thread::current().id()
                ));
                std::fs::create_dir_all(&path).unwrap();
                Self(path)
            }
        }
        impl Drop for Dir {
            fn drop(&mut self) {
                let _ = std::fs::remove_dir_all(&self.0);
            }
        }
    }

    #[test]
    fn a_short_log_is_shown_whole_and_an_empty_one_says_so() {
        let (_dir, path) = file(b"line one\nline two\n");
        assert_eq!(log_tail(&path).unwrap(), "line one\nline two\n");
        let (_dir, path) = file(b"");
        assert_eq!(log_tail(&path).unwrap(), "No output yet.");
    }

    #[test]
    fn a_long_log_shows_its_end_and_says_that_it_is_cut() {
        let mut bytes = vec![b'a'; 100_000];
        bytes.extend_from_slice(b"THE END");
        let (_dir, path) = file(&bytes);
        let text = log_tail(&path).unwrap();
        assert!(text.starts_with("[Showing the latest 64 KB]\n\n"));
        assert!(text.ends_with("THE END"));
        assert_eq!(text.len(), "[Showing the latest 64 KB]\n\n".len() + 65_536);
    }

    #[test]
    fn a_cut_inside_a_character_decodes_with_a_replacement_as_the_mac_does() {
        // The window is the last 65 536 bytes and the file ends on a character, so a two-byte character is never cut
        // (65 536 is even). A three-byte one is: 65 536 = 3 * 21 845 + 1, so the window starts on the last byte of a
        // character, a lone continuation byte, which `String(decoding:)` on the Mac and `from_utf8_lossy` here both
        // turn into one U+FFFD before the whole characters that follow.
        let (_dir, path) = file("€".repeat(30_000).as_bytes());
        let want = format!(
            "[Showing the latest 64 KB]\n\n\u{FFFD}{}",
            "€".repeat(21_845)
        );
        assert_eq!(log_tail(&path).unwrap(), want);
    }

    #[test]
    fn a_missing_log_is_an_error_the_detail_words() {
        assert!(log_tail(Path::new("/nonexistent/agent-queue.log")).is_err());
    }
}
