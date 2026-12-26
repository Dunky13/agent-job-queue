//! Settings > General: whether the app opens at login (the Mac's `GeneralSettings`, `native/Settings/QueueSettings.swift`). One
//! switch in a Login group, the state of the autostart entry in words under it, and the Mac's caption about why it matters.
//! The entry is what `autostart.rs` reads and writes; this page shows it as it is and never remembers a choice of its own.

use crate::autostart::{State, Status};
use crate::model::Tone;
use crate::pages::Page;
use crate::system::{Notice, caption};
use crate::words;
use adw::prelude::*;
use std::cell::Cell;
use std::rc::Rc;

/// The Mac's words, as `ui-copy.json` has them under `loginPage`.
pub mod copy {
    pub const TITLE: &str = "Login";
    pub const SWITCH: &str = "Open Agent Queue at login";
    pub const ENABLED: &str = "Agent Queue opens when you log in.";
    pub const NOT_REGISTERED: &str =
        "Agent Queue does not open at login. Setup and updates leave it off.";
    pub const NOT_FOUND: &str = crate::autostart::NOT_INSTALLED;
    pub const READING: &str = "Reading the login item…";
    pub const CAPTION: &str = "Agent Queue starts its queue, resource scheduler and phone access while it runs, so jobs wait until it opens.";
    pub const CHANGE_FAILED: &str = "Could not change the login item. {}";

    /// What only a Linux desktop can say: the entry is a file other tools edit (not in the Mac's source).
    pub const TURNED_OFF: &str = "Agent Queue does not open at login: another tool turned its login entry off. Turning the switch on writes it again.";
    pub const BROKEN: &str = "The login entry for Agent Queue starts {}, which cannot be found. Turn the switch off and on to write it again.";
    pub const NO_PROGRAM: &str = "The login entry for Agent Queue names no program to start. Turn the switch off and on to write it again.";
    pub const UNREADABLE: &str = "Could not read the login item. {}";
}

/// The state of the login item in plain words (the Mac's `loginWords`), or that it is still being read.
pub fn state_words(state: Option<&State>) -> String {
    let Some(state) = state else {
        return copy::READING.to_string();
    };
    match &state.status {
        Status::Enabled => copy::ENABLED.into(),
        // A copy that cannot write an entry says so before it says what is wrong with one: nothing here can mend it, and the
        // sentences that say "turn the switch on" would be a promise it cannot keep.
        Status::NotRegistered | Status::TurnedOff | Status::Broken(_) if !state.can_enable => {
            copy::NOT_FOUND.into()
        }
        Status::NotRegistered => copy::NOT_REGISTERED.into(),
        Status::TurnedOff => copy::TURNED_OFF.into(),
        Status::Broken(program) if program.is_empty() => copy::NO_PROGRAM.into(),
        Status::Broken(program) => words::fill(copy::BROKEN, std::slice::from_ref(program)),
        Status::Unreadable(why) => words::fill(copy::UNREADABLE, std::slice::from_ref(why)),
    }
}

/// What the page shows.
pub struct View<'a> {
    pub state: Option<&'a State>,
    pub error: Option<&'a str>,
    /// Counts the failed changes: each is announced.
    pub error_event: u64,
}

pub struct General {
    pub page: adw::PreferencesPage,
    row: adw::SwitchRow,
    error: Notice,
    error_group: adw::PreferencesGroup,
    /// The switch set by the window, not by the person.
    syncing: Cell<bool>,
}

impl General {
    /// `ask` is told what the person switched to.
    pub fn new(ask: Rc<dyn Fn(bool)>) -> Rc<Self> {
        let page = adw::PreferencesPage::new();
        page.set_description(Page::General.subtitle());
        let group = adw::PreferencesGroup::builder().title(copy::TITLE).build();
        let row = adw::SwitchRow::builder()
            .title(copy::SWITCH)
            .subtitle(copy::READING)
            .sensitive(false)
            .build();
        // The state is a sentence, not a line: it wraps instead of being cut.
        row.set_subtitle_lines(0);
        let note = caption();
        note.set_label(copy::CAPTION);
        group.add(&row);
        group.add(&note);
        row.update_relation(&[gtk::accessible::Relation::DescribedBy(&[note
            .upcast_ref::<gtk::Accessible>(
        )])]);
        let error_group = adw::PreferencesGroup::new();
        let error = Notice::new(Tone::Caution, None);
        error_group.add(&error.root);
        error_group.set_visible(false);
        page.add(&group);
        page.add(&error_group);
        let general = Rc::new(Self {
            page,
            row,
            error,
            error_group,
            syncing: Cell::new(false),
        });
        let weak = Rc::downgrade(&general);
        general.row.connect_active_notify(move |row| {
            if weak.upgrade().is_some_and(|g| !g.syncing.get()) {
                ask(row.is_active());
            }
        });
        general
    }

    pub fn update(&self, view: &View) {
        self.syncing.set(true);
        self.row.set_active(view.state.is_some_and(State::is_on));
        self.syncing.set(false);
        // Off while the entry is unknown or cannot be written. It stays on during a change, so the switch keeps focus; a
        // second change is refused until the first ends (`Shell::set_login`).
        self.row
            .set_sensitive(view.state.is_some_and(State::can_change));
        self.row.set_subtitle(&state_words(view.state));
        self.error_group.set_visible(view.error.is_some());
        self.error
            .report(view.error, Some(self.row.upcast_ref()), view.error_event);
    }

    /// The sentences announced to assistive technology so far, and the Notice's label, for the tests.
    #[doc(hidden)]
    pub fn announced(&self) -> Vec<String> {
        self.error.announced()
    }

    #[doc(hidden)]
    pub fn error_label(&self) -> &gtk::Label {
        &self.error.text
    }

    /// The switch, for the tests.
    #[doc(hidden)]
    pub fn switch(&self) -> &adw::SwitchRow {
        &self.row
    }

    /// The labels the page shows, in order, for the tests: hidden ones are left out.
    #[doc(hidden)]
    pub fn shown_text(&self) -> Vec<String> {
        fn visit(widget: &gtk::Widget, out: &mut Vec<String>) {
            if !widget.is_visible() {
                return;
            }
            if let Some(label) = widget.downcast_ref::<gtk::Label>() {
                if !label.label().is_empty() {
                    out.push(label.label().to_string());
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
