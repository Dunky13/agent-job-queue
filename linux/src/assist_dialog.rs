//! The Ask agent dialog: the Mac's `AssistSheet` as a libadwaita dialog. It shows what Go prepared (the exact command and text), starts
//! the harness only when the operator clicks Send, shows the suggestions with their effect in the report's real names, and applies
//! each by its own click. Every blocking step (Go, the harness) runs off the main thread, so the window never waits. All state and
//! every decision is in `assist.rs`; this file draws it.

use crate::assist::{self, Backend, Kind, Outcome, Phase, Reply, Session, Suggestion, copy};
use crate::harness::{self, Stopper};
use crate::model::Tone;
use crate::style;
use crate::system::AccessibleName;
use crate::system::{Notice, caption, label};
use adw::prelude::*;
use gtk::glib;
use std::cell::{Cell, RefCell};
use std::rc::{Rc, Weak};

/// What one suggestion's row draws, so Apply and its outcome change in place and keep the focus where it is.
struct Row {
    apply: Option<gtk::Button>,
    outcome: gtk::Label,
}

pub struct Assist {
    pub dialog: adw::Dialog,
    backend: Backend,
    session: RefCell<Session>,
    stopper: RefCell<Stopper>,
    closed: Cell<bool>,
    /// A capture's Send, made once the report is there.
    send_when_ready: Cell<bool>,
    /// The question Merge or Split asks before it applies, while it is open.
    confirming: RefCell<Option<adw::AlertDialog>>,
    /// Steps on their way (Go, the harness), for the tests and the captures to wait on.
    in_flight: Cell<u32>,
    syncing: Cell<bool>,
    told_error: RefCell<Option<String>>,
    error_event: Cell<u64>,
    shown_serial: Cell<Option<u64>>,
    shown_runners: RefCell<Vec<String>>,
    rows: RefCell<Vec<Row>>,

    error: Notice,
    raw_box: gtk::Box,
    raw: gtk::TextView,
    results: gtk::Box,
    summary: gtk::Label,
    none: gtk::Label,
    list: gtk::ListBox,
    consent: gtk::Box,
    picker_group: adw::PreferencesGroup,
    pub picker: adw::ComboRow,
    command: gtk::Label,
    custom: Notice,
    pub names: adw::SwitchRow,
    exact: gtk::Label,
    prompt: gtk::TextView,
    spinner: gtk::Spinner,
    status: gtk::Label,
    pub stop: gtk::Button,
    pub send: gtk::Button,
}

fn block(name: &str, height: i32) -> (gtk::Frame, gtk::TextView) {
    let view = gtk::TextView::builder()
        .editable(false)
        .cursor_visible(false)
        .monospace(true)
        .wrap_mode(gtk::WrapMode::WordChar)
        .left_margin(8)
        .right_margin(8)
        .top_margin(8)
        .bottom_margin(8)
        .build();
    view.accessible_name(name);
    let scroll = gtk::ScrolledWindow::builder()
        .child(&view)
        .min_content_height(height)
        .hscrollbar_policy(gtk::PolicyType::Never)
        .build();
    let frame = gtk::Frame::builder().child(&scroll).build();
    (frame, view)
}

fn column(spacing: i32) -> gtk::Box {
    gtk::Box::builder()
        .orientation(gtk::Orientation::Vertical)
        .spacing(spacing)
        .build()
}

impl Assist {
    pub fn new(backend: Backend) -> Rc<Self> {
        let intro = label(&["body", &style::tone_class(Tone::Neutral)]);
        intro.set_label(copy::INTRO);

        let error = Notice::new(Tone::Caution, None);
        let (raw_frame, raw) = block(copy::RAW, 120);
        let raw_box = column(6);
        raw_box.append(&raw_frame);
        raw_box.set_visible(false);

        let heading = |text: &str| {
            let heading = label(&["heading"]);
            heading.set_label(text);
            heading
        };
        let results = column(8);
        let summary = label(&["body"]);
        summary.set_selectable(true);
        let none = label(&["body", &style::tone_class(Tone::Neutral)]);
        none.set_label(copy::NONE);
        let list = gtk::ListBox::builder()
            .selection_mode(gtk::SelectionMode::None)
            .css_classes(["boxed-list"])
            .build();
        for widget in [
            heading(copy::SUGGESTIONS).upcast::<gtk::Widget>(),
            summary.clone().upcast(),
            none.clone().upcast(),
            list.clone().upcast(),
        ] {
            results.append(&widget);
        }
        results.set_visible(false);

        // What is about to be sent: the harness, its exact command, whether names go too, and the exact text.
        let consent = column(12);
        consent.set_visible(false);
        let picker = adw::ComboRow::builder().title(copy::HARNESS).build();
        let picker_group = adw::PreferencesGroup::new();
        picker_group.add(&picker);
        let command = label(&["caption", "monospace"]);
        command.set_selectable(true);
        command.set_wrap_mode(gtk::pango::WrapMode::Char);
        command.accessible_name(copy::COMMAND);
        let custom = Notice::new(Tone::Caution, None);
        let names = adw::SwitchRow::builder().title(copy::INCLUDE_NAMES).build();
        names.set_use_markup(false);
        let names_group = adw::PreferencesGroup::new();
        names_group.add(&names);
        let exact = heading("");
        let (prompt_frame, prompt) = block(copy::REPORT, 200);
        for widget in [
            picker_group.clone().upcast::<gtk::Widget>(),
            heading(copy::COMMAND).upcast(),
            command.clone().upcast(),
            custom.root.clone().upcast(),
            names_group.upcast(),
            exact.clone().upcast(),
            prompt_frame.upcast(),
        ] {
            consent.append(&widget);
        }

        let page = column(18);
        page.set_margin_top(12);
        page.set_margin_bottom(18);
        page.set_margin_start(18);
        page.set_margin_end(18);
        // Answers first, so they are in view when they arrive.
        for widget in [
            intro.upcast::<gtk::Widget>(),
            error.root.clone().upcast(),
            raw_box.clone().upcast(),
            results.clone().upcast(),
            consent.clone().upcast(),
        ] {
            page.append(&widget);
        }
        let scroll = gtk::ScrolledWindow::builder()
            .child(&adw::Clamp::builder().maximum_size(720).child(&page).build())
            .hscrollbar_policy(gtk::PolicyType::Never)
            .vexpand(true)
            .build();

        let spinner = gtk::Spinner::builder().visible(false).build();
        let status = label(&["caption", &style::tone_class(Tone::Neutral)]);
        status.set_hexpand(true);
        let stop = gtk::Button::builder()
            .label(copy::STOP)
            .visible(false)
            .build();
        let send = gtk::Button::builder()
            .label(copy::SEND)
            .css_classes(["suggested-action"])
            .sensitive(false)
            .build();
        let bar = gtk::Box::builder()
            .spacing(8)
            .margin_top(8)
            .margin_bottom(8)
            .margin_start(12)
            .margin_end(12)
            .build();
        for widget in [
            spinner.clone().upcast::<gtk::Widget>(),
            status.clone().upcast(),
            stop.clone().upcast(),
            send.clone().upcast(),
        ] {
            bar.append(&widget);
        }

        let view = adw::ToolbarView::new();
        view.add_top_bar(&adw::HeaderBar::new());
        view.set_content(Some(&scroll));
        view.add_bottom_bar(&bar);
        let dialog = adw::Dialog::builder()
            .title(copy::TITLE)
            .content_width(680)
            .content_height(640)
            .child(&view)
            .build();
        dialog.set_default_widget(Some(&send));

        let assist = Rc::new(Self {
            dialog,
            backend,
            session: RefCell::default(),
            stopper: RefCell::default(),
            closed: Cell::new(false),
            send_when_ready: Cell::new(false),
            confirming: RefCell::default(),
            in_flight: Cell::new(0),
            syncing: Cell::new(false),
            told_error: RefCell::default(),
            error_event: Cell::new(0),
            shown_serial: Cell::new(None),
            shown_runners: RefCell::default(),
            rows: RefCell::default(),
            error,
            raw_box,
            raw,
            results,
            summary,
            none,
            list,
            consent,
            picker_group,
            picker,
            command,
            custom,
            names,
            exact,
            prompt,
            spinner,
            status,
            stop,
            send,
        });
        assist.connect();
        assist
    }

    fn connect(self: &Rc<Self>) {
        let weak = Rc::downgrade(self);
        let with = move |act: fn(&Rc<Assist>)| {
            let weak = weak.clone();
            move |_: &gtk::Button| {
                if let Some(assist) = weak.upgrade() {
                    act(&assist);
                }
            }
        };
        self.send.connect_clicked(with(Self::send));
        self.stop.connect_clicked(with(Self::stop));
        let weak = Rc::downgrade(self);
        self.names.connect_active_notify(move |row| {
            if let Some(assist) = weak.upgrade()
                && !assist.syncing.get()
                && assist.session.borrow().phase == Phase::Idle
            {
                let prepare = assist
                    .session
                    .borrow_mut()
                    .set_include_names(row.is_active());
                assist.ask_go(prepare);
            }
        });
        let weak = Rc::downgrade(self);
        self.picker.connect_selected_notify(move |row| {
            let Some(assist) = weak.upgrade() else { return };
            if assist.syncing.get() || assist.session.borrow().phase != Phase::Idle {
                return;
            }
            let chosen = assist
                .shown_runners
                .borrow()
                .get(row.selected() as usize)
                .cloned();
            let current = assist
                .session
                .borrow()
                .prepared
                .as_ref()
                .map(|p| p.runner.clone());
            if chosen.is_some() && chosen != current {
                let prepare = assist.session.borrow_mut().begin_prepare(chosen);
                assist.ask_go(prepare);
            }
        });
        // Closing the dialog stops a harness that is running and ignores whatever is still on its way. The closure keeps the
        // dialog's state alive until then, and no longer.
        let keep = RefCell::new(Some(Rc::clone(self)));
        self.dialog.connect_closed(move |_| {
            if let Some(assist) = keep.borrow_mut().take() {
                assist.closed.set(true);
                assist.stopper.borrow().stop();
                assist.session.borrow_mut().close();
            }
        });
    }

    /// Opens the dialog over `parent` and asks Go for the report.
    pub fn present(self: &Rc<Self>, parent: &impl IsA<gtk::Widget>) {
        let prepare = self.session.borrow_mut().begin_prepare(None);
        self.render();
        self.dialog.present(Some(parent));
        self.ask_go(prepare);
    }

    /// Clicks Send once the report is there: for a capture of the answer, which has no one to click.
    pub fn send_after_prepare(&self) {
        self.send_when_ready.set(true);
    }

    /// The question that is open before a merge or a split applies, for the tests.
    #[doc(hidden)]
    pub fn confirmation_dialog(&self) -> Option<adw::AlertDialog> {
        self.confirming.borrow().clone()
    }

    /// The text the dialog shows as what will be sent, for the tests.
    #[doc(hidden)]
    pub fn shown_prompt(&self) -> String {
        let buffer = self.prompt.buffer();
        buffer
            .text(&buffer.start_iter(), &buffer.end_iter(), false)
            .to_string()
    }

    /// How many steps are on their way, for the tests' diagnostics.
    #[doc(hidden)]
    pub fn in_flight_steps(&self) -> u32 {
        self.in_flight.get()
    }

    /// Whether Go or the harness has a step on its way.
    pub fn in_flight(&self) -> bool {
        self.in_flight.get() > 0
    }

    pub fn phase(&self) -> Phase {
        self.session.borrow().phase
    }

    pub fn is_closed(&self) -> bool {
        self.closed.get()
    }

    /// The Apply buttons, one per suggestion that has one, in order.
    pub fn apply_buttons(&self) -> Vec<gtk::Button> {
        self.rows
            .borrow()
            .iter()
            .filter_map(|row| row.apply.clone())
            .collect()
    }

    fn ask_go(self: &Rc<Self>, prepare: assist::Prepare) {
        self.render();
        let (assist, backend) = (Rc::clone(self), self.backend.clone());
        self.in_flight.set(self.in_flight.get() + 1);
        glib::spawn_future_local(async move {
            let assist::Prepare {
                epoch,
                runner,
                names,
            } = prepare;
            let result = gtk::gio::spawn_blocking(move || {
                backend
                    .prepare(runner.as_deref(), names)
                    .map_err(|e| e.to_string())
            })
            .await
            .unwrap_or_else(|_| Err(copy::STOPPED.into()));
            assist.in_flight.set(assist.in_flight.get() - 1);
            if !assist.closed.get() && assist.session.borrow_mut().finish_prepare(epoch, result) {
                assist.render();
                if assist.send_when_ready.take() {
                    assist.send();
                }
            }
        });
    }

    /// Runs the harness with exactly the shown text and command. Nothing is sent before this.
    pub fn send(self: &Rc<Self>) {
        let Some(run) = self.session.borrow_mut().begin_send() else {
            return;
        };
        let stopper = Stopper::default();
        *self.stopper.borrow_mut() = stopper.clone();
        let asked = stopper.clone();
        self.render();
        let (assist, backend) = (Rc::clone(self), self.backend.clone());
        self.in_flight.set(self.in_flight.get() + 1);
        glib::spawn_future_local(async move {
            let reply =
                gtk::gio::spawn_blocking(move || backend.ask(&run, harness::TIMEOUT, &stopper))
                    .await
                    .unwrap_or_else(|_| Reply::Failed(copy::STOPPED.into()));
            assist.in_flight.set(assist.in_flight.get() - 1);
            // A Stop handled on this thread while the answer was on its way wins: both run here, so nothing can slip between.
            let reply = if asked.stopped() {
                Reply::Stopped
            } else {
                reply
            };
            if !assist.closed.get() {
                assist.session.borrow_mut().finish_send(reply);
                assist.render();
            }
        });
    }

    /// Stops a running harness; its process group is killed.
    pub fn stop(self: &Rc<Self>) {
        self.stopper.borrow().stop();
    }

    /// Stops a running harness for the app's Quit, and waits (briefly) until its working directory is removed too.
    pub fn stop_for_quit(&self) {
        self.stopper
            .borrow()
            .stop_and_wait(std::time::Duration::from_secs(2));
    }

    /// Merge and split ask what Learning asks first; the rest apply at once.
    fn choose(self: &Rc<Self>, index: usize) {
        let confirmation = {
            let session = self.session.borrow();
            session
                .prepared
                .as_ref()
                .zip(
                    session
                        .answer
                        .as_ref()
                        .and_then(|a| a.suggestions.get(index)),
                )
                .and_then(|(prepared, suggestion)| prepared.confirmation(suggestion))
        };
        let Some(confirmation) = confirmation else {
            return self.apply(index);
        };
        let ask = adw::AlertDialog::new(Some(confirmation.title), Some(&confirmation.message));
        ask.add_response("cancel", "Cancel");
        ask.add_response("accept", confirmation.action);
        ask.set_response_appearance("accept", adw::ResponseAppearance::Suggested);
        ask.set_default_response(Some("cancel"));
        ask.set_close_response("cancel");
        let weak = Rc::downgrade(self);
        ask.connect_response(None, move |_, response| {
            if let Some(assist) = weak.upgrade() {
                assist.confirming.borrow_mut().take();
                if response == "accept" {
                    assist.apply(index);
                }
            }
        });
        *self.confirming.borrow_mut() = Some(ask.clone());
        ask.present(Some(&self.dialog));
    }

    /// Applies one suggestion, once, through the operations the app already calls.
    pub fn apply(self: &Rc<Self>, index: usize) {
        let started = self.session.borrow_mut().begin_apply(index);
        self.render();
        let Some((commands, revision)) = started else {
            return;
        };
        let (assist, backend) = (Rc::clone(self), self.backend.clone());
        self.in_flight.set(self.in_flight.get() + 1);
        glib::spawn_future_local(async move {
            let applied = gtk::gio::spawn_blocking(move || backend.apply(&commands, revision))
                .await
                .unwrap_or(assist::Applied {
                    outcome: Err(copy::STOPPED.into()),
                    revision,
                    unread: false,
                });
            assist.in_flight.set(assist.in_flight.get() - 1);
            if !assist.closed.get() {
                assist.session.borrow_mut().finish_apply(index, applied);
                assist.render();
            }
        });
    }

    /// Draws the session. The list of suggestions is built when the answers change and updated in place after that.
    fn render(self: &Rc<Self>) {
        self.syncing.set(true);
        let session = self.session.borrow();
        let phase = session.phase;
        let busy = phase != Phase::Idle;
        self.spinner
            .set_visible(matches!(phase, Phase::Preparing | Phase::Running));
        self.spinner
            .set_spinning(matches!(phase, Phase::Preparing | Phase::Running));
        let status = match phase {
            Phase::Running => copy::waiting(session.runner_name()),
            Phase::Preparing => copy::BUILDING.to_string(),
            _ => String::new(),
        };
        self.status.set_visible(!status.is_empty());
        self.status.set_label(&status);
        self.stop.set_visible(phase == Phase::Running);
        self.send.set_sensitive(session.can_send());
        // Once answers show, Return must not ask again: Send stops being the prominent action.
        let answered = session.answer.is_some();
        if answered {
            self.send.remove_css_class("suggested-action");
            self.dialog.set_default_widget(None::<&gtk::Widget>);
        } else {
            self.send.add_css_class("suggested-action");
            self.dialog.set_default_widget(Some(&self.send));
        }

        // A failure is told at once, and again when it comes back after it went.
        if *self.told_error.borrow() != session.error {
            self.error_event.set(self.error_event.get() + 1);
            *self.told_error.borrow_mut() = session.error.clone();
        }
        self.error
            .report(session.error.as_deref(), None, self.error_event.get());
        self.raw_box.set_visible(session.raw.is_some());
        if let Some(raw) = &session.raw {
            self.raw.buffer().set_text(raw);
        }

        self.consent.set_visible(session.prepared.is_some());
        if let Some(prepared) = &session.prepared {
            let ids: Vec<String> = prepared.runners.iter().map(|r| r.id.clone()).collect();
            if *self.shown_runners.borrow() != ids {
                let names: Vec<&str> = prepared.runners.iter().map(|r| r.name.as_str()).collect();
                self.picker.set_model(Some(&gtk::StringList::new(&names)));
                *self.shown_runners.borrow_mut() = ids.clone();
            }
            if let Some(at) = ids.iter().position(|id| *id == prepared.runner) {
                self.picker.set_selected(at as u32);
            }
            self.picker_group.set_visible(ids.len() > 1);
            self.picker.set_sensitive(!busy);
            self.command.set_label(&harness::display(&prepared.command));
            self.custom.show((!prepared.preset).then_some(copy::CUSTOM));
            self.names.set_sensitive(!busy);
            self.names.set_active(session.include_names);
            self.names.set_subtitle(if session.include_names {
                copy::NAMES_SENT
            } else {
                copy::NAMES_HIDDEN
            });
            self.exact
                .set_label(&copy::exact(&assist::size(prepared.prompt.len())));
            self.prompt.buffer().set_text(&prepared.prompt);
        }

        self.results.set_visible(session.answer.is_some());
        if let Some(answer) = &session.answer {
            if self.shown_serial.get() != Some(session.serial) {
                self.shown_serial.set(Some(session.serial));
                self.summary.set_label(&answer.summary);
                self.summary.set_visible(!answer.summary.is_empty());
                self.none.set_visible(answer.suggestions.is_empty());
                self.list.set_visible(!answer.suggestions.is_empty());
                self.list.remove_all();
                let mut rows = Vec::new();
                for (index, suggestion) in answer.suggestions.iter().enumerate() {
                    let (widget, row) = self.row(&session, index, suggestion);
                    self.list.append(&widget);
                    rows.push(row);
                }
                // The answers are what the operator came for, and a key pressed for Send must not land on an Apply: the keyboard
                // goes to the first suggestion's row, which does nothing on Return or Space (a label that took it would show all
                // its text selected, and a plain label refuses focus).
                if let Some(first) = self.list.row_at_index(0) {
                    first.grab_focus();
                }
                *self.rows.borrow_mut() = rows;
            }
            for (index, row) in self.rows.borrow().iter().enumerate() {
                let outcome = session.outcomes.get(&index);
                if let Some(apply) = &row.apply {
                    apply.set_sensitive(!busy && !session.applied(index));
                }
                row.outcome.set_visible(outcome.is_some());
                match outcome {
                    Some(Outcome::Applied) => {
                        row.outcome.set_label(copy::APPLIED);
                        style::set_tone(&row.outcome, Tone::Positive);
                    }
                    Some(Outcome::AppliedUnread) => {
                        row.outcome.set_label(copy::APPLIED_UNREAD);
                        style::set_tone(&row.outcome, Tone::Caution);
                    }
                    Some(Outcome::Failed(why)) => {
                        row.outcome.set_label(why);
                        style::set_tone(&row.outcome, Tone::Critical);
                    }
                    None => {}
                }
            }
        } else {
            self.shown_serial.set(None);
            self.rows.borrow_mut().clear();
        }
        self.syncing.set(false);
    }

    /// One suggestion: its kind, the change itself in the report's real names (the harness's title only says why), the reason,
    /// the source and, unless it is a note, Apply. The harness's words are plain text.
    fn row(
        self: &Rc<Self>,
        session: &Session,
        index: usize,
        suggestion: &Suggestion,
    ) -> (gtk::ListBoxRow, Row) {
        let effect = if suggestion.kind == Kind::Note {
            None
        } else {
            session.prepared.as_ref().map(|p| p.effect(suggestion))
        };
        let top = gtk::Box::builder().spacing(8).build();
        let kind = label(&["caption-heading", &style::tone_class(Tone::Neutral)]);
        kind.set_label(suggestion.kind.word());
        kind.set_valign(gtk::Align::Start);
        let main = label(&["heading"]);
        main.set_hexpand(true);
        main.set_selectable(true);
        // A word longer than the line (a command, a path, a token in a suggestion) is broken where it must be, not left to make the
        // dialog as wide as it is: a wrapping label's least width is its longest word's unless it may break inside one. Not for
        // labels that sit beside others (the kind word beside this one): they would be squeezed to a letter a line.
        main.set_wrap_mode(gtk::pango::WrapMode::WordChar);
        match &effect {
            Some(Ok(text)) => main.set_label(text),
            Some(Err(why)) => {
                main.set_label(why);
                style::set_tone(&main, Tone::Critical);
            }
            None => main.set_label(&suggestion.title),
        }
        top.append(&kind);
        top.append(&main);
        let mut spoken = vec![suggestion.kind.word().to_string(), main.label().to_string()];
        let apply = match &effect {
            Some(Ok(text)) => {
                let apply = gtk::Button::builder()
                    .child(
                        &adw::ButtonContent::builder()
                            .label(copy::APPLY)
                            .icon_name("object-select-symbolic")
                            .build(),
                    )
                    .valign(gtk::Align::Start)
                    .tooltip_text(text)
                    .build();
                apply.accessible_name(&format!("Apply suggestion {}: {text}", index + 1));
                let weak: Weak<Assist> = Rc::downgrade(self);
                apply.connect_clicked(move |_| {
                    if let Some(assist) = weak.upgrade() {
                        assist.choose(index);
                    }
                });
                top.append(&apply);
                Some(apply)
            }
            _ => None,
        };
        let column = column(4);
        column.set_margin_top(10);
        column.set_margin_bottom(10);
        column.set_margin_start(12);
        column.set_margin_end(12);
        column.append(&top);
        if effect.is_some() {
            let title = label(&["caption-heading"]);
            title.set_label(&suggestion.title);
            title.set_selectable(true);
            column.append(&title);
        }
        let reason = caption();
        reason.set_label(&suggestion.rationale);
        reason.set_selectable(true);
        let source = caption();
        source.set_label(&copy::source(session.runner_name()));
        let outcome = label(&["caption"]);
        outcome.set_selectable(true);
        outcome.set_visible(false);
        for widget in [
            reason.clone().upcast::<gtk::Widget>(),
            source.clone().upcast(),
            outcome.clone().upcast(),
        ] {
            column.append(&widget);
        }
        spoken.extend([suggestion.rationale.clone(), source.label().to_string()]);
        let row = gtk::ListBoxRow::builder()
            .child(&column)
            .activatable(false)
            .selectable(false)
            .build();
        row.accessible_name(&spoken.join(", "));
        (row, Row { apply, outcome })
    }
}
