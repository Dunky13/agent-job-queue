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

/// Every trailing button in the row's order: command, visible label, accessible label and the icon it shows instead of its
/// label when the row is narrow, as the Mac's `RowAction` does. The shared copy's `actions` are `ROW_ACTIONS`; Pause and
/// Resume are Go's `pause` and `resume` actions, worded by its `jobState`, and sit before Cancel as on the Mac.
pub const ROW_BUTTONS: [(&str, &str, &str, &str); 5] = [
    ("next", "Run next", "Run job {} next", "go-top-symbolic"),
    (
        "start",
        "Start now",
        "Start job {} now",
        "media-playback-start-symbolic",
    ),
    (
        "pause-job",
        "Pause",
        "Pause job {}",
        "media-playback-pause-symbolic",
    ),
    (
        "resume-job",
        "Resume",
        "Resume job {}",
        "media-playback-start-symbolic",
    ),
    ("cancel", "Cancel", "Cancel job {}", "window-close-symbolic"),
];
/// The menu's words for Pause and Resume, as the shared copy's `queueRows.jobState` words them.
pub const PAUSE_MENU: &str = "Pause job";
pub const RESUME_MENU: &str = "Resume job";
/// The Mac's words for moving several waiting jobs at once (`QueueSection.swift`).
pub const PICK_HELP: &str = "Select to move together with other waiting jobs";
pub const CLEAR: &str = "Clear";
/// Command, label, help and the icon a narrow page shows instead of the label.
pub const MOVES: [(&str, &str, &str, &str); 2] = [
    (
        "next",
        "Move to top",
        "Run the selected jobs next, in the order they have",
        "go-top-symbolic",
    ),
    (
        "last",
        "Move to end",
        "Run the selected jobs last, in the order they have",
        "go-bottom-symbolic",
    ),
];
const OPEN_LOG_ICON: &str = "document-open-symbolic";
const OPEN_LOG_LABEL: &str = "Open log";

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
    /// What a screen reader is told for the row, which leaves the ticking elapsed time out.
    shown_name: RefCell<String>,
    /// Below the Mac's labelled-actions width the buttons show their icon; the words move to the tooltip.
    compact: Cell<bool>,
    /// Go's reason for each button (Run next, Start now, Pause, Resume, Cancel, Open log) when it is refused.
    reasons: RefCell<[Option<String>; 6]>,
    tone: Cell<Tone>,
    pub actions: Vec<ActionButton>,
    pub open_log: gtk::Button,
    /// Picks a waiting job to move together with others; shown while that is possible (the window decides).
    pub pick: gtk::CheckButton,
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
        for (command, label, spoken, _) in ROW_BUTTONS {
            let button = gtk::Button::builder()
                .label(label)
                .css_classes(["flat"])
                .build();
            button.update_property(&[gtk::accessible::Property::Label(
                &spoken.replace("{}", &job.id.to_string()),
            )]);
            // Cancel is the destructive action: its text takes the critical tone, as the Mac's role does.
            if command == "cancel" {
                button.add_css_class(&style::tone_class(Tone::Critical));
            }
            buttons.append(&button);
            actions.push(ActionButton {
                button,
                enabled: Cell::new(false),
                confirm: RefCell::new(None),
            });
        }
        let open_log = gtk::Button::builder()
            .label(OPEN_LOG_LABEL)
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
        let pick = gtk::CheckButton::builder()
            .valign(gtk::Align::Center)
            .tooltip_text(PICK_HELP)
            .visible(false)
            .build();
        pick.update_property(&[gtk::accessible::Property::Label(&format!(
            "Select job {}",
            job.id
        ))]);
        let content = gtk::Box::builder()
            .spacing(12)
            .margin_top(8)
            .margin_bottom(8)
            .margin_start(12)
            .margin_end(12)
            .build();
        content.append(&pick);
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
            shown_name: RefCell::default(),
            compact: Cell::new(false),
            reasons: RefCell::default(),
            tone: Cell::new(Tone::Neutral),
            actions,
            open_log,
            pick,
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
        let states = [
            &job.actions.next,
            &job.actions.start,
            &job.actions.pause,
            &job.actions.resume,
            &job.actions.cancel,
        ];
        for (entry, action) in self.actions.iter().zip(states) {
            entry.button.set_visible(action.visible);
            entry.enabled.set(action.enabled);
            *entry.confirm.borrow_mut() = action.confirm.as_ref().map(|c| {
                (
                    c.title.clone(),
                    c.body.clone(),
                    c.decline.clone(),
                    c.action.clone(),
                )
            });
        }
        // Open log is Go's action too: it shows for a finished job that kept a log.
        self.open_log.set_visible(job.actions.open_log.visible);
        self.open_log.set_sensitive(job.actions.open_log.enabled);
        {
            let mut reasons = self.reasons.borrow_mut();
            for (slot, action) in reasons.iter_mut().zip([
                &job.actions.next,
                &job.actions.start,
                &job.actions.pause,
                &job.actions.resume,
                &job.actions.cancel,
                &job.actions.open_log,
            ]) {
                *slot = action.reason.clone().filter(|reason| !reason.is_empty());
            }
        }
        self.apply_compact();
    }

    /// Whether the row is narrow: the buttons then show their icons, and the words are their tooltips.
    pub fn set_compact(&self, compact: bool) {
        if self.compact.replace(compact) != compact {
            self.apply_compact();
        }
    }

    fn apply_compact(&self) {
        let compact = self.compact.get();
        let reasons = self.reasons.borrow();
        for (index, (entry, (_, label, _, icon))) in
            self.actions.iter().zip(ROW_BUTTONS).enumerate()
        {
            if compact {
                entry.button.set_icon_name(icon);
            } else {
                entry.button.set_label(label);
            }
            entry
                .button
                .set_tooltip_text(reasons[index].as_deref().or(compact.then_some(label)));
        }
        if compact {
            self.open_log.set_icon_name(OPEN_LOG_ICON);
        } else {
            self.open_log.set_label(OPEN_LOG_LABEL);
        }
        self.open_log
            .set_tooltip_text(reasons[5].as_deref().or(compact.then_some(OPEN_LOG_LABEL)));
    }

    /// The detail line, which depends on the clock for a running job.
    pub fn update_detail(&self, job: &Job, clock: &Clock) {
        let line = words::detail_line(job, clock);
        if *self.shown_detail.borrow() != line {
            // A running job's time changes each second: the labels stay, so that a tooltip on one stays up.
            let same_shape = {
                let shown = self.shown_detail.borrow();
                shown.len() == line.len()
                    && shown
                        .iter()
                        .zip(&line)
                        .all(|(old, new)| old.tone == new.tone && old.live == new.live)
            };
            if same_shape {
                let mut child = self.detail.first_child();
                for segment in &line {
                    let Some(label) = child.and_downcast::<gtk::Label>() else {
                        break;
                    };
                    label.set_label(&segment.text);
                    if label.tooltip_text().as_deref() != segment.help.as_deref() {
                        label.set_tooltip_text(segment.help.as_deref());
                    }
                    child = label.next_sibling();
                }
                *self.shown_detail.borrow_mut() = line.clone();
            }
        }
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
                label.set_tooltip_text(segment.help.as_deref());
                self.detail.append(&label);
            }
            *self.shown_detail.borrow_mut() = line;
        }
        // One name for a screen reader (`rowName` in the shared copy): the position, the name, the status when the line
        // leaves it out, the line's parts and the tags, joined with ", ", empty parts skipped. The ticking elapsed time is
        // left out so it is not read again each second, and so are the line's "·" separators.
        let mut parts = Vec::new();
        if let Some(position) = job.queue_position.filter(|_| job.list == List::Waiting) {
            parts.push(format!("Position {position}"));
        }
        parts.push(words::name(job).to_string());
        if !job.status_in_line {
            parts.push(job.status_word.clone());
        }
        parts.extend(
            self.shown_detail
                .borrow()
                .iter()
                .filter(|s| !s.live)
                .map(|s| s.text.trim().trim_start_matches('·').trim().to_string()),
        );
        parts.extend(
            self.shown_tags
                .borrow()
                .iter()
                .map(|(text, _)| text.clone()),
        );
        parts.retain(|part| !part.is_empty());
        let name = parts.join(", ");
        if *self.shown_name.borrow() != name {
            self.row
                .update_property(&[gtk::accessible::Property::Label(&name)]);
            *self.shown_name.borrow_mut() = name;
        }
    }

    /// The words of the visible trailing buttons, whether they show the words or only their icons.
    #[doc(hidden)]
    pub fn button_labels(&self) -> Vec<String> {
        self.actions
            .iter()
            .zip(ROW_BUTTONS)
            .filter(|(entry, _)| entry.button.is_visible())
            .map(|(_, (_, label, _, _))| label.to_string())
            .chain(
                self.open_log
                    .is_visible()
                    .then(|| OPEN_LOG_LABEL.to_string()),
            )
            .collect()
    }

    #[doc(hidden)]
    pub fn accessible_name(&self) -> String {
        self.shown_name.borrow().clone()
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

/// What the picked waiting jobs can do together, below the lists so the first pick does not shift the rows under the pointer.
pub struct SelectionBar {
    pub widget: gtk::ActionBar,
    /// Go's refusal of a move, whole: a toast cuts a long one off. It sits on the bar, where the person is looking.
    pub refused: gtk::Label,
    pub count: gtk::Label,
    pub clear: gtk::Button,
    /// Move to top and Move to end, in the order of `MOVES`.
    pub moves: [gtk::Button; 2],
}

impl SelectionBar {
    pub fn new() -> Self {
        let widget = gtk::ActionBar::builder().revealed(false).build();
        let count = gtk::Label::builder().css_classes(["numeric"]).build();
        widget.pack_start(&count);
        // One box, so Tab walks the buttons in the order they are drawn.
        let buttons = gtk::Box::builder().spacing(6).build();
        let clear = gtk::Button::with_label(CLEAR);
        buttons.append(&clear);
        let moves = MOVES.map(|(_, label, help, _)| {
            let button = gtk::Button::builder()
                .label(label)
                .tooltip_text(help)
                .build();
            button.update_property(&[gtk::accessible::Property::Label(label)]);
            buttons.append(&button);
            button
        });
        widget.pack_end(&buttons);
        let refused = gtk::Label::builder()
            .css_classes(["caption", "error"])
            .wrap(true)
            .xalign(0.0)
            .margin_top(6)
            .margin_start(12)
            .margin_end(12)
            .visible(false)
            .build();
        Self {
            widget,
            refused,
            count,
            clear,
            moves,
        }
    }

    /// On a narrow page the moves show their icons, as the rows' buttons do, so the bar fits 360 px.
    pub fn set_compact(&self, compact: bool) {
        for (button, (_, label, _, icon)) in self.moves.iter().zip(MOVES) {
            if compact {
                button.set_icon_name(icon);
                // GTK keeps naming the button by the label it just dropped, which outranks the name set in `new`.
                button.reset_relation(gtk::AccessibleRelation::LabelledBy);
            } else {
                button.set_label(label);
            }
        }
    }
}

impl Default for SelectionBar {
    fn default() -> Self {
        Self::new()
    }
}
