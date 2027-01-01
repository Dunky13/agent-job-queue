//! Settings > About and updates: the Mac's `QueueUpdatesSettings` (`native/Updates/AgentUpdates.swift`) without Sparkle's installer.
//! The page shows the running version and build and, when Go says a newer build exists, says so and tells the person to update
//! through the package manager (ADR 0016). The app never downloads or installs anything.
//!
//! Go decides (ADR 0014): `agent-heavy update-check --json` reads the signed Sparkle feed the Mac reads, verifies its signature
//! with the Mac's public key and compares build numbers. The shell asks, shows the answer and decides only *when* to ask: when
//! the page opens (the installed side, no network), when **Check for Updates…** is pressed, and, if the person has allowed it,
//! once a day. A scheduled check that finds a new build sends one notification for it, and never sends another for that build.

use crate::client::ClientError;
use crate::model::Tone;
use crate::pages::Page;
use crate::style;
use crate::system::{Notice, caption};
use adw::prelude::*;
use std::cell::{Cell, RefCell};
use std::path::PathBuf;
use std::rc::Rc;

/// The Mac's words are as `ui-copy.json` has them under `aboutPage`; the rest are this platform's own and wait for the owner's
/// review (the handoff lists them).
pub mod copy {
    pub const ABOUT: &str = "About";
    pub const VERSION: &str = "Version";
    pub const UNKNOWN_VERSION: &str = "Unknown version";
    pub const UNTRACKED_BUILD: &str = "{} · untracked build";
    /// The third part is the Mac's marker for a build that was never published (`UNTRACKED_SUFFIX`), or empty.
    pub const BUILD: &str = "{} · build {}{}";
    /// The Mac marks a build its metadata cannot confirm as published (`" (untracked)"`).
    pub const UNTRACKED_SUFFIX: &str = " (untracked)";
    pub const NO_PUBLISHED_BUILD: &str = "This installation has no published build number.";
    pub const UPDATES: &str = "Updates";
    pub const UNTRACKED_REASON: &str =
        "This is an untracked build. Only published builds check for updates.";
    pub const RELEASES: &str = "Open the releases page";
    pub const CHECK: &str = "Check for Updates…";
    pub const AVAILABLE_TITLE: &str = "Agent Queue {} is available";

    /// Linux only: Sparkle's own dialogs say these on the Mac, and its installer has no counterpart here.
    pub const NOTIFICATION_BODY: &str = "Update it with your package manager.";
    pub const AVAILABLE_LINE: &str =
        "Agent Queue {} is available. Update it with your package manager.";
    pub const UP_TO_DATE: &str = "Agent Queue is up to date.";
    pub const CHECKING: &str = "Checking for updates…";
    pub const READING: &str = "Reading the version…";
    pub const FAILED: &str = "Could not check for updates. {}";
    pub const AUTOMATIC: &str = "Check for updates automatically";
    pub const AUTOMATIC_NOTE: &str = "Once a day, Agent Queue reads its signed update feed from dunky13.github.io and tells you when a newer build exists. The request shows your internet address and this build's number, and carries no identifier, profile or queue data. Nothing is downloaded or installed.";
    pub const SAVE_FAILED: &str = "Could not save this choice. {}";
    pub const UNEXPECTED: &str =
        "The update check returned an answer this app does not understand.";
}

/// Where the Mac's untracked-build line sends the person, and the only other address the page opens: the release page Go names.
pub const RELEASES_PAGE: &str = "https://github.com/Dunky13/agent-job-queue/releases";

/// The Mac's automatic checks run once a day (Sparkle's default interval).
pub const INTERVAL_SECONDS: u64 = 86_400;

#[derive(Debug, Clone, Copy, PartialEq, Eq, serde::Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Kind {
    /// This build's own version and number only: nothing was fetched.
    Unchecked,
    /// A build with no number compares nothing and fetches nothing.
    Untracked,
    Current,
    Available,
}

/// The newest build the signed feed names.
#[derive(Debug, Clone, PartialEq, Eq, serde::Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Latest {
    pub version: String,
    pub build: u32,
    pub release_url: String,
}

/// Go's answer to `update-check --json`.
#[derive(Debug, Clone, PartialEq, Eq, serde::Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Report {
    pub schema_version: u32,
    pub state: Kind,
    pub version: Option<String>,
    pub build: Option<u32>,
    pub latest: Option<Latest>,
}

impl Report {
    /// Whether this is the feed's answer rather than only the installed side.
    pub fn is_answer(&self) -> bool {
        matches!(self.state, Kind::Current | Kind::Available)
    }
}

fn plain(text: &str, limit: usize) -> bool {
    !text.is_empty() && text.chars().count() <= limit && text.chars().all(|c| !c.is_control())
}

/// Parses Go's answer strictly: a field out of place, a state that does not fit its fields, or a link that does not lead to the
/// project's releases is not an answer.
pub fn parse(bytes: &[u8]) -> Result<Report, ClientError> {
    let report: Report =
        serde_json::from_slice(bytes).map_err(|e| ClientError::Contract(e.to_string()))?;
    let latest_fits = report.latest.as_ref().is_none_or(|l| {
        plain(&l.version, 80)
            && l.build > 0
            && l.release_url.starts_with(&format!("{RELEASES_PAGE}/tag/"))
            && plain(&l.release_url, 200)
    });
    let fits = latest_fits
        && report.schema_version == 1
        && report.version.as_deref().is_none_or(|v| plain(v, 80))
        && match (report.state, report.build, report.latest.as_ref()) {
            // A build with no number, or a pull-request or local build, which has a number but was never published.
            (Kind::Untracked, build, None) => build.is_none_or(|b| b > 0),
            (Kind::Unchecked, Some(b), None) => b > 0,
            (Kind::Current, Some(b), Some(l)) => b > 0 && l.build <= b,
            (Kind::Available, Some(b), Some(l)) => b > 0 && l.build > b,
            _ => false,
        };
    if fits {
        Ok(report)
    } else {
        Err(ClientError::Failed(copy::UNEXPECTED.into()))
    }
}

/// "0.1.0 · build 6", "0.1.0 · build 6 (untracked)", "0.1.0 · untracked build" or "Unknown version · build 6": the Mac's
/// `displayVersion`. `published` is false for a build Go says is untracked.
pub fn display(version: Option<&str>, build: Option<u32>, published: bool) -> String {
    let label = version.unwrap_or(copy::UNKNOWN_VERSION).to_string();
    match build {
        Some(build) => {
            let mark = if published {
                ""
            } else {
                copy::UNTRACKED_SUFFIX
            };
            crate::words::fill(copy::BUILD, &[label, build.to_string(), mark.to_string()])
        }
        None => crate::words::fill(copy::UNTRACKED_BUILD, &[label]),
    }
}

/// What the person has chosen, and what the app remembers so it does not ask or tell twice.
#[derive(Debug, Clone, Default, PartialEq, Eq, serde::Serialize, serde::Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase", default)]
pub struct Preference {
    /// Automatic checks are off until the person allows them, as Sparkle asks once on the Mac.
    pub automatic: bool,
    /// Unix seconds of the last attempt, so a restart does not check again within the day.
    pub last_checked: u64,
    /// The newest build a notification was sent for.
    pub notified_build: u32,
}

/// The tray's line for a newer build, in the About page's words; nothing unless the last check found one.
pub fn available_title(checked: Option<&Report>) -> Option<String> {
    let latest = checked
        .filter(|report| report.state == Kind::Available)
        .and_then(|report| report.latest.as_ref())?;
    Some(crate::words::fill(
        copy::AVAILABLE_TITLE,
        &[display(Some(&latest.version), Some(latest.build), true)],
    ))
}

/// Whether a scheduled check is due. A clock set back makes it due, so an attempt time in the future cannot stop checks.
pub fn due(preference: &Preference, now: u64) -> bool {
    preference.automatic
        && (preference.last_checked > now || now - preference.last_checked >= INTERVAL_SECONDS)
}

/// What a scheduled check's answer does to the notification.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Outcome {
    Nothing,
    Send(NotificationText),
    /// The update no longer applies (the build is current): take back a notification still showing.
    Withdraw,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct NotificationText {
    pub title: String,
    pub body: String,
}

/// The one notification per new build: a build already told about never sends another, however often it is found.
pub fn after_scheduled_check(report: &Report, preference: &mut Preference) -> Outcome {
    match (report.state, report.latest.as_ref()) {
        (Kind::Available, Some(latest)) if latest.build > preference.notified_build => {
            preference.notified_build = latest.build;
            Outcome::Send(NotificationText {
                title: crate::words::fill(
                    copy::AVAILABLE_TITLE,
                    &[display(Some(&latest.version), Some(latest.build), true)],
                ),
                body: copy::NOTIFICATION_BODY.to_string(),
            })
        }
        (Kind::Current, _) => Outcome::Withdraw,
        _ => Outcome::Nothing,
    }
}

/// The one update notification's id: a second send replaces it, and a current build takes it back.
pub const NOTIFICATION_ID: &str = "update-available";

/// The notification for a new build. A click opens About and updates, as the Mac's opens the update.
pub fn alert(text: NotificationText) -> crate::notify::Alert {
    crate::notify::Alert {
        id: NOTIFICATION_ID.into(),
        notice: crate::notify::Notice {
            title: text.title,
            body: text.body,
        },
        priority: gtk::gio::NotificationPriority::Normal,
        opens: crate::notify::Opens::Page(Page::Updates),
    }
}

/// A button press that finds the build current takes back a notification still showing, whatever the switch says now. It never
/// sends one: the person is looking at the answer.
pub fn after_button_check(report: &Report) -> Option<Outcome> {
    (report.state == Kind::Current).then_some(Outcome::Withdraw)
}

/// The preference file: `$XDG_STATE_HOME/agent-queue/updates.json` (a record of what this app did, not a setting another tool
/// edits). A store with no path keeps nothing, as a capture or a test with no home does.
#[derive(Debug, Clone, Default)]
pub struct Store {
    path: Option<PathBuf>,
}

impl Store {
    pub fn none() -> Self {
        Self { path: None }
    }

    pub fn at(path: PathBuf) -> Self {
        Self { path: Some(path) }
    }

    pub fn for_this_user() -> Self {
        Self::at(app_state_directory().join("updates.json"))
    }

    /// Fail closed: a missing, unreadable, oversize or unrecognised file is the default, which checks nothing.
    pub fn load(&self) -> Preference {
        self.path
            .as_ref()
            .and_then(|path| read_bounded(path, STATE_FILE_LIMIT))
            .and_then(|bytes| serde_json::from_slice(&bytes).ok())
            .unwrap_or_default()
    }

    /// Written the way the login entry is (`autostart::write_atomically`): a private temporary file that cannot be a link, synced,
    /// renamed over the old one, and the directory synced.
    pub fn save(&self, preference: &Preference) -> Result<(), String> {
        let Some(path) = &self.path else {
            return Ok(());
        };
        let body = serde_json::to_vec(preference).map_err(|e| e.to_string())?;
        let directory = path.parent().ok_or("the state file has no directory")?;
        crate::autostart::write_atomically(directory, path, &body).map_err(|e| e.to_string())
    }
}

/// The preference file is a few dozen bytes; more than this is not ours.
const STATE_FILE_LIMIT: u64 = 4096;

/// The app's own state folder.
pub fn app_state_directory() -> PathBuf {
    state_home(std::env::var_os("XDG_STATE_HOME"), &gtk::glib::home_dir()).join("agent-queue")
}

pub(crate) fn read_bounded(path: &std::path::Path, limit: u64) -> Option<Vec<u8>> {
    use std::io::Read;
    let mut bytes = Vec::new();
    std::fs::File::open(path)
        .ok()?
        .take(limit + 1)
        .read_to_end(&mut bytes)
        .ok()?;
    (bytes.len() as u64 <= limit).then_some(bytes)
}

/// `$XDG_STATE_HOME`, or `~/.local/state`. As the specification says and Go's `paths` does (`xdgDirectory`), a value that is not an
/// absolute, clean path is invalid and ignored: GLib would use a relative one.
pub fn state_home(variable: Option<std::ffi::OsString>, home: &std::path::Path) -> PathBuf {
    use std::path::Component;
    match variable.map(PathBuf::from) {
        Some(dir)
            if dir.is_absolute()
                // `PathBuf` equality compares components, which ignore a trailing slash; the text must match as Go's `Clean` does.
                && dir.components().collect::<PathBuf>().as_os_str() == dir.as_os_str()
                && !dir
                    .components()
                    .any(|c| matches!(c, Component::ParentDir | Component::CurDir)) =>
        {
            dir
        }
        _ => home.join(".local/state"),
    }
}

/// Seconds since the epoch, for the preference.
pub fn now() -> u64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map_or(0, |d| d.as_secs())
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub enum Busy {
    #[default]
    No,
    /// The installed side, as the page opens.
    Reading,
    /// A check on the feed.
    Checking,
}

/// Everything the page shows, kept by the window (the Mac's `QueueUpdateStore`).
#[derive(Debug, Default)]
pub struct State {
    /// What Go said of this build, with nothing fetched.
    pub installed: Option<Report>,
    /// The last answer from the feed in this run.
    pub checked: Option<Report>,
    pub busy: Busy,
    pub error: Option<String>,
    pub error_event: u64,
    /// Counts the answers from the feed: each one's sentence is announced once.
    pub answer_event: u64,
    pub preference: Preference,
}

pub struct View<'a> {
    pub installed: Option<&'a Report>,
    pub checked: Option<&'a Report>,
    pub busy: Busy,
    pub error: Option<&'a str>,
    pub error_event: u64,
    pub answer_event: u64,
    pub automatic: bool,
}

impl State {
    pub fn view(&self) -> View<'_> {
        View {
            installed: self.installed.as_ref(),
            // A check made before a package upgrade says nothing of the build installed now.
            checked: self.checked.as_ref().filter(|checked| {
                self.installed
                    .as_ref()
                    .is_none_or(|installed| installed.build == checked.build)
            }),
            busy: self.busy,
            error: self.error.as_deref(),
            error_event: self.error_event,
            answer_event: self.answer_event,
            automatic: self.preference.automatic,
        }
    }

    /// A reading of the installed side; an answer from the feed (a recording of one, in a capture) is kept as the check too.
    pub fn apply_read(&mut self, report: Report) {
        if report.is_answer() {
            self.checked = Some(report.clone());
            self.answer_event += 1;
        }
        self.installed = Some(report);
        self.error = None;
    }
}

/// What the page asks of the window.
pub struct Hooks {
    pub check: Rc<dyn Fn()>,
    pub automatic: Rc<dyn Fn(bool)>,
    pub open: Rc<dyn Fn(String)>,
}

pub struct Updates {
    pub page: adw::PreferencesPage,
    version: adw::ActionRow,
    untracked_note: gtk::Label,
    progress: gtk::Box,
    progress_label: gtk::Label,
    available: Notice,
    up_to_date: Notice,
    reason: gtk::Label,
    releases: gtk::Button,
    check: gtk::Button,
    automatic: adw::SwitchRow,
    error_group: adw::PreferencesGroup,
    error: Notice,
    /// The release page the link opens now, and the switch set by the window rather than the person.
    target: RefCell<String>,
    syncing: Cell<bool>,
}

impl Updates {
    pub fn new(hooks: Hooks) -> Rc<Self> {
        let page = adw::PreferencesPage::new();
        page.set_description(Page::Updates.subtitle());

        let about = adw::PreferencesGroup::builder().title(copy::ABOUT).build();
        let version = adw::ActionRow::builder()
            .title(copy::VERSION)
            .subtitle(copy::READING)
            .subtitle_selectable(true)
            .build();
        version.set_subtitle_lines(0);
        let untracked_note = caption();
        untracked_note.set_label(copy::NO_PUBLISHED_BUILD);
        untracked_note.set_visible(false);
        about.add(&version);
        about.add(&untracked_note);

        let updates = adw::PreferencesGroup::builder()
            .title(copy::UPDATES)
            .build();
        let spinner_label = gtk::Label::builder()
            .label(copy::CHECKING)
            .xalign(0.0)
            .css_classes(["caption", style::tone_class(Tone::Neutral).as_str()])
            .build();
        let progress = gtk::Box::builder().spacing(8).visible(false).build();
        progress.append(&gtk::Spinner::builder().spinning(true).build());
        progress.append(&spinner_label);
        // A newer build is good news told once and politely; a failure is told at once.
        let available =
            Notice::with_icon("software-update-available-symbolic", Tone::Caution, None)
                .announcing(gtk::AccessibleAnnouncementPriority::Medium);
        let up_to_date = Notice::with_icon("emblem-ok-symbolic", Tone::Positive, None)
            .announcing(gtk::AccessibleAnnouncementPriority::Medium);
        let reason = gtk::Label::builder()
            .xalign(0.0)
            .wrap(true)
            .css_classes([style::tone_class(Tone::Neutral).as_str()])
            .visible(false)
            .build();
        let releases = gtk::Button::builder()
            .label(copy::RELEASES)
            .css_classes(["link", "aq-link"])
            .halign(gtk::Align::Start)
            .visible(false)
            .build();
        if let Some(child) = releases
            .child()
            .and_then(|c| c.downcast::<gtk::Label>().ok())
        {
            child.set_xalign(0.0);
        }
        let check = gtk::Button::builder()
            .label(copy::CHECK)
            .css_classes(["suggested-action"])
            .halign(gtk::Align::Start)
            .build();
        let automatic = adw::SwitchRow::builder()
            .title(copy::AUTOMATIC)
            .subtitle(copy::AUTOMATIC_NOTE)
            .build();
        automatic.set_subtitle_lines(0);
        updates.add(&available.root);
        updates.add(&up_to_date.root);
        updates.add(&reason);
        updates.add(&progress);
        updates.add(&releases);
        updates.add(&check);
        // A row sits in its group's list, ahead of any other widget, so the choice has a group of its own, after the check.
        let choice = adw::PreferencesGroup::new();
        choice.add(&automatic);

        let error_group = adw::PreferencesGroup::new();
        let error = Notice::new(Tone::Caution, None);
        error_group.add(&error.root);
        error_group.set_visible(false);
        page.add(&about);
        page.add(&updates);
        page.add(&choice);
        page.add(&error_group);

        let this = Rc::new(Self {
            page,
            version,
            untracked_note,
            progress,
            progress_label: spinner_label,
            available,
            up_to_date,
            reason,
            releases,
            check,
            automatic,
            error_group,
            error,
            target: RefCell::new(RELEASES_PAGE.to_string()),
            syncing: Cell::new(false),
        });
        let ask = hooks.check;
        this.check.connect_clicked(move |_| ask());
        let (weak, open) = (Rc::downgrade(&this), hooks.open);
        this.releases.connect_clicked(move |_| {
            if let Some(page) = weak.upgrade() {
                open(page.target.borrow().clone());
            }
        });
        let (weak, change) = (Rc::downgrade(&this), hooks.automatic);
        this.automatic.connect_active_notify(move |row| {
            if weak.upgrade().is_some_and(|p| !p.syncing.get()) {
                change(row.is_active());
            }
        });
        this
    }

    pub fn update(&self, view: &View) {
        // The version comes from the newest reading: the feed's answer also carries this build's own version and number.
        let known = view.checked.or(view.installed);
        let text = match known {
            Some(report) => display(
                report.version.as_deref(),
                report.build,
                report.state != Kind::Untracked,
            ),
            None => copy::READING.to_string(),
        };
        self.version.set_subtitle(&text);
        let untracked = known.is_some_and(|r| r.state == Kind::Untracked);
        self.untracked_note.set_visible(untracked);

        let working = view.busy != Busy::No;
        self.progress.set_visible(working);
        self.progress_label
            .set_label(if view.busy == Busy::Checking {
                copy::CHECKING
            } else {
                copy::READING
            });
        self.reason.set_label(copy::UNTRACKED_REASON);
        self.reason.set_visible(untracked);
        let answer = view.checked.filter(|r| !untracked && r.is_answer());
        let latest = answer.and_then(|r| r.latest.as_ref());
        let available = answer.filter(|r| r.state == Kind::Available).and(latest);
        let line = available.map(|latest| {
            crate::words::fill(
                copy::AVAILABLE_LINE,
                &[display(Some(&latest.version), Some(latest.build), true)],
            )
        });
        self.available
            .report(line.as_deref(), None, view.answer_event);
        let current = answer.filter(|r| r.state == Kind::Current);
        self.up_to_date
            .report(current.map(|_| copy::UP_TO_DATE), None, view.answer_event);
        // The release page Go names for the new build, or, for an untracked build, the Mac's general releases page.
        *self.target.borrow_mut() = available
            .map(|latest| latest.release_url.clone())
            .unwrap_or_else(|| RELEASES_PAGE.to_string());
        self.releases.set_visible(untracked || available.is_some());
        // Only a published build checks, and one check at a time.
        self.check
            .set_sensitive(!working && known.is_some_and(|r| r.state != Kind::Untracked));
        self.syncing.set(true);
        self.automatic.set_active(view.automatic);
        self.syncing.set(false);
        self.automatic.set_sensitive(!untracked && known.is_some());
        let message = view.error.map(str::to_string);
        self.error_group.set_visible(message.is_some());
        self.error
            .report(message.as_deref(), None, view.error_event);
    }

    /// The labels the page shows, in order, hidden ones left out, for the tests.
    #[doc(hidden)]
    pub fn shown_text(&self) -> Vec<String> {
        fn visit(widget: &gtk::Widget, out: &mut Vec<String>) {
            if !widget.is_visible() {
                return;
            }
            if let Some(label) = widget.downcast_ref::<gtk::Label>()
                && !label.label().is_empty()
            {
                out.push(label.label().to_string());
            }
            let mut child = widget.first_child();
            while let Some(c) = child {
                visit(&c, out);
                child = c.next_sibling();
            }
        }
        let mut out = Vec::new();
        visit(self.page.upcast_ref(), &mut out);
        out
    }

    /// Every sentence announced to assistive technology, in order, for the tests.
    #[doc(hidden)]
    pub fn announced(&self) -> Vec<String> {
        [&self.available, &self.up_to_date, &self.error]
            .iter()
            .flat_map(|n| n.announced())
            .collect()
    }

    #[doc(hidden)]
    pub fn check_button(&self) -> &gtk::Button {
        &self.check
    }

    #[doc(hidden)]
    pub fn releases_button(&self) -> &gtk::Button {
        &self.releases
    }

    #[doc(hidden)]
    pub fn automatic_row(&self) -> &adw::SwitchRow {
        &self.automatic
    }

    #[doc(hidden)]
    pub fn version_row(&self) -> &adw::ActionRow {
        &self.version
    }

    #[doc(hidden)]
    pub fn target(&self) -> String {
        self.target.borrow().clone()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn report(state: &str, build: &str, latest: &str) -> Vec<u8> {
        format!(
            r#"{{"schemaVersion":1,"state":"{state}","version":"0.1.0","build":{build},"latest":{latest}}}"#
        )
        .into_bytes()
    }

    fn edited(bytes: Vec<u8>, from: &str, to: &str) -> Vec<u8> {
        String::from_utf8(bytes)
            .unwrap()
            .replace(from, to)
            .into_bytes()
    }

    const LATEST7: &str = r#"{"version":"0.1.0","build":7,"releaseUrl":"https://github.com/Dunky13/agent-job-queue/releases/tag/build-7-7777777"}"#;

    #[test]
    fn go_answers_are_parsed_strictly_and_must_fit_their_state() {
        assert!(parse(&report("available", "6", LATEST7)).is_ok());
        assert!(parse(&report("current", "7", LATEST7)).is_ok());
        assert!(parse(&report("current", "9", LATEST7)).is_ok());
        assert!(parse(&report("unchecked", "6", "null")).is_ok());
        assert!(
            parse(&report("untracked", "6", "null")).is_ok(),
            "an unpublished build keeps its number"
        );
        assert!(parse(&report("untracked", "0", "null")).is_err());
        assert!(parse(&report("untracked", "6", LATEST7)).is_err());
        assert!(
            parse(br#"{"schemaVersion":1,"state":"untracked","version":null,"build":null,"latest":null}"#).is_ok()
        );
        for (name, bad) in [
            ("available but not newer", report("available", "7", LATEST7)),
            ("current but older", report("current", "6", LATEST7)),
            (
                "unchecked with a feed answer",
                report("unchecked", "6", LATEST7),
            ),
            ("available with no latest", report("available", "6", "null")),
            ("no build", report("current", "null", LATEST7)),
            ("build zero", report("current", "0", LATEST7)),
            (
                "another schema",
                edited(
                    report("current", "7", LATEST7),
                    "\"schemaVersion\":1",
                    "\"schemaVersion\":2",
                ),
            ),
            (
                "a link elsewhere",
                report(
                    "available",
                    "6",
                    &LATEST7.replace("github.com/Dunky13", "example.invalid/x"),
                ),
            ),
            (
                "an unknown field",
                edited(
                    report("current", "7", LATEST7),
                    "\"state\"",
                    "\"extra\":1,\"state\"",
                ),
            ),
            ("an unknown state", report("soon", "7", LATEST7)),
            ("not json", b"up to date".to_vec()),
        ] {
            assert!(parse(&bad).is_err(), "{name} was accepted");
        }
    }

    #[test]
    fn the_version_reads_as_the_macs_display() {
        assert_eq!(display(Some("0.1.0"), Some(6), true), "0.1.0 · build 6");
        assert_eq!(
            display(Some("0.1.0"), Some(6), false),
            "0.1.0 · build 6 (untracked)",
            "a pull-request build has a number and is not published"
        );
        assert_eq!(
            display(Some("0.1.0"), None, false),
            "0.1.0 · untracked build"
        );
        assert_eq!(display(None, Some(6), true), "Unknown version · build 6");
    }

    #[test]
    fn a_check_is_due_once_a_day_and_only_when_allowed() {
        let on = |last| Preference {
            automatic: true,
            last_checked: last,
            notified_build: 0,
        };
        assert!(
            !due(&Preference::default(), 10_000_000),
            "off until allowed"
        );
        assert!(due(&on(0), INTERVAL_SECONDS), "never checked");
        assert!(!due(&on(1_000), 1_000 + INTERVAL_SECONDS - 1));
        assert!(due(&on(1_000), 1_000 + INTERVAL_SECONDS));
        assert!(
            due(&on(5_000), 4_000),
            "a clock set back does not stop checks"
        );
    }

    #[test]
    fn one_notification_per_new_build_and_a_current_one_takes_it_back() {
        let available = parse(&report("available", "6", LATEST7)).unwrap();
        let current = parse(&report("current", "7", LATEST7)).unwrap();
        let mut preference = Preference {
            automatic: true,
            ..Preference::default()
        };
        let Outcome::Send(text) = after_scheduled_check(&available, &mut preference) else {
            panic!("a new build is told");
        };
        assert_eq!(text.title, "Agent Queue 0.1.0 · build 7 is available");
        assert_eq!(text.body, "Update it with your package manager.");
        assert_eq!(preference.notified_build, 7);
        for _ in 0..3 {
            assert_eq!(
                after_scheduled_check(&available, &mut preference),
                Outcome::Nothing,
                "never again for build 7"
            );
        }
        assert_eq!(
            after_scheduled_check(&current, &mut preference),
            Outcome::Withdraw
        );
        let newer = parse(&report(
            "available",
            "7",
            &LATEST7.replace("\"build\":7", "\"build\":8"),
        ))
        .unwrap();
        assert!(
            matches!(
                after_scheduled_check(&newer, &mut preference),
                Outcome::Send(_)
            ),
            "the next build is told"
        );
        assert_eq!(preference.notified_build, 8);
    }

    #[test]
    fn the_preference_survives_a_restart_and_fails_closed() {
        let dir = std::env::temp_dir().join(format!("agent-queue-updates-{}", std::process::id()));
        let store = Store::at(dir.join("state").join("updates.json"));
        assert_eq!(
            store.load(),
            Preference::default(),
            "no file is the default: off"
        );
        let saved = Preference {
            automatic: true,
            last_checked: 42,
            notified_build: 7,
        };
        store.save(&saved).unwrap();
        assert_eq!(store.load(), saved);
        {
            use std::os::unix::fs::PermissionsExt;
            let mode =
                |p: &std::path::Path| std::fs::metadata(p).unwrap().permissions().mode() & 0o777;
            assert_eq!(mode(&dir.join("state")), 0o700);
            assert_eq!(mode(&dir.join("state").join("updates.json")), 0o600);
        }
        for bad in [
            "",
            "{",
            r#"{"automatic":"yes"}"#,
            r#"{"automatic":true,"extra":1}"#,
        ] {
            std::fs::write(dir.join("state").join("updates.json"), bad).unwrap();
            assert!(!store.load().automatic, "{bad:?} must not turn checks on");
        }
        assert!(Store::none().save(&saved).is_ok());
        assert_eq!(Store::none().load(), Preference::default());
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn a_click_on_the_notification_opens_about_and_updates() {
        let alert = alert(NotificationText {
            title: "a".into(),
            body: "b".into(),
        });
        assert_eq!(alert.opens, crate::notify::Opens::Page(Page::Updates));
        assert_eq!(alert.id, NOTIFICATION_ID);
    }

    #[test]
    fn a_button_press_takes_back_the_notification_but_never_sends_one() {
        let available = parse(&report("available", "6", LATEST7)).unwrap();
        let current = parse(&report("current", "7", LATEST7)).unwrap();
        assert_eq!(after_button_check(&available), None);
        assert_eq!(after_button_check(&current), Some(Outcome::Withdraw));
    }

    #[test]
    fn a_check_from_before_an_upgrade_does_not_describe_the_build_installed_now() {
        let mut state = State::default();
        state.apply_read(parse(&report("available", "6", LATEST7)).unwrap());
        assert!(state.view().checked.is_some());
        // The package manager upgraded to build 7 while the app ran: the next read of the installed side says so.
        state.installed = Some(parse(&report("unchecked", "7", "null")).unwrap());
        assert!(state.view().checked.is_none(), "the old check is dropped");
        assert_eq!(state.view().installed.unwrap().build, Some(7));
    }

    #[test]
    fn the_state_directory_follows_the_specification_as_gos_paths_does() {
        use std::ffi::OsString;
        let home = std::path::Path::new("/srv/queue-account");
        let state = |value: Option<&str>| state_home(value.map(OsString::from), home);
        assert_eq!(
            state(None),
            PathBuf::from("/srv/queue-account/.local/state")
        );
        assert_eq!(state(Some("/var/state")), PathBuf::from("/var/state"));
        // A relative or unclean value is invalid and ignored (Go: `filepath.IsAbs(value) && filepath.Clean(value) == value`).
        for bad in [
            "",
            "state",
            "./state",
            "/var/state/",
            "/var//state",
            "/var/./state",
            "/var/../state",
        ] {
            assert_eq!(
                state(Some(bad)),
                PathBuf::from("/srv/queue-account/.local/state"),
                "{bad:?}"
            );
        }
    }

    #[test]
    fn a_state_file_bigger_than_ours_is_not_ours_and_a_link_at_the_target_is_replaced() {
        let dir =
            std::env::temp_dir().join(format!("agent-queue-updates-edge-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join("updates.json");
        let store = Store::at(path.clone());
        // Valid, and accepted but for its size: only the bound refuses it.
        let on = format!(r#"{{"automatic":true}}{}"#, " ".repeat(5000));
        std::fs::write(&path, on).unwrap();
        assert!(!store.load().automatic);
        std::fs::write(&path, r#"{"automatic":true}"#).unwrap();
        assert!(store.load().automatic, "a small file is read");
        // A link planted at the target is replaced, not followed.
        let other = dir.join("other");
        std::fs::write(&other, "mine").unwrap();
        std::fs::remove_file(&path).unwrap();
        std::os::unix::fs::symlink(&other, &path).unwrap();
        store
            .save(&Preference {
                automatic: true,
                ..Preference::default()
            })
            .unwrap();
        assert_eq!(std::fs::read_to_string(&other).unwrap(), "mine");
        assert!(
            !std::fs::symlink_metadata(&path)
                .unwrap()
                .file_type()
                .is_symlink()
        );
        assert!(store.load().automatic);
        let _ = std::fs::remove_dir_all(&dir);
    }
}
