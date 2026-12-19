//! One job row of the Queue page, as the Mac's `QueueJobRow` lays it out: a status glyph (a position number for a waiting
//! job), the name, the detail line, the tags, the trailing actions and a chevron. Go decides the words, tones and which
//! actions show; `words` spells the numbers.

use crate::model::{Icon, Job, List, Tone};
use crate::style;
use crate::words::{self, Clock, Segment};
use adw::prelude::*;
use std::cell::{Cell, RefCell};

/// The trailing actions, in the Mac's order: command, visible label, accessible label. Move to end is in the menu only.
pub const ROW_ACTIONS: [(&str, &str, &str); 3] = [
    ("next", "Run next", "Run job {} next"),
    ("start", "Start now", "Start job {} now"),
    ("cancel", "Cancel", "Cancel job {}"),
];

/// A confirmation's title, body, decline and accept words, all Go's.
pub type Confirmation = (String, String, String, String);

pub struct ActionButton {
    pub button: gtk::Button,
    pub enabled: Cell<bool>,
    pub confirm: RefCell<Option<Confirmation>>,
}

pub struct JobRow {
    pub row: gtk::ListBoxRow,
    /// The index into the Running, Waiting, Finished groups of the list this row's widget is in.
    pub group: Cell<usize>,
    glyph: gtk::Image,
    position: gtk::Label,
    title: gtk::Label,
    detail: gtk::Box,
    tags: gtk::FlowBox,
    shown_tags: RefCell<Vec<(String, bool)>>,
    shown_detail: RefCell<Vec<Segment>>,
    tone: Cell<Tone>,
    pub actions: Vec<ActionButton>,
    pub open_log: gtk::Button,
    pub menu: gtk::PopoverMenu,
    /// The context menu's actions (`job.details`, `job.next`, ...), which the window connects.
    pub menu_actions: gtk::gio::SimpleActionGroup,
}

/// The symbolic icon for what Go calls the job's glyph.
pub fn icon_name(icon: Icon) -> &'static str {
    match icon {
        Icon::Paused => "media-playback-pause-symbolic",
        Icon::Running => "media-playback-start-symbolic",
        Icon::Failed => "dialog-error-symbolic",
        Icon::Waiting => "preferences-system-time-symbolic",
        Icon::Succeeded => "object-select-symbolic",
        Icon::Stopped => "process-stop-symbolic",
    }
}

fn tone_label(label: &gtk::Label, tone: Tone) {
    for other in [Tone::Neutral, Tone::Positive, Tone::Caution, Tone::Critical] {
        label.remove_css_class(&style::tone_class(other));
    }
    label.add_css_class(&style::tone_class(tone));
}

impl JobRow {
    pub fn new(job: &Job, group: usize) -> Self {
        let glyph = gtk::Image::builder()
            .pixel_size(16)
            .valign(gtk::Align::Start)
            .accessible_role(gtk::AccessibleRole::Presentation)
            .build();
        // A waiting job's glyph is its position in the start order; the number says what the icon would not.
        let position = gtk::Label::builder()
            .css_classes(["caption-heading", "numeric"])
            .valign(gtk::Align::Start)
            .width_chars(2)
            .visible(false)
            .build();
        let lead = gtk::Box::builder().valign(gtk::Align::Start).build();
        lead.append(&glyph);
        lead.append(&position);
        let title = gtk::Label::builder()
            .css_classes(["heading"])
            .xalign(0.0)
            .ellipsize(gtk::pango::EllipsizeMode::End)
            .single_line_mode(true)
            .build();
        let detail = gtk::Box::builder().spacing(4).build();
        let tags = gtk::FlowBox::builder()
            .selection_mode(gtk::SelectionMode::None)
            .max_children_per_line(64)
            .column_spacing(4)
            .row_spacing(4)
            .homogeneous(false)
            .can_focus(false)
            .focusable(false)
            .build();
        let text = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .spacing(3)
            .hexpand(true)
            .build();
        text.append(&title);
        text.append(&detail);
        text.append(&tags);
        let buttons = gtk::Box::builder()
            .spacing(4)
            .valign(gtk::Align::Center)
            .build();
        let mut actions = Vec::new();
        for (_, label, spoken) in ROW_ACTIONS {
            let button = gtk::Button::builder()
                .label(label)
                .css_classes(["flat"])
                .build();
            button.update_property(&[gtk::accessible::Property::Label(
                &spoken.replace("{}", &job.id.to_string()),
            )]);
            buttons.append(&button);
            actions.push(ActionButton {
                button,
                enabled: Cell::new(false),
                confirm: RefCell::new(None),
            });
        }
        let open_log = gtk::Button::builder()
            .label("Open log")
            .css_classes(["flat"])
            .visible(false)
            .build();
        open_log.update_property(&[gtk::accessible::Property::Label(&format!(
            "Open the log of job {}",
            job.id
        ))]);
        buttons.append(&open_log);
        // The chevron says the row opens something. It is decoration: no focus, and a screen reader skips it.
        let chevron = gtk::Image::builder()
            .icon_name("go-next-symbolic")
            .css_classes(["dim-label"])
            .valign(gtk::Align::Center)
            .accessible_role(gtk::AccessibleRole::Presentation)
            .build();
        let content = gtk::Box::builder()
            .spacing(12)
            .margin_top(8)
            .margin_bottom(8)
            .margin_start(12)
            .margin_end(12)
            .build();
        content.append(&lead);
        content.append(&text);
        content.append(&buttons);
        content.append(&chevron);
        let row = gtk::ListBoxRow::builder()
            .child(&content)
            .activatable(true)
            .css_classes(["aq-job-row"])
            // The sort function finds the row's rank by this name.
            .name(job.id.to_string())
            .build();
        let menu = gtk::PopoverMenu::from_model(None::<&gtk::gio::MenuModel>);
        menu.set_has_arrow(false);
        menu.set_halign(gtk::Align::Start);
        menu.set_parent(&row);
        let menu_actions = gtk::gio::SimpleActionGroup::new();
        row.insert_action_group("job", Some(&menu_actions));
        Self {
            row,
            group: Cell::new(group),
            glyph,
            position,
            title,
            detail,
            tags,
            shown_tags: RefCell::default(),
            shown_detail: RefCell::default(),
            tone: Cell::new(Tone::Neutral),
            actions,
            open_log,
            menu,
            menu_actions,
        }
    }

    /// The title the row shows.
    pub fn title_text(&self) -> String {
        self.title.label().to_string()
    }

    /// Everything but the detail line, which the clock updates each second.
    pub fn update(&self, job: &Job, clock: &Clock) {
        self.title.set_label(words::name(job));
        self.title.set_tooltip_text(Some(words::name(job)));
        self.tone.set(job.tone);
        self.glyph.set_icon_name(Some(icon_name(job.icon)));
        for tone in [Tone::Neutral, Tone::Positive, Tone::Caution, Tone::Critical] {
            self.glyph.remove_css_class(&style::tone_class(tone));
        }
        self.glyph.add_css_class(&style::tone_class(job.tone));
        let position = job.queue_position.filter(|_| job.list == List::Waiting);
        match position {
            Some(position) => {
                self.position.set_label(&position.to_string());
                self.position.set_visible(true);
                self.glyph.set_visible(false);
                self.position
                    .update_property(&[gtk::accessible::Property::Label(&format!(
                        "Position {position}"
                    ))]);
            }
            None => {
                self.position.set_visible(false);
                self.glyph.set_visible(true);
            }
        }
        let tags: Vec<(String, bool)> = job
            .tags
            .iter()
            .map(|tag| (tag.text.clone(), tag.accent))
            .collect();
        if *self.shown_tags.borrow() != tags {
            while let Some(child) = self.tags.first_child() {
                self.tags.remove(&child);
            }
            for (text, accent) in &tags {
                let chip = gtk::Label::builder()
                    .label(text)
                    .css_classes(["caption", "aq-tag"])
                    .ellipsize(gtk::pango::EllipsizeMode::Middle)
                    .max_width_chars(40)
                    .build();
                if *accent {
                    chip.add_css_class("aq-tag-accent");
                }
                let child = gtk::FlowBoxChild::builder()
                    .child(&chip)
                    .focusable(false)
                    .build();
                self.tags.append(&child);
            }
            self.tags.set_visible(!tags.is_empty());
            *self.shown_tags.borrow_mut() = tags;
        }
        self.row.set_tooltip_text(Some(&format!(
            "Show details and output for job #{}",
            job.id
        )));
        self.update_detail(job, clock);
        let states = [&job.actions.next, &job.actions.start, &job.actions.cancel];
        for (entry, action) in self.actions.iter().zip(states) {
            entry.button.set_visible(action.visible);
            entry.enabled.set(action.enabled);
            entry
                .button
                .set_tooltip_text(action.reason.as_deref().filter(|reason| !reason.is_empty()));
            *entry.confirm.borrow_mut() = action.confirm.as_ref().map(|c| {
                (
                    c.title.clone(),
                    c.body.clone(),
                    c.decline.clone(),
                    c.action.clone(),
                )
            });
        }
        // A finished job with a log opens it from the row, as on the Mac.
        self.open_log
            .set_visible(job.list == List::Finished && !job.log_path.is_empty());
    }

    /// The detail line, which depends on the clock for a running job.
    pub fn update_detail(&self, job: &Job, clock: &Clock) {
        let line = words::detail_line(job, clock);
        if *self.shown_detail.borrow() != line {
            while let Some(child) = self.detail.first_child() {
                self.detail.remove(&child);
            }
            for segment in &line {
                let label = gtk::Label::builder()
                    .label(&segment.text)
                    .css_classes(["caption", "numeric"])
                    .xalign(0.0)
                    .ellipsize(gtk::pango::EllipsizeMode::End)
                    .build();
                tone_label(&label, segment.tone.unwrap_or(Tone::Neutral));
                self.detail.append(&label);
            }
            // One name for a screen reader: the title and the whole line, as the Mac combines the row.
            let spoken: Vec<&str> = line.iter().map(|s| s.text.as_str()).collect();
            self.row
                .update_property(&[gtk::accessible::Property::Label(&format!(
                    "{}, {}",
                    words::name(job),
                    spoken.join(" ")
                ))]);
            *self.shown_detail.borrow_mut() = line;
        }
    }

    /// The detail line as text, and the tags, for the tests.
    #[doc(hidden)]
    pub fn detail_text(&self) -> String {
        self.shown_detail
            .borrow()
            .iter()
            .map(|s| s.text.as_str())
            .collect::<Vec<_>>()
            .join(" ")
    }

    #[doc(hidden)]
    pub fn tag_texts(&self) -> Vec<String> {
        self.shown_tags
            .borrow()
            .iter()
            .map(|(text, _)| text.clone())
            .collect()
    }

    #[doc(hidden)]
    pub fn glyph_shows_position(&self) -> Option<String> {
        self.position
            .is_visible()
            .then(|| self.position.label().to_string())
    }
}
