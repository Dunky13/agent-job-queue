//! Report a Problem and the crash prompt (`native/Reporting/` on the Mac). Nothing is sent by the app: it opens GitHub's
//! issue form with the fields filled in, and can copy the details.
//!
//! When the app panics on its main thread, which ends it, the hook writes two private files in the app's state folder:
//! `crash.log`, the message and backtrace for the person, and `crash.json`, the only thing a report is made from. It holds
//! allowed fields only: the version and build, the place in this crate's code and the names of this crate's functions,
//! never the message. The free text is never read back. A GTK abort or another crash outside Rust writes nothing.

use serde::{Deserialize, Serialize};
use std::backtrace::Backtrace;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};

/// The form's address; the fields are the ids of `.github/ISSUE_TEMPLATE/problem.yml`.
pub const ISSUES_URL: &str = "https://github.com/Dunky13/agent-job-queue/issues/new";
/// The link stays shorter than this: browsers and launchers cut longer ones.
pub const MAXIMUM_URL: usize = 2_000;

/// The prompt's words are the Mac's, with "computer" for "Mac".
pub mod copy {
    pub const MENU: &str = "Report a Problem…";
    pub const TITLE: &str = "Agent Queue quit unexpectedly. Report it?";
    pub const EXPLANATION: &str = "This summary was redacted on your computer. Report… replaces the clipboard with the full redacted report, to paste into the GitHub issue form that opens. You review the form before posting. Nothing is sent automatically.";
    pub const REPORT: &str = "Report…";
    pub const NOT_NOW: &str = "Not Now";
    pub const SUMMARY: &str = "Crash summary";
    pub const NOT_COPIED: &str = "The report could not be copied";
    pub const NOT_COPIED_BODY: &str =
        "The clipboard still holds what it held. The form opens with the summary only.";
    pub const OPEN_FORM: &str = "Open the Form";
    pub const NOT_OPENED: &str = "The issue form could not be opened";
    pub const NOT_OPENED_BODY: &str = "{}. No browser opened the form; its address is below.";
    pub const ADDRESS: &str = "Address of the issue form";
    pub const CLOSE: &str = "Close";
    pub const WHAT_HAPPENED: &str = "Agent Queue quit unexpectedly.\n\nThe full redacted crash report is on my clipboard. Pasted below:\n\n";
    pub const WHAT_HAPPENED_NOT_COPIED: &str = "Agent Queue quit unexpectedly.";
}

/// A crash older than this is not offered, as the Mac's first scan.
const OFFER_SECONDS: u64 = 7 * 24 * 3600;
/// `crash.json` is a few kilobytes at most; more than this is not ours.
const ENTRY_LIMIT: u64 = 16 * 1024;
const LOG_LIMIT: usize = 256 * 1024;
const FRAMES: usize = 12;
const SYMBOL_LIMIT: usize = 200;

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Crash {
    /// Seconds since the epoch.
    pub at: u64,
    pub version: String,
    pub build: u32,
    /// "src/ui.rs:10:5", only for a place in this crate.
    #[serde(default)]
    pub location: Option<String>,
    /// This crate's functions, innermost first.
    pub functions: Vec<String>,
}

/// The app's version, which a release build passes in; a development build has none.
pub fn version() -> &'static str {
    option_env!("AGENT_QUEUE_VERSION").unwrap_or("unknown")
}

fn now() -> u64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map_or(0, |elapsed| elapsed.as_secs())
}

/// A place in this crate: the compiler names this crate's files relative to it, and everything else in full.
fn own_location(file: &str, line: u32, column: u32) -> Option<String> {
    let location = format!("{file}:{line}:{column}");
    allowed_location(&location).then_some(location)
}

fn allowed_location(text: &str) -> bool {
    text.starts_with("src/")
        && !text.contains("..")
        && text
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b"/_.:".contains(&b))
}

/// A function of this crate by name: the characters Rust's names are made of, and no path of a file.
fn allowed_function(text: &str) -> bool {
    (text.starts_with("agent_queue::") || text.starts_with("<agent_queue::"))
        && text.len() <= SYMBOL_LIMIT
        && text
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b"_:<>{}()[]#&'*;,.+=- ".contains(&b))
        && !text.contains("..")
        && spaced_as_rust(text)
}

/// A space or a comma stands only inside brackets, and a space only beside a separator or a keyword, so an entry altered
/// by another program cannot carry a sentence.
fn spaced_as_rust(text: &str) -> bool {
    let mut depth = 0_i32;
    let mut previous = ' ';
    for c in text.chars() {
        match c {
            '<' | '(' | '[' => depth += 1,
            '>' if previous == '-' => {}
            '>' | ')' | ']' => depth -= 1,
            ' ' | ',' if depth <= 0 => return false,
            _ => {}
        }
        previous = c;
    }
    let words: Vec<&str> = text.split(' ').collect();
    words.windows(2).all(|pair| {
        pair[0].ends_with([',', ';'])
            || pair.iter().any(|w| ["as", "->", "+", "="].contains(w))
            || ["mut", "dyn", "impl", "const"]
                .iter()
                .any(|keyword| pair[0].ends_with(keyword))
    })
}

/// This crate's frames of a backtrace as std prints it ("  4: agent_queue::ui::Shell::new"), without the hook's own.
pub fn functions_of(backtrace: &str) -> Vec<String> {
    backtrace
        .lines()
        .filter_map(|line| {
            let (number, symbol) = line.trim_start().split_once(": ")?;
            number.parse::<u32>().ok()?;
            // A legacy symbol ends in a hash that differs between builds.
            let symbol = match symbol.rsplit_once("::h") {
                Some((name, hash))
                    if hash.len() == 16 && hash.bytes().all(|b| b.is_ascii_hexdigit()) =>
                {
                    name
                }
                _ => symbol,
            };
            // Every backtrace of the main thread ends in `main`: it tells one crash from no other.
            (allowed_function(symbol)
                && symbol != "agent_queue::main"
                && !symbol.starts_with("agent_queue::report::"))
            .then(|| symbol.to_string())
        })
        .take(FRAMES)
        .collect()
}

/// `crash.json` and `crash.log`. A store with no folder keeps nothing, as a capture or a test does.
#[derive(Debug, Clone, Default)]
pub struct Store {
    directory: Option<PathBuf>,
}

impl Store {
    pub fn none() -> Self {
        Self::default()
    }

    pub fn at(directory: PathBuf) -> Self {
        Self {
            directory: Some(directory),
        }
    }

    pub fn for_this_user() -> Self {
        let state =
            crate::updates::state_home(std::env::var_os("XDG_STATE_HOME"), &gtk::glib::home_dir());
        Self::at(state.join("agent-queue"))
    }

    fn write(directory: &Path, name: &str, data: &[u8]) -> std::io::Result<()> {
        crate::autostart::write_atomically(directory, &directory.join(name), data)
    }

    pub fn save(&self, crash: &Crash) -> std::io::Result<()> {
        let Some(directory) = &self.directory else {
            return Ok(());
        };
        Self::write(directory, "crash.json", &serde_json::to_vec(crash)?)
    }

    /// The crash on offer. It stays until `settle`: the person declined it, or the form was opened.
    pub fn pending(&self) -> Option<Crash> {
        self.pending_unless(&RECORDED)
    }

    /// A process that recorded the panic itself has not quit (glib catches one in a task): it offers nothing.
    fn pending_unless(&self, recorded: &AtomicBool) -> Option<Crash> {
        if recorded.load(Ordering::SeqCst) {
            return None;
        }
        self.pending_at(now())
    }

    fn has_entry(&self) -> bool {
        self.directory
            .as_ref()
            .is_some_and(|directory| directory.join("crash.json").exists())
    }

    /// Ends the offer.
    pub fn settle(&self) {
        let Some(directory) = &self.directory else {
            return;
        };
        if let Err(error) = std::fs::remove_file(directory.join("crash.json"))
            && error.kind() != std::io::ErrorKind::NotFound
        {
            eprintln!("agent-queue: the crash could not be removed: {error}");
        }
    }

    /// Reads only a regular file of this user's, never through a link and never waiting on a pipe. An entry that is too
    /// large, altered or old is removed.
    fn pending_at(&self, now: u64) -> Option<Crash> {
        use std::io::Read;
        use std::os::unix::fs::{MetadataExt, OpenOptionsExt};
        let file = std::fs::OpenOptions::new()
            .read(true)
            .custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK)
            .open(self.directory.as_ref()?.join("crash.json"))
            .ok()?;
        let metadata = file.metadata().ok()?;
        // SAFETY: geteuid only reads the process's own user id.
        if !metadata.is_file() || metadata.uid() != unsafe { libc::geteuid() } {
            return None;
        }
        let mut bytes = Vec::new();
        file.take(ENTRY_LIMIT + 1).read_to_end(&mut bytes).ok()?;
        let crash = serde_json::from_slice::<Crash>(&bytes)
            .ok()
            .filter(|crash| {
                bytes.len() as u64 <= ENTRY_LIMIT
                    && crash.version.len() <= 32
                    && crash
                        .version
                        .bytes()
                        .all(|b| b.is_ascii_alphanumeric() || b".+-".contains(&b))
                    && crash.location.as_deref().is_none_or(allowed_location)
                    && crash.functions.len() <= FRAMES
                    && crash.functions.iter().all(|f| allowed_function(f))
                    && now.saturating_sub(crash.at) <= OFFER_SECONDS
            });
        if crash.is_none() {
            self.settle();
        }
        crash
    }
}

/// Records a panic: the entry from allowed fields, and the message with the backtrace as local text beside it.
pub fn record(
    store: &Store,
    place: Option<(&str, u32, u32)>,
    message: &str,
    backtrace: &str,
) -> std::io::Result<()> {
    let Some(directory) = &store.directory else {
        return Ok(());
    };
    store.save(&Crash {
        at: now(),
        version: version().to_string(),
        build: crate::buildinfo::embedded(),
        location: place.and_then(|(file, line, column)| own_location(file, line, column)),
        functions: functions_of(backtrace),
    })?;
    let mut text = format!("{message}\n\n{backtrace}");
    let mut end = text.len().min(LOG_LIMIT);
    while !text.is_char_boundary(end) {
        end -= 1;
    }
    text.truncate(end);
    Store::write(directory, "crash.log", text.as_bytes())
}

/// Whether this process has recorded a panic.
static RECORDED: AtomicBool = AtomicBool::new(false);

/// Only a panic on the main thread is a crash, as the app survives one on another thread; and the first is kept while its
/// entry exists: what follows it, such as the panic of a closure that cannot unwind through GTK, says less.
fn first_crash(thread: Option<&str>, recorded: &AtomicBool, store: &Store) -> bool {
    thread == Some("main") && (!recorded.swap(true, Ordering::SeqCst) || !store.has_entry())
}

/// Adds the record to the panic hook, after the hook that prints.
pub fn install(store: Store) {
    let previous = std::panic::take_hook();
    std::panic::set_hook(Box::new(move |info| {
        previous(info);
        if !first_crash(std::thread::current().name(), &RECORDED, &store) {
            return;
        }
        let place = info
            .location()
            .map(|at| (at.file(), at.line(), at.column()));
        let backtrace = Backtrace::force_capture().to_string();
        if let Err(error) = record(&store, place, &info.to_string(), &backtrace) {
            // Not `eprintln!`, which panics when standard error cannot be written.
            let _ = writeln!(
                std::io::stderr(),
                "agent-queue: the crash could not be recorded: {error}"
            );
        }
    }));
}

/// What a report says about this computer: nothing that names it or its owner.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Computer {
    pub system: String,
    pub hardware: String,
}

/// Printable and on one line; what is longer than `limit` is cut, and shows it.
fn clean(text: &str, limit: usize) -> String {
    let mut kept: String = text.trim().chars().filter(|c| !c.is_control()).collect();
    if kept.chars().count() > limit {
        kept = kept.chars().take(limit - 1).collect();
        kept.push('…');
    }
    kept
}

impl Computer {
    /// The distribution's name from `os-release`, and the machine's maker and model from the firmware.
    pub fn this() -> Self {
        let read = |path: &str| std::fs::read_to_string(path).unwrap_or_default();
        let release = ["/etc/os-release", "/usr/lib/os-release"]
            .map(read)
            .into_iter()
            .find(|text| !text.is_empty())
            .unwrap_or_default();
        Self::of(
            &release,
            &read("/sys/class/dmi/id/sys_vendor"),
            &read("/sys/class/dmi/id/product_name"),
        )
    }

    pub fn of(release: &str, vendor: &str, product: &str) -> Self {
        let system = release
            .lines()
            .find_map(|line| line.strip_prefix("PRETTY_NAME="))
            .map(|name| clean(name.trim_matches(['"', '\'']), 60))
            .filter(|name| !name.is_empty())
            .unwrap_or_else(|| "Linux".to_string());
        let model = format!("{} {}", clean(vendor, 60), clean(product, 60));
        let model = model.trim();
        let architecture = std::env::consts::ARCH;
        let hardware = if model.is_empty() {
            architecture.to_string()
        } else {
            format!("{model} ({architecture})")
        };
        Self { system, hardware }
    }
}

fn app(version: &str, build: u32) -> String {
    format!("{version} (build {build})")
}

impl Crash {
    /// The same for everyone with this crash, to search the issues by: the place in the app's code, which every build
    /// has, and the innermost of its functions, which optimizing can leave out.
    pub fn signature(&self) -> String {
        let at = self
            .location
            .as_deref()
            .and_then(|location| location.rsplit_once(':'))
            .map(|(line, _column)| line);
        let mut signature = match at {
            Some(at) => format!("panic at {at}"),
            None => "panic".to_string(),
        };
        match self.functions.first() {
            Some(function) => {
                signature.push_str(" > ");
                signature.push_str(function);
            }
            None if at.is_none() => signature.push_str(" outside the app's code"),
            None => {}
        }
        signature.truncate(160);
        signature
    }

    pub fn summary(&self, computer: &Computer) -> String {
        let mut lines = vec![
            format!("Agent Queue {}", app(&self.version, self.build)),
            computer.system.clone(),
            format!("Hardware: {}", computer.hardware),
            format!(
                "Panic at {}",
                self.location
                    .as_deref()
                    .unwrap_or("a place outside the app's code")
            ),
        ];
        lines.extend(self.functions.iter().cloned());
        lines.join("\n")
    }

    /// What goes on the clipboard: fenced, so GitHub shows `<` and `>` as they are.
    pub fn report(&self, computer: &Computer) -> String {
        format!("```text\n{}\n```\n", self.summary(computer))
    }

    /// The form with this crash. `copied` is whether the report is on the clipboard.
    pub fn url(&self, computer: &Computer, copied: bool) -> String {
        let signature = self.signature();
        // The signature is a field GitHub reads as Markdown: in code, `<...>` in a name is not taken for a tag.
        link(
            &format!("Crash: {signature}"),
            &[
                (
                    "what_happened",
                    if copied {
                        copy::WHAT_HAPPENED
                    } else {
                        copy::WHAT_HAPPENED_NOT_COPIED
                    },
                ),
                ("app_version", &app(&self.version, self.build)),
                ("signature", &format!("`{signature}`")),
                ("macos", &computer.system),
                ("hardware", &computer.hardware),
            ],
            &self.summary(computer),
        )
    }
}

/// The form for a problem the person describes.
pub fn problem_url(computer: &Computer) -> String {
    link(
        "Problem: ",
        &[
            ("app_version", &app(version(), crate::buildinfo::embedded())),
            ("macos", &computer.system),
            ("hardware", &computer.hardware),
        ],
        "",
    )
}

fn encode(text: &str) -> String {
    text.bytes()
        .map(|b| {
            if b.is_ascii_alphanumeric() || b"-._~".contains(&b) {
                char::from(b).to_string()
            } else {
                format!("%{b:02X}")
            }
        })
        .collect()
}

/// The link, with the summary cut to what fits under `MAXIMUM_URL`. Names outside the Latin script take many bytes
/// each: then the last fields go too.
fn link(title: &str, fields: &[(&str, &str)], summary: &str) -> String {
    let title: String = title.chars().take(80).collect();
    let mut fields = fields.to_vec();
    let base = loop {
        let mut base = format!("{ISSUES_URL}?template=problem.yml&title={}", encode(&title));
        for (name, value) in &fields {
            base.push_str(&format!("&{name}={}", encode(value)));
        }
        if base.len() < MAXIMUM_URL || fields.pop().is_none() {
            break base;
        }
    };
    if summary.is_empty() {
        return base;
    }
    let mut kept = summary.chars().count();
    loop {
        let text: String = summary.chars().take(kept).collect();
        let cut = if kept < summary.chars().count() {
            "\n[truncated]"
        } else {
            ""
        };
        let url = format!("{base}&summary={}", encode(&format!("{text}{cut}")));
        if url.len() < MAXIMUM_URL {
            return url;
        }
        if kept == 0 {
            return base;
        }
        kept = kept.saturating_sub(((url.len() - MAXIMUM_URL) / 9).max(1));
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const PLANTED: [&str; 6] = [
        "jdoe",
        "jdoe-laptop",
        "secret",
        "/srv/jdoe/secret",
        "ghp_0123456789abcdef",
        "cargo/registry",
    ];

    struct Scratch(PathBuf);

    impl Scratch {
        fn new(name: &str) -> Self {
            Self(
                std::env::temp_dir()
                    .join(format!("agent-queue-report-{name}-{}", std::process::id())),
            )
        }
    }

    impl Drop for Scratch {
        fn drop(&mut self) {
            let _ = std::fs::remove_dir_all(&self.0);
        }
    }

    fn backtrace() -> String {
        "   0: agent_queue::report::install::{{closure}}\n\
         \x20  1: core::panicking::panic_fmt\n\
         \x20            at /srv/jdoe/cargo/registry/src/x.rs:1:1\n\
         \x20  2: <agent_queue::tray::AgentTray as ksni::Tray>::menu::h0123456789abcdef\n\
         \x20            at /srv/jdoe/secret/linux/src/tray.rs:5:9\n\
         \x20  3: agent_queue::ui::Shell::new::{{closure}}\n\
         \x20  4: agent_queue::ghp_0123456789abcdef@jdoe-laptop\n\
         \x20  5: /srv/jdoe/secret/agent_queue::x\n"
            .to_string()
    }

    fn computer() -> Computer {
        Computer::of(
            "NAME=x\nPRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\n",
            "Maker\n",
            "Model 1\n",
        )
    }

    #[test]
    fn nothing_of_the_message_or_a_path_reaches_the_entry_the_link_or_the_report() {
        use std::os::unix::fs::PermissionsExt;
        let scratch = Scratch::new("planted");
        let store = Store::at(scratch.0.clone());
        let message = PLANTED.join(" ");
        record(&store, Some(("src/tray.rs", 5, 9)), &message, &backtrace()).expect("recorded");
        let mode = |name: &str| {
            std::fs::metadata(scratch.0.join(name))
                .expect(name)
                .permissions()
                .mode()
                & 0o777
        };
        assert_eq!((mode("crash.json"), mode("crash.log")), (0o600, 0o600));
        assert_eq!(
            std::fs::metadata(&scratch.0).unwrap().permissions().mode() & 0o777,
            0o700
        );
        // The local text has the message, for the person; the entry and what is made from it have none of it.
        let log = std::fs::read_to_string(scratch.0.join("crash.log")).unwrap();
        assert!(log.contains(&message));
        let entry = std::fs::read_to_string(scratch.0.join("crash.json")).unwrap();
        let crash = store.pending().expect("a crash to offer");
        assert_eq!(crash.location.as_deref(), Some("src/tray.rs:5:9"));
        assert_eq!(
            crash.functions,
            [
                "<agent_queue::tray::AgentTray as ksni::Tray>::menu",
                "agent_queue::ui::Shell::new::{{closure}}",
            ]
        );
        for text in [
            entry,
            crash.report(&computer()),
            crash.url(&computer(), true),
        ] {
            for planted in PLANTED {
                assert!(!text.contains(planted), "{planted} in {text}");
                assert!(!text.contains(&encode(planted)), "{planted} in {text}");
            }
        }
        assert_eq!(store.pending(), Some(crash), "on offer until settled");
        store.settle();
        assert_eq!(store.pending(), None);
    }

    #[test]
    fn a_place_outside_the_crate_is_not_named() {
        assert_eq!(
            own_location("/srv/jdoe/cargo/registry/src/a.rs", 1, 2),
            None
        );
        assert_eq!(own_location("library/core/src/panicking.rs", 1, 2), None);
        assert_eq!(
            own_location("src/ui.rs", 1, 2).as_deref(),
            Some("src/ui.rs:1:2")
        );
    }

    #[test]
    fn an_old_or_altered_entry_is_dropped() {
        let scratch = Scratch::new("old");
        let store = Store::at(scratch.0.clone());
        let crash = Crash {
            at: 1_000,
            version: "0.1.0".into(),
            build: 7,
            location: None,
            functions: vec![],
        };
        store.save(&crash).unwrap();
        assert_eq!(store.pending_at(1_000 + OFFER_SECONDS), Some(crash.clone()));
        store.save(&crash).unwrap();
        assert_eq!(store.pending_at(1_001 + OFFER_SECONDS), None);
        for altered in [
            Crash {
                functions: vec!["agent_queue::x /srv/jdoe".into()],
                ..crash.clone()
            },
            Crash {
                location: Some("/srv/jdoe/a.rs:1:1".into()),
                ..crash.clone()
            },
        ] {
            store.save(&altered).unwrap();
            assert_eq!(store.pending_at(1_000), None, "{altered:?}");
        }
        assert_eq!(store.pending_at(1_000), None);
    }

    #[test]
    fn the_link_stays_under_the_limit_and_names_keep_their_angle_brackets() {
        let long = "<agent_queue::a::B<C> as agent_queue::D<E>>::f::{{closure}}".to_string();
        let crash = Crash {
            at: 0,
            version: "0.1.0".into(),
            build: 7,
            location: Some("src/ui.rs:1:1".into()),
            functions: vec![long.clone(); FRAMES],
        };
        let wide = Computer::of(
            &format!("PRETTY_NAME={}", "漢".repeat(200)),
            &"漢".repeat(200),
            &"漢".repeat(200),
        );
        let url = crash.url(&wide, true);
        assert!(url.len() < MAXIMUM_URL, "{}", url.len());
        assert!(url.contains("%5Btruncated%5D"));
        assert!(url.contains(&format!(
            "&signature={}",
            encode("`panic at src/ui.rs:1 > <")
        )));
        let report = crash.report(&wide);
        assert!(report.starts_with("```text\n") && report.ends_with("\n```\n"));
        assert!(report.contains(&long));
    }

    #[test]
    fn crashes_at_two_places_have_two_signatures() {
        let backtrace = "   0: fakeglib::trampoline\n   1: agent_queue::main\n";
        assert!(functions_of(backtrace).is_empty());
        let at = |location: &str| Crash {
            at: 0,
            version: "0.1.0".into(),
            build: 7,
            location: Some(location.into()),
            functions: functions_of(backtrace),
        };
        assert_eq!(at("src/ui.rs:10:5").signature(), "panic at src/ui.rs:10");
        assert_ne!(
            at("src/ui.rs:10:5").signature(),
            at("src/ui.rs:1042:12").signature()
        );
    }

    #[test]
    fn the_first_panic_of_the_main_thread_is_kept_while_its_entry_is() {
        let scratch = Scratch::new("first");
        let store = Store::at(scratch.0.clone());
        let recorded = AtomicBool::new(false);
        assert!(!first_crash(Some("worker"), &recorded, &store));
        assert!(!first_crash(None, &recorded, &store));
        assert!(first_crash(Some("main"), &recorded, &store));
        record(&store, None, "m", "").unwrap();
        assert!(!first_crash(Some("main"), &recorded, &store));

        // The process that recorded it has not quit, so only a later one offers it.
        assert_eq!(store.pending_unless(&recorded), None);
        assert!(store.pending_unless(&AtomicBool::new(false)).is_some());

        store.settle();
        assert!(first_crash(Some("main"), &recorded, &store));
    }

    #[test]
    fn a_link_or_a_pipe_in_place_of_the_entry_is_not_read() {
        let scratch = Scratch::new("pipe");
        let store = Store::at(scratch.0.clone());
        let path = scratch.0.join("crash.json");
        std::fs::create_dir_all(&scratch.0).unwrap();
        let made = std::process::Command::new("mkfifo").arg(&path).status();
        assert!(made.unwrap().success());
        assert_eq!(store.pending(), None);
        std::fs::remove_file(&path).unwrap();
        record(&store, None, "m", "").unwrap();
        let real = scratch.0.join("real.json");
        std::fs::rename(&path, &real).unwrap();
        std::os::unix::fs::symlink(&real, &path).unwrap();
        assert_eq!(store.pending(), None);
    }

    #[test]
    fn names_keep_their_spaces_and_sentences_do_not_pass() {
        for name in [
            "<agent_queue::a::B<C, D> as agent_queue::E>::f",
            "<agent_queue::a::B<&mut dyn Fn(u8) -> u8 + Send>>::f",
        ] {
            assert!(allowed_function(name), "{name}");
        }
        for text in [
            "agent_queue:: my secret words",
            "<agent_queue::x my secret words>",
            "agent_queue::x, y",
        ] {
            assert!(!allowed_function(text), "{text}");
        }
    }

    #[test]
    fn a_long_hardware_name_is_whole_or_shows_its_cut() {
        let msi = Computer::of("", "Micro-Star International Co., Ltd.", "MS-7C02");
        assert!(
            msi.hardware
                .starts_with("Micro-Star International Co., Ltd. MS-7C02 ("),
            "{}",
            msi.hardware
        );
        let long = Computer::of("", "v", &"p".repeat(100));
        assert!(
            long.hardware
                .starts_with(&format!("v {}… (", "p".repeat(59)))
        );
    }

    #[test]
    fn a_problem_link_says_the_app_and_the_computer() {
        let url = problem_url(&computer());
        assert!(url.starts_with(&format!(
            "{ISSUES_URL}?template=problem.yml&title=Problem%3A%20&app_version="
        )));
        assert!(url.contains("&macos=Debian%20GNU%2FLinux%2013%20%28trixie%29"));
        assert!(url.contains("&hardware=Maker%20Model%201%20%28"));
    }
}
