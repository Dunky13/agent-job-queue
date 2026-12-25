//! Start at login (the Mac's `SMAppService.mainApp` login item, `QueueServiceManagement`): the XDG autostart entry
//! `$XDG_CONFIG_HOME/autostart/io.went.AgentQueue.desktop`, by default `~/.config/autostart`, as the freedesktop Desktop
//! Application Autostart specification has it. GNOME and KDE both start such entries at login.
//!
//! The shell owns the file, as the Mac's shell owns its login item and the Windows shell its Run value (ADR 0015, 0016): it is
//! an operating-system registration of this very executable, and Go has nothing to decide about it. The file is the truth, not
//! a remembered switch: every read parses what is there now, so an entry another tool turned off, rewrote or deleted shows as
//! it is. The entry starts the installed executable with `--background`, so a login launch shows no window (ADR 0016).
//!
//! The entry is written atomically (a private temporary file in the same directory, synced, then renamed over the entry, so a
//! reader sees the old file or the new one, never half of one) with mode 0600 in a directory created with 0700 when it is
//! missing, as the XDG base directory specification asks of a directory it has to create. A symbolic link at the entry's
//! place (a dotfile manager's) is replaced by the file, never written through into the tree it points at; removing the entry
//! removes the link only.

use crate::APP_ID;
use gtk::glib;
use std::fs::{self, DirBuilder, OpenOptions};
use std::io::{self, Write};
use std::os::unix::fs::{DirBuilderExt, OpenOptionsExt};
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};

/// The packaged desktop file: the name, comment and icon of the entry come from it, so the two never differ.
const PACKAGED: &str = include_str!("../data/io.went.AgentQueue.desktop");
const GROUP: &str = "Desktop Entry";
/// The argument a login launch carries: the app starts with no window (ADR 0016, `main.rs`).
pub const BACKGROUND: &str = "--background";
/// Where the packages install the executable (deb, rpm and the AUR tarball: `/usr/bin`; a manual install: `/usr/local/bin`).
const INSTALLED_IN: [&str; 2] = ["/usr/bin", "/usr/local/bin"];

/// Whether an activation of the app shows its window. A login launch starts silent: its first activation, the one the launch
/// itself causes, shows nothing, and every later one (the launcher or a second start reaching the running app) shows the window.
pub struct Activations {
    silent: std::cell::Cell<bool>,
}

impl Activations {
    pub fn new(background: bool) -> Self {
        Self {
            silent: std::cell::Cell::new(background),
        }
    }

    /// Called at each activation.
    pub fn shows_window(&self) -> bool {
        !self.silent.replace(false)
    }
}

/// What the entry on disk does at the next login.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Status {
    /// The entry starts the app.
    Enabled,
    /// No entry.
    NotRegistered,
    /// An entry exists and something in it keeps it from starting: `Hidden=true`, `X-GNOME-Autostart-enabled=false`
    /// (what a desktop's startup settings write), or an `OnlyShowIn` or `NotShowIn` that leaves this desktop out.
    TurnedOff,
    /// The entry would start a program that is not there; the text names it.
    Broken(String),
    /// The entry cannot be read; the text says why.
    Unreadable(String),
}

/// The login item as the page shows it.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct State {
    pub status: Status,
    /// Whether this copy of the app can write an entry: only the installed one can (the Mac's `notFound`).
    pub can_enable: bool,
}

impl State {
    /// Whether the switch shows on: an entry that starts (or tries to start) the app.
    pub fn is_on(&self) -> bool {
        matches!(self.status, Status::Enabled | Status::Broken(_))
    }

    /// Whether the switch can be used: an entry can always be removed, and one is only written by the installed app.
    pub fn can_change(&self) -> bool {
        self.is_on() || self.can_enable
    }
}

/// The login item of this app: the entry on disk, or, for a recorded status, a stand-in that never touches the files.
#[derive(Clone)]
pub struct LoginItem {
    inner: Inner,
}

#[derive(Clone)]
enum Inner {
    Files(Files),
    Recorded(Arc<Mutex<State>>),
}

#[derive(Clone)]
struct Files {
    /// `$XDG_CONFIG_HOME/autostart`.
    directory: PathBuf,
    /// The running executable, with a replaced package's " (deleted)" taken off.
    executable: Option<PathBuf>,
    /// Where an executable counts as installed.
    installed_in: Vec<PathBuf>,
    /// `$XDG_CURRENT_DESKTOP`, split.
    desktops: Vec<String>,
}

impl LoginItem {
    /// This app's own login item: the user's autostart directory and the running executable.
    pub fn for_this_app() -> Self {
        let config_home = std::env::var_os("XDG_CONFIG_HOME")
            .map(PathBuf::from)
            // A relative XDG_CONFIG_HOME is invalid and ignored, as the base directory specification says.
            .filter(|path| path.is_absolute())
            .unwrap_or_else(|| glib::home_dir().join(".config"));
        let desktops = std::env::var("XDG_CURRENT_DESKTOP")
            .map(|value| value.split(':').map(str::to_string).collect())
            .unwrap_or_default();
        Self::files(
            config_home.join("autostart"),
            running_executable(),
            INSTALLED_IN.iter().map(PathBuf::from).collect(),
            desktops,
        )
    }

    pub fn files(
        directory: PathBuf,
        executable: Option<PathBuf>,
        installed_in: Vec<PathBuf>,
        desktops: Vec<String>,
    ) -> Self {
        Self {
            inner: Inner::Files(Files {
                directory,
                executable,
                installed_in,
                desktops,
            }),
        }
    }

    /// A recorded reading's login item: it answers with `state`, and switching it changes only what it remembers.
    pub fn recorded(state: State) -> Self {
        Self {
            inner: Inner::Recorded(Arc::new(Mutex::new(state))),
        }
    }

    /// Where the entry is, for the words that name it and for the tests.
    pub fn entry(&self) -> Option<PathBuf> {
        match &self.inner {
            Inner::Files(files) => Some(files.entry()),
            Inner::Recorded(_) => None,
        }
    }

    /// What the entry does now. Never fails: a file that cannot be read is a state of its own.
    pub fn read(&self) -> State {
        match &self.inner {
            Inner::Files(files) => files.read(),
            Inner::Recorded(state) => state.lock().map(|s| s.clone()).unwrap_or(State {
                status: Status::NotRegistered,
                can_enable: false,
            }),
        }
    }

    /// Writes the entry, or removes it. The caller reads it back: what is on disk is the answer.
    pub fn set(&self, enabled: bool) -> Result<(), String> {
        match &self.inner {
            Inner::Files(files) => files.set(enabled),
            Inner::Recorded(state) => {
                let mut state = state.lock().map_err(|_| "The recording is broken.")?;
                if enabled && !state.can_enable {
                    return Err(NOT_INSTALLED.into());
                }
                state.status = if enabled {
                    Status::Enabled
                } else {
                    Status::NotRegistered
                };
                Ok(())
            }
        }
    }
}

/// The running executable. Linux reports a file a package upgrade replaced as "/usr/bin/agent-queue (deleted)".
fn running_executable() -> Option<PathBuf> {
    let path = std::env::current_exe().ok()?;
    let text = path.to_str()?;
    Some(PathBuf::from(
        text.strip_suffix(" (deleted)").unwrap_or(text),
    ))
}

/// The Mac's words for a copy that cannot be a login item.
pub const NOT_INSTALLED: &str =
    "This copy of Agent Queue cannot be a login item. Open the installed app to change it.";

impl Files {
    fn entry(&self) -> PathBuf {
        self.directory.join(format!("{APP_ID}.desktop"))
    }

    /// The executable the entry may start: this one, when it sits where the packages install it.
    fn installed(&self) -> Option<&Path> {
        let executable = self.executable.as_deref()?;
        let name_is_ours = executable.file_name()?.to_str()? == env!("CARGO_PKG_NAME");
        let parent = executable.parent()?;
        (name_is_ours && self.installed_in.iter().any(|dir| dir == parent)).then_some(executable)
    }

    fn read(&self) -> State {
        State {
            status: self.status(),
            can_enable: self.installed().is_some(),
        }
    }

    fn status(&self) -> Status {
        let data = match fs::read(self.entry()) {
            Ok(data) => data,
            Err(error) if error.kind() == io::ErrorKind::NotFound => return Status::NotRegistered,
            Err(error) => return Status::Unreadable(error.to_string()),
        };
        let file = glib::KeyFile::new();
        if let Err(error) =
            file.load_from_data(&String::from_utf8_lossy(&data), glib::KeyFileFlags::NONE)
        {
            return Status::Unreadable(error.message().to_string());
        }
        let flag = |key: &str, default: bool| file.boolean(GROUP, key).unwrap_or(default);
        let lists = |key: &str| -> Vec<String> {
            file.string_list(GROUP, key)
                .map(|list| list.iter().map(|item| item.to_string()).collect())
                .unwrap_or_default()
        };
        let (only, not) = (lists("OnlyShowIn"), lists("NotShowIn"));
        let here = |list: &[String]| list.iter().any(|name| self.desktops.contains(name));
        // The specification's rules for a desktop that is not named: OnlyShowIn must name it, NotShowIn must not.
        if flag("Hidden", false)
            || !flag("X-GNOME-Autostart-enabled", true)
            || (!only.is_empty() && !here(&only))
            || here(&not)
        {
            return Status::TurnedOff;
        }
        let program = file
            .string(GROUP, "Exec")
            .ok()
            .and_then(|exec| glib::shell_parse_argv(exec.as_str()).ok())
            .and_then(|argv| argv.first().map(|arg| arg.to_string_lossy().into_owned()));
        match program {
            Some(program) if program_exists(&program) => Status::Enabled,
            Some(program) => Status::Broken(program),
            None => Status::Broken(String::new()),
        }
    }

    fn set(&self, enabled: bool) -> Result<(), String> {
        let entry = self.entry();
        if !enabled {
            return match fs::remove_file(&entry) {
                Err(error) if error.kind() != io::ErrorKind::NotFound => {
                    Err(format!("Could not remove the login entry: {error}"))
                }
                _ => Ok(()),
            };
        }
        let Some(executable) = self.installed() else {
            return Err(NOT_INSTALLED.into());
        };
        let text = render(executable).map_err(|error| error.to_string())?;
        write_atomically(&self.directory, &entry, text.as_bytes())
            .map_err(|error| format!("Could not write the login entry: {error}"))
    }
}

/// A program an `Exec` names exists: an absolute path is a file, a bare name is on `PATH`.
fn program_exists(program: &str) -> bool {
    if program.starts_with('/') {
        Path::new(program).is_file()
    } else {
        glib::find_program_in_path(program).is_some()
    }
}

/// The entry: the packaged desktop file's name, comment and icon, `Exec` the installed executable with `--background`, and
/// no startup notification, which a program started by the session never answers.
fn render(executable: &Path) -> Result<String, glib::Error> {
    let file = glib::KeyFile::new();
    file.load_from_data(PACKAGED, glib::KeyFileFlags::NONE)?;
    for key in ["Categories", "StartupNotify"] {
        file.remove_key(GROUP, key)?;
    }
    let path = executable.to_str().ok_or_else(|| {
        glib::Error::new(glib::FileError::Inval, "The executable's path is not text.")
    })?;
    file.set_string(GROUP, "Exec", &format!("{} {BACKGROUND}", exec_quote(path)));
    file.set_boolean(GROUP, "X-GNOME-Autostart-enabled", true);
    Ok(file.to_data().to_string())
}

/// One argument of an `Exec` line, quoted as the Desktop Entry specification says: an argument with a reserved character is
/// double-quoted, with `"`, `` ` ``, `$` and `\` escaped by a backslash, and a literal `%` doubled. (The key file's own
/// escaping of the backslash comes on top, from `KeyFile::set_string`.)
fn exec_quote(argument: &str) -> String {
    let reserved = " \t\n\"'\\><~|&;$*?#()`";
    let argument = argument.replace('%', "%%");
    if !argument.chars().any(|c| reserved.contains(c)) {
        return argument;
    }
    let mut quoted = String::from("\"");
    for c in argument.chars() {
        if matches!(c, '"' | '`' | '$' | '\\') {
            quoted.push('\\');
        }
        quoted.push(c);
    }
    quoted.push('"');
    quoted
}

/// Writes `data` to `target` so that a reader sees the old file or the whole new one: a private temporary file beside it,
/// synced, renamed over it, and the directory synced.
fn write_atomically(directory: &Path, target: &Path, data: &[u8]) -> io::Result<()> {
    DirBuilder::new()
        .recursive(true)
        .mode(0o700)
        .create(directory)?;
    let nonce = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map_or(0, |d| d.subsec_nanos());
    let temporary = directory.join(format!(".{APP_ID}.{}.{nonce}.tmp", std::process::id()));
    let written = (|| {
        let mut file = OpenOptions::new()
            .write(true)
            .create_new(true)
            .mode(0o600)
            .open(&temporary)?;
        file.write_all(data)?;
        file.sync_all()?;
        fs::rename(&temporary, target)
    })();
    if written.is_err() {
        let _ = fs::remove_file(&temporary);
        return written;
    }
    fs::File::open(directory)?.sync_all()
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::{MetadataExt, symlink};

    struct Scratch(PathBuf);

    impl Scratch {
        fn new(name: &str) -> Self {
            let path = std::env::temp_dir().join(format!(
                "agent-queue-autostart-{name}-{}-{}",
                std::process::id(),
                std::time::SystemTime::now()
                    .duration_since(std::time::UNIX_EPOCH)
                    .unwrap()
                    .subsec_nanos()
            ));
            fs::create_dir_all(&path).unwrap();
            Self(path)
        }

        /// A login item over this directory whose app is installed in a directory of the scratch's own, with a real file.
        fn item(&self, desktops: &[&str]) -> (LoginItem, PathBuf) {
            let bin = self.0.join("usr/bin");
            fs::create_dir_all(&bin).unwrap();
            let exe = bin.join(env!("CARGO_PKG_NAME"));
            fs::write(&exe, "").unwrap();
            let item = LoginItem::files(
                self.0.join("config/autostart"),
                Some(exe.clone()),
                vec![bin],
                desktops.iter().map(|d| d.to_string()).collect(),
            );
            (item, exe)
        }
    }

    impl Drop for Scratch {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.0);
        }
    }

    fn entry_text(item: &LoginItem) -> String {
        fs::read_to_string(item.entry().unwrap()).unwrap()
    }

    #[test]
    fn the_entry_starts_the_installed_executable_in_the_background() {
        let scratch = Scratch::new("write");
        let (item, exe) = scratch.item(&["GNOME"]);
        assert_eq!(item.read().status, Status::NotRegistered);
        item.set(true).unwrap();
        assert_eq!(item.read().status, Status::Enabled);
        let text = entry_text(&item);
        let file = glib::KeyFile::new();
        file.load_from_data(&text, glib::KeyFileFlags::NONE)
            .unwrap();
        let exec = file.string(GROUP, "Exec").unwrap();
        assert_eq!(exec.as_str(), format!("{} --background", exe.display()));
        assert_eq!(file.string(GROUP, "Type").unwrap().as_str(), "Application");
        assert_eq!(file.string(GROUP, "Name").unwrap().as_str(), "Agent Queue");
        assert_eq!(file.string(GROUP, "Icon").unwrap().as_str(), APP_ID);
        assert!(file.boolean(GROUP, "X-GNOME-Autostart-enabled").unwrap());
        // The session answers no startup notification, and a login item is no menu entry.
        assert!(file.string(GROUP, "StartupNotify").is_err());
        assert!(file.string(GROUP, "Categories").is_err());
        item.set(false).unwrap();
        assert_eq!(item.read().status, Status::NotRegistered);
        // Removing what is not there is not a failure.
        item.set(false).unwrap();
    }

    #[test]
    fn the_name_comment_and_icon_are_the_packaged_desktop_files() {
        let packaged = glib::KeyFile::new();
        packaged
            .load_from_data(PACKAGED, glib::KeyFileFlags::NONE)
            .unwrap();
        let scratch = Scratch::new("packaged");
        let (item, _) = scratch.item(&[]);
        item.set(true).unwrap();
        let written = glib::KeyFile::new();
        written
            .load_from_data(&entry_text(&item), glib::KeyFileFlags::NONE)
            .unwrap();
        for key in ["Name", "Comment", "Icon", "Type", "Terminal"] {
            assert_eq!(
                written.string(GROUP, key).unwrap(),
                packaged.string(GROUP, key).unwrap(),
                "{key}"
            );
        }
    }

    #[test]
    fn the_entry_is_private_and_its_directory_is_created_private() {
        let scratch = Scratch::new("modes");
        let (item, _) = scratch.item(&[]);
        item.set(true).unwrap();
        let entry = item.entry().unwrap();
        assert_eq!(fs::metadata(&entry).unwrap().mode() & 0o777, 0o600);
        assert_eq!(
            fs::metadata(entry.parent().unwrap()).unwrap().mode() & 0o777,
            0o700
        );
        // No temporary file is left beside it.
        let names: Vec<_> = fs::read_dir(entry.parent().unwrap())
            .unwrap()
            .map(|e| e.unwrap().file_name().to_string_lossy().into_owned())
            .collect();
        assert_eq!(names, [format!("{APP_ID}.desktop")]);
    }

    #[test]
    fn a_failed_write_leaves_the_old_entry_and_no_temporary_file() {
        let scratch = Scratch::new("atomic");
        let (item, _) = scratch.item(&[]);
        item.set(true).unwrap();
        // The target is a directory, so the rename fails after the temporary file was written.
        let target = item.entry().unwrap();
        fs::remove_file(&target).unwrap();
        fs::create_dir(&target).unwrap();
        assert!(item.set(true).is_err());
        let leftovers: Vec<_> = fs::read_dir(target.parent().unwrap())
            .unwrap()
            .map(|e| e.unwrap().file_name().to_string_lossy().into_owned())
            .filter(|name| name.ends_with(".tmp"))
            .collect();
        assert!(leftovers.is_empty(), "{leftovers:?}");
    }

    #[test]
    fn a_link_at_the_entrys_place_is_replaced_never_written_through() {
        let scratch = Scratch::new("link");
        let (item, _) = scratch.item(&[]);
        let elsewhere = scratch.0.join("dotfiles/io.went.AgentQueue.desktop");
        fs::create_dir_all(elsewhere.parent().unwrap()).unwrap();
        fs::write(&elsewhere, "[Desktop Entry]\nHidden=true\n").unwrap();
        fs::create_dir_all(item.entry().unwrap().parent().unwrap()).unwrap();
        symlink(&elsewhere, item.entry().unwrap()).unwrap();
        assert_eq!(item.read().status, Status::TurnedOff);
        item.set(true).unwrap();
        assert_eq!(item.read().status, Status::Enabled);
        assert_eq!(
            fs::read_to_string(&elsewhere).unwrap(),
            "[Desktop Entry]\nHidden=true\n"
        );
        assert!(
            !fs::symlink_metadata(item.entry().unwrap())
                .unwrap()
                .is_symlink()
        );
        // Removing a link removes the link.
        fs::remove_file(item.entry().unwrap()).unwrap();
        symlink(&elsewhere, item.entry().unwrap()).unwrap();
        item.set(false).unwrap();
        assert!(elsewhere.exists());
        assert_eq!(item.read().status, Status::NotRegistered);
    }

    fn write_entry(item: &LoginItem, body: &str) {
        let entry = item.entry().unwrap();
        fs::create_dir_all(entry.parent().unwrap()).unwrap();
        fs::write(entry, format!("[Desktop Entry]\nType=Application\n{body}")).unwrap();
    }

    #[test]
    fn what_another_tool_wrote_is_read_as_it_is() {
        let scratch = Scratch::new("read");
        let (item, exe) = scratch.item(&["KDE"]);
        let exec = format!("Exec={} --background\n", exe.display());
        for (body, expected) in [
            (exec.clone(), Status::Enabled),
            (format!("{exec}Hidden=true\n"), Status::TurnedOff),
            (format!("{exec}Hidden=false\n"), Status::Enabled),
            (
                format!("{exec}X-GNOME-Autostart-enabled=false\n"),
                Status::TurnedOff,
            ),
            (format!("{exec}OnlyShowIn=GNOME;\n"), Status::TurnedOff),
            (format!("{exec}OnlyShowIn=GNOME;KDE;\n"), Status::Enabled),
            (format!("{exec}NotShowIn=KDE;\n"), Status::TurnedOff),
            (format!("{exec}NotShowIn=GNOME;\n"), Status::Enabled),
            (
                "Exec=/nonexistent/agent-queue\n".into(),
                Status::Broken("/nonexistent/agent-queue".into()),
            ),
            (
                "Exec=agent-queue-not-on-the-path --background\n".into(),
                Status::Broken("agent-queue-not-on-the-path".into()),
            ),
            ("Name=No exec\n".into(), Status::Broken(String::new())),
        ] {
            write_entry(&item, &body);
            assert_eq!(item.read().status, expected, "{body}");
        }
        // A file that is not a key file is said so, not guessed at.
        fs::write(item.entry().unwrap(), "this is not a desktop file\n").unwrap();
        assert!(matches!(item.read().status, Status::Unreadable(_)));
        // The switch turns an entry another tool changed back into ours.
        item.set(true).unwrap();
        assert_eq!(item.read().status, Status::Enabled);
    }

    #[test]
    fn only_the_installed_executable_can_write_an_entry() {
        let scratch = Scratch::new("installed");
        let directory = scratch.0.join("config/autostart");
        let item = |exe: Option<&str>, installed: &[&str]| {
            LoginItem::files(
                directory.clone(),
                exe.map(PathBuf::from),
                installed.iter().map(PathBuf::from).collect(),
                vec![],
            )
        };
        let name = env!("CARGO_PKG_NAME");
        assert!(
            item(Some(&format!("/usr/bin/{name}")), &["/usr/bin"])
                .read()
                .can_enable
        );
        // A build directory, another file name and an unknown executable are none of them an install.
        assert!(
            !item(Some(&format!("/src/target/debug/{name}")), &["/usr/bin"])
                .read()
                .can_enable
        );
        assert!(
            !item(Some("/usr/bin/other"), &["/usr/bin"])
                .read()
                .can_enable
        );
        assert!(!item(None, &["/usr/bin"]).read().can_enable);
        let refused = item(Some(&format!("/src/target/debug/{name}")), &["/usr/bin"]);
        assert_eq!(refused.set(true).unwrap_err(), NOT_INSTALLED);
        assert!(!directory.exists(), "a refused write creates nothing");
        // The switch can still remove an entry a copy that is not installed finds.
        let state = refused.read();
        assert!(!state.can_change());
        write_entry(&refused, "Exec=/usr/bin/agent-queue --background\n");
        assert!(refused.read().can_change());
        refused.set(false).unwrap();
        assert_eq!(refused.read().status, Status::NotRegistered);
    }

    #[test]
    fn an_exec_path_with_reserved_characters_is_quoted_and_survives_the_key_file() {
        assert_eq!(exec_quote("/usr/bin/agent-queue"), "/usr/bin/agent-queue");
        assert_eq!(
            exec_quote("/opt/My App/agent-queue"),
            "\"/opt/My App/agent-queue\""
        );
        assert_eq!(
            exec_quote("/opt/100%/agent-queue"),
            "/opt/100%%/agent-queue"
        );
        assert_eq!(
            exec_quote("/opt/a\"b$c`d\\e"),
            "\"/opt/a\\\"b\\$c\\`d\\\\e\""
        );
        // Written through a key file and read back through the shell parser, the path is the same one.
        for path in [
            "/opt/My App/agent-queue",
            "/opt/a\"b$c`d\\e/agent-queue",
            "/opt/it's/x",
        ] {
            let text = render(Path::new(path)).unwrap();
            let file = glib::KeyFile::new();
            file.load_from_data(&text, glib::KeyFileFlags::NONE)
                .unwrap();
            let exec = file.string(GROUP, "Exec").unwrap();
            let argv = glib::shell_parse_argv(exec.as_str()).unwrap();
            assert_eq!(argv[0].to_string_lossy(), path, "{exec}");
            assert_eq!(argv[1].to_string_lossy(), BACKGROUND);
        }
    }

    #[test]
    fn a_replaced_package_is_still_the_installed_executable() {
        // `running_executable` is what readlink of /proc/self/exe gives, which is this test binary: no suffix to strip.
        assert!(
            !running_executable()
                .unwrap()
                .to_string_lossy()
                .ends_with(" (deleted)")
        );
        let stripped = "/usr/bin/agent-queue (deleted)"
            .strip_suffix(" (deleted)")
            .unwrap();
        assert_eq!(stripped, "/usr/bin/agent-queue");
    }

    #[test]
    fn a_login_launch_starts_silent_and_every_later_activation_shows_the_window() {
        let login = Activations::new(true);
        assert!(
            [
                login.shows_window(),
                login.shows_window(),
                login.shows_window()
            ] == [false, true, true]
        );
        let ordinary = Activations::new(false);
        assert!(ordinary.shows_window() && ordinary.shows_window());
    }

    #[test]
    fn a_recorded_item_never_touches_files() {
        let item = LoginItem::recorded(State {
            status: Status::NotRegistered,
            can_enable: true,
        });
        assert!(item.entry().is_none());
        item.set(true).unwrap();
        assert_eq!(item.read().status, Status::Enabled);
        item.set(false).unwrap();
        assert_eq!(item.read().status, Status::NotRegistered);
        let blocked = LoginItem::recorded(State {
            status: Status::NotRegistered,
            can_enable: false,
        });
        assert!(blocked.set(true).is_err());
    }
}
