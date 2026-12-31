//! The job detail: the window's inspector for the selected job (the Mac's `JobDetail`). It shows what Go sent about the
//! job in the Mac's order and words, and the latest 64 KB of the job's log. Go decides every word and tone; the
//! numbers are spelled by `words`.

use crate::desktop;
use crate::model::Job;
use crate::style;
use crate::words;
use adw::prelude::*;
use gtk::{gio, glib};
use std::cell::{Cell, RefCell};
use std::path::PathBuf;
use std::rc::Rc;

/// One line of the detail's grid.
#[derive(Debug, Clone, PartialEq)]
pub enum Field {
    Text {
        label: &'static str,
        value: String,
    },
    /// The learned workload link, with Go's reason beside it.
    Learning {
        id: String,
        label: String,
        reason: String,
    },
}

impl Field {
    fn label(&self) -> &'static str {
        match self {
            Field::Text { label, .. } => label,
            Field::Learning { .. } => "Learning",
        }
    }
}

fn time(value: &str) -> String {
    words::detail_time(value, words::Style::platform())
}

/// The grid, in the Mac's order. A field with no value says "Not provided" when it is shown.
pub fn fields(job: &Job) -> Vec<Field> {
    let text = |label, value: &str| Field::Text {
        label,
        value: value.to_string(),
    };
    let mut out = vec![
        text("Project", &job.project),
        text("Branch", &job.branch),
        text("Directory", &job.directory),
        text("Executable", &job.executable),
        text("Command", job.command.as_deref().unwrap_or_default()),
    ];
    // The phase only when it says more than the status above.
    if !job.phase_text.is_empty() {
        out.push(text("Phase", &job.phase_text));
    }
    for (label, value) in [
        ("Submitted", &job.submitted_at),
        ("Started", &job.started_at),
        ("Finished", &job.finished_at),
    ] {
        if let Some(value) = value {
            out.push(text(label, &time(value)));
        }
    }
    match &job.resources {
        Some(resources) => {
            out.push(text(
                "Prediction",
                &words::prediction_summary(&resources.prediction),
            ));
            if let Some(seconds) = resources.prediction.duration_seconds {
                out.push(text("Expected duration", &words::duration(seconds)));
            }
            out.push(text(
                "Measured usage",
                &resources.observed.as_ref().map_or_else(
                    || "No measurements available.".to_string(),
                    words::observation_summary,
                ),
            ));
            if let Some(observed) = &resources.observed {
                out.push(text("CPU cost", &words::cpu_cost(observed)));
            }
            if let Some(decision) = &resources.decision {
                out.push(text("Admission", &decision.reason));
            }
            if let Some(learning) = &resources.learning {
                out.push(Field::Learning {
                    id: learning.id.clone(),
                    label: learning.label.clone(),
                    reason: learning.reason.clone(),
                });
            }
        }
        None => out.push(text(
            "Resources",
            "No measurements or predictions available.",
        )),
    }
    out
}

/// What the detail asks of the window.
pub struct Hooks {
    /// Done, or Escape: close the detail.
    pub done: Box<dyn Fn()>,
    /// Open the log in the default application.
    pub open_log: Box<dyn Fn(PathBuf)>,
    /// Show the learned workload with this id.
    pub learning: Box<dyn Fn(String)>,
}

pub struct Detail {
    pub widget: gtk::Box,
    name: gtk::Label,
    status: gtk::Label,
    grid: gtk::Grid,
    shown: RefCell<Vec<Field>>,
    values: RefCell<Vec<gtk::Label>>,
    output: gtk::TextView,
    refresh: gtk::Button,
    open_log: gtk::Button,
    done: gtk::Button,
    /// The person opened the inspector and it was not yet on screen: Done takes focus on the first map after that, once.
    wants_focus: Cell<bool>,
    job: Cell<Option<i64>>,
    log_path: RefCell<String>,
    loading: Cell<bool>,
    /// Each read of the log takes the next number, so an answer for an earlier read (job A, then B, then A) is dropped.
    generation: Cell<u64>,
    hooks: Hooks,
}

impl Detail {
    pub fn new(hooks: Hooks) -> Rc<Self> {
        let name = gtk::Label::builder()
            .css_classes(["title-3"])
            .xalign(0.0)
            .wrap(true)
            // A path or a long word may break anywhere: the inspector's least width must not depend on its text.
            .wrap_mode(gtk::pango::WrapMode::WordChar)
            .lines(3)
            .ellipsize(gtk::pango::EllipsizeMode::End)
            .selectable(true)
            .hexpand(true)
            .build();
        let status = gtk::Label::builder()
            .css_classes(["caption"])
            .xalign(0.0)
            .build();
        let done = gtk::Button::builder()
            .label("Done")
            .valign(gtk::Align::Start)
            .css_classes(["suggested-action"])
            .build();
        done.update_property(&[gtk::accessible::Property::Label("Done")]);
        let title = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .spacing(5)
            .hexpand(true)
            .build();
        title.append(&name);
        title.append(&status);
        let header = gtk::Box::builder().spacing(12).build();
        header.append(&title);
        header.append(&done);
        let grid = gtk::Grid::builder()
            .column_spacing(14)
            .row_spacing(7)
            .build();
        let grid_scroll = gtk::ScrolledWindow::builder()
            .child(&grid)
            .hscrollbar_policy(gtk::PolicyType::Never)
            .max_content_height(200)
            .propagate_natural_height(true)
            .build();
        let output = gtk::TextView::builder()
            .editable(false)
            .cursor_visible(false)
            .monospace(true)
            .wrap_mode(gtk::WrapMode::WordChar)
            .left_margin(12)
            .right_margin(12)
            .top_margin(12)
            .bottom_margin(12)
            .build();
        output.update_property(&[gtk::accessible::Property::Label("Output")]);
        let output_scroll = gtk::ScrolledWindow::builder()
            .child(&output)
            .vexpand(true)
            .css_classes(["card"])
            .build();
        let refresh = gtk::Button::builder()
            .child(
                &adw::ButtonContent::builder()
                    .icon_name("view-refresh-symbolic")
                    .label("Refresh")
                    .build(),
            )
            .css_classes(["flat"])
            .build();
        let open_log = gtk::Button::builder()
            .child(
                &adw::ButtonContent::builder()
                    .icon_name("document-open-symbolic")
                    .label("Open log")
                    .build(),
            )
            .css_classes(["flat"])
            .build();
        let heading = gtk::Label::builder()
            .label("Output")
            .css_classes(["heading"])
            .build();
        let note = gtk::Label::builder()
            .label("Latest 64 KB")
            .css_classes([
                "caption",
                style::tone_class(crate::model::Tone::Neutral).as_str(),
            ])
            .hexpand(true)
            .xalign(0.0)
            .build();
        // Two lines, so the bar fits the narrowest inspector: the heading and its note, then the buttons.
        let titles = gtk::Box::builder().spacing(8).build();
        titles.append(&heading);
        titles.append(&note);
        let buttons = gtk::Box::builder()
            .spacing(8)
            .halign(gtk::Align::End)
            .build();
        buttons.append(&refresh);
        buttons.append(&open_log);
        let bar = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .spacing(4)
            .build();
        bar.append(&titles);
        bar.append(&buttons);
        // A group labelled by the job's name, so a screen reader announces the inspector as that job's details.
        // The widget itself has no margin: a CSS background does not paint margins, so the 18 px of space sits on the box inside,
        // and the opaque widget fills the whole pane (on libadwaita 1.5 the page behind the overlay showed through otherwise).
        let widget = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .accessible_role(gtk::AccessibleRole::Group)
            .css_classes(["background"])
            .vexpand(true)
            .build();
        let inner = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .vexpand(true)
            .spacing(16)
            .margin_top(18)
            .margin_bottom(18)
            .margin_start(18)
            .margin_end(18)
            .build();
        inner.append(&header);
        inner.append(&grid_scroll);
        inner.append(&gtk::Separator::new(gtk::Orientation::Horizontal));
        inner.append(&bar);
        inner.append(&output_scroll);
        widget.append(&inner);
        widget.update_relation(&[gtk::accessible::Relation::LabelledBy(&[name
            .upcast_ref::<gtk::Accessible>(
        )])]);
        let detail = Rc::new(Self {
            widget,
            name,
            status,
            grid,
            shown: RefCell::default(),
            values: RefCell::default(),
            output,
            refresh,
            open_log,
            done: done.clone(),
            wants_focus: Cell::new(false),
            job: Cell::new(None),
            log_path: RefCell::default(),
            loading: Cell::new(false),
            generation: Cell::new(0),
            hooks,
        });
        // A widget that is not on screen cannot take focus, so the one request made when the person opens the inspector
        // waits for its first map and is spent there. Later maps (a resize that moves the inspector) never move focus.
        detail.widget.connect_map({
            let detail = Rc::downgrade(&detail);
            move |_| {
                if let Some(detail) = detail.upgrade()
                    && detail.wants_focus.replace(false)
                {
                    detail.done.grab_focus();
                }
            }
        });
        done.connect_clicked({
            let detail = Rc::downgrade(&detail);
            move |_| {
                if let Some(detail) = detail.upgrade() {
                    (detail.hooks.done)();
                }
            }
        });
        detail.refresh.connect_clicked({
            let detail = Rc::downgrade(&detail);
            move |_| {
                if let Some(detail) = detail.upgrade() {
                    detail.load();
                }
            }
        });
        detail.open_log.connect_clicked({
            let detail = Rc::downgrade(&detail);
            move |_| {
                if let Some(detail) = detail.upgrade() {
                    (detail.hooks.open_log)(PathBuf::from(detail.log_path.borrow().as_str()));
                }
            }
        });
        detail
    }

    /// Shows `job`. The fields follow each reading; the output loads when another job is shown.
    pub fn show(self: &Rc<Self>, job: &Job) {
        self.name.set_label(words::name(job));
        self.status
            .set_label(&format!("Job #{} · {}", job.id, job.status_word));
        for tone in [
            crate::model::Tone::Neutral,
            crate::model::Tone::Positive,
            crate::model::Tone::Caution,
            crate::model::Tone::Critical,
        ] {
            self.status.remove_css_class(&style::tone_class(tone));
        }
        self.status.add_css_class(&style::tone_class(job.tone));
        let wanted = fields(job);
        let same_shape = {
            let shown = self.shown.borrow();
            shown.len() == wanted.len()
                && shown.iter().zip(&wanted).all(|(a, b)| {
                    a.label() == b.label()
                        && matches!(
                            (a, b),
                            (Field::Text { .. }, Field::Text { .. })
                                | (Field::Learning { .. }, Field::Learning { .. })
                        )
                })
        };
        if same_shape {
            // Update in place, so a selection the person is making in a value survives the next reading.
            for (label, (old, new)) in self
                .values
                .borrow()
                .iter()
                .zip(self.shown.borrow().iter().zip(&wanted))
            {
                if old != new
                    && let Field::Text { value, .. } = new
                {
                    label.set_label(&shown_value(value));
                }
            }
            if self.shown.borrow().iter().zip(&wanted).any(|(a, b)| {
                matches!((a, b), (Field::Learning { .. }, Field::Learning { .. })) && a != b
            }) {
                self.rebuild(&wanted);
            }
        } else {
            self.rebuild(&wanted);
        }
        *self.shown.borrow_mut() = wanted;
        let moved = self.log_path.replace(job.log_path.clone()) != job.log_path;
        self.open_log.set_sensitive(!job.log_path.is_empty());
        // Another job, or the same job whose log moved: read the output again.
        if self.job.replace(Some(job.id)) != Some(job.id) || moved {
            self.load();
        }
    }

    fn rebuild(self: &Rc<Self>, wanted: &[Field]) {
        while let Some(child) = self.grid.first_child() {
            self.grid.remove(&child);
        }
        let mut values = Vec::new();
        for (row, field) in wanted.iter().enumerate() {
            let row = i32::try_from(row).unwrap_or(i32::MAX);
            let key = gtk::Label::builder()
                .label(field.label())
                .css_classes([
                    "caption",
                    style::tone_class(crate::model::Tone::Neutral).as_str(),
                ])
                .xalign(0.0)
                .yalign(0.0)
                .build();
            self.grid.attach(&key, 0, row, 1, 1);
            let value = gtk::Label::builder()
                .css_classes(["caption"])
                .xalign(0.0)
                .hexpand(true)
                .wrap(true)
                .wrap_mode(gtk::pango::WrapMode::WordChar)
                .width_chars(1)
                .lines(3)
                .ellipsize(gtk::pango::EllipsizeMode::End)
                .selectable(true)
                .build();
            if field.label() == "Command" {
                // The whole command shows. An ellipsized label without a line limit would stop at one line.
                value.set_ellipsize(gtk::pango::EllipsizeMode::None);
                value.set_lines(-1);
            }
            match field {
                Field::Text { value: text, .. } => {
                    value.set_label(&shown_value(text));
                    self.grid.attach(&value, 1, row, 1, 1);
                }
                Field::Learning { id, label, reason } => {
                    let link = gtk::Button::builder()
                        .label(label)
                        .css_classes(["link", "aq-link"])
                        .halign(gtk::Align::Start)
                        .build();
                    let (detail, id) = (Rc::downgrade(self), id.clone());
                    link.connect_clicked(move |_| {
                        if let Some(detail) = detail.upgrade() {
                            (detail.hooks.learning)(id.clone());
                        }
                    });
                    value.set_label(reason);
                    value.add_css_class(&style::tone_class(crate::model::Tone::Neutral));
                    let cell = gtk::Box::builder()
                        .orientation(gtk::Orientation::Vertical)
                        .spacing(5)
                        .build();
                    cell.append(&link);
                    cell.append(&value);
                    self.grid.attach(&cell, 1, row, 1, 1);
                }
            }
            // A screen reader names each value by its key.
            value.update_relation(&[gtk::accessible::Relation::LabelledBy(&[
                key.upcast_ref::<gtk::Accessible>()
            ])]);
            values.push(value);
        }
        *self.values.borrow_mut() = values;
    }

    /// Forgets the job shown, so showing it again reads its output afresh.
    pub fn clear(&self) {
        self.job.set(None);
        self.wants_focus.set(false);
        self.generation.set(self.generation.get() + 1);
        self.loading.set(false);
        self.set_output("");
    }

    pub fn done_button(&self) -> gtk::Button {
        self.done.clone()
    }

    /// Puts focus on Done, the inspector's default action, because the person opened the inspector: at once when it is on
    /// screen, else on its first map.
    pub fn focus_done(&self) {
        let taken = self.widget.is_mapped() && self.done.grab_focus();
        self.wants_focus.set(!taken);
    }

    /// Whether the opening is still waiting to give Done focus, for the tests' failure messages.
    #[doc(hidden)]
    pub fn pending_focus_target(&self) -> String {
        self.wants_focus.get().to_string()
    }

    /// Whether `widget` is inside the inspector.
    pub fn contains(&self, widget: &gtk::Widget) -> bool {
        widget.is_ancestor(&self.widget) || *widget == *self.widget.upcast_ref::<gtk::Widget>()
    }

    /// Reads the latest 64 KB of the log off the main thread. An answer for a read that another has replaced is dropped.
    pub fn load(self: &Rc<Self>) {
        let generation = self.generation.get() + 1;
        self.generation.set(generation);
        let path = self.log_path.borrow().clone();
        if path.is_empty() {
            self.loading.set(false);
            self.set_output("This job has no output log.");
            return;
        }
        self.loading.set(true);
        self.set_output("Loading output…");
        let detail = Rc::clone(self);
        glib::spawn_future_local(async move {
            let result =
                gio::spawn_blocking(move || desktop::log_tail(std::path::Path::new(&path))).await;
            if detail.generation.get() == generation {
                detail.set_output(&match result {
                    Ok(Ok(text)) => text,
                    Ok(Err(error)) => format!("Cannot read output: {error}"),
                    Err(_) => "Cannot read output: the reader stopped unexpectedly.".into(),
                });
                detail.loading.set(false);
            }
        });
    }

    fn set_output(&self, text: &str) {
        self.output.buffer().set_text(text);
    }

    // The members below are what the tests read.

    #[doc(hidden)]
    pub fn output_text(&self) -> String {
        let buffer = self.output.buffer();
        buffer
            .text(&buffer.start_iter(), &buffer.end_iter(), false)
            .to_string()
    }

    #[doc(hidden)]
    pub fn is_loading(&self) -> bool {
        self.loading.get()
    }

    #[doc(hidden)]
    pub fn shown_fields(&self) -> Vec<Field> {
        self.shown.borrow().clone()
    }

    #[doc(hidden)]
    pub fn heading(&self) -> (String, String) {
        (
            self.name.label().to_string(),
            self.status.label().to_string(),
        )
    }
}

fn shown_value(value: &str) -> String {
    if value.is_empty() {
        "Not provided".into()
    } else {
        value.to_string()
    }
}
