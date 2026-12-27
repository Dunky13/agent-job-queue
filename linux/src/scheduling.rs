//! Scheduling: the Settings page and the Queue page's Parallel and Scheduling pickers with the advice hint beside them (the
//! Mac's `SchedulingSettings` and `QueueSchedulingPickers`, `native/Settings/QueueSettings.swift`,
//! `native/Queue/QueueSection.swift`). Go decides everything it can (ADR 0014): the limits and modes on offer and whether each
//! control is allowed come from the status's `actions`, the headroom and the whole percents it accepts, with the sentences that
//! refuse anything else, from `settings get`, and the notice and the advice hint are its words. The shell lays them out in
//! libadwaita rows and sends each change through the same `agent-heavy` commands the Mac uses. The static words are the Mac's,
//! from `schedulingPage` in `native/tests/fixtures/ui-copy.json` in this platform's words (`words::platform`); the Linux tests
//! compare what the widgets show with that file.

use crate::model::{Advice, ChoiceAction, Settings, Snapshot, Tone};
use crate::pages::Page;
use crate::style;
use crate::system::{Notice, caption};
use crate::words;
use adw::prelude::*;
use gtk::glib;
use std::cell::{Cell, RefCell};
use std::rc::Rc;

/// The Mac's words, as `ui-copy.json` has them under `schedulingPage` (`{}` is where a value goes).
pub mod copy {
    pub const PARALLEL: [&str; 4] = [
        "Parallel jobs",
        "Always allowed to run",
        "Limit",
        "That many jobs may always run, whatever the Mac has free. Lowering it lets active jobs finish.",
    ];
    pub const MODE: [&str; 4] = [
        "Mode",
        "Whether extra jobs may start",
        "Scheduling",
        "Fixed runs the limit. Adaptive also starts extra jobs it expects to fit in the spare memory and CPU. Running jobs are never stopped automatically.",
    ];
    pub const HEADROOM: [&str; 4] = [
        "Headroom",
        "Kept free when Adaptive adds jobs",
        "Memory",
        "CPU",
    ];
    pub const HEADROOM_CAPTION: &str = "Extra jobs start only while this much stays free. It never holds back the jobs the limit allows. {}";
    pub const READING: &str = "Reading the headroom…";
    pub const UNREADABLE: &str = "The headroom could not be read. Use Refresh to try again.";
    pub const HEADROOM_NAME: &str = "{} headroom";
    pub const HEADROOM_VALUE: &str = "{} percent";
    pub const READ_FAILED: [&str; 2] = [
        "Could not read the headroom. {}",
        "Could not read the queue advice. {}",
    ];
    pub const SAVE_FAILED: &str = "Could not save the headroom. {}";
    /// The Queue page's pickers: their labels, the limit's accessible name, the two help texts and the advice hint's name.
    pub const PICKERS: [&str; 6] = [
        "Parallel",
        "Scheduling",
        "Parallel job limit",
        "How many jobs run at a time{}. Lowering the limit lets active jobs finish.",
        "Fixed runs your parallel limit. Adaptive also starts jobs it knows will fit the spare memory and CPU. Running jobs are never stopped automatically.",
        "{}. {}",
    ];
    /// ", 1 to 8", from the limits the controller offers.
    pub const LIMIT_RANGE: &str = ", {} to {}";
}

/// What the page and the pickers show, from what the window has read.
pub struct View<'a> {
    pub snapshot: Option<&'a Snapshot>,
    pub settings: Option<&'a Settings>,
    pub advice: Option<&'a Advice>,
    /// The headroom read is on its way.
    pub reading: bool,
    /// What failed to read or save, in words; the Mac's `store.error`.
    pub error: Option<&'a str>,
    /// The headroom the error is about, when it is about one: its row is marked invalid with the error as its message.
    pub error_about: Option<crate::client::Headroom>,
    /// Counts the refusals and failures: each is announced, even when it reads like the one before.
    pub error_event: u64,
    /// The sentence the last saved change answered with.
    pub notice: Option<&'a str>,
    /// The last read of the queue failed: its controls are off.
    pub offline: bool,
    /// A change to the queue is on its way: the controls keep what the person chose until the queue reports it.
    pub changing: bool,
    /// A headroom is being saved: its rows keep what the person chose.
    pub saving: bool,
}

/// The values of a choice list, in the order the picker shows them, so a position is a value again.
struct Picker<T> {
    values: RefCell<Vec<T>>,
    /// The labels the model was built from: it is rebuilt only when they change.
    labels: RefCell<Vec<String>>,
    /// A change made by the window, not by the person: not a request.
    syncing: Cell<bool>,
}

impl<T: Clone + PartialEq> Picker<T> {
    fn new() -> Self {
        Self {
            values: RefCell::default(),
            labels: RefCell::default(),
            syncing: Cell::new(false),
        }
    }

    /// Shows `action`'s choices with `current` selected. `set_model` and `set_selected` are the widget's own.
    fn sync(
        &self,
        action: &ChoiceAction<T>,
        current: Option<&T>,
        set_model: impl Fn(&gtk::StringList),
        set_selected: impl Fn(u32),
    ) {
        self.syncing.set(true);
        let labels: Vec<String> = action.choices.iter().map(|c| c.label.clone()).collect();
        if *self.labels.borrow() != labels {
            let refs: Vec<&str> = labels.iter().map(String::as_str).collect();
            set_model(&gtk::StringList::new(&refs));
            *self.labels.borrow_mut() = labels;
        }
        *self.values.borrow_mut() = action.choices.iter().map(|c| c.value.clone()).collect();
        let at =
            current.and_then(|current| action.choices.iter().position(|c| &c.value == current));
        set_selected(at.map_or(gtk::INVALID_LIST_POSITION, |i| i as u32));
        self.syncing.set(false);
    }

    /// The value at a position the person picked, unless the window set it.
    fn picked(&self, position: u32) -> Option<T> {
        if self.syncing.get() {
            return None;
        }
        self.values.borrow().get(position as usize).cloned()
    }
}

/// What the person asked for from the page or the pickers.
pub struct Hooks {
    pub limit: Rc<dyn Fn(i64)>,
    pub mode: Rc<dyn Fn(String)>,
    /// A headroom was set to a value inside Go's range.
    pub headroom: Rc<dyn Fn(crate::client::Headroom, i64)>,
    /// A headroom was typed outside Go's range, or as no number.
    pub rejected: Rc<dyn Fn(crate::client::Headroom)>,
}

fn limit_range(action: &ChoiceAction<i64>) -> String {
    match (action.choices.first(), action.choices.last()) {
        (Some(first), Some(last)) => words::fill(
            copy::LIMIT_RANGE,
            &[first.value.to_string(), last.value.to_string()],
        ),
        _ => String::new(),
    }
}

/// The advice hint, while it is about the limit the queue has now (the Mac's `QueueAdvice.hint(for:)`).
pub fn hint(advice: Option<&Advice>, limit: Option<i64>) -> Option<&Advice> {
    advice.filter(|a| a.limit.is_some() && a.limit == limit && !a.hint.is_empty())
}

/// The Queue page's Parallel and Scheduling pickers, and the hint.
pub struct Pickers {
    /// The two pickers side by side, each with its label.
    pub root: gtk::Box,
    /// The advice hint, in the caution tone with its reason as help.
    pub hint: gtk::Label,
    limit: gtk::DropDown,
    mode: gtk::DropDown,
    mode_box: gtk::Box,
    limit_picker: Picker<i64>,
    mode_picker: Picker<String>,
}

impl Pickers {
    pub fn new(hooks: &Hooks) -> Rc<Self> {
        let dropdown = |name: &str| {
            let dropdown = gtk::DropDown::builder()
                .model(&gtk::StringList::new(&[]))
                .build();
            dropdown.update_property(&[gtk::accessible::Property::Label(name)]);
            dropdown
        };
        let limit = dropdown(copy::PICKERS[2]);
        let mode = dropdown(copy::PICKERS[1]);
        mode.set_tooltip_text(Some(copy::PICKERS[4]));
        let labelled = |text: &str, dropdown: &gtk::DropDown| {
            let label = gtk::Label::builder()
                .label(text)
                .css_classes(["caption", &style::tone_class(Tone::Neutral)])
                .accessible_role(gtk::AccessibleRole::Presentation)
                .build();
            let row = gtk::Box::builder().spacing(6).build();
            row.append(&label);
            row.append(dropdown);
            row
        };
        let root = gtk::Box::builder().spacing(12).build();
        root.append(&labelled(copy::PICKERS[0], &limit));
        let mode_box = labelled(copy::PICKERS[1], &mode);
        root.append(&mode_box);
        let hint = gtk::Label::builder()
            .xalign(0.0)
            .wrap(true)
            .visible(false)
            .css_classes(["caption-heading"])
            .build();
        style::set_tone(&hint, Tone::Caution);
        let pickers = Rc::new(Self {
            root,
            hint,
            limit,
            mode,
            mode_box,
            limit_picker: Picker::new(),
            mode_picker: Picker::new(),
        });
        let (weak, ask) = (Rc::downgrade(&pickers), hooks.limit.clone());
        pickers.limit.connect_selected_notify(move |dropdown| {
            if let Some(value) = weak
                .upgrade()
                .and_then(|p| p.limit_picker.picked(dropdown.selected()))
            {
                ask(value);
            }
        });
        let (weak, ask) = (Rc::downgrade(&pickers), hooks.mode.clone());
        pickers.mode.connect_selected_notify(move |dropdown| {
            if let Some(value) = weak
                .upgrade()
                .and_then(|p| p.mode_picker.picked(dropdown.selected()))
            {
                ask(value);
            }
        });
        pickers
    }

    pub fn update(&self, view: &View) {
        let actions = view
            .snapshot
            .and_then(|snapshot| snapshot.queue.actions.as_ref());
        // A picker keeps what the person chose while a change is on its way, and stays on, so the one with focus keeps it;
        // only a failed read turns it off.
        if let (Some(actions), false) = (actions, view.changing) {
            self.limit_picker.sync(
                &actions.limit,
                view.snapshot.and_then(|s| s.queue.limit).as_ref(),
                |model| self.limit.set_model(Some(model)),
                |at| self.limit.set_selected(at),
            );
            let mode = view
                .snapshot
                .and_then(|s| s.scheduler.as_ref())
                .map(|s| s.mode.name().to_string());
            self.mode_picker.sync(
                &actions.scheduling,
                mode.as_ref(),
                |model| self.mode.set_model(Some(model)),
                |at| self.mode.set_selected(at),
            );
        }
        let offline = view.offline;
        self.limit
            .set_sensitive(!offline && actions.is_some_and(|a| a.limit.enabled));
        self.mode
            .set_sensitive(!offline && actions.is_some_and(|a| a.scheduling.enabled));
        self.mode_box
            .set_visible(actions.is_some_and(|a| a.scheduling.visible));
        if let Some(actions) = actions {
            self.limit.set_tooltip_text(Some(&words::fill(
                copy::PICKERS[3],
                &[limit_range(&actions.limit)],
            )));
        }
        let shown = hint(view.advice, view.snapshot.and_then(|s| s.queue.limit));
        self.hint.set_visible(shown.is_some());
        if let Some(advice) = shown {
            self.hint.set_label(&advice.hint);
            self.hint.set_tooltip_text(Some(&advice.reason));
            self.hint
                .update_property(&[gtk::accessible::Property::Label(&words::fill(
                    copy::PICKERS[5],
                    &[advice.hint.clone(), advice.reason.clone()],
                ))]);
        }
    }

    /// The labels each picker offers and which is selected, for the tests.
    #[doc(hidden)]
    pub fn state(&self) -> [(Vec<String>, Option<String>, bool); 2] {
        let read = |dropdown: &gtk::DropDown| {
            let model = dropdown.model().and_downcast::<gtk::StringList>();
            let labels: Vec<String> = model
                .iter()
                .flat_map(|m| (0..m.n_items()).filter_map(move |i| m.string(i)))
                .map(|s| s.to_string())
                .collect();
            let selected = labels.get(dropdown.selected() as usize).cloned();
            (labels, selected, dropdown.is_sensitive())
        };
        [read(&self.limit), read(&self.mode)]
    }

    #[doc(hidden)]
    pub fn widgets(&self) -> (&gtk::DropDown, &gtk::DropDown, &gtk::Box) {
        (&self.limit, &self.mode, &self.mode_box)
    }
}

/// Settings > Scheduling.
pub struct Scheduling {
    pub page: adw::PreferencesPage,
    limit: adw::ComboRow,
    mode: adw::ComboRow,
    mode_group: adw::PreferencesGroup,
    memory: adw::SpinRow,
    cpu: adw::SpinRow,
    headroom_group: adw::PreferencesGroup,
    headroom_caption: gtk::Label,
    headroom_missing: gtk::Label,
    over_headroom: Notice,
    over_group: adw::PreferencesGroup,
    error: Notice,
    done: Notice,
    messages: adw::PreferencesGroup,
    limit_picker: Picker<i64>,
    mode_picker: Picker<String>,
    /// A headroom row set by the window: not a request.
    syncing: Cell<bool>,
    /// The value each headroom row (memory, CPU) was last set to or asked for: a notification that repeats it asks for nothing.
    known: [Cell<i64>; 2],
}

fn headroom_row(title: &str, hooks: &Hooks, key: crate::client::Headroom) -> adw::SpinRow {
    let row = adw::SpinRow::new(
        Some(&gtk::Adjustment::new(0.0, 0.0, 0.0, 1.0, 5.0, 0.0)),
        1.0,
        0,
    );
    row.set_title(title);
    row.set_snap_to_ticks(true);
    // A text that is no valid value leaves the value as it was (the default policy would clamp it to the nearest bound).
    row.set_update_policy(gtk::SpinButtonUpdatePolicy::IfValid);
    // "10%": the number with its unit, as the Mac's stepper shows it.
    row.connect_output(|row| {
        let percent = row.value().round() as i64;
        row.set_text(&format!("{percent}%"));
        // The spoken value follows every step, not only each reading: "11 percent", not the bare number.
        row.update_property(&[gtk::accessible::Property::ValueText(&words::fill(
            copy::HEADROOM_VALUE,
            &[percent.to_string()],
        ))]);
        glib::Propagation::Stop.into()
    });
    let rejected = hooks.rejected.clone();
    // The text is read here, with its unit, and the value is set here too: whether a handler's own answer is taken as the
    // parse is not the same on every libadwaita (1.5 falls back to GTK's parser, which refuses "30%"). Every answer says "not
    // parsed", so GTK only shows the value again, with its unit.
    row.connect_input(move |row| {
        match row
            .text()
            .trim()
            .trim_end_matches('%')
            .trim()
            .parse::<i64>()
        {
            Ok(value)
                if (row.adjustment().lower()..=row.adjustment().upper())
                    .contains(&(value as f64)) =>
            {
                row.set_value(value as f64);
            }
            // A value Go does not accept, or no number at all, is told in Go's sentence, never clamped to one it does.
            _ => rejected(key),
        }
        Some(Err(()))
    });
    row
}

impl Scheduling {
    pub fn new(hooks: &Hooks) -> Rc<Self> {
        let page = adw::PreferencesPage::new();
        page.set_description(Page::Scheduling.subtitle());
        let group = |title: &str, subtitle: &str| {
            adw::PreferencesGroup::builder()
                .title(title)
                .description(subtitle)
                .build()
        };
        let combo = |title: &str, name: Option<&str>| {
            let row = adw::ComboRow::builder()
                .title(title)
                .model(&gtk::StringList::new(&[]))
                .build();
            if let Some(name) = name {
                row.update_property(&[gtk::accessible::Property::Label(name)]);
            }
            row
        };
        let described = |row: &adw::ComboRow, text: &str, group: &adw::PreferencesGroup| {
            let note = caption();
            note.set_label(&words::platform(text));
            group.add(&note);
            row.update_relation(&[gtk::accessible::Relation::DescribedBy(&[note
                .upcast_ref::<gtk::Accessible>(
            )])]);
        };

        let parallel = group(copy::PARALLEL[0], copy::PARALLEL[1]);
        let limit = combo(copy::PARALLEL[2], Some(copy::PICKERS[2]));
        parallel.add(&limit);
        described(&limit, copy::PARALLEL[3], &parallel);

        let mode_group = group(copy::MODE[0], copy::MODE[1]);
        let mode = combo(copy::MODE[2], None);
        mode_group.add(&mode);
        described(&mode, copy::MODE[3], &mode_group);

        let headroom_group = group(copy::HEADROOM[0], copy::HEADROOM[1]);
        let memory = headroom_row(copy::HEADROOM[2], hooks, crate::client::Headroom::Memory);
        let cpu = headroom_row(copy::HEADROOM[3], hooks, crate::client::Headroom::Cpu);
        let name = |title: &str| words::fill(copy::HEADROOM_NAME, &[title.to_string()]);
        memory.update_property(&[gtk::accessible::Property::Label(&name(copy::HEADROOM[2]))]);
        cpu.update_property(&[gtk::accessible::Property::Label(&name(copy::HEADROOM[3]))]);
        let headroom_missing =
            crate::system::label(&["callout", &style::tone_class(Tone::Neutral)]);
        headroom_missing.set_label(copy::READING);
        let headroom_caption = caption();
        for widget in [
            headroom_missing.upcast_ref::<gtk::Widget>(),
            memory.upcast_ref(),
            cpu.upcast_ref(),
            headroom_caption.upcast_ref(),
        ] {
            headroom_group.add(widget);
        }
        for row in [&memory, &cpu] {
            row.update_relation(&[gtk::accessible::Relation::DescribedBy(&[headroom_caption
                .upcast_ref::<gtk::Accessible>(
            )])]);
        }

        let over_group = group("", "");
        let over_headroom = Notice::new(Tone::Caution, None);
        over_group.add(&over_headroom.root);
        over_group.set_visible(false);
        let messages = group("", "");
        let error = Notice::new(Tone::Caution, None);
        let done = Notice::with_icon("object-select-symbolic", Tone::Neutral, None);
        messages.add(&error.root);
        messages.add(&done.root);
        messages.set_visible(false);
        for group in [
            &parallel,
            &mode_group,
            &headroom_group,
            &over_group,
            &messages,
        ] {
            page.add(group);
        }

        let scheduling = Rc::new(Self {
            page,
            limit,
            mode,
            mode_group,
            memory,
            cpu,
            headroom_group,
            headroom_caption,
            headroom_missing,
            over_headroom,
            over_group,
            error,
            done,
            messages,
            limit_picker: Picker::new(),
            mode_picker: Picker::new(),
            syncing: Cell::new(false),
            known: [Cell::new(i64::MIN), Cell::new(i64::MIN)],
        });
        let (weak, ask) = (Rc::downgrade(&scheduling), hooks.limit.clone());
        scheduling.limit.connect_selected_notify(move |row| {
            if let Some(value) = weak
                .upgrade()
                .and_then(|s| s.limit_picker.picked(row.selected()))
            {
                ask(value);
            }
        });
        let (weak, ask) = (Rc::downgrade(&scheduling), hooks.mode.clone());
        scheduling.mode.connect_selected_notify(move |row| {
            if let Some(value) = weak
                .upgrade()
                .and_then(|s| s.mode_picker.picked(row.selected()))
            {
                ask(value);
            }
        });
        for (index, (row, key)) in [
            (&scheduling.memory, crate::client::Headroom::Memory),
            (&scheduling.cpu, crate::client::Headroom::Cpu),
        ]
        .into_iter()
        .enumerate()
        {
            let (weak, ask) = (Rc::downgrade(&scheduling), hooks.headroom.clone());
            row.connect_value_notify(move |row| {
                let value = row.value().round() as i64;
                if let Some(page) = weak.upgrade()
                    && !page.syncing.get()
                    && page.known[index].replace(value) != value
                {
                    ask(key, value);
                }
            });
        }
        scheduling
    }

    pub fn update(&self, view: &View) {
        let actions = view
            .snapshot
            .and_then(|snapshot| snapshot.queue.actions.as_ref());
        if let (Some(actions), false) = (actions, view.changing) {
            self.limit_picker.sync(
                &actions.limit,
                view.snapshot.and_then(|s| s.queue.limit).as_ref(),
                |model| self.limit.set_model(Some(model)),
                |at| self.limit.set_selected(at),
            );
            let mode = view
                .snapshot
                .and_then(|s| s.scheduler.as_ref())
                .map(|s| s.mode.name().to_string());
            self.mode_picker.sync(
                &actions.scheduling,
                mode.as_ref(),
                |model| self.mode.set_model(Some(model)),
                |at| self.mode.set_selected(at),
            );
        }
        let offline = view.offline;
        self.limit
            .set_sensitive(!offline && actions.is_some_and(|a| a.limit.enabled));
        self.mode
            .set_sensitive(!offline && actions.is_some_and(|a| a.scheduling.enabled));
        self.mode_group
            .set_visible(actions.is_none_or(|a| a.scheduling.visible));
        if let Some(actions) = actions {
            self.limit.set_tooltip_text(Some(&words::fill(
                copy::PICKERS[3],
                &[limit_range(&actions.limit)],
            )));
        }
        self.mode.set_tooltip_text(Some(copy::PICKERS[4]));

        self.headroom_update(view);

        let notice = view
            .snapshot
            .and_then(|s| s.scheduler.as_ref())
            .and_then(|scheduler| {
                scheduler.over_headroom_text.as_deref().map(|template| {
                    words::over_headroom_notice(template, scheduler.over_headroom_values.as_ref())
                })
            });
        self.over_headroom.show(notice.as_deref());
        self.over_group.set_visible(notice.is_some());
        let about = match view.error_about {
            Some(crate::client::Headroom::Memory) => Some(self.memory.upcast_ref::<gtk::Widget>()),
            Some(crate::client::Headroom::Cpu) => Some(self.cpu.upcast_ref::<gtk::Widget>()),
            None => None,
        };
        self.done.show(view.notice);
        // The group is shown before the sentence is announced from it: a hidden group is not on screen for GTK.
        self.messages
            .set_visible(view.error.is_some() || view.notice.is_some());
        self.error.report(view.error, about, view.error_event);
    }

    fn headroom_update(&self, view: &View) {
        let Some(settings) = view.settings else {
            self.headroom_missing.set_visible(true);
            self.headroom_missing.set_label(if view.reading {
                copy::READING
            } else {
                copy::UNREADABLE
            });
            for row in [&self.memory, &self.cpu] {
                row.set_visible(false);
            }
            self.headroom_caption.set_label(
                words::fill(copy::HEADROOM_CAPTION, &[String::new()])
                    .trim()
                    .to_string()
                    .as_str(),
            );
            return;
        };
        self.headroom_missing.set_visible(false);
        let range = &settings.range;
        self.headroom_caption.set_label(
            words::fill(copy::HEADROOM_CAPTION, std::slice::from_ref(&range.text))
                .trim()
                .to_string()
                .as_str(),
        );
        for (index, (row, value)) in [
            (&self.memory, settings.headroom_memory),
            (&self.cpu, settings.headroom_cpu),
        ]
        .into_iter()
        .enumerate()
        {
            row.set_visible(true);
            row.set_sensitive(!view.offline);
            // A row keeps what the person chose while it is being saved, and is put right once Go has answered.
            if view.saving {
                continue;
            }
            self.syncing.set(true);
            let adjustment = row.adjustment();
            adjustment.set_lower(range.min as f64);
            adjustment.set_upper(range.max as f64);
            row.set_value(value as f64);
            self.known[index].set(value);
            self.syncing.set(false);
        }
    }

    /// What the page shows, in order, for the tests: hidden widgets are left out.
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

    /// The sentences announced to assistive technology so far, and the Notice's label, for the tests.
    #[doc(hidden)]
    pub fn announced(&self) -> Vec<String> {
        self.error.announced()
    }

    #[doc(hidden)]
    pub fn error_label(&self) -> &gtk::Label {
        &self.error.text
    }

    /// The rows, for the tests.
    #[doc(hidden)]
    pub fn rows(&self) -> (&adw::ComboRow, &adw::ComboRow, &adw::SpinRow, &adw::SpinRow) {
        (&self.limit, &self.mode, &self.memory, &self.cpu)
    }

    #[doc(hidden)]
    pub fn mode_group(&self) -> &adw::PreferencesGroup {
        &self.mode_group
    }

    #[doc(hidden)]
    pub fn headroom_group(&self) -> &adw::PreferencesGroup {
        &self.headroom_group
    }

    /// Whether each picker row is on and the labels it offers, for the tests.
    #[doc(hidden)]
    pub fn choice_state(&self) -> [(Vec<String>, Option<String>, bool); 2] {
        let read = |row: &adw::ComboRow| {
            let model = row.model().and_downcast::<gtk::StringList>();
            let labels: Vec<String> = model
                .iter()
                .flat_map(|m| (0..m.n_items()).filter_map(move |i| m.string(i)))
                .map(|s| s.to_string())
                .collect();
            let selected = labels.get(row.selected() as usize).cloned();
            (labels, selected, row.is_sensitive())
        };
        [read(&self.limit), read(&self.mode)]
    }
}
