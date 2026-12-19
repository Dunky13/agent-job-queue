//! The main window: an `AdwNavigationSplitView` with the nine pages (spec section 1). The Queue
//! page renders Go's status as it is; the other pages are placeholders in `AdwPreferencesPage`s.
//! Click rule (ADR 0008): actions are trailing buttons; each one's visibility, state and
//! confirmation text come from Go's action state.

use crate::client::{Client, ClientError, parse_status};
use crate::model::{Job, Snapshot};
use crate::pages::{Page, SETTINGS_HEADING};
use crate::style;
use adw::prelude::*;
use gtk::glib;
use std::cell::RefCell;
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

pub struct Shell {
    pub window: adw::ApplicationWindow,
    pub sidebar: gtk::ListBox,
    pub split: adw::NavigationSplitView,
    stack: gtk::Stack,
    content: adw::NavigationPage,
    toasts: adw::ToastOverlay,
    queue_box: gtk::Box,
    source: Source,
    last: RefCell<Option<Snapshot>>,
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

        let stack = gtk::Stack::new();
        let queue_box = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .spacing(12)
            .margin_top(12)
            .margin_bottom(24)
            .margin_start(12)
            .margin_end(12)
            .build();
        let queue_scroll = gtk::ScrolledWindow::builder()
            .hscrollbar_policy(gtk::PolicyType::Never)
            .child(
                &adw::Clamp::builder()
                    .maximum_size(960)
                    .child(&queue_box)
                    .build(),
            )
            .build();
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
            queue_box,
            source,
            last: RefCell::new(None),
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

    /// Reads status off the main thread and renders it.
    pub fn refresh(self: &Rc<Self>) {
        let (shell, source) = (Rc::clone(self), self.source.clone());
        glib::spawn_future_local(async move {
            let result = gtk::gio::spawn_blocking(move || source.read()).await;
            match result {
                Ok(Ok(snapshot)) => shell.render(snapshot),
                Ok(Err(error)) => shell.render_error(&error.to_string()),
                Err(_) => shell.render_error("The status reader stopped unexpectedly."),
            }
        });
    }

    /// Renders one reading.
    pub fn render(self: &Rc<Self>, snapshot: Snapshot) {
        clear(&self.queue_box);
        let queue = &snapshot.queue;
        if let Some(text) = queue.paused_text.as_deref() {
            let banner = adw::Banner::new(text);
            banner.set_revealed(true);
            self.queue_box.append(&banner);
        }
        let summary = gtk::Box::builder()
            .orientation(gtk::Orientation::Horizontal)
            .spacing(12)
            .build();
        let word = gtk::Label::builder()
            .label(&queue.status_word)
            .css_classes(["title-3".to_string(), style::tone_class(&queue.tone)])
            .build();
        let counts = gtk::Label::builder()
            .label(&queue.active_text)
            .css_classes(["dim-label"])
            .build();
        summary.append(&word);
        summary.append(&counts);
        self.queue_box.append(&summary);
        for (list, title, note) in [
            ("running", "Running", ""),
            ("waiting", "Waiting", "In start order"),
            ("finished", "Finished", "Newest first"),
        ] {
            let jobs: Vec<&Job> = snapshot
                .jobs
                .iter()
                .filter(|job| job.list == list)
                .collect();
            if jobs.is_empty() {
                continue;
            }
            let group = adw::PreferencesGroup::builder()
                .title(title)
                .description(note)
                .build();
            for job in jobs {
                group.add(&self.job_row(job));
            }
            self.queue_box.append(&group);
        }
        if let Some(hook) = self.on_reading.borrow().as_ref() {
            hook(self.last.borrow().as_ref(), &snapshot);
        }
        *self.last.borrow_mut() = Some(snapshot);
    }

    fn render_error(&self, message: &str) {
        clear(&self.queue_box);
        let status = adw::StatusPage::builder()
            .icon_name("network-offline-symbolic")
            .title("Cannot load the queue")
            .description("Use Refresh to reconnect to agent-heavy.")
            .build();
        self.queue_box.append(&status);
        let banner = adw::Banner::new(message);
        banner.set_revealed(true);
        self.queue_box.append(&banner);
    }

    fn job_row(self: &Rc<Self>, job: &Job) -> adw::ActionRow {
        let tags: Vec<&str> = job.tags.iter().map(|tag| tag.text.as_str()).collect();
        let detail = if job.wait_detail.is_empty() {
            tags.join(" · ")
        } else {
            format!("{} · {}", job.wait_detail, tags.join(" · "))
        };
        let row = adw::ActionRow::builder()
            .title(glib::markup_escape_text(&job.title))
            .subtitle(glib::markup_escape_text(&detail))
            .build();
        let word = gtk::Label::builder()
            .label(&job.status_word)
            .valign(gtk::Align::Center)
            .css_classes([style::tone_class(&job.tone)])
            .build();
        row.add_suffix(&word);
        for (command, label, action) in [
            ("next", "Run next", &job.actions.next),
            ("last", "Move to end", &job.actions.last),
            ("start", "Start now", &job.actions.start),
            ("cancel", "Cancel", &job.actions.cancel),
        ] {
            if !action.visible {
                continue;
            }
            let button = gtk::Button::builder()
                .label(label)
                .valign(gtk::Align::Center)
                .css_classes(["flat"])
                .sensitive(action.enabled)
                .build();
            if let Some(reason) = action.reason.as_deref().filter(|reason| !reason.is_empty()) {
                button.set_tooltip_text(Some(reason));
            }
            let (shell, id, confirm) = (
                Rc::clone(self),
                job.id,
                action.confirm.as_ref().map(|c| {
                    (
                        c.title.clone(),
                        c.body.clone(),
                        c.decline.clone(),
                        c.action.clone(),
                    )
                }),
            );
            button.connect_clicked(move |button| {
                shell.act(button, command, id, confirm.clone(), command == "cancel")
            });
            row.add_suffix(&button);
        }
        row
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
            shell.refresh();
        });
    }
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

fn heading_row() -> gtk::ListBoxRow {
    let label = gtk::Label::builder()
        .label(SETTINGS_HEADING)
        .xalign(0.0)
        .margin_top(12)
        .margin_bottom(4)
        .css_classes(["heading", "dim-label"])
        .build();
    gtk::ListBoxRow::builder()
        .child(&label)
        .selectable(false)
        .activatable(false)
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

fn clear(container: &gtk::Box) {
    while let Some(child) = container.first_child() {
        container.remove(&child);
    }
}
