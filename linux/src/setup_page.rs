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
use crate::setup::{self, Found, Issue, Kind, Outcome, Packager, Reinstall, Report};
use crate::style;
use crate::system::AccessibleName;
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
    pub const IF_IT_STAYS: &str = "If this stays after you reopen Agent Queue";
    pub const COPY_COMMAND: &str = "Copy command";
    pub const COPIED: &str = "Command copied";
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
            0 => format!("{} {}", headline(report), report.page_text()),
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
    /// The refusal last found, and whether the supervisor has now found it on two asks in a row.
    seen: Option<Report>,
    standing: bool,
    /// The person closed the page over this refusal, or while a question was on its way: it stays down until the result
    /// changes, whatever answer comes late.
    dismissed: bool,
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
            standing: false,
            dismissed: false,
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

    /// The page is up and in front: `Show` presents a window that is already open too (it may be behind others, or minimized).
    fn show(&mut self) -> Vec<Effect> {
        self.visible = true;
        vec![Effect::Show, Effect::Render]
    }

    /// `--setup`, or Check again: the page is up with "Checking…" and the answer to come is announced.
    pub fn ask(&mut self) -> Vec<Effect> {
        self.asked = true;
        self.awaiting = true;
        self.windowed = true;
        self.dismissed = false;
        self.screen = Screen::Checking;
        self.show()
    }

    /// A person opened the app: a refusal that stands is shown now.
    pub fn opened_app(&mut self) -> Vec<Effect> {
        self.windowed = true;
        let Some(report) = self.seen.clone().filter(|_| self.standing) else {
            return Vec::new();
        };
        if self.visible {
            // It is up: bring it over the main window that was just presented.
            return vec![Effect::Show];
        }
        self.asked = true;
        self.dismissed = false;
        self.screen = Screen::Needs(report);
        let mut effects = self.show();
        effects.push(Effect::Announce(announcement(&self.screen)));
        effects
    }

    /// What the supervisor found. It counts the asks and says when a refusal has stood for two in a row (`standing`); it does not
    /// repeat a result that has not changed, and a result that has not changed here moves nothing on screen: no redraw, no focus, no
    /// announcement, unless the person is waiting for it.
    pub fn result(&mut self, found: Found) -> Vec<Effect> {
        let awaited = std::mem::take(&mut self.awaiting);
        match found.outcome {
            Outcome::Needs(report) => {
                if self.seen.as_ref().is_some_and(|seen| *seen != report) {
                    self.dismissed = false;
                }
                self.seen = Some(report.clone());
                self.standing = found.standing;
                let screen = Screen::Needs(report);
                let moved = self.screen != screen;
                if self.visible {
                    if !moved && !awaited {
                        return Vec::new();
                    }
                    self.screen = screen;
                    return vec![Effect::Render, Effect::Announce(announcement(&self.screen))];
                }
                if self.windowed && found.standing && !self.dismissed {
                    self.asked = false;
                    self.screen = screen;
                    let mut effects = self.show();
                    effects.push(Effect::Announce(announcement(&self.screen)));
                    return effects;
                }
                Vec::new()
            }
            Outcome::Clear => {
                self.seen = None;
                self.standing = false;
                self.dismissed = false;
                if !self.visible {
                    return Vec::new();
                }
                if !self.asked {
                    // It came by itself, so it leaves by itself.
                    self.visible = false;
                    return vec![Effect::Hide];
                }
                if self.screen == Screen::Ready && !awaited {
                    return Vec::new();
                }
                self.screen = Screen::Ready;
                vec![
                    Effect::Render,
                    Effect::Announce(announcement(&Screen::Ready)),
                ]
            }
        }
    }

    /// Done, over the all-good page.
    pub fn done(&mut self) -> Vec<Effect> {
        self.closed();
        vec![Effect::Hide]
    }

    /// The person closed the window: the page stays down until its result changes. That covers a question still on its way, whose
    /// late answer must not bring the page back.
    pub fn closed(&mut self) {
        self.dismissed = self.seen.is_some() || self.awaiting;
        self.visible = false;
        self.asked = false;
        self.awaiting = false;
    }
}

/// Tells a failure in words (shown on the setup window).
pub type Failed = Rc<dyn Fn(String)>;

/// Asks the desktop to do something for a window.
pub type DesktopHook = Rc<dyn Fn(Request, &gtk::Window, Failed)>;

/// What the window asks of the rest of the app.
pub struct Hooks {
    /// Asks the desktop to do something (show a file, copy text) for this window; a failure is told in words through the last
    /// argument, which shows it on this window and not on the main one that may be closed.
    pub desktop: DesktopHook,
}

pub struct SetupWindow {
    pub window: adw::Window,
    presenter: RefCell<Presenter>,
    hooks: Hooks,
    packager: Cell<Option<Packager>>,
    toasts: adw::ToastOverlay,
    headline: gtk::Label,
    detail: gtk::Label,
    spinner: gtk::Spinner,
    status_icon: gtk::Image,
    content: adw::PreferencesPage,
    built: RefCell<Vec<adw::PreferencesGroup>>,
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
    toasted: Rc<RefCell<Vec<String>>>,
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
            .content(&toasts)
            .build();
        {
            // The least width is for the default text size, and grows with it (`style::scaled`).
            let window = window.clone();
            style::follow_text_scale(move || window.set_width_request(style::scaled(360)));
        }
        style::follow_appearance(&window);
        let this = Rc::new(Self {
            window,
            presenter: RefCell::new(Presenter::new(windowed)),
            hooks,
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
            toasted: Rc::default(),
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
            self.result(Found {
                outcome,
                standing: false,
            });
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
    pub fn result(&self, found: Found) {
        let effects = self.presenter.borrow_mut().result(found);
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
            self.content.remove(&built);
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
                    .then(|| report.page_text()),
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
                self.built.borrow_mut().push(group);
            }
            if report.reinstall != Reinstall::No {
                let group = self.reinstall(report.reinstall == Reinstall::IfItStays);
                self.content.add(&group);
                self.built.borrow_mut().push(group);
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
        reason.accessible_name(&issue.title);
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
            let (window, toaster) = (self.window.downgrade(), self.toaster());
            row.connect_activated(move |_| {
                if let Some(window) = window.upgrade() {
                    desktop(
                        Request::Reveal(path.clone().into()),
                        window.upcast_ref(),
                        toaster.clone(),
                    );
                }
            });
            group.add(&row);
        }
        group
    }

    /// The package manager's way to repair the files Go lives in: the sentence for the one in use, and its command to copy.
    fn reinstall(&self, only_if_it_stays: bool) -> adw::PreferencesGroup {
        let (sentence, command) = setup::reinstall(self.packager.get());
        let group = adw::PreferencesGroup::new();
        if only_if_it_stays {
            group.set_title(copy::IF_IT_STAYS);
        }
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
            let (desktop, window, toaster) = (
                self.hooks.desktop.clone(),
                self.window.downgrade(),
                self.toaster(),
            );
            let command = command.to_string();
            copy_row.connect_activated(move |_| {
                if let Some(window) = window.upgrade() {
                    desktop(
                        Request::Copy(command.clone()),
                        window.upcast_ref(),
                        toaster.clone(),
                    );
                    toaster(copy::COPIED.to_string());
                }
            });
            group.add(&copy_row);
        }
        group
    }

    /// Tells a short message under the page (a recovery the desktop refused, the command copied).
    fn toaster(&self) -> Failed {
        let (toasts, said) = (self.toasts.downgrade(), self.toasted.clone());
        Rc::new(move |text: String| {
            if let Some(toasts) = toasts.upgrade() {
                toasts.add_toast(adw::Toast::new(&text));
            }
            said.borrow_mut().push(text);
        })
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
            cause: String::new(),
            issues: Vec::new(),
            reinstall: Reinstall::No,
        }
    }

    /// A refusal as the supervisor tells it: `standing` once it has been found on two asks in a row.
    fn needs(reason: &str, standing: bool) -> Found {
        Found {
            outcome: Outcome::Needs(report(Kind::Attention, reason)),
            standing,
        }
    }

    fn clear() -> Found {
        Found {
            outcome: Outcome::Clear,
            standing: false,
        }
    }

    #[test]
    fn a_sound_start_shows_nothing_at_all() {
        let mut page = Presenter::new(true);
        assert!(page.result(clear()).is_empty());
        assert!(!page.is_visible());
    }

    #[test]
    fn a_refusal_opens_the_page_when_it_stands_and_clearing_closes_it() {
        let mut page = Presenter::new(true);
        // The first sighting could be a holder on its way out: only the line shows.
        assert!(page.result(needs("a", false)).is_empty());
        assert!(!page.is_visible());
        let effects = page.result(needs("a", true));
        assert_eq!(&effects[..2], [Effect::Show, Effect::Render]);
        assert!(
            matches!(&effects[2], Effect::Announce(text) if text.contains("Review these requirements"))
        );
        assert!(page.is_visible());
        // The same result again moves nothing: no redraw (which would take the focus), no announcement.
        assert!(page.result(needs("a", true)).is_empty());
        // A changed result is drawn and announced.
        assert_eq!(page.result(needs("b", true)).len(), 2);
        // The cause is gone: a page that came by itself leaves by itself.
        assert_eq!(page.result(clear()), vec![Effect::Hide]);
        assert!(!page.is_visible());
    }

    #[test]
    fn asking_or_opening_the_app_brings_an_open_page_forward() {
        // `--setup` over a setup window that is already open (behind others, minimized) presents it again.
        let mut page = Presenter::new(true);
        page.ask();
        assert_eq!(page.ask(), vec![Effect::Show, Effect::Render]);
        // So does opening the app over a refusal that stands, since the main window has just been presented over it.
        page.result(needs("a", true));
        assert_eq!(page.opened_app(), vec![Effect::Show]);
        // With nothing standing, opening the app moves nothing.
        let mut calm = Presenter::new(true);
        calm.ask();
        calm.result(clear());
        assert!(calm.opened_app().is_empty());
    }

    #[test]
    fn a_page_the_person_closed_stays_down_until_the_result_changes() {
        let mut page = Presenter::new(true);
        page.result(needs("a", false));
        page.result(needs("a", true));
        page.closed();
        assert!(
            page.result(needs("a", true)).is_empty(),
            "the same refusal is not news"
        );
        assert!(
            page.result(needs("b", false)).is_empty(),
            "a changed one is a first sighting"
        );
        assert_eq!(page.result(needs("b", true)).first(), Some(&Effect::Show));
    }

    #[test]
    fn a_late_answer_does_not_bring_back_a_page_closed_while_checking() {
        // `--setup`, closed while the question is on its way: whatever comes late, standing or not, stays down.
        let mut page = Presenter::new(true);
        page.ask();
        page.closed();
        assert!(page.result(needs("a", true)).is_empty());
        assert!(!page.is_visible());
        // After one sighting and a close, the late answer to Check again is covered the same way.
        let mut page = Presenter::new(true);
        page.result(needs("a", false));
        page.ask();
        page.closed();
        assert!(page.result(needs("a", true)).is_empty());
        // Only a change opens it again, and only once it stands.
        assert!(page.result(needs("b", false)).is_empty());
        assert_eq!(page.result(needs("b", true)).first(), Some(&Effect::Show));
    }

    #[test]
    fn a_background_start_opens_nothing_until_the_person_opens_the_app() {
        let mut page = Presenter::new(false);
        for standing in [false, true, true] {
            assert!(page.result(needs("a", standing)).is_empty());
        }
        assert!(!page.is_visible());
        let effects = page.opened_app();
        assert_eq!(&effects[..2], [Effect::Show, Effect::Render]);
        assert!(matches!(page.screen(), Screen::Needs(r) if r.reason == "a"));
        // A refusal that has been found once only is not shown to someone opening the app, nor is a sound start.
        let mut once = Presenter::new(false);
        once.result(needs("a", false));
        assert!(once.opened_app().is_empty());
        let mut sound = Presenter::new(false);
        sound.result(clear());
        assert!(sound.opened_app().is_empty());
    }

    #[test]
    fn asking_shows_checking_then_the_answer_and_keeps_all_good_until_done() {
        let mut page = Presenter::new(true);
        assert_eq!(page.ask(), vec![Effect::Show, Effect::Render]);
        assert_eq!(page.screen(), &Screen::Checking);
        assert!(page.is_awaiting());
        let effects = page.result(clear());
        assert_eq!(page.screen(), &Screen::Ready);
        assert!(
            matches!(&effects[1], Effect::Announce(text) if text.starts_with("Agent Queue is set up."))
        );
        // Another sound result changes nothing and is not announced again.
        assert!(page.result(clear()).is_empty());
        // Check again over the same all-good answer is announced again: the person asked.
        page.ask();
        assert_eq!(page.result(clear()).len(), 2);
        assert!(page.is_visible(), "it stays until Done");
        assert_eq!(page.done(), vec![Effect::Hide]);
        assert!(!page.is_visible());
        // Done is not a dismissal of what comes next.
        page.result(needs("a", false));
        assert_eq!(page.result(needs("a", true)).first(), Some(&Effect::Show));
    }

    #[test]
    fn a_refusal_that_clears_under_a_page_the_person_opened_ends_in_all_good() {
        let mut page = Presenter::new(true);
        page.ask();
        page.result(needs("a", false));
        assert!(page.is_visible());
        page.result(clear());
        assert_eq!(page.screen(), &Screen::Ready);
        assert!(page.is_visible());
    }

    /// Every outcome an attempt or a question can have, as the page sees it.
    fn every_outcome() -> Vec<Found> {
        let unavailable = |reinstall| Found {
            outcome: Outcome::Needs(Report {
                reinstall,
                ..report(Kind::Unavailable, "could not")
            }),
            standing: true,
        };
        vec![
            clear(),
            needs("refused", true),
            Found {
                outcome: Outcome::Needs(report(Kind::Waiting, "waiting")),
                standing: true,
            },
            unavailable(Reinstall::No),
            unavailable(Reinstall::Yes),
            unavailable(Reinstall::IfItStays),
        ]
    }

    fn shows(page: &Presenter, found: &Found) -> bool {
        match &found.outcome {
            Outcome::Clear => page.screen() == &Screen::Ready,
            Outcome::Needs(report) => page.screen() == &Screen::Needs(report.clone()),
        }
    }

    /// A page that is up always shows the latest outcome, whatever came before it and however the page came up: by itself, or
    /// asked for by the person. A page that is closed opens for a refusal that stands, and stays closed for a clear one.
    #[test]
    fn an_open_page_always_shows_the_latest_outcome() {
        let outcomes = every_outcome();
        for first in &outcomes {
            for second in &outcomes {
                for how in ["by itself", "asked", "closed"] {
                    let mut page = Presenter::new(true);
                    match how {
                        "asked" => {
                            page.ask();
                            page.result(first.clone());
                        }
                        "by itself" => {
                            // Up by itself over a refusal that stands, then the first outcome.
                            page.result(needs("opening", true));
                            assert!(page.is_visible());
                            page.result(first.clone());
                        }
                        _ => {
                            page.closed();
                            page.seen = None;
                            page.dismissed = false;
                        }
                    }
                    let was_up = page.is_visible();
                    page.result(second.clone());
                    let context = format!("{how}: {first:?} then {second:?}");
                    if was_up && page.is_visible() {
                        assert!(shows(&page, second), "{context}");
                    }
                    // A clear outcome ends a page that came by itself and all-goods one the person asked for; a refusal
                    // keeps or opens a page.
                    match (&second.outcome, how) {
                        (Outcome::Clear, "by itself") => assert!(!page.is_visible(), "{context}"),
                        (Outcome::Clear, "asked") => {
                            assert!(page.is_visible() && shows(&page, second), "{context}")
                        }
                        (Outcome::Clear, _) => assert!(!page.is_visible(), "{context}"),
                        (Outcome::Needs(_), _) => {
                            assert!(page.is_visible() && shows(&page, second), "{context}")
                        }
                    }
                }
            }
        }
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
