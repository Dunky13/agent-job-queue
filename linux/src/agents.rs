//! Settings > Agents: the Mac's `AgentIntegrationSettings` (`native/Settings/AgentIntegration.swift`). One switch per coding agent
//! in a "Queue instructions" group: on adds the marked queue section to that agent's instruction file, off removes only that
//! section. A second group has the instructions to copy into a harness this app does not manage. Go decides everything that is
//! not layout (ADR 0014): which agents there are, where each one's file is, whether it is installed, what a change did and why
//! it failed. The shell asks `agent-heavy agents status|install|remove` and shows the answer; it never finds an agent or edits
//! a file.

use crate::client::ClientError;
use crate::model::Tone;
use crate::pages::Page;
use crate::style;
use crate::system::{Notice, announce, caption};
use adw::prelude::*;
use std::cell::{Cell, RefCell};
use std::rc::Rc;

/// The Mac's words, as `ui-copy.json` has them under `agentsPage`. A sentence that names the platform or the registry file is
/// worded for this platform by `account` and `other_text`.
pub mod copy {
    pub const TITLE: &str = "Queue instructions";
    /// The Mac's subtitle; `account` words it for Linux.
    pub const ACCOUNT: &str = "For this macOS account";
    pub const CHECKING: &str = "Checking instruction files…";
    pub const UPDATING: &str = "Updating…";
    pub const INSTALLED: &str = "Installed";
    pub const NOT_INSTALLED: &str = "Not installed";
    pub const PATH_UNAVAILABLE: &str = "Instruction path unavailable";
    pub const CAPTION: &str = "Turning an agent on adds a marked queue section to its instructions and backs up the file; existing instructions stay in place. Turning it off removes only that section. These are instructions, not enforcement: agents can still run commands directly. Start new sessions afterwards.";
    pub const SAVED: &str = "Instructions saved. Start a new agent session to load them.";
    pub const RETRY: &str = "{} Refresh status before retrying; some changes may have been saved.";
    pub const OTHER_TITLE: &str = "Other harness";
    /// The registry file as the Mac's text names it: Go's own path replaces it (`other_text`).
    pub const REGISTRY: &str = "~/.config/agent-heavy/runners.json";
    pub const OTHER_TEXT: &str = "Copy the queue instructions into the harness's shared instructions, or list it in ~/.config/agent-heavy/runners.json to manage it here.";
    pub const DISCLOSURE: &str = "Queue instructions";
    pub const UNEXPECTED: &str = "Agent integration returned an unexpected runner list.";

    /// Linux only: the Mac's text can be selected where this page has a button, so the words are not in the Mac's source.
    pub const COPY: &str = "Copy instructions";
    pub const COPIED: &str = "Instructions copied";
}

/// "For this Linux account": the Mac's subtitle in this platform's words (spec section 1).
pub fn account() -> String {
    copy::ACCOUNT.replace("macOS", "Linux")
}

/// The "Other harness" text with the registry file Go reads on this machine (`registry` in its answer), which the XDG
/// configuration directory moves; with no path from Go the Mac's own words stand.
pub fn other_text(registry: Option<&str>) -> String {
    match registry {
        Some(path) => copy::OTHER_TEXT.replace(copy::REGISTRY, path),
        None => copy::OTHER_TEXT.to_string(),
    }
}

/// One agent as Go reports it (`agent-heavy agents status --json`).
#[derive(Debug, Clone, PartialEq, Eq, serde::Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Runner {
    pub id: String,
    pub name: String,
    pub path: Option<String>,
    pub configured: bool,
    pub error: Option<String>,
}

/// Go's answer to `agents status`, `agents install` and `agents remove`.
#[derive(Debug, Clone, PartialEq, Eq, serde::Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Status {
    pub runners: Vec<Runner>,
    pub instruction: String,
    /// The file where the person lists another harness, as Go resolves it.
    pub registry: Option<String>,
}

/// The id Go gives the row that carries a registry error; no runner id can match it.
const REGISTRY_ERROR_ID: &str = "runners.json";

/// Ids follow the CLI's pattern (`^[a-z][a-z0-9-]{0,31}$`).
fn valid_id(id: &str) -> bool {
    let mut chars = id.chars();
    chars.next().is_some_and(|c| c.is_ascii_lowercase())
        && id.len() <= 32
        && chars.all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == '-')
}

/// Parses Go's answer strictly, and refuses what the Mac refuses: no runners, an id that is not one, a repeated id.
pub fn parse(bytes: &[u8]) -> Result<Status, ClientError> {
    let status: Status =
        serde_json::from_slice(bytes).map_err(|e| ClientError::Contract(e.to_string()))?;
    let mut seen = std::collections::HashSet::new();
    if status.runners.is_empty()
        || !status
            .runners
            .iter()
            .all(|r| r.id == REGISTRY_ERROR_ID || valid_id(&r.id))
        || !status.runners.iter().all(|r| seen.insert(r.id.as_str()))
    {
        return Err(ClientError::Failed(copy::UNEXPECTED.into()));
    }
    Ok(status)
}

/// What the page is waiting for.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub enum Busy {
    #[default]
    No,
    /// The first read of the instruction files, or a Refresh.
    Reading,
    /// An install or a remove for this runner.
    Changing,
}

/// Everything the page shows, kept by the window (the Mac's `AgentIntegrationStore`).
#[derive(Debug, Default)]
pub struct State {
    pub status: Option<Status>,
    pub busy: Busy,
    pub error: Option<String>,
    /// The runner a failed change was for, so its switch is marked.
    pub error_about: Option<String>,
    pub error_event: u64,
    pub notice: Option<String>,
    pub notice_event: u64,
    /// The change on its way as the person asked for it, shown on its switch until Go answers (the Mac's `selected`).
    pub pending: Option<(String, bool)>,
}

pub struct View<'a> {
    pub status: Option<&'a Status>,
    pub busy: Busy,
    pub error: Option<&'a str>,
    pub error_about: Option<&'a str>,
    pub error_event: u64,
    pub notice: Option<&'a str>,
    pub notice_event: u64,
    pub pending: Option<(&'a str, bool)>,
}

impl State {
    pub fn view(&self) -> View<'_> {
        View {
            status: self.status.as_ref(),
            busy: self.busy,
            error: self.error.as_deref(),
            error_about: self.error_about.as_deref(),
            error_event: self.error_event,
            notice: self.notice.as_deref(),
            notice_event: self.notice_event,
            pending: self.pending.as_ref().map(|(id, on)| (id.as_str(), *on)),
        }
    }
}

/// Told which runner the person switched and to what.
pub type Ask = Rc<dyn Fn(&str, bool)>;

/// One runner's row and what it shows.
struct RunnerRow {
    id: String,
    row: adw::SwitchRow,
    word: gtk::Label,
    warning: gtk::Image,
    /// The name and the description last given to the row's accessible, for the tests (GTK has no getter).
    spoken: RefCell<(String, String)>,
}

pub struct Agents {
    pub page: adw::PreferencesPage,
    group: adw::PreferencesGroup,
    rows: RefCell<Vec<RunnerRow>>,
    checking: gtk::Box,
    busy: gtk::Box,
    error_group: adw::PreferencesGroup,
    error: Notice,
    notice_group: adw::PreferencesGroup,
    notice: Notice,
    other: adw::PreferencesGroup,
    expander: adw::ExpanderRow,
    instruction: gtk::Label,
    copy_button: gtk::Button,
    /// What a refused change was told as, for the tests.
    told: RefCell<Vec<String>>,
    /// The switch set by the window, not by the person.
    syncing: Cell<bool>,
    ask: Ask,
}

impl Agents {
    /// `ask` is told which runner the person switched and to what; `copy` is told to put the instructions on the clipboard.
    pub fn new(ask: Ask, copy_instructions: Rc<dyn Fn(String)>) -> Rc<Self> {
        let page = adw::PreferencesPage::new();
        page.set_description(Page::Agents.subtitle());
        let group = adw::PreferencesGroup::builder()
            .title(copy::TITLE)
            .description(account())
            .build();
        // The Mac's order: the rows, "Checking instruction files…" while there is nothing to show yet, "Updating…" while Go
        // works, then the caption.
        let progress = |text: &str| {
            let label = gtk::Label::builder().label(text).xalign(0.0).build();
            label.add_css_class("caption");
            label.add_css_class(&style::tone_class(Tone::Neutral));
            let line = gtk::Box::builder().spacing(8).visible(false).build();
            line.append(&gtk::Spinner::builder().spinning(true).build());
            line.append(&label);
            line
        };
        let (checking, busy) = (progress(copy::CHECKING), progress(copy::UPDATING));
        let note = caption();
        note.set_label(copy::CAPTION);
        group.add(&checking);
        group.add(&busy);
        group.add(&note);

        let error_group = adw::PreferencesGroup::new();
        let error = Notice::new(Tone::Caution, None);
        error_group.add(&error.root);
        error_group.set_visible(false);
        let notice_group = adw::PreferencesGroup::new();
        // A saved change is good news, said once and politely; a failure is announced at once.
        let notice = Notice::with_icon("emblem-ok-symbolic", Tone::Positive, None)
            .announcing(gtk::AccessibleAnnouncementPriority::Medium);
        notice_group.add(&notice.root);
        notice_group.set_visible(false);

        let other = adw::PreferencesGroup::builder()
            .title(copy::OTHER_TITLE)
            .description(escape(&other_text(None)))
            .visible(false)
            .build();
        let expander = adw::ExpanderRow::builder().title(copy::DISCLOSURE).build();
        let instruction = gtk::Label::builder()
            .xalign(0.0)
            .wrap(true)
            .wrap_mode(gtk::pango::WrapMode::WordChar)
            .selectable(true)
            .css_classes(["caption", "monospace"])
            .margin_top(8)
            .margin_bottom(8)
            .margin_start(12)
            .margin_end(12)
            .build();
        expander.add_row(&instruction);
        let copy_button = gtk::Button::builder()
            .icon_name("edit-copy-symbolic")
            .css_classes(["flat", "circular"])
            .valign(gtk::Align::Center)
            .tooltip_text(copy::COPY)
            .build();
        copy_button.update_property(&[gtk::accessible::Property::Label(copy::COPY)]);
        let weak_instruction = instruction.clone();
        copy_button.connect_clicked(move |_| copy_instructions(weak_instruction.label().into()));
        expander.add_suffix(&copy_button);
        other.add(&expander);

        page.add(&group);
        page.add(&error_group);
        page.add(&notice_group);
        page.add(&other);
        Rc::new(Self {
            page,
            group,
            rows: RefCell::default(),
            checking,
            busy,
            error_group,
            error,
            notice_group,
            notice,
            other,
            expander,
            instruction,
            copy_button,
            told: RefCell::default(),
            syncing: Cell::new(false),
            ask,
        })
    }

    /// One switch for a runner. Its words are Go's: the name, the file's path and any reason it cannot be changed.
    fn make_row(self: &Rc<Self>, runner: &Runner) -> RunnerRow {
        // libadwaita reads a row's title and subtitle as Pango markup, and a name comes from the user's runners.json.
        let row = adw::SwitchRow::builder()
            .title(escape(&runner.name))
            .build();
        row.set_title_lines(0);
        row.set_subtitle_lines(0);
        row.set_subtitle_selectable(true);
        let word = gtk::Label::builder()
            .css_classes(["caption-heading"])
            .valign(gtk::Align::Center)
            .build();
        // A reason the switch cannot be changed gets the caution icon as well as its words.
        let warning = gtk::Image::builder()
            .icon_name("dialog-warning-symbolic")
            .css_classes([style::tone_class(Tone::Caution).as_str()])
            .accessible_role(gtk::AccessibleRole::Presentation)
            .visible(false)
            .build();
        row.add_suffix(&warning);
        row.add_suffix(&word);
        let (weak, id) = (Rc::downgrade(self), runner.id.clone());
        row.connect_active_notify(move |row| {
            if let Some(agents) = weak.upgrade().filter(|a| !a.syncing.get()) {
                (agents.ask)(&id, row.is_active());
            }
        });
        RunnerRow {
            id: runner.id.clone(),
            row,
            word,
            warning,
            spoken: RefCell::default(),
        }
    }

    pub fn update(self: &Rc<Self>, view: &View) {
        self.syncing.set(true);
        let ids_now: Vec<String> = self.rows.borrow().iter().map(|r| r.id.clone()).collect();
        let ids_new: Vec<String> = view
            .status
            .map(|s| s.runners.iter().map(|r| r.id.clone()).collect())
            .unwrap_or_default();
        // The same agents keep their widgets (a focused switch keeps focus through a refresh); a different list is rebuilt.
        if ids_now != ids_new {
            for old in self.rows.take() {
                self.group.remove(&old.row);
            }
            if let Some(status) = view.status {
                let mut rows = Vec::new();
                for runner in &status.runners {
                    let row = self.make_row(runner);
                    // Rows go before the caption and the progress line, in Go's order.
                    self.group.add(&row.row);
                    rows.push(row);
                }
                *self.rows.borrow_mut() = rows;
            }
        }
        if let Some(status) = view.status {
            for (runner, row) in status.runners.iter().zip(self.rows.borrow().iter()) {
                row.row.set_title(&escape(&runner.name));
                // The person's request is what the switch shows while Go works, as on the Mac.
                let shown = match view.pending {
                    Some((id, on)) if id == runner.id => on,
                    _ => runner.configured,
                };
                row.row.set_active(shown);
                row.word.set_label(if runner.configured {
                    copy::INSTALLED
                } else {
                    copy::NOT_INSTALLED
                });
                for class in [Tone::Positive, Tone::Neutral] {
                    row.word.remove_css_class(&style::tone_class(class));
                }
                row.word
                    .add_css_class(&style::tone_class(if runner.configured {
                        Tone::Positive
                    } else {
                        Tone::Neutral
                    }));
                row.row.set_subtitle(&subtitle(runner));
                row.warning.set_visible(runner.error.is_some());
                // A runner with a problem, and every runner while Go works, cannot be switched (the Mac disables the toggle).
                // The row itself stays at full contrast and focusable, so the reason can be read and the focus is kept; it is
                // marked disabled for assistive technology, is not activatable, and its slider is insensitive.
                let locked = runner.error.is_some() || view.busy != Busy::No;
                row.row.set_activatable(!locked);
                if let Some(toggle) = find_switch(row.row.upcast_ref()) {
                    toggle.set_sensitive(!locked);
                }
                if locked {
                    row.row
                        .update_state(&[gtk::accessible::State::Disabled(true)]);
                } else {
                    row.row.reset_state(gtk::AccessibleState::Disabled);
                }
                // The row (role switch) is named by the agent alone, and described by its state, file and reason.
                let description = describe(runner);
                row.row
                    .update_property(&[gtk::accessible::Property::Label(&runner.name)]);
                row.row
                    .update_property(&[gtk::accessible::Property::Description(&description)]);
                *row.spoken.borrow_mut() = (runner.name.clone(), description);
            }
            let other = other_text(status.registry.as_deref());
            self.other.set_description(Some(&escape(&other)));
            self.instruction.set_label(&status.instruction);
        }
        self.syncing.set(false);
        // The card is always there, with its caption, and a failed first read is told under it, as on the Mac.
        self.other.set_visible(view.status.is_some());
        self.busy.set_visible(view.busy != Busy::No);
        self.checking
            .set_visible(view.status.is_none() && view.busy != Busy::No);
        let about = view.error_about.and_then(|id| {
            self.rows
                .borrow()
                .iter()
                .find(|r| r.id == id)
                .map(|r| r.row.clone().upcast::<gtk::Widget>())
        });
        self.error_group.set_visible(view.error.is_some());
        self.error
            .report(view.error, about.as_ref(), view.error_event);
        self.notice_group.set_visible(view.notice.is_some());
        self.notice.report(view.notice, None, view.notice_event);
    }

    /// The rows' switches in Go's order, for the tests.
    #[doc(hidden)]
    pub fn switches(&self) -> Vec<(String, adw::SwitchRow)> {
        self.rows
            .borrow()
            .iter()
            .map(|r| (r.id.clone(), r.row.clone()))
            .collect()
    }

    /// The `GtkSwitch` inside a runner's row, for the tests.
    #[doc(hidden)]
    pub fn toggle_of(&self, id: &str) -> Option<gtk::Switch> {
        self.rows
            .borrow()
            .iter()
            .find(|r| r.id == id)
            .and_then(|r| find_switch(r.row.upcast_ref()))
    }

    /// A change was asked for while Go is still working on one. The switches cannot be used meanwhile, so this is only a
    /// programmatic or assistive-technology activation: the page says what it is doing instead of ignoring it.
    pub fn refuse_while_busy(&self) {
        self.told.borrow_mut().push(copy::UPDATING.to_string());
        // On the window, which GTK has made ready for assistive technology once it is mapped: the progress line that just became
        // visible may have no accessible context yet.
        if let Some(window) = self
            .page
            .root()
            .and_then(|root| root.dynamic_cast::<gtk::Widget>().ok())
        {
            announce(
                &window,
                copy::UPDATING,
                gtk::AccessibleAnnouncementPriority::Medium,
            );
        }
    }

    /// What was said of refused changes, for the tests.
    #[doc(hidden)]
    pub fn told(&self) -> Vec<String> {
        self.told.borrow().clone()
    }

    /// The accessible name and description last set on a runner's row, for the tests.
    #[doc(hidden)]
    pub fn spoken_of(&self, id: &str) -> Option<(String, String)> {
        self.rows
            .borrow()
            .iter()
            .find(|r| r.id == id)
            .map(|r| r.spoken.borrow().clone())
    }

    /// How urgently the saved sentence was announced, for the tests.
    #[doc(hidden)]
    pub fn notice_priority(&self) -> Option<gtk::AccessibleAnnouncementPriority> {
        self.notice.announced_priority()
    }

    /// The word beside a runner's switch, for the tests.
    #[doc(hidden)]
    pub fn word_of(&self, id: &str) -> Option<gtk::Label> {
        self.rows
            .borrow()
            .iter()
            .find(|r| r.id == id)
            .map(|r| r.word.clone())
    }

    #[doc(hidden)]
    pub fn copy_button(&self) -> &gtk::Button {
        &self.copy_button
    }

    #[doc(hidden)]
    pub fn expander(&self) -> &adw::ExpanderRow {
        &self.expander
    }

    #[doc(hidden)]
    pub fn instruction(&self) -> &gtk::Label {
        &self.instruction
    }

    /// The sentences announced to assistive technology so far (failures, then good news), for the tests.
    #[doc(hidden)]
    pub fn announced(&self) -> (Vec<String>, Vec<String>) {
        (self.error.announced(), self.notice.announced())
    }

    #[doc(hidden)]
    pub fn error_label(&self) -> &gtk::Label {
        &self.error.text
    }

    /// The labels the page shows, in order, hidden ones left out, for the tests.
    #[doc(hidden)]
    pub fn shown_text(&self) -> Vec<String> {
        fn visit(widget: &gtk::Widget, out: &mut Vec<String>) {
            if !widget.is_visible() {
                return;
            }
            if let Some(label) = widget.downcast_ref::<gtk::Label>() {
                // What is drawn, not the markup it was set from.
                if !label.text().is_empty() {
                    out.push(label.text().to_string());
                }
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
}

/// Text for a label that libadwaita reads as markup.
pub(crate) fn escape(text: &str) -> String {
    gtk::glib::markup_escape_text(text).into()
}

/// The switch a `AdwSwitchRow` draws (libadwaita has no accessor for it).
pub(crate) fn find_switch(widget: &gtk::Widget) -> Option<gtk::Switch> {
    if let Some(toggle) = widget.downcast_ref::<gtk::Switch>() {
        return Some(toggle.clone());
    }
    let mut child = widget.first_child();
    while let Some(c) = child {
        if let Some(found) = find_switch(&c) {
            return Some(found);
        }
        child = c.next_sibling();
    }
    None
}

/// The path in monospace and, under it, the reason Go gives that the agent cannot be changed. Everything is escaped: a path
/// can hold any character.
fn subtitle(runner: &Runner) -> String {
    let path = runner.path.as_deref().unwrap_or(copy::PATH_UNAVAILABLE);
    let mut text = format!(
        "<span font_family=\"monospace\">{}</span>",
        gtk::glib::markup_escape_text(path)
    );
    if let Some(error) = &runner.error {
        text.push('\n');
        text.push_str(&gtk::glib::markup_escape_text(error));
    }
    text
}

/// What a screen reader hears after the name: the word, the path, and the reason when there is one.
fn describe(runner: &Runner) -> String {
    let word = if runner.configured {
        copy::INSTALLED
    } else {
        copy::NOT_INSTALLED
    };
    let path = runner.path.as_deref().unwrap_or(copy::PATH_UNAVAILABLE);
    match &runner.error {
        Some(error) => format!("{word}. {path}. {error}"),
        None => format!("{word}. {path}"),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn json(runners: &str) -> String {
        format!(r#"{{"runners":{runners},"instruction":"x","registry":null}}"#)
    }

    #[test]
    fn parses_what_go_says_and_refuses_what_the_mac_refuses() {
        let row = |id: &str| {
            format!(r#"{{"id":"{id}","name":"N","path":null,"configured":false,"error":null}}"#)
        };
        assert!(parse(json(&format!("[{}]", row("codex"))).as_bytes()).is_ok());
        // The registry error row has its own reserved id.
        assert!(
            parse(json(&format!("[{},{}]", row("codex"), row("runners.json"))).as_bytes()).is_ok()
        );
        for refused in [
            "[]".to_string(),
            format!("[{}]", row("Codex")),
            format!("[{}]", row("1x")),
            format!("[{}]", row(&"a".repeat(33))),
            format!("[{},{}]", row("codex"), row("codex")),
            format!("[{}]", row("")),
        ] {
            assert!(
                parse(json(&refused).as_bytes()).is_err(),
                "accepted {refused}"
            );
        }
        // An unknown or mistyped field is a contract break, not a guess.
        assert!(parse(br#"{"runners":[],"instruction":"x","registry":null,"extra":1}"#).is_err());
        assert!(
            parse(
                json(r#"[{"id":"a","name":"N","path":null,"configured":"yes","error":null}]"#)
                    .as_bytes()
            )
            .is_err()
        );
    }

    #[test]
    fn id_pattern_is_the_clis() {
        for good in ["a", "codex", "claude-code", "a1", &"a".repeat(32)] {
            assert!(valid_id(good), "{good}");
        }
        for bad in ["", "A", "1a", "-a", "a_b", "a b", &"a".repeat(33)] {
            assert!(!valid_id(bad), "{bad}");
        }
    }

    #[test]
    fn the_registry_path_is_goss_and_the_account_is_linux() {
        assert_eq!(account(), "For this Linux account");
        assert!(other_text(None).contains("~/.config/agent-heavy/runners.json"));
        let text = other_text(Some("/srv/queue-account/.config/agent-heavy/runners.json"));
        assert!(text.contains(
            "list it in /srv/queue-account/.config/agent-heavy/runners.json to manage it here."
        ));
        assert!(!text.contains('~'));
    }

    #[test]
    fn a_row_is_the_path_in_monospace_and_the_reason() {
        let runner = Runner {
            id: "a".into(),
            name: "A".into(),
            path: Some("/x/<&>.md".into()),
            configured: false,
            error: Some("Too <big> & wide".into()),
        };
        assert_eq!(
            subtitle(&runner),
            "<span font_family=\"monospace\">/x/&lt;&amp;&gt;.md</span>\nToo &lt;big&gt; &amp; wide"
        );
        assert_eq!(
            describe(&runner),
            "Not installed. /x/<&>.md. Too <big> & wide"
        );
        let bare = Runner {
            path: None,
            error: None,
            configured: true,
            ..runner
        };
        assert_eq!(describe(&bare), "Installed. Instruction path unavailable");
    }
}
