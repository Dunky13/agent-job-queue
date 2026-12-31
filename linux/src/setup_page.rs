//! The setup page (spec section 1, "Setup window"; the Mac's `QueueBootstrapView`): what is wrong with the installation,
//! why and what to do, then Quit and Check again, or, when all is well, Done. The window is its own libadwaita window and not
//! a page of the main one, as the Mac's is, so it can show while the main window is closed.
//!
//! Go decides and this file renders (ADR 0014): the requirements, their reasons and their recoveries are Go's words
//! (`setup next --json`, see `setup.rs`); the title, the lines around them and the buttons are the Mac's. What the Mac has no
//! word for (the all-good state, the check that could not answer, the reinstall command) is Linux's own, and the handoff lists it.
//!
//! * `Presenter` is the state machine and holds no widget: when the page opens by itself, when it stays, when it leaves, and
//!   what is announced. A refusal opens the page by itself only on its second sighting in a row (the supervisor asks again at
//!   its own pace, so a holder that is only exiting clears before then) and only when the app was started to show a window; a
//!   background launch leaves the tray line and the notification as they are, and shows the page when the person opens the app.
//! * `SetupWindow` draws it.

use crate::desktop::Request;
use crate::setup::{self, Issue, Kind, Outcome, Packager, Report};
use crate::style;
use crate::system::announce;
use adw::prelude::*;
use gtk::glib;
use std::cell::{Cell, RefCell};
use std::rc::Rc;

/// The Mac's words (`QueueBootstrapView`, `QueueBootstrapModel`) and this platform's own.
pub mod copy {
    // The Mac's.
    pub const TITLE: &str = "Set up Agent Queue";
    pub const SUBTITLE: &str = "Existing jobs, history and credentials are preserved.";
    pub const CHECKING: &str = "Checking installation requirements…";
    pub const REVIEW: &str = "Review these requirements before continuing.";
    pub const WAITING: &str = "Waiting for the listed requirements to clear…";
    pub const QUIT: &str = "Quit";
    pub const CHECK_AGAIN: &str = "Check again";
    // Linux only; the handoff lists them for the owner.
    pub const READY: &str = "Agent Queue is set up.";
    pub const READY_DETAIL: &str = "The installation is sound and nothing is waiting.";
    pub const DONE: &str = "Done";
    pub const UNAVAILABLE: &str = "Setup could not check the installation.";
    pub const COPY_COMMAND: &str = "Copy command";
    pub const COPIED: &str = "Command copied";
    pub const OPEN_FAILED: &str = "Cannot open that: {}";
}

/// What the page shows.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Screen {
    /// A question the person asked is on its way.
    Checking,
    /// Nothing is in the way, and the person asked, so the page says so until Done.
    Ready,
    Needs(Report),
}

/// What the window has to do after the presenter moved.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Effect {
    Show,
    Hide,
    Render,
    Announce(String),
}

/// The headline over the requirements.
pub fn headline(report: &Report) -> &'static str {
    match report.kind {
        Kind::Waiting => copy::WAITING,
        Kind::Attention => copy::REVIEW,
        Kind::Unavailable => copy::UNAVAILABLE,
    }
}

/// What a screen reader is told when a result arrives: the headline, and how many requirements need a decision.
pub fn announcement(screen: &Screen) -> String {
    match screen {
        Screen::Checking => copy::CHECKING.to_string(),
        Screen::Ready => format!("{} {}", copy::READY, copy::READY_DETAIL),
        Screen::Needs(report) => match report.issues.len() {
            0 => format!("{} {}", headline(report), report.reason),
            1 => format!("{} 1 requirement needs your attention.", headline(report)),
            n => format!("{} {n} requirements need your attention.", headline(report)),
        },
    }
}

/// The page's state machine. It reads the supervisor's results and the person's requests, and says what to do.
pub struct Presenter {
    screen: Screen,
    visible: bool,
    /// A person opened or asked: all-good stays on screen until Done. A page that opened by itself leaves by itself.
    asked: bool,
    /// A check the person asked for has not answered yet, so its answer is announced even when it is the one already shown.
    awaiting: bool,
    /// The app was started to show a window, or a person has opened it since.
    windowed: bool,
    /// The refusal last seen and how many times in a row.
    seen: Option<Report>,
    looks: u32,
}

impl Presenter {
    pub fn new(windowed: bool) -> Self {
        Self {
            screen: Screen::Checking,
            visible: false,
            asked: false,
            awaiting: false,
            windowed,
            seen: None,
            looks: 0,
        }
    }

    pub fn screen(&self) -> &Screen {
        &self.screen
    }

    pub fn set_windowed(&mut self, windowed: bool) {
        self.windowed = windowed;
    }

    pub fn is_visible(&self) -> bool {
        self.visible
    }

    pub fn is_awaiting(&self) -> bool {
        self.awaiting
    }

    fn show(&mut self) -> Vec<Effect> {
        if self.visible {
            return vec![Effect::Render];
        }
        self.visible = true;
        vec![Effect::Show, Effect::Render]
    }

    /// `--setup`, or Check again: the page is up with "Checking…" and the answer to come is announced.
    pub fn ask(&mut self) -> Vec<Effect> {
        self.asked = true;
        self.awaiting = true;
        self.windowed = true;
        self.screen = Screen::Checking;
        self.show()
    }

    /// A person opened the app: a refusal that is still standing is shown now.
    pub fn opened_app(&mut self) -> Vec<Effect> {
        self.windowed = true;
        let Some(report) = self.seen.clone().filter(|_| !self.visible) else {
            return Vec::new();
        };
        self.asked = true;
        self.screen = Screen::Needs(report);
        let mut effects = self.show();
        effects.push(Effect::Announce(announcement(&self.screen)));
        effects
    }

    /// The supervisor's answer to a question.
    pub fn result(&mut self, outcome: Outcome) -> Vec<Effect> {
        let awaited = std::mem::take(&mut self.awaiting);
        match outcome {
            Outcome::Needs(report) => {
                let changed = self.seen.as_ref() != Some(&report);
                self.looks = if changed { 1 } else { self.looks + 1 };
                self.seen = Some(report.clone());
                self.screen = Screen::Needs(report);
                let said = Effect::Announce(announcement(&self.screen));
                if self.visible {
                    let mut effects = vec![Effect::Render];
                    if changed || awaited {
                        effects.push(said);
                    }
                    effects
                } else if self.windowed && self.looks == 2 {
                    // The same refusal twice in a row, a supervisor's pace apart: it is not a holder on its way out.
                    self.asked = false;
                    let mut effects = self.show();
                    effects.push(said);
                    effects
                } else {
                    Vec::new()
                }
            }
            Outcome::Clear => {
                self.seen = None;
                self.looks = 0;
                if !self.visible {
                    return Vec::new();
                }
                if self.asked {
                    let changed = self.screen != Screen::Ready;
                    self.screen = Screen::Ready;
                    let mut effects = vec![Effect::Render];
                    if changed || awaited {
                        effects.push(Effect::Announce(announcement(&Screen::Ready)));
                    }
                    effects
                } else {
                    self.visible = false;
                    vec![Effect::Hide]
                }
            }
        }
    }

    /// Done, over the all-good page.
    pub fn done(&mut self) -> Vec<Effect> {
        self.closed();
        vec![Effect::Hide]
    }

    /// The person closed the window: the page stays down until its result changes.
    pub fn closed(&mut self) {
        self.visible = false;
        self.asked = false;
        self.awaiting = false;
    }
}

/// What the window asks of the rest of the app.
pub struct Hooks {
    /// Quit the app (the application's own `quit` action is what the Quit button runs).
    pub desktop: Rc<dyn Fn(Request)>,
}

/// One requirement's widgets: rebuilt with every render, since the issues change as the cause clears.
struct Built {
    group: adw::PreferencesGroup,
}

pub struct SetupWindow {
    pub window: adw::Window,
    presenter: RefCell<Presenter>,
    hooks: Hooks,
    app: adw::Application,
    packager: Cell<Option<Packager>>,
    toasts: adw::ToastOverlay,
    headline: gtk::Label,
    detail: gtk::Label,
    spinner: gtk::Spinner,
    status_icon: gtk::Image,
    content: adw::PreferencesPage,
    built: RefCell<Vec<Built>>,
    /// The rows that carry a requirement's title and reason, named and described for a screen reader.
    reasons: RefCell<Vec<adw::ActionRow>>,
    quit: gtk::Button,
    check: gtk::Button,
    done: gtk::Button,
    /// What Check again does where the app does not supervise (a recording): feeds the recorded answer back.
    recording: RefCell<Option<Outcome>>,
    /// Told when Check again or `--setup` asks for a fresh answer: the supervisor's `check_setup`.
    pub on_check: RefCell<Option<Box<dyn Fn()>>>,
    /// The sentences announced, and the toasts shown, for the tests.
    announced: RefCell<Vec<String>>,
    toasted: RefCell<Vec<String>>,
    checks: Cell<u32>,
}

impl SetupWindow {
    pub fn new(
        app: &adw::Application,
        windowed: bool,
        packager: Option<Packager>,
        hooks: Hooks,
    ) -> Rc<Self> {
        let heading = gtk::Label::builder()
            .label(copy::TITLE)
            .xalign(0.0)
            .wrap(true)
            .css_classes(["title-2"])
            .accessible_role(gtk::AccessibleRole::Heading)
            .build();
        let subtitle = gtk::Label::builder()
            .label(copy::SUBTITLE)
            .xalign(0.0)
            .wrap(true)
            .css_classes(["dim-label"])
            .build();
        let status_icon = gtk::Image::builder()
            .valign(gtk::Align::Start)
            .accessible_role(gtk::AccessibleRole::Presentation)
            .build();
        let spinner = gtk::Spinner::builder()
            .valign(gtk::Align::Start)
            .visible(false)
            .accessible_role(gtk::AccessibleRole::Presentation)
            .build();
        let headline = gtk::Label::builder()
            .xalign(0.0)
            .wrap(true)
            .hexpand(true)
            .selectable(true)
            .css_classes(["heading"])
            .build();
        let detail = gtk::Label::builder()
            .xalign(0.0)
            .wrap(true)
            .selectable(true)
            .visible(false)
            .build();
        let status = gtk::Box::builder().spacing(8).build();
        status.append(&spinner);
        status.append(&status_icon);
        status.append(&headline);
        // The page is an `AdwPreferencesPage` (the idiom map's choice): it scrolls and clamps itself. The words above the
        // requirements are one group of its own.
        let content = adw::PreferencesPage::new();
        let intro = adw::PreferencesGroup::new();
        let words = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .spacing(12)
            .build();
        words.append(&heading);
        words.append(&subtitle);
        words.append(&status);
        words.append(&detail);
        intro.add(&words);
        content.add(&intro);
        let quit = gtk::Button::builder().label(copy::QUIT).build();
        let check = gtk::Button::builder()
            .label(copy::CHECK_AGAIN)
            .css_classes(["suggested-action"])
            .build();
        let done = gtk::Button::builder()
            .label(copy::DONE)
            .css_classes(["suggested-action"])
            .visible(false)
            .build();
        let bar = gtk::ActionBar::new();
        bar.pack_start(&quit);
        bar.pack_end(&done);
        bar.pack_end(&check);
        let toolbar = adw::ToolbarView::new();
        toolbar.add_top_bar(&adw::HeaderBar::new());
        toolbar.set_content(Some(&content));
        toolbar.add_bottom_bar(&bar);
        let toasts = adw::ToastOverlay::new();
        toasts.set_child(Some(&toolbar));
        let window = adw::Window::builder()
            .application(app)
            .title(copy::TITLE)
            .default_width(560)
            .default_height(520)
            .width_request(360)
            .content(&toasts)
            .build();
        style::follow_appearance(&window);
        let this = Rc::new(Self {
            window,
            presenter: RefCell::new(Presenter::new(windowed)),
            hooks,
            app: app.clone(),
            packager: Cell::new(packager),
            toasts,
            headline,
            detail,
            spinner,
            status_icon,
            content,
            built: RefCell::default(),
            reasons: RefCell::default(),
            quit,
            check,
            done,
            recording: RefCell::default(),
            on_check: RefCell::default(),
            announced: RefCell::default(),
            toasted: RefCell::default(),
            checks: Cell::new(0),
        });
        let weak = Rc::downgrade(&this);
        this.quit.connect_clicked({
            let app = app.clone();
            move |_| app.activate_action("quit", None)
        });
        this.check.connect_clicked({
            let weak = weak.clone();
            move |_| {
                if let Some(page) = weak.upgrade() {
                    page.check_again();
                }
            }
        });
        this.done.connect_clicked({
            let weak = weak.clone();
            move |_| {
                if let Some(page) = weak.upgrade() {
                    let effects = page.presenter.borrow_mut().done();
                    page.apply(effects);
                }
            }
        });
        // The close button, Escape and Alt+F4 hide the page and keep the window for the next time; the app ends only with Quit.
        this.window.connect_close_request({
            let weak = weak.clone();
            move |window| {
                if let Some(page) = weak.upgrade() {
                    page.presenter.borrow_mut().closed();
                }
                window.set_visible(false);
                glib::Propagation::Stop
            }
        });
        let escape = gtk::ShortcutController::new();
        escape.add_shortcut(gtk::Shortcut::new(
            gtk::ShortcutTrigger::parse_string("Escape"),
            Some(gtk::CallbackAction::new({
                let weak = weak.clone();
                move |_, _| {
                    if let Some(page) = weak.upgrade() {
                        page.presenter.borrow_mut().closed();
                        page.window.set_visible(false);
                    }
                    glib::Propagation::Stop
                }
            })),
        ));
        this.window.add_controller(escape);
        this.render();
        this
    }

    /// Check again: asks for a fresh answer. A press while one is on its way adds nothing.
    pub fn check_again(&self) {
        if self.presenter.borrow().is_awaiting() {
            return;
        }
        self.checks.set(self.checks.get() + 1);
        let effects = self.presenter.borrow_mut().ask();
        self.apply(effects);
        self.ask_for_an_answer();
    }

    fn ask_for_an_answer(&self) {
        if let Some(check) = self.on_check.borrow().as_ref() {
            check();
        } else {
            // Nothing supervises this window (a recording): the recorded answer is the one Go gave.
            let outcome = self.recording.borrow().clone().unwrap_or(Outcome::Clear);
            self.result(outcome);
        }
    }

    /// `--setup`: the page, with a fresh answer.
    pub fn open_asked(&self) {
        let effects = self.presenter.borrow_mut().ask();
        self.apply(effects);
        self.ask_for_an_answer();
    }

    /// A person opened the app.
    pub fn opened_app(&self) {
        let effects = self.presenter.borrow_mut().opened_app();
        self.apply(effects);
    }

    /// The supervisor's answer.
    pub fn result(&self, outcome: Outcome) {
        let effects = self.presenter.borrow_mut().result(outcome);
        self.apply(effects);
    }

    /// The package manager the reinstall words name (a test or a capture fixes it; the app reads os-release).
    pub fn set_packager(&self, packager: Option<Packager>) {
        self.packager.set(packager);
    }

    /// Whether the app was started to show a window (a login launch is not).
    pub fn set_windowed(&self, windowed: bool) {
        self.presenter.borrow_mut().set_windowed(windowed);
    }

    /// What a recorded window answers to a check.
    pub fn set_recording(&self, outcome: Outcome) {
        *self.recording.borrow_mut() = Some(outcome);
    }

    fn apply(&self, effects: Vec<Effect>) {
        for effect in effects {
            match effect {
                Effect::Show => self.window.present(),
                Effect::Hide => self.window.set_visible(false),
                Effect::Render => self.render(),
                Effect::Announce(text) => {
                    announce(
                        &self.headline,
                        &text,
                        gtk::AccessibleAnnouncementPriority::Medium,
                    );
                    self.announced.borrow_mut().push(text);
                }
            }
        }
    }

    fn render(&self) {
        let screen = self.presenter.borrow().screen().clone();
        for built in self.built.take() {
            self.content.remove(&built.group);
        }
        self.reasons.borrow_mut().clear();
        self.spinner.set_visible(matches!(screen, Screen::Checking));
        self.spinner
            .set_spinning(matches!(screen, Screen::Checking));
        let (icon, tone, text, detail) = match &screen {
            Screen::Checking => (None, None, copy::CHECKING, None),
            Screen::Ready => (
                Some("object-select-symbolic"),
                Some(crate::model::Tone::Positive),
                copy::READY,
                Some(copy::READY_DETAIL.to_string()),
            ),
            Screen::Needs(report) => (
                Some("dialog-warning-symbolic"),
                Some(match report.kind {
                    Kind::Waiting => crate::model::Tone::Neutral,
                    Kind::Attention => crate::model::Tone::Caution,
                    Kind::Unavailable => crate::model::Tone::Critical,
                }),
                headline(report),
                // The requirements say why; without any, the reason is what there is to say.
                (report.issues.is_empty() || report.kind == Kind::Unavailable)
                    .then(|| report.reason.clone()),
            ),
        };
        self.status_icon.set_visible(icon.is_some());
        if let Some(icon) = icon {
            self.status_icon.set_icon_name(Some(icon));
        }
        if let Some(tone) = tone {
            style::set_tone(&self.status_icon, tone);
        }
        self.headline.set_label(text);
        self.detail.set_visible(detail.is_some());
        self.detail.set_label(detail.as_deref().unwrap_or(""));
        if let Screen::Needs(report) = &screen {
            for issue in &report.issues {
                let group = self.requirement(issue);
                self.content.add(&group);
                self.built.borrow_mut().push(Built { group });
            }
            if report.reinstall {
                let group = self.reinstall();
                self.content.add(&group);
                self.built.borrow_mut().push(Built { group });
            }
        }
        // The primary button is the one a person needs next, and the keyboard starts on it.
        let ready = matches!(screen, Screen::Ready);
        self.done.set_visible(ready);
        self.check.set_visible(!ready);
        let primary = if ready { &self.done } else { &self.check };
        self.window.set_default_widget(Some(primary));
        primary.grab_focus();
    }

    /// One requirement as Go words it: its title, its reason, the file, its jobs and the recoveries this desktop can do.
    fn requirement(&self, issue: &Issue) -> adw::PreferencesGroup {
        let group = adw::PreferencesGroup::new();
        let reason = adw::ActionRow::builder()
            .title(format!("<b>{}</b>", crate::agents::escape(&issue.title)))
            .subtitle(crate::agents::escape(&issue.detail))
            .title_lines(0)
            .subtitle_lines(0)
            .subtitle_selectable(true)
            .build();
        // The row is named by the requirement and described by its reason, as the Permissions rows are.
        reason.update_property(&[gtk::accessible::Property::Label(&issue.title)]);
        reason.update_property(&[gtk::accessible::Property::Description(&issue.detail)]);
        self.reasons.borrow_mut().push(reason.clone());
        group.add(&reason);
        if let Some(path) = &issue.path {
            let row = adw::ActionRow::builder()
                .title(crate::agents::escape(path))
                .title_lines(0)
                .title_selectable(true)
                .css_classes(["monospace", "caption"])
                .build();
            group.add(&row);
        }
        for job in issue.jobs.iter().flatten() {
            let row = adw::ActionRow::builder()
                .title(crate::agents::escape(&format!(
                    "Job {}: {}",
                    job.id, job.label
                )))
                .subtitle(crate::agents::escape(&job.status))
                .title_lines(0)
                .build();
            group.add(&row);
        }
        for recovery in &issue.actions {
            // Only `reveal` is something this desktop does; any other recovery is Go's for a platform that has it.
            let (Some(path), "reveal") = (&issue.path, recovery.id.as_str()) else {
                continue;
            };
            let row = link_row(&recovery.title);
            let (desktop, path) = (self.hooks.desktop.clone(), path.clone());
            row.connect_activated(move |_| desktop(Request::Reveal(path.clone().into())));
            group.add(&row);
        }
        group
    }

    /// The package manager's way to repair the files Go lives in: the sentence for the one in use, and its command to copy.
    fn reinstall(&self) -> adw::PreferencesGroup {
        let (sentence, command) = setup::reinstall(self.packager.get());
        let group = adw::PreferencesGroup::new();
        let row = adw::ActionRow::builder()
            .title(crate::agents::escape(sentence))
            .title_lines(0)
            .build();
        group.add(&row);
        if let Some(command) = command {
            let shown = adw::ActionRow::builder()
                .title(crate::agents::escape(command))
                .title_lines(0)
                .title_selectable(true)
                .css_classes(["monospace"])
                .build();
            group.add(&shown);
            let copy_row = link_row(copy::COPY_COMMAND);
            let (desktop, weak) = (self.hooks.desktop.clone(), self.window.downgrade());
            let (command, toasts) = (command.to_string(), self.toasts.downgrade());
            copy_row.connect_activated(move |_| {
                desktop(Request::Copy(command.clone()));
                if let (Some(toasts), Some(_)) = (toasts.upgrade(), weak.upgrade()) {
                    toasts.add_toast(adw::Toast::new(copy::COPIED));
                }
            });
            group.add(&copy_row);
        }
        group
    }

    /// A message under the page that is not part of the answer (a recovery Linux refused).
    pub fn toast(&self, text: &str) {
        self.toasts.add_toast(adw::Toast::new(text));
        self.toasted.borrow_mut().push(text.to_string());
    }

    /// The application this page belongs to.
    pub fn application(&self) -> &adw::Application {
        &self.app
    }

    // ---- For the tests. ----

    #[doc(hidden)]
    pub fn screen(&self) -> Screen {
        self.presenter.borrow().screen().clone()
    }

    #[doc(hidden)]
    pub fn is_shown(&self) -> bool {
        self.window.is_visible()
    }

    #[doc(hidden)]
    pub fn announced(&self) -> Vec<String> {
        self.announced.borrow().clone()
    }

    #[doc(hidden)]
    pub fn checks(&self) -> u32 {
        self.checks.get()
    }

    #[doc(hidden)]
    pub fn buttons(&self) -> (gtk::Button, gtk::Button, gtk::Button) {
        (self.quit.clone(), self.check.clone(), self.done.clone())
    }

    /// Every label the page shows, in order, hidden ones left out.
    #[doc(hidden)]
    pub fn shown_text(&self) -> Vec<String> {
        fn visit(widget: &gtk::Widget, out: &mut Vec<String>) {
            if !widget.is_visible() {
                return;
            }
            if let Some(label) = widget.downcast_ref::<gtk::Label>()
                && !label.text().is_empty()
            {
                out.push(label.text().to_string());
            }
            if let Some(button) = widget.downcast_ref::<gtk::Button>()
                && let Some(text) = button.label()
            {
                out.push(text.to_string());
            }
            let mut child = widget.first_child();
            while let Some(c) = child {
                visit(&c, out);
                child = c.next_sibling();
            }
        }
        let mut out = Vec::new();
        visit(self.window.upcast_ref(), &mut out);
        out
    }

    /// The rows that open something (a recovery, Copy command), for the tests.
    #[doc(hidden)]
    pub fn link_rows(&self) -> Vec<adw::ActionRow> {
        fn visit(widget: &gtk::Widget, out: &mut Vec<adw::ActionRow>) {
            if let Some(row) = widget.downcast_ref::<adw::ActionRow>()
                && row.is_activatable()
                && row.is_visible()
            {
                out.push(row.clone());
            }
            let mut child = widget.first_child();
            while let Some(c) = child {
                visit(&c, out);
                child = c.next_sibling();
            }
        }
        let mut out = Vec::new();
        visit(self.content.upcast_ref(), &mut out);
        out
    }

    #[doc(hidden)]
    pub fn requirement_rows(&self) -> Vec<adw::ActionRow> {
        self.reasons.borrow().clone()
    }

    /// The icon beside the headline, when it is shown.
    #[doc(hidden)]
    pub fn status_icon_name(&self) -> Option<String> {
        self.status_icon
            .is_visible()
            .then(|| self.status_icon.icon_name().map(|n| n.to_string()))
            .flatten()
    }

    /// Everything that must lie inside the window: the headline, the reason and every row, and the buttons.
    #[doc(hidden)]
    pub fn edges(&self) -> Vec<(&'static str, gtk::Widget)> {
        fn rows(widget: &gtk::Widget, out: &mut Vec<(&'static str, gtk::Widget)>) {
            if widget.is::<adw::ActionRow>() && widget.is_visible() {
                out.push(("a row", widget.clone()));
            }
            let mut child = widget.first_child();
            while let Some(c) = child {
                rows(&c, out);
                child = c.next_sibling();
            }
        }
        let mut out = vec![
            ("the headline", self.headline.clone().upcast()),
            ("Quit", self.quit.clone().upcast()),
            ("Check again", self.check.clone().upcast()),
        ];
        rows(self.content.upcast_ref(), &mut out);
        out
    }

    #[doc(hidden)]
    pub fn toasted(&self) -> Vec<String> {
        self.toasted.borrow().clone()
    }

    #[doc(hidden)]
    pub fn is_spinning(&self) -> bool {
        self.spinner.is_spinning()
    }
}

/// A row that does something when activated, in the house style of the Permissions page: its title and an arrow.
fn link_row(title: &str) -> adw::ActionRow {
    let row = adw::ActionRow::builder()
        .title(crate::agents::escape(title))
        .title_lines(0)
        .activatable(true)
        .build();
    row.add_suffix(
        &gtk::Image::builder()
            .icon_name("go-next-symbolic")
            .accessible_role(gtk::AccessibleRole::Presentation)
            .build(),
    );
    row
}

#[cfg(test)]
mod tests {
    use super::*;

    fn report(kind: Kind, reason: &str) -> Report {
        Report {
            kind,
            reason: reason.into(),
            issues: Vec::new(),
            reinstall: false,
        }
    }

    fn needs(reason: &str) -> Outcome {
        Outcome::Needs(report(Kind::Attention, reason))
    }

    #[test]
    fn a_sound_start_shows_nothing_at_all() {
        let mut page = Presenter::new(true);
        assert!(page.result(Outcome::Clear).is_empty());
        assert!(!page.is_visible());
    }

    #[test]
    fn a_refusal_opens_the_page_on_its_second_sighting_and_clearing_closes_it() {
        let mut page = Presenter::new(true);
        // The first sighting could be a holder on its way out: only the line shows.
        assert!(page.result(needs("a")).is_empty());
        assert!(!page.is_visible());
        let effects = page.result(needs("a"));
        assert_eq!(&effects[..2], [Effect::Show, Effect::Render]);
        assert!(
            matches!(&effects[2], Effect::Announce(text) if text.contains("Review these requirements"))
        );
        assert!(page.is_visible());
        // The same result again changes nothing on screen and is not announced again.
        assert_eq!(page.result(needs("a")), vec![Effect::Render]);
        // A changed result is announced.
        assert_eq!(page.result(needs("b")).len(), 2);
        // The cause is gone: a page that came by itself leaves by itself.
        assert_eq!(page.result(Outcome::Clear), vec![Effect::Hide]);
        assert!(!page.is_visible());
    }

    #[test]
    fn a_page_the_person_closed_stays_down_until_the_result_changes() {
        let mut page = Presenter::new(true);
        page.result(needs("a"));
        page.result(needs("a"));
        page.closed();
        assert!(
            page.result(needs("a")).is_empty(),
            "the same refusal is not news"
        );
        assert!(page.result(needs("a")).is_empty());
        assert!(
            page.result(needs("b")).is_empty(),
            "the first sighting of a new result"
        );
        assert_eq!(
            page.result(needs("b")).first(),
            Some(&Effect::Show),
            "its second opens it"
        );
    }

    #[test]
    fn a_background_start_opens_nothing_until_the_person_opens_the_app() {
        let mut page = Presenter::new(false);
        for _ in 0..3 {
            assert!(page.result(needs("a")).is_empty());
        }
        assert!(!page.is_visible());
        let effects = page.opened_app();
        assert_eq!(&effects[..2], [Effect::Show, Effect::Render]);
        assert!(matches!(page.screen(), Screen::Needs(r) if r.reason == "a"));
        // With nothing in the way, opening the app shows no page.
        let mut sound = Presenter::new(false);
        sound.result(Outcome::Clear);
        assert!(sound.opened_app().is_empty());
    }

    #[test]
    fn asking_shows_checking_then_the_answer_and_keeps_all_good_until_done() {
        let mut page = Presenter::new(true);
        assert_eq!(page.ask(), vec![Effect::Show, Effect::Render]);
        assert_eq!(page.screen(), &Screen::Checking);
        assert!(page.is_awaiting());
        let effects = page.result(Outcome::Clear);
        assert_eq!(page.screen(), &Screen::Ready);
        assert!(
            matches!(&effects[1], Effect::Announce(text) if text.starts_with("Agent Queue is set up."))
        );
        // Another sound result changes nothing and is not announced again.
        assert_eq!(page.result(Outcome::Clear), vec![Effect::Render]);
        // Check again over the same all-good answer is announced again: the person asked.
        page.ask();
        assert_eq!(page.result(Outcome::Clear).len(), 2);
        assert!(page.is_visible(), "it stays until Done");
        assert_eq!(page.done(), vec![Effect::Hide]);
        assert!(!page.is_visible());
    }

    #[test]
    fn a_refusal_that_clears_under_a_page_the_person_opened_ends_in_all_good() {
        let mut page = Presenter::new(true);
        page.ask();
        page.result(needs("a"));
        assert!(page.is_visible());
        page.result(Outcome::Clear);
        assert_eq!(page.screen(), &Screen::Ready);
        assert!(page.is_visible());
    }

    #[test]
    fn announcements_count_the_requirements() {
        let issue = |id: &str| Issue {
            id: id.into(),
            title: "t".into(),
            detail: "d".into(),
            path: None,
            actions: Vec::new(),
            jobs: None,
        };
        let mut r = report(Kind::Attention, "why");
        assert_eq!(
            announcement(&Screen::Needs(r.clone())),
            "Review these requirements before continuing. why"
        );
        r.issues = vec![issue("a")];
        assert_eq!(
            announcement(&Screen::Needs(r.clone())),
            "Review these requirements before continuing. 1 requirement needs your attention."
        );
        r.issues.push(issue("b"));
        assert!(announcement(&Screen::Needs(r)).ends_with("2 requirements need your attention."));
    }
}
