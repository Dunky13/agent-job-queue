//! The main window: an `AdwNavigationSplitView` with the nine pages (spec section 1). The Queue
//! page renders Go's status as it is; the other pages are placeholders in `AdwPreferencesPage`s.
//! Click rule (ADR 0008): actions are trailing buttons; each one's visibility, state and
//! confirmation text come from Go's action state.
//!
//! Refreshing is single-flight and updates rows in place by job id, so a read that lands while a
//! row has focus never replaces the row, and a screen reader keeps its place.

use crate::client::{Client, ClientError, parse_status};
use crate::model::{Job, List, Snapshot, Tone};
use crate::pages::{Page, SETTINGS_HEADING};
use crate::style;
use adw::prelude::*;
use gtk::glib;
use std::cell::{Cell, RefCell};
use std::collections::HashMap;
use std::rc::Rc;

/// Where status comes from: the real controller, or a recorded reading for screenshots and tests.
#[derive(Clone)]
pub enum Source {
    Live(Client),
    Fixture(Vec<u8>),
}

impl Source {
    pub fn read(&self) -> Result<Snapshot, ClientError> {
        match self {
            Source::Live(client) => client.status(),
            Source::Fixture(bytes) => parse_status(bytes),
        }
    }
}

/// Told of each reading with the one before it.
pub type ReadingHook = Box<dyn Fn(Option<&Snapshot>, &Snapshot)>;

/// A confirmation's title, body, decline and accept words, all Go's.
type Confirmation = (String, String, String, String);

/// The four row actions, in the order the Mac lists them: command, visible label, accessible label.
const ROW_ACTIONS: [(&str, &str, &str); 4] = [
    ("next", "Run next", "Run job {} next"),
    ("last", "Move to end", "Move job {} to end"),
    ("start", "Start now", "Start job {} now"),
    ("cancel", "Cancel", "Cancel job {}"),
];

const GROUPS: [(List, &str, &str); 3] = [
    (List::Running, "Running", ""),
    (List::Waiting, "Waiting", "In start order"),
    (List::Finished, "Finished", "Newest first"),
];

struct ActionButton {
    button: gtk::Button,
    enabled: Cell<bool>,
    confirm: RefCell<Option<Confirmation>>,
}

struct JobRow {
    row: adw::ActionRow,
    word: gtk::Label,
    tone: Cell<Tone>,
    actions: Vec<ActionButton>,
}

pub struct Shell {
    pub window: adw::ApplicationWindow,
    pub sidebar: gtk::ListBox,
    pub split: adw::NavigationSplitView,
    stack: gtk::Stack,
    content: adw::NavigationPage,
    toasts: adw::ToastOverlay,
    banner: adw::Banner,
    summary: gtk::Box,
    word: gtk::Label,
    counts: gtk::Label,
    groups: Vec<adw::PreferencesGroup>,
    error_page: adw::StatusPage,
    error_banner: adw::Banner,
    rows: RefCell<HashMap<i64, JobRow>>,
    orders: RefCell<Vec<Vec<i64>>>,
    source: Source,
    last: RefCell<Option<Snapshot>>,
    refreshing: Cell<bool>,
    refresh_again: Cell<bool>,
    reads: Cell<u32>,
    /// A job action is in flight: every action is off until it ends.
    busy: Cell<bool>,
    /// The last read failed: the rows shown are the last received, and their actions are off.
    offline: Cell<bool>,
    /// Told of each reading with the one before it: the tray and the notifications follow it.
    pub on_reading: RefCell<Option<ReadingHook>>,
}

impl Shell {
    pub fn new(app: &adw::Application, source: Source) -> Rc<Self> {
        let sidebar = gtk::ListBox::builder()
            .selection_mode(gtk::SelectionMode::Single)
            .css_classes(["navigation-sidebar"])
            .build();
        for page in Page::SECTIONS {
            sidebar.append(&page_row(page));
        }
        sidebar.append(&heading_row());
        for page in Page::SETTINGS {
            sidebar.append(&page_row(page));
        }
        let sidebar_bar = adw::HeaderBar::new();
        // The only visible Quit in background mode, where there is no tray.
        let menu = gtk::gio::Menu::new();
        menu.append(Some("Settings…"), Some("app.settings"));
        menu.append(Some("Quit"), Some("app.quit"));
        let menu_button = gtk::MenuButton::builder()
            .icon_name("open-menu-symbolic")
            .menu_model(&menu)
            .primary(true)
            .tooltip_text("Main menu")
            .build();
        menu_button.update_property(&[gtk::accessible::Property::Label("Main menu")]);
        sidebar_bar.pack_end(&menu_button);
        let sidebar_view = adw::ToolbarView::new();
        sidebar_view.add_top_bar(&sidebar_bar);
        sidebar_view.set_content(Some(
            &gtk::ScrolledWindow::builder()
                .child(&sidebar)
                .hscrollbar_policy(gtk::PolicyType::Never)
                .build(),
        ));
        let sidebar_page = adw::NavigationPage::builder()
            .title("Agent Queue")
            .child(&sidebar_view)
            .build();

        let queue_box = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .spacing(12)
            .margin_top(12)
            .margin_bottom(24)
            .margin_start(12)
            .margin_end(12)
            .build();
        let banner = adw::Banner::new("");
        let word = gtk::Label::builder().css_classes(["title-3"]).build();
        let counts = gtk::Label::builder()
            .css_classes([style::tone_class(Tone::Neutral)])
            .build();
        let summary = gtk::Box::builder()
            .orientation(gtk::Orientation::Horizontal)
            .spacing(12)
            .visible(false)
            .build();
        summary.append(&word);
        summary.append(&counts);
        let error_page = adw::StatusPage::builder()
            .icon_name("network-offline-symbolic")
            .title("Cannot load the queue")
            .description("Use Refresh to reconnect to agent-heavy.")
            .visible(false)
            .build();
        let error_banner = adw::Banner::new("");
        queue_box.append(&banner);
        queue_box.append(&error_banner);
        queue_box.append(&summary);
        queue_box.append(&error_page);
        let groups: Vec<adw::PreferencesGroup> = GROUPS
            .iter()
            .map(|(_, title, note)| {
                let group = adw::PreferencesGroup::builder()
                    .title(*title)
                    .description(*note)
                    .visible(false)
                    .build();
                queue_box.append(&group);
                group
            })
            .collect();
        let queue_scroll = gtk::ScrolledWindow::builder()
            .hscrollbar_policy(gtk::PolicyType::Never)
            .child(
                &adw::Clamp::builder()
                    .maximum_size(960)
                    .child(&queue_box)
                    .build(),
            )
            .build();
        let stack = gtk::Stack::new();
        stack.add_named(&queue_scroll, Some(Page::Queue.title()));
        for page in Page::all().filter(|page| *page != Page::Queue) {
            stack.add_named(&placeholder(page), Some(page.title()));
        }
        let toasts = adw::ToastOverlay::new();
        toasts.set_child(Some(&stack));
        let refresh = gtk::Button::builder()
            .icon_name("view-refresh-symbolic")
            .tooltip_text("Refresh")
            .action_name("win.refresh")
            .build();
        refresh.update_property(&[gtk::accessible::Property::Label("Refresh")]);
        let content_bar = adw::HeaderBar::new();
        content_bar.pack_end(&refresh);
        let content_view = adw::ToolbarView::new();
        content_view.add_top_bar(&content_bar);
        content_view.set_content(Some(&toasts));
        let content = adw::NavigationPage::builder()
            .title(Page::Queue.title())
            .child(&content_view)
            .build();

        let split = adw::NavigationSplitView::builder()
            .sidebar(&sidebar_page)
            .content(&content)
            .build();
        let window = adw::ApplicationWindow::builder()
            .application(app)
            .title("Agent Queue")
            .default_width(960)
            .default_height(680)
            .content(&split)
            .build();
        let narrow = adw::Breakpoint::new(adw::BreakpointCondition::new_length(
            adw::BreakpointConditionLengthType::MaxWidth,
            400.0,
            adw::LengthUnit::Sp,
        ));
        narrow.add_setter(&split, "collapsed", Some(&true.to_value()));
        window.add_breakpoint(narrow);
        style::follow_appearance(&window);
        // Closing the window never stops the queue or the app: it hides (spec section 2, app presence).
        window.connect_close_request(|window| {
            window.set_visible(false);
            glib::Propagation::Stop
        });

        let shell = Rc::new(Self {
            window,
            sidebar,
            split,
            stack,
            content,
            toasts,
            banner,
            summary,
            word,
            counts,
            groups,
            error_page,
            error_banner,
            rows: RefCell::default(),
            orders: RefCell::new(vec![Vec::new(); GROUPS.len()]),
            source,
            last: RefCell::new(None),
            refreshing: Cell::new(false),
            refresh_again: Cell::new(false),
            reads: Cell::new(0),
            busy: Cell::new(false),
            offline: Cell::new(false),
            on_reading: RefCell::new(None),
        });
        let weak = Rc::downgrade(&shell);
        shell.sidebar.connect_row_selected(move |_, row| {
            if let (Some(shell), Some(row)) = (weak.upgrade(), row) {
                if let Some(page) =
                    Page::all().find(|page| page.title() == row.widget_name().as_str())
                {
                    shell.show(page);
                    shell.split.set_show_content(true);
                }
            }
        });
        if let Some(row) = shell.sidebar.row_at_index(0) {
            shell.sidebar.select_row(Some(&row));
        }
        let weak = Rc::downgrade(&shell);
        let action = gtk::gio::SimpleAction::new("refresh", None);
        action.connect_activate(move |_, _| {
            if let Some(shell) = weak.upgrade() {
                shell.refresh();
            }
        });
        shell.window.add_action(&action);
        app.set_accels_for_action("win.refresh", &["<Control>r"]);
        shell
    }

    pub fn show(&self, page: Page) {
        self.stack.set_visible_child_name(page.title());
        self.content.set_title(page.title());
        if let Some(row) = self.sidebar.row_at_index(index_of(page)) {
            self.sidebar.select_row(Some(&row));
        }
    }

    pub fn toast(&self, text: &str) {
        self.toasts.add_toast(adw::Toast::new(text));
    }

    pub fn snapshot_ref(&self) -> std::cell::Ref<'_, Option<Snapshot>> {
        self.last.borrow()
    }

    pub fn is_refreshing(&self) -> bool {
        self.refreshing.get()
    }

    /// How many status reads this window has started; a test reads it to see reads coalesce.
    pub fn reads_started(&self) -> u32 {
        self.reads.get()
    }

    /// Reads status off the main thread and renders it. Only one read is ever in flight: a request
    /// that arrives meanwhile is remembered and served by one more read when the first ends, so
    /// readings render in the order they were taken.
    pub fn refresh(self: &Rc<Self>) {
        if self.refreshing.replace(true) {
            self.refresh_again.set(true);
            return;
        }
        self.reads.set(self.reads.get() + 1);
        let (shell, source) = (Rc::clone(self), self.source.clone());
        glib::spawn_future_local(async move {
            let result = gtk::gio::spawn_blocking(move || source.read()).await;
            match result {
                Ok(Ok(snapshot)) => shell.render(snapshot),
                Ok(Err(error)) => shell.render_error(&error.to_string()),
                Err(_) => shell.render_error("The status reader stopped unexpectedly."),
            }
            shell.refreshing.set(false);
            if shell.refresh_again.replace(false) {
                shell.refresh();
            }
        });
    }

    /// Renders one reading in place: rows are reused by job id, so focus survives.
    pub fn render(self: &Rc<Self>, snapshot: Snapshot) {
        self.offline.set(false);
        self.error_banner.set_revealed(false);
        self.error_page.set_visible(false);
        let queue = &snapshot.queue;
        match queue.paused_text.as_deref() {
            Some(text) => {
                self.banner.set_title(text);
                self.banner.set_revealed(true);
            }
            None => self.banner.set_revealed(false),
        }
        self.summary.set_visible(true);
        set_tone(&self.word, None, queue.tone);
        self.word.set_label(&queue.status_word);
        self.counts.set_label(&queue.active_text);
        let mut rows = self.rows.borrow_mut();
        let mut orders = self.orders.borrow_mut();
        for (index, (list, _, _)) in GROUPS.iter().enumerate() {
            let group = &self.groups[index];
            let jobs: Vec<&Job> = snapshot.jobs.iter().filter(|j| j.list == *list).collect();
            let wanted: Vec<i64> = jobs.iter().map(|job| job.id).collect();
            // Rows that left this list go; the rest keep their widgets.
            for id in orders[index].iter().filter(|id| !wanted.contains(id)) {
                if let Some(gone) = rows.remove(id) {
                    group.remove(&gone.row);
                }
            }
            let kept: Vec<i64> = orders[index]
                .iter()
                .copied()
                .filter(|id| wanted.contains(id))
                .collect();
            // New jobs at the end keep every existing widget where it is; a reorder rebuilds the list.
            let in_order = wanted.starts_with(&kept);
            if !in_order {
                for id in &kept {
                    if let Some(row) = rows.get(id) {
                        group.remove(&row.row);
                    }
                }
            }
            let present: Vec<i64> = if in_order { kept } else { Vec::new() };
            for job in &jobs {
                let row = rows.entry(job.id).or_insert_with(|| self.new_row(job));
                self.update_row(row, job);
                if !present.contains(&job.id) {
                    group.add(&row.row);
                }
            }
            orders[index] = wanted;
            group.set_visible(!jobs.is_empty());
        }
        drop((rows, orders));
        self.apply_sensitivity();
        if let Some(hook) = self.on_reading.borrow().as_ref() {
            hook(self.last.borrow().as_ref(), &snapshot);
        }
        *self.last.borrow_mut() = Some(snapshot);
    }

    fn render_error(&self, message: &str) {
        if self.last.borrow().is_some() {
            // The rows stay as last received, with their actions off, as on the Mac.
            self.offline.set(true);
            self.error_banner.set_title(&format!(
                "{message} Showing the last received queue. Actions are disabled."
            ));
            self.error_banner.set_revealed(true);
            self.apply_sensitivity();
            return;
        }
        self.error_page.set_visible(true);
        self.error_banner.set_title(message);
        self.error_banner.set_revealed(true);
    }

    fn new_row(self: &Rc<Self>, job: &Job) -> JobRow {
        let row = adw::ActionRow::builder()
            .use_markup(false)
            .title_lines(0)
            .build();
        let word = gtk::Label::builder().valign(gtk::Align::Center).build();
        row.add_suffix(&word);
        let mut actions = Vec::new();
        for (command, label, spoken) in ROW_ACTIONS {
            let button = gtk::Button::builder()
                .label(label)
                .valign(gtk::Align::Center)
                .css_classes(["flat"])
                .build();
            button.update_property(&[gtk::accessible::Property::Label(
                &spoken.replace("{}", &job.id.to_string()),
            )]);
            let entry = ActionButton {
                button: button.clone(),
                enabled: Cell::new(false),
                confirm: RefCell::new(None),
            };
            let (weak, id) = (Rc::downgrade(self), job.id);
            button.connect_clicked(move |button| {
                let Some(shell) = weak.upgrade() else { return };
                let confirm = shell
                    .rows
                    .borrow()
                    .get(&id)
                    .and_then(|row| {
                        row.actions
                            .iter()
                            .find(|a| &a.button == button)
                            .map(|a| a.confirm.borrow().clone())
                    })
                    .flatten();
                shell.act(button, command, id, confirm, command == "cancel");
            });
            row.add_suffix(&button);
            actions.push(entry);
        }
        JobRow {
            row,
            word,
            tone: Cell::new(Tone::Neutral),
            actions,
        }
    }

    fn update_row(&self, row: &JobRow, job: &Job) {
        let tags: Vec<&str> = job.tags.iter().map(|tag| tag.text.as_str()).collect();
        let detail = if job.wait_detail.is_empty() {
            tags.join(" · ")
        } else {
            format!("{} · {}", job.wait_detail, tags.join(" · "))
        };
        row.row.set_title(&job.title);
        row.row.set_subtitle(&detail);
        set_tone(&row.word, Some(row.tone.replace(job.tone)), job.tone);
        row.word.set_label(&job.status_word);
        let states = [
            &job.actions.next,
            &job.actions.last,
            &job.actions.start,
            &job.actions.cancel,
        ];
        for (entry, action) in row.actions.iter().zip(states) {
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
    }

    fn apply_sensitivity(&self) {
        let allowed = !self.busy.get() && !self.offline.get();
        for row in self.rows.borrow().values() {
            for entry in &row.actions {
                entry.button.set_sensitive(allowed && entry.enabled.get());
            }
        }
    }

    /// Whether row actions are off because one is in flight or the last read failed.
    pub fn actions_locked(&self) -> bool {
        self.busy.get() || self.offline.get()
    }

    /// Sends one job action, asking first when Go gave it a confirmation.
    fn act(
        self: &Rc<Self>,
        from: &gtk::Button,
        command: &'static str,
        id: i64,
        confirm: Option<Confirmation>,
        destructive: bool,
    ) {
        if self.actions_locked() {
            return;
        }
        let Some((title, body, decline, accept)) = confirm else {
            self.send(command, id);
            return;
        };
        let dialog = adw::AlertDialog::new(Some(&title), Some(&body));
        dialog.add_response("decline", &decline);
        dialog.add_response("accept", &accept);
        dialog.set_response_appearance(
            "accept",
            if destructive {
                adw::ResponseAppearance::Destructive
            } else {
                adw::ResponseAppearance::Suggested
            },
        );
        // Destructive is never the default button (spec section 2).
        dialog.set_default_response(Some("decline"));
        dialog.set_close_response("decline");
        let shell = Rc::clone(self);
        dialog.connect_response(None, move |_, response| {
            if response == "accept" {
                shell.send(command, id);
            }
        });
        dialog.present(Some(from));
    }

    fn send(self: &Rc<Self>, command: &'static str, id: i64) {
        self.busy.set(true);
        self.apply_sensitivity();
        let (shell, source) = (Rc::clone(self), self.source.clone());
        glib::spawn_future_local(async move {
            let result = gtk::gio::spawn_blocking(move || match source {
                Source::Live(client) => client.job_action(command, id),
                Source::Fixture(_) => Err(ClientError::Unavailable(
                    "A recorded status cannot change the queue.".into(),
                )),
            })
            .await;
            match result {
                Ok(Ok(message)) => shell.toast(&message),
                Ok(Err(error)) => shell.toast(&error.to_string()),
                Err(_) => shell.toast("The action stopped unexpectedly."),
            }
            shell.busy.set(false);
            shell.apply_sensitivity();
            shell.refresh();
        });
    }
}

/// Puts the token class for `tone` on a label and takes the previous one off.
fn set_tone(label: &gtk::Label, previous: Option<Tone>, tone: Tone) {
    if let Some(previous) = previous {
        label.remove_css_class(&style::tone_class(previous));
    } else {
        for tone in [Tone::Neutral, Tone::Positive, Tone::Caution, Tone::Critical] {
            label.remove_css_class(&style::tone_class(tone));
        }
    }
    label.add_css_class(&style::tone_class(tone));
}

fn index_of(page: Page) -> i32 {
    let position = Page::all().position(|p| p == page).unwrap_or(0);
    // The Settings heading row sits between the sections and the settings pages.
    i32::try_from(if Page::SECTIONS.contains(&page) {
        position
    } else {
        position + 1
    })
    .unwrap_or(0)
}

fn page_row(page: Page) -> gtk::ListBoxRow {
    let content = gtk::Box::builder()
        .orientation(gtk::Orientation::Horizontal)
        .spacing(12)
        .margin_top(8)
        .margin_bottom(8)
        .build();
    content.append(&gtk::Image::from_icon_name(page.icon()));
    content.append(&gtk::Label::new(Some(page.title())));
    gtk::ListBoxRow::builder()
        .child(&content)
        .name(page.title())
        .build()
}

/// The Settings heading: a label the screen reader announces as a heading, which the keyboard skips.
fn heading_row() -> gtk::ListBoxRow {
    let label = gtk::Label::builder()
        .label(SETTINGS_HEADING)
        .xalign(0.0)
        .margin_top(12)
        .margin_bottom(4)
        .accessible_role(gtk::AccessibleRole::Heading)
        .css_classes(["heading", style::tone_class(Tone::Neutral).as_str()])
        .build();
    gtk::ListBoxRow::builder()
        .child(&label)
        .selectable(false)
        .activatable(false)
        .focusable(false)
        .build()
}

/// A page without content yet, or one that does not apply here, in the shape its real page will have.
fn placeholder(page: Page) -> adw::PreferencesPage {
    let group = adw::PreferencesGroup::builder()
        .title(page.subtitle())
        .build();
    let row = adw::ActionRow::builder().title(page.placeholder()).build();
    row.set_title_lines(0);
    group.add(&row);
    let preferences = adw::PreferencesPage::new();
    preferences.add(&group);
    preferences
}
