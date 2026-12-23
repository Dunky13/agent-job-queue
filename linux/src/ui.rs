//! The main window: an `AdwNavigationSplitView` with the nine pages (spec section 1). The Queue
//! page renders Go's status as it is; the other pages are placeholders in `AdwPreferencesPage`s.
//! Click rule (ADR 0008): actions are trailing buttons; each one's visibility, state and
//! confirmation text come from Go's action state.
//!
//! Refreshing is single-flight and updates rows in place by job id, so a read that lands while a
//! row has focus never replaces the row, and a screen reader keeps its place.

use crate::client::{Client, ClientError, parse_status};
use crate::desktop::{self, Request};
use crate::detail::{Detail, Hooks};
use crate::model::{Job, List, Snapshot, Tone};
use crate::pages::{Page, SETTINGS_HEADING};
use crate::rows::{Confirmation, JobRow, ROW_ACTIONS};
use crate::style;
use crate::words::{self, Clock};
use adw::prelude::*;
use gtk::{gdk, gio, glib};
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

const GROUPS: [(List, &str, &str); 3] = [
    (List::Running, "Running", ""),
    (List::Waiting, "Waiting", "In start order"),
    (List::Finished, "Finished", "Newest first"),
];

/// What one Queue row shows, read from the widget tree, for the tests that check a render against Go's reading.
#[doc(hidden)]
#[derive(Debug, PartialEq, Eq)]
pub struct RowReport {
    pub id: i64,
    pub title: String,
    /// The index into the Running, Waiting, Finished groups the row sits in.
    pub group: usize,
    /// Whether the row's widget really is inside that group's widget.
    pub inside_group: bool,
    /// The labels of the visible action buttons, in order.
    pub buttons: Vec<String>,
    /// The confirmation title the Cancel button would ask, if it has one.
    pub cancel_confirm: Option<String>,
    /// The detail line, the tags, the waiting position shown in place of the glyph, and whether the fold shows the row.
    pub detail: String,
    pub tags: Vec<String>,
    pub position: Option<String>,
    pub shown: bool,
}

/// What an empty list says: a symbol, what is missing and how it fills (the Mac's `EmptyState`).
struct Empty {
    widget: gtk::Box,
    icon: gtk::Image,
    title: gtk::Label,
    message: gtk::Label,
    snippet: gtk::Box,
}

/// The command a new person runs through the queue, which the Running list offers to copy.
const SNIPPET: &str = "agent-heavy run -- <command>";

pub struct Shell {
    pub window: adw::ApplicationWindow,
    pub sidebar: gtk::ListBox,
    pub split: adw::NavigationSplitView,
    stack: gtk::Stack,
    content: adw::NavigationPage,
    toasts: adw::ToastOverlay,
    /// The Queue page's header bar, whose end holds the window controls: it must lie inside the window.
    content_bar: adw::HeaderBar,
    refresh: gtk::Button,
    banner: adw::Banner,
    summary: gtk::Box,
    word: gtk::Label,
    counts: gtk::Label,
    groups: Vec<adw::PreferencesGroup>,
    group_counts: Vec<gtk::Label>,
    empties: Vec<Empty>,
    /// Past a few waiting jobs the rest fold away, so Finished and its failures stay in reach.
    fold: gtk::Button,
    show_all_waiting: Cell<bool>,
    /// The page is narrow: the rows' buttons show icons, not words.
    compact: Cell<bool>,
    /// A test fixes the buttons' look whatever the window's width.
    compact_pin: Cell<Option<bool>>,
    /// The selected job's detail, in the window's inspector.
    inspector: adw::OverlaySplitView,
    /// The widget inside the inspector that last had focus, so a resize that moves the inspector gives it back.
    restore_target: glib::WeakRef<gtk::Widget>,
    /// A layout change moved focus and it is being put back (see `restore_focus_after_paint`).
    restore_pending: Cell<bool>,
    /// The `collapsed` value last seen, so only a real change starts a focus restore.
    collapsed_seen: Cell<bool>,
    /// The same for the navigation split view, whose collapsing also moves the page's widgets.
    split_collapsed_seen: Cell<bool>,
    /// The person pressed a key or a button while focus was being put back: it stops, and takes nothing back.
    restore_cancelled: Cell<bool>,
    /// The window itself is hiding the inspector (the page is not Queue), which is not the person closing it.
    hiding_inspector: Cell<bool>,
    /// `after-paint` handlers of the focus restoring that are connected right now (none when it is not running).
    restore_handlers: Cell<u32>,
    detail: Rc<Detail>,
    selected: Cell<Option<i64>>,
    /// A test replaces how the desktop is asked; the window's own carries the requests out.
    desktop_hook: RefCell<Option<desktop::Handler>>,
    /// The list box inside each group: rows are sorted in place by Go's order, never detached to reorder.
    lists: Vec<gtk::ListBox>,
    ranks: Vec<Rc<RefCell<HashMap<i64, usize>>>>,
    error_page: adw::StatusPage,
    error_banner: adw::Banner,
    rows: RefCell<HashMap<i64, JobRow>>,
    sent: Cell<u32>,
    source: Source,
    last: RefCell<Option<Snapshot>>,
    refreshing: Cell<bool>,
    refresh_again: Cell<bool>,
    reads: Cell<u32>,
    /// A job action is in flight: a second one is refused until it ends. The buttons stay as they are, so
    /// the focused one keeps focus.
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
        // The Settings heading is the header of its first row: GTK's cursor and Tab skip headers, and a
        // screen reader announces the label as a heading.
        let heading = heading_label();
        let first_setting = Page::SETTINGS[0].title();
        sidebar.set_header_func(move |row, _| {
            if row.widget_name() == first_setting {
                row.set_header(Some(&heading));
                // As a header the label is the last child in the accessible tree; this puts the words
                // where a screen reader lands on the row.
                row.update_relation(&[gtk::accessible::Relation::DescribedBy(&[heading
                    .upcast_ref::<gtk::Accessible>(
                )])]);
            } else {
                row.set_header(None::<&gtk::Label>);
            }
        });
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
        let me: Rc<RefCell<std::rc::Weak<Shell>>> = Rc::new(RefCell::new(std::rc::Weak::new()));
        let fold = gtk::Button::builder()
            .css_classes(["link", "aq-link", "caption"])
            .halign(gtk::Align::Start)
            .visible(false)
            .build();
        let mut groups = Vec::new();
        let mut group_counts = Vec::new();
        let mut empties = Vec::new();
        let mut lists = Vec::new();
        let mut ranks = Vec::new();
        for (index, (_, title, note)) in GROUPS.into_iter().enumerate() {
            let group = adw::PreferencesGroup::builder()
                .title(title)
                .description(note)
                .build();
            let count = gtk::Label::builder()
                .label("0")
                .css_classes([
                    "caption",
                    "numeric",
                    style::tone_class(Tone::Neutral).as_str(),
                ])
                .valign(gtk::Align::Center)
                .build();
            count.update_property(&[gtk::accessible::Property::Label(&format!("{title} jobs"))]);
            group.set_header_suffix(Some(&count));
            let list = gtk::ListBox::builder()
                .selection_mode(gtk::SelectionMode::None)
                .css_classes(["boxed-list"])
                .build();
            // Rows keep their place by Go's rank; a reorder is a re-sort, not a removal, so focus stays.
            let rank: Rc<RefCell<HashMap<i64, usize>>> = Rc::default();
            let by = rank.clone();
            list.set_sort_func(move |a, b| {
                let rank_of = |row: &gtk::ListBoxRow| {
                    row.widget_name()
                        .parse::<i64>()
                        .ok()
                        .and_then(|id| by.borrow().get(&id).copied())
                };
                rank_of(a).cmp(&rank_of(b)).into()
            });
            let mut label = vec![gtk::accessible::Property::Label(title)];
            if !note.is_empty() {
                label.push(gtk::accessible::Property::Description(note));
            }
            list.update_property(&label);
            let empty = build_empty(&me);
            list.set_placeholder(Some(&empty.widget));
            group.add(&list);
            if index == 1 {
                group.add(&fold);
            }
            queue_box.append(&group);
            group_counts.push(count);
            empties.push(empty);
            groups.push(group);
            lists.push(list);
            ranks.push(rank);
        }
        let queue_scroll = gtk::ScrolledWindow::builder()
            .hscrollbar_policy(gtk::PolicyType::Never)
            .child(
                &adw::Clamp::builder()
                    .maximum_size(960)
                    .child(&queue_box)
                    .build(),
            )
            .build();
        // Only the page on show sets the window's least size: a homogeneous stack takes the widest of all nine.
        let stack = gtk::Stack::builder()
            .hhomogeneous(false)
            .vhomogeneous(false)
            .build();
        // The Queue page sits in a breakpoint bin: below the Mac's labelled-actions width (the page's own, not the window's)
        // the rows' buttons show icons. A breakpoint acts only when the width crosses it, where a tick callback would
        // keep the frame clock running for the app's whole life. The bin's least size is the request, 360 px wide as
        // libadwaita recommends, because a breakpoint bin does not take its child's.
        let queue_bin = adw::BreakpointBin::builder()
            .child(&queue_scroll)
            .width_request(MINIMUM_WIDTH)
            .height_request(MINIMUM_HEIGHT)
            .build();
        let compact = adw::Breakpoint::new(adw::BreakpointCondition::new_length(
            adw::BreakpointConditionLengthType::MaxWidth,
            f64::from(LABELLED_ACTIONS_WIDTH),
            adw::LengthUnit::Px,
        ));
        queue_bin.add_breakpoint(compact.clone());
        stack.add_named(&queue_bin, Some(Page::Queue.title()));
        for page in Page::all().filter(|page| *page != Page::Queue) {
            stack.add_named(&placeholder(page), Some(page.title()));
        }
        let toasts = adw::ToastOverlay::new();
        toasts.set_child(Some(&stack));
        let detail = Detail::new(Hooks {
            done: Box::new({
                let me = me.clone();
                move || {
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.close_detail();
                    }
                }
            }),
            open_log: Box::new({
                let me = me.clone();
                move |path| {
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.desktop(Request::Open(path));
                    }
                }
            }),
            learning: Box::new({
                let me = me.clone();
                move |_id| {
                    // The learned workload's own page comes with the Learning pages; until then its page opens.
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.show(Page::Learning);
                    }
                }
            }),
        });
        let inspector = adw::OverlaySplitView::builder()
            .content(&toasts)
            .sidebar(&detail.widget)
            .sidebar_position(gtk::PackType::End)
            .show_sidebar(false)
            // adw-overlay-split-view.c (checked at 1.5, 1.6 and 1.7), set_collapsed: unless the sidebar is pinned, collapsing
            // hides it and expanding shows it, and set_show_sidebar moves focus between the panes as it does. The window's
            // own selection decides whether the inspector shows, so it is pinned.
            .pin_sidebar(true)
            .enable_hide_gesture(false)
            .enable_show_gesture(false)
            .min_sidebar_width(360.0)
            .max_sidebar_width(520.0)
            .sidebar_width_fraction(0.4)
            .build();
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
        content_view.set_content(Some(&inspector));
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
        // A window states its least size: on libadwaita 1.5 a breakpoint window with no request reports none, and logs a
        // warning on every size change.
        window.set_width_request(MINIMUM_WIDTH);
        window.set_height_request(MINIMUM_HEIGHT);
        // libadwaita applies the last of the breakpoints whose condition holds (adw-breakpoint-bin.c), never several. So the
        // wider condition is added first and the narrower one after it carries everything that holds below it too: below
        // `NAVIGATION_COLLAPSES_BELOW` the navigation pane collapses and the inspector overlays; below 1100 sp only the
        // inspector overlays (the default window has no room for it beside the page, spec section 2). Done or Escape closes
        // the overlay.
        let overlay = adw::Breakpoint::new(adw::BreakpointCondition::new_length(
            adw::BreakpointConditionLengthType::MaxWidth,
            INSPECTOR_OVERLAY_BELOW,
            adw::LengthUnit::Sp,
        ));
        overlay.add_setter(&inspector, "collapsed", Some(&true.to_value()));
        window.add_breakpoint(overlay);
        let narrow = adw::Breakpoint::new(adw::BreakpointCondition::new_length(
            adw::BreakpointConditionLengthType::MaxWidth,
            NAVIGATION_COLLAPSES_BELOW,
            adw::LengthUnit::Sp,
        ));
        narrow.add_setter(&split, "collapsed", Some(&true.to_value()));
        narrow.add_setter(&inspector, "collapsed", Some(&true.to_value()));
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
            content_bar,
            refresh,
            banner,
            summary,
            word,
            counts,
            groups,
            group_counts,
            empties,
            fold,
            show_all_waiting: Cell::new(false),
            compact: Cell::new(false),
            compact_pin: Cell::new(None),
            inspector,
            restore_target: glib::WeakRef::new(),
            restore_pending: Cell::new(false),
            collapsed_seen: Cell::new(false),
            split_collapsed_seen: Cell::new(false),
            restore_cancelled: Cell::new(false),
            hiding_inspector: Cell::new(false),
            restore_handlers: Cell::new(0),
            detail,
            selected: Cell::new(None),
            desktop_hook: RefCell::new(None),
            lists,
            ranks,
            error_page,
            error_banner,
            rows: RefCell::default(),
            sent: Cell::new(0),
            source,
            last: RefCell::new(None),
            refreshing: Cell::new(false),
            refresh_again: Cell::new(false),
            reads: Cell::new(0),
            busy: Cell::new(false),
            offline: Cell::new(false),
            on_reading: RefCell::new(None),
        });
        *me.borrow_mut() = Rc::downgrade(&shell);
        let weak = Rc::downgrade(&shell);
        shell.inspector.connect_show_sidebar_notify(move |_| {
            if let Some(shell) = weak.upgrade() {
                shell.sync_page_focusable();
            }
        });
        let weak = Rc::downgrade(&shell);
        shell.inspector.connect_collapsed_notify(move |split| {
            if let Some(shell) = weak.upgrade() {
                // The page behind the overlay is inert first, so GTK's own focus move at after-paint already sees it so.
                shell.sync_page_focusable();
                // A notify that repeats the value (a late first layout) changes nothing and starts nothing.
                if shell.collapsed_seen.replace(split.is_collapsed()) == split.is_collapsed() {
                    return;
                }
                // This runs while the layout changes, before GTK's own focus move at after-paint, so focus is still where
                // the person left it, on a row, a button, the sidebar or the inspector. That widget is what is given back.
                let focus = gtk::prelude::GtkWindowExt::focus(&shell.window);
                shell.restore_focus_after_paint(focus);
            }
        });
        let weak = Rc::downgrade(&shell);
        shell.split.connect_collapsed_notify(move |split| {
            if let Some(shell) = weak.upgrade() {
                if shell.split_collapsed_seen.replace(split.is_collapsed()) == split.is_collapsed()
                {
                    return;
                }
                let focus = gtk::prelude::GtkWindowExt::focus(&shell.window);
                shell.restore_focus_after_paint(focus);
            }
        });
        // libadwaita hides the overlay itself when the dimmed page behind it is clicked (adw-overlay-split-view.c,
        // released_cb calls set_show_sidebar (FALSE)): the window's own close path runs then, so the selection, the default
        // button, the remembered output and the focus follow, as they do for Done and Escape.
        let weak = Rc::downgrade(&shell);
        shell.inspector.connect_show_sidebar_notify(move |split| {
            if let Some(shell) = weak.upgrade() {
                if !split.shows_sidebar()
                    && shell.selected.get().is_some()
                    && !shell.hiding_inspector.get()
                {
                    shell.close_detail();
                }
            }
        });
        // A key or a button pressed while focus is being put back is the person's: stop taking it back.
        let click = gtk::GestureClick::builder()
            .button(0)
            .propagation_phase(gtk::PropagationPhase::Capture)
            .build();
        let weak = Rc::downgrade(&shell);
        click.connect_pressed(move |_, _, _, _| {
            if let Some(shell) = weak.upgrade() {
                shell.cancel_restore();
            }
        });
        shell.window.add_controller(click);
        let keys = gtk::EventControllerKey::builder()
            .propagation_phase(gtk::PropagationPhase::Capture)
            .build();
        let weak = Rc::downgrade(&shell);
        keys.connect_key_pressed(move |_, _, _, _| {
            if let Some(shell) = weak.upgrade() {
                shell.cancel_restore();
            }
            glib::Propagation::Proceed
        });
        shell.window.add_controller(keys);
        // A row opens its detail (Enter, Space or a click); the trailing buttons keep their own clicks.
        for list in &shell.lists {
            let weak = Rc::downgrade(&shell);
            list.connect_row_activated(move |_, row| {
                if let (Some(shell), Ok(id)) = (weak.upgrade(), row.widget_name().parse::<i64>()) {
                    shell.open_detail(id);
                }
            });
        }
        let weak = Rc::downgrade(&shell);
        shell.fold.connect_clicked(move |_| {
            if let Some(shell) = weak.upgrade() {
                shell.show_all_waiting.set(!shell.show_all_waiting.get());
                shell.apply_fold();
            }
        });
        let weak = Rc::downgrade(&shell);
        compact.connect_apply(move |_| {
            if let Some(shell) = weak.upgrade() {
                shell.set_compact_by_width(true);
            }
        });
        let weak = Rc::downgrade(&shell);
        compact.connect_unapply(move |_| {
            if let Some(shell) = weak.upgrade() {
                shell.set_compact_by_width(false);
            }
        });
        // Escape closes the detail, as Done does; with no detail open it goes on to whatever else wants it.
        let escape = gtk::ShortcutController::new();
        let weak = Rc::downgrade(&shell);
        escape.add_shortcut(gtk::Shortcut::new(
            gtk::ShortcutTrigger::parse_string("Escape"),
            Some(gtk::CallbackAction::new(move |_, _| match weak.upgrade() {
                Some(shell) if shell.escape() => glib::Propagation::Stop,
                _ => glib::Propagation::Proceed,
            })),
        ));
        shell.window.add_controller(escape);
        // The elapsed time of running jobs moves every second.
        let weak = Rc::downgrade(&shell);
        glib::timeout_add_seconds_local(1, move || match weak.upgrade() {
            Some(shell) => {
                shell.tick();
                glib::ControlFlow::Continue
            }
            None => glib::ControlFlow::Break,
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
        // The job inspector belongs to the Queue, as on the Mac: other pages do not show it, and the Queue shows it again.
        let wanted = page == Page::Queue && self.selected.get().is_some();
        if self.inspector.shows_sidebar() != wanted {
            self.hiding_inspector.set(true);
            self.inspector.set_show_sidebar(wanted);
            self.hiding_inspector.set(false);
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

    /// The rows as the window shows them, read from each group's list box in display order.
    #[doc(hidden)]
    pub fn row_report(&self) -> Vec<RowReport> {
        let rows = self.rows.borrow();
        let mut report = Vec::new();
        for (group, list) in self.lists.iter().enumerate() {
            let mut index = 0;
            while let Some(widget) = list.row_at_index(index) {
                index += 1;
                let id: i64 = widget
                    .widget_name()
                    .parse()
                    .expect("a job row is named by its id");
                let row = &rows[&id];
                let buttons = row.button_labels();
                report.push(RowReport {
                    id,
                    title: row.title_text(),
                    group,
                    inside_group: widget
                        .ancestor(adw::PreferencesGroup::static_type())
                        .as_ref()
                        == Some(self.groups[group].upcast_ref::<gtk::Widget>()),
                    buttons,
                    cancel_confirm: row.actions[2]
                        .confirm
                        .borrow()
                        .as_ref()
                        .map(|c| c.0.clone()),
                    detail: row.detail_text(),
                    tags: row.tag_texts(),
                    position: row.glyph_shows_position(),
                    shown: widget.is_visible(),
                });
            }
        }
        report
    }

    /// What each list shows when it is empty: the title, the sentence and whether the command to copy shows.
    #[doc(hidden)]
    pub fn empty_texts(&self) -> Vec<(String, String, bool)> {
        self.empties
            .iter()
            .map(|e| {
                (
                    e.title.label().to_string(),
                    e.message.label().to_string(),
                    e.snippet.is_visible(),
                )
            })
            .collect()
    }

    /// The Running list's button that copies the command.
    #[doc(hidden)]
    pub fn copy_button(&self) -> Option<gtk::Button> {
        self.empties[0]
            .snippet
            .last_child()
            .and_then(|w| w.downcast().ok())
    }

    /// The fold's words while it shows.
    #[doc(hidden)]
    pub fn fold_label(&self) -> Option<String> {
        self.fold
            .is_visible()
            .then(|| self.fold.label().unwrap_or_default().to_string())
    }

    #[doc(hidden)]
    pub fn fold_button(&self) -> gtk::Button {
        self.fold.clone()
    }

    /// How many job actions this window has sent.
    pub fn actions_sent(&self) -> u32 {
        self.sent.get()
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

    /// The time the rows speak with: the real clock, or a test's.
    fn with_clock<R>(now: f64, body: impl FnOnce(&Clock) -> R) -> R {
        let clock = Clock {
            now,
            parse: &words::parse_time,
            finished: &words::finished_text,
        };
        body(&clock)
    }

    fn now() -> f64 {
        glib::real_time() as f64 / 1_000_000.0
    }

    /// Moves every running job's elapsed time on; the second tick of the window's clock.
    pub fn tick(&self) {
        self.tick_at(Self::now());
    }

    /// `tick` at a given time, for the tests.
    #[doc(hidden)]
    pub fn tick_at(&self, now: f64) {
        let last = self.last.borrow();
        let Some(snapshot) = last.as_ref() else {
            return;
        };
        let rows = self.rows.borrow();
        Self::with_clock(now, |clock| {
            for job in snapshot.jobs.iter().filter(|job| job.list == List::Running) {
                if let Some(row) = rows.get(&job.id) {
                    row.update_detail(job, clock);
                }
            }
        });
    }

    /// Renders one reading in place: rows are reused by job id, so focus survives.
    pub fn render(self: &Rc<Self>, snapshot: Snapshot) {
        self.render_at(snapshot, Self::now());
    }

    #[doc(hidden)]
    pub fn render_at(self: &Rc<Self>, snapshot: Snapshot, now: f64) {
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
        // A row that holds focus and is detached would have GTK move focus after the next frame, from wherever
        // its parent is then, over any grab made earlier. So the window focus is cleared before the detach
        // and given back after the rows are placed: to the same widget if its row moved to another list, to
        // the neighbouring row if its row is gone.
        let focus = gtk::prelude::GtkWindowExt::focus(&self.window);
        let holds = |row: &gtk::ListBoxRow| {
            focus
                .as_ref()
                .is_some_and(|f| f == row.upcast_ref::<gtk::Widget>() || f.is_ancestor(row))
        };
        let mut moved_focus: Option<(i64, gtk::Widget)> = None;
        let mut neighbour: Option<gtk::Widget> = None;
        let mut rows = self.rows.borrow_mut();
        let wanted: Vec<Vec<&Job>> = GROUPS
            .iter()
            .map(|(list, _, _)| snapshot.jobs.iter().filter(|j| j.list == *list).collect())
            .collect();
        let group_of = |id: i64| {
            wanted
                .iter()
                .position(|jobs| jobs.iter().any(|j| j.id == id))
        };
        // Rows that are gone, or in another list now, leave their list first; every list then adds what
        // it lacks. Within a list nothing is ever removed to reorder: the sort function moves rows.
        let known: Vec<(i64, usize)> = rows
            .iter()
            .map(|(id, row)| (*id, row.group.get()))
            .collect();
        for (id, group) in known {
            match group_of(id) {
                None => {
                    if let Some(gone) = rows.remove(&id) {
                        if holds(&gone.row) {
                            let at = gone.row.index();
                            neighbour = self.lists[group]
                                .row_at_index(at + 1)
                                .or_else(|| self.lists[group].row_at_index(at - 1))
                                .map(|row| row.upcast::<gtk::Widget>());
                            gtk::prelude::GtkWindowExt::set_focus(
                                &self.window,
                                None::<&gtk::Widget>,
                            );
                        }
                        // The menu is parented to its row, and a parent must let it go before it is dropped.
                        gone.menu.unparent();
                        self.lists[group].remove(&gone.row);
                    }
                }
                Some(now) if now != group => {
                    // The one case a live row is detached: a job that started or finished is in another list now.
                    let row = &rows[&id].row;
                    if holds(row) {
                        moved_focus = focus.clone().map(|f| (id, f));
                        gtk::prelude::GtkWindowExt::set_focus(&self.window, None::<&gtk::Widget>);
                    }
                    self.lists[group].remove(row);
                }
                Some(_) => {}
            }
        }
        Self::with_clock(now, |clock| {
            for (index, jobs) in wanted.iter().enumerate() {
                let list = &self.lists[index];
                for job in jobs {
                    let row = rows
                        .entry(job.id)
                        .or_insert_with(|| self.new_row(job, index));
                    row.update(job, clock);
                    row.set_compact(self.compact.get());
                    if row.row.parent().as_ref() != Some(list.upcast_ref::<gtk::Widget>()) {
                        list.append(&row.row);
                    }
                    row.group.set(index);
                }
                *self.ranks[index].borrow_mut() = jobs
                    .iter()
                    .enumerate()
                    .map(|(rank, job)| (job.id, rank))
                    .collect();
                list.invalidate_sort();
                self.group_counts[index].set_label(&jobs.len().to_string());
            }
        });
        drop(rows);
        self.sync_menu_actions(&snapshot);
        self.update_empties(&snapshot);
        self.apply_fold_for(&snapshot);
        self.apply_sensitivity();
        if moved_focus.is_some() || neighbour.is_some() {
            self.cancel_restore();
        }
        if let Some((id, widget)) = moved_focus {
            if !(widget.is_visible() && widget.grab_focus()) {
                if let Some(row) = self.rows.borrow().get(&id) {
                    row.row.grab_focus();
                }
            }
        } else if let Some(next) = neighbour {
            if next.parent().is_some() {
                next.grab_focus();
            }
        }
        if let Some(id) = self.selected.get() {
            if let Some(job) = snapshot.jobs.iter().find(|job| job.id == id) {
                self.detail.show(job);
            }
        }
        self.apply_selection();
        if let Some(hook) = self.on_reading.borrow().as_ref() {
            hook(self.last.borrow().as_ref(), &snapshot);
        }
        *self.last.borrow_mut() = Some(snapshot);
    }

    /// Every row's menu items follow Go's `enabled` for the action, and are all off while the window is busy or offline.
    /// This runs with each reading, so the state is right whether or not a menu is open.
    fn sync_menu_actions(&self, snapshot: &Snapshot) {
        let locked = self.actions_locked();
        let rows = self.rows.borrow();
        for job in &snapshot.jobs {
            let Some(row) = rows.get(&job.id) else {
                continue;
            };
            for (name, state) in [
                ("next", &job.actions.next),
                ("last", &job.actions.last),
                ("start", &job.actions.start),
                ("cancel", &job.actions.cancel),
            ] {
                if let Some(action) = row
                    .menu_actions
                    .lookup_action(name)
                    .and_then(|action| action.downcast::<gio::SimpleAction>().ok())
                {
                    action.set_enabled(!locked && state.enabled);
                }
            }
        }
    }

    /// Each list says what it lacks, in the Mac's words; Running tells a paused queue from an idle one.
    fn update_empties(&self, snapshot: &Snapshot) {
        let paused = snapshot
            .queue
            .actions
            .as_ref()
            .is_some_and(|actions| actions.resume.enabled);
        let waiting_empty = !snapshot.jobs.iter().any(|job| job.list == List::Waiting);
        let (running, waiting, finished) = (&self.empties[0], &self.empties[1], &self.empties[2]);
        let (icon, title, message) = if paused {
            (
                "media-playback-pause-symbolic",
                "Queue paused",
                "Resume the queue to start waiting jobs.",
            )
        } else if waiting_empty {
            (
                "media-playback-start-symbolic",
                "Nothing running",
                "Agents add heavy commands by running them through the queue:",
            )
        } else {
            (
                "media-playback-start-symbolic",
                "Nothing running",
                "Waiting jobs start when the queue has room.",
            )
        };
        running.icon.set_icon_name(Some(icon));
        running.title.set_label(title);
        running.message.set_label(message);
        running.snippet.set_visible(!paused && waiting_empty);
        for (empty, icon, title, message) in [
            (
                waiting,
                "preferences-system-time-symbolic",
                "Nothing waiting",
                "Jobs wait here while the queue is full or paused.",
            ),
            (
                finished,
                "object-select-symbolic",
                "Nothing finished yet",
                "Jobs appear here with their outcome once they end.",
            ),
        ] {
            empty.icon.set_icon_name(Some(icon));
            empty.title.set_label(title);
            empty.message.set_label(message);
            empty.snippet.set_visible(false);
        }
    }

    /// The first few waiting jobs show; the rest are behind the fold's button.
    fn apply_fold_for(&self, snapshot: &Snapshot) {
        let count = snapshot
            .jobs
            .iter()
            .filter(|job| job.list == List::Waiting)
            .count();
        let all = self.show_all_waiting.get();
        let rows = self.rows.borrow();
        let focus = gtk::prelude::GtkWindowExt::focus(&self.window);
        let mut lost_focus = false;
        for (rank, job) in snapshot
            .jobs
            .iter()
            .filter(|job| job.list == List::Waiting)
            .enumerate()
        {
            if let Some(row) = rows.get(&job.id) {
                let show = all || rank < WAITING_PREVIEW;
                if !show
                    && focus.as_ref().is_some_and(|f| {
                        f == row.row.upcast_ref::<gtk::Widget>() || f.is_ancestor(&row.row)
                    })
                {
                    lost_focus = true;
                }
                row.row.set_visible(show);
            }
        }
        self.fold.set_visible(count > WAITING_PREVIEW);
        // A row pushed behind the fold while it held focus hands focus to the fold's button, so it is not lost.
        if lost_focus {
            self.cancel_restore();
            self.fold.grab_focus();
        }
        self.fold.set_label(&if all {
            words::SHOW_FEWER.to_string()
        } else {
            words::more_waiting(count.saturating_sub(WAITING_PREVIEW))
        });
    }

    fn apply_fold(&self) {
        if let Some(snapshot) = self.last.borrow().as_ref() {
            self.apply_fold_for(snapshot);
        }
    }

    fn apply_selection(&self) {
        let selected = self.selected.get();
        for (id, row) in self.rows.borrow().iter() {
            if selected == Some(*id) {
                row.row.add_css_class("aq-selected");
            } else {
                row.row.remove_css_class("aq-selected");
            }
        }
    }

    /// Fixes the buttons' look (icons or words) whatever the width, or lets the width decide again; for the tests.
    #[doc(hidden)]
    pub fn pin_compact(&self, pin: Option<bool>) {
        self.compact_pin.set(pin);
        if let Some(compact) = pin {
            self.set_compact(compact);
        }
    }

    /// The breakpoint's word on narrow or wide; a test's pin overrides it.
    fn set_compact_by_width(&self, compact: bool) {
        self.set_compact(self.compact_pin.get().unwrap_or(compact));
    }

    /// Narrow or wide: the rows' buttons show icons or words.
    pub fn set_compact(&self, compact: bool) {
        if self.compact.replace(compact) != compact {
            for row in self.rows.borrow().values() {
                row.set_compact(compact);
            }
        }
    }

    /// The person pressed a key or a button: whatever focus restoring is under way stops.
    fn cancel_restore(&self) {
        if self.restore_pending.get() {
            self.restore_cancelled.set(true);
        }
    }

    /// While the inspector overlays the page, the page behind it takes no focus, so Tab and a screen reader cannot enter it.
    /// libadwaita makes it so itself from 1.7 (adw-overlay-split-view.c, `set_show_sidebar` and `set_collapsed`:
    /// `gtk_widget_set_can_focus (content_bin, !collapsed || !show_sidebar)`); 1.5 and 1.6 do not, so the window does the same
    /// on the page it gives the split view. `can-focus` false keeps focus from the widget and all its descendants.
    fn sync_page_focusable(&self) {
        let modal = self.inspector.is_collapsed() && self.inspector.shows_sidebar();
        self.toasts.set_can_focus(!modal);
    }

    /// Whether focus is being put back after a layout change (see `restore_focus_after_paint`).
    #[doc(hidden)]
    pub fn restoring_focus(&self) -> bool {
        self.restore_pending.get()
    }

    /// The least width the window's content allows, in pixels.
    #[doc(hidden)]
    pub fn window_minimum_width(&self) -> i32 {
        self.window.measure(gtk::Orientation::Horizontal, -1).0
    }

    /// The window's sizes and the focus restoring's state, for the failure message of a wait that did not end.
    #[doc(hidden)]
    pub fn size_diagnostics(&self) -> String {
        format!(
            "window {}x{} (default {:?}, minimum width {}); focus restoring {} with {} after-paint handler(s) connected",
            self.window.width(),
            self.window.height(),
            self.window.default_size(),
            self.window_minimum_width(),
            self.restore_pending.get(),
            self.restore_handlers.get()
        )
    }

    /// Whether the inspector overlays the page (the window is narrow) or sits beside it.
    #[doc(hidden)]
    pub fn inspector_collapsed(&self) -> bool {
        self.inspector.is_collapsed()
    }

    /// A resize across the breakpoint changes the split view's layout, and GTK moves focus in response: when the widget
    /// that holds it is hidden, unparented or made child-invisible (gtkwidget.c, `gtk_widget_unparent`, `gtk_widget_hide`,
    /// `gtk_widget_set_child_visible`) it calls `_gtk_window_unset_focus_and_default` (gtkwindow.c, about line 5253), which
    /// records `move_focus` and asks for the frame's after-paint phase; there `maybe_unset_focus_and_default` (gtkwindow.c,
    /// about line 4787, connected to the frame clock's `after-paint` at realize, line 4413) walks the parents of the
    /// hidden widget and calls `gtk_widget_grab_focus` on the first that accepts it, which for a container is its first
    /// focusable descendant: here the output view. So the person's place is given back after that handler, from an
    /// `after-paint` handler connected later (handlers of one signal run in connection order), until the widget has had it
    /// for two paints in a row. The widget given back is whichever had focus when the layout began to change, wherever it
    /// was: a row, a button, the sidebar or the inspector.
    fn restore_focus_after_paint(self: &Rc<Self>, focus: Option<gtk::Widget>) {
        // Nothing had focus, or no frame clock yet: nothing to give back.
        let Some(focus) = focus else { return };
        if self.restore_pending.replace(true) {
            // One still settling after the person took over is replaced by this one; a live one is left to finish.
            if self.restore_cancelled.get() {
                self.restore_target.set(Some(&focus));
                self.restore_cancelled.set(false);
            }
            return;
        }
        self.restore_target.set(Some(&focus));
        self.restore_cancelled.set(false);
        let Some(clock) = self.window.frame_clock() else {
            self.restore_pending.set(false);
            return;
        };
        let weak = Rc::downgrade(self);
        let id: Rc<RefCell<Option<glib::SignalHandlerId>>> = Rc::default();
        let (steady, tries) = (Cell::new(0_u32), Cell::new(0_u32));
        let own = id.clone();
        let handler = clock.connect_after_paint(move |clock| {
            let Some(shell) = weak.upgrade() else {
                return;
            };
            tries.set(tries.get() + 1);
            // While this runs every change of focus is the toolkit's (GTK's fallback, libadwaita's panes taking it); a
            // person can only move it by input, which cancels this, and the app's own moves cancel it before they act.
            let target = shell
                .restore_target
                .upgrade()
                .filter(|_| !shell.restore_cancelled.get());
            let current = gtk::prelude::GtkWindowExt::focus(&shell.window);
            match target {
                Some(target) if current.as_ref() != Some(&target) => {
                    // A widget that cannot take focus now (the page behind an overlay inspector is not focusable, see
                    // `sync_page_focusable`) is given up on, not retried; one not yet on screen is waited for.
                    let given_up = target.is_mapped() && !target.grab_focus();
                    steady.set(if given_up { 2 } else { 0 });
                }
                _ => steady.set(steady.get() + 1),
            }
            // Settled: it has held for two paints, the person has taken over, or the bound is reached. GTK's own move comes
            // in the first paint or two after the layout change; 30 paints, about half a second at 60 Hz, only bound the
            // wait for a widget that cannot take focus.
            if steady.get() >= 2 || tries.get() >= 30 {
                shell.restore_pending.set(false);
                shell
                    .restore_handlers
                    .set(shell.restore_handlers.get().saturating_sub(1));
                if let Some(id) = own.borrow_mut().take() {
                    clock.disconnect(id);
                }
            } else {
                // A frame clock with nothing to draw goes idle and would never paint again: ask for the next frame, so
                // the count of paints is the count of frames asked for here.
                shell.window.queue_draw();
                clock.request_phase(gdk::FrameClockPhase::AFTER_PAINT);
            }
        });
        self.restore_handlers.set(self.restore_handlers.get() + 1);
        *id.borrow_mut() = Some(handler);
        self.window.queue_draw();
        clock.request_phase(gdk::FrameClockPhase::AFTER_PAINT);
    }

    /// Shows the job's detail in the inspector.
    pub fn open_detail(&self, id: i64) {
        // The app moves focus on purpose below: a restore in progress must not take it back.
        self.cancel_restore();
        self.selected.set(Some(id));
        if let Some(job) = self
            .last
            .borrow()
            .as_ref()
            .and_then(|snapshot| snapshot.jobs.iter().find(|job| job.id == id))
        {
            self.detail.show(job);
        }
        self.inspector.set_show_sidebar(true);
        self.apply_selection();
        // Focus moves into the inspector, to Done, which Return activates; closing it brings focus back to the row.
        self.window
            .set_default_widget(Some(&self.detail.done_button()));
        self.detail.focus_done();
    }

    /// Done: the inspector closes and focus goes back to the row that opened it.
    pub fn close_detail(&self) {
        self.cancel_restore();
        let id = self.selected.take();
        self.inspector.set_show_sidebar(false);
        self.window.set_default_widget(None::<&gtk::Widget>);
        self.restore_target.set(None);
        // Showing the job again reads its output afresh.
        self.detail.clear();
        self.apply_selection();
        if let Some(row) = id.and_then(|id| self.rows.borrow().get(&id).map(|r| r.row.clone())) {
            row.grab_focus();
        }
    }

    /// Escape: closes the inspector when it is open. Whether it did tells the shortcut to stop there.
    pub fn escape(&self) -> bool {
        let open = self.inspector.shows_sidebar();
        if open {
            self.close_detail();
        }
        open
    }

    /// The job selected for the inspector, shown or not (it is not shown on another page).
    #[doc(hidden)]
    pub fn selected_job(&self) -> Option<i64> {
        self.selected.get()
    }

    /// What is wrong with the layout if it does not fit the window: the navigation split view allocated less than it needs
    /// (its content overflows the window, as at a width between the pane and the page fitting), or the content header bar,
    /// with the window controls at its end, reaches past the window's edge. `None` when everything is inside.
    #[doc(hidden)]
    pub fn layout_overflows(&self) -> Option<String> {
        let (width, needed) = (
            self.split.width(),
            self.split.measure(gtk::Orientation::Horizontal, -1).0,
        );
        let mut problems = Vec::new();
        if needed > width {
            problems.push(format!(
                "the split view needs {needed} px and has {width} (window {}, collapsed {})",
                self.window.width(),
                self.split.is_collapsed()
            ));
        }
        // The header bar's own bounds are not the measure: libadwaita's stylesheet gives it a 1 px negative side margin (seen at
        // runtime: the bar is 1 px outside the box that allocates it on each side, every ancestor fits exactly), so it
        // always sticks out by that. What must lie inside the window are the controls at its end: the window buttons
        // (close, maximize) and the page's own end button.
        let mut ends = Vec::new();
        collect_end_controls(self.content_bar.upcast_ref(), &mut ends);
        ends.push(self.refresh.clone().upcast());
        for control in ends {
            let Some(bounds) = control.compute_bounds(&self.window) else {
                continue;
            };
            if bounds.width() > 0.0
                && control.is_mapped()
                && (bounds.x() < -0.5
                    || bounds.x() + bounds.width() > self.window.width() as f32 + 0.5)
            {
                problems.push(format!(
                    "{} reaches {}..{} in a window {} wide",
                    control.type_().name(),
                    bounds.x(),
                    bounds.x() + bounds.width(),
                    self.window.width()
                ));
            }
        }
        (!problems.is_empty()).then(|| problems.join("; "))
    }

    /// Every window-controls widget in the content header bar, and the Refresh button: whether it is mapped and visible, and its
    /// bounds in the window's coordinates, to show where the controls are when the layout does not fit.
    #[doc(hidden)]
    pub fn layout_controls(&self) -> String {
        let mut ends = Vec::new();
        collect_end_controls(self.content_bar.upcast_ref(), &mut ends);
        ends.push(self.refresh.clone().upcast());
        let mut out = format!("window {} wide", self.window.width());
        for control in ends {
            let bounds = control
                .compute_bounds(&self.window)
                .map(|b| format!("x {} w {}", b.x(), b.width()))
                .unwrap_or_else(|| "no bounds".to_string());
            out.push_str(&format!(
                "\n  {}: {bounds}, mapped {}, visible {}",
                control.type_().name(),
                control.is_mapped(),
                control.is_visible()
            ));
        }
        out
    }

    /// The header bar and each widget above it up to the window: type, and bounds in the window's coordinates against the
    /// window's own size, to say which one reaches past the edge when `layout_overflows` reports something.
    #[doc(hidden)]
    pub fn layout_chain(&self) -> String {
        let mut out = format!("window {}x{}", self.window.width(), self.window.height());
        let mut widget = Some(self.content_bar.clone().upcast::<gtk::Widget>());
        while let Some(current) = widget {
            let bounds = current
                .compute_bounds(&self.window)
                .map(|b| format!("x {} w {} (ends {})", b.x(), b.width(), b.x() + b.width()))
                .unwrap_or_else(|| "no bounds".to_string());
            out.push_str(&format!("\n  {}: {bounds}", current.type_().name()));
            widget = current.parent();
        }
        out
    }

    /// Whether the page behind the inspector can take focus now: false only while the inspector overlays it.
    #[doc(hidden)]
    pub fn page_can_focus(&self) -> bool {
        self.toasts.can_focus()
    }

    /// The title of the page on show.
    #[doc(hidden)]
    pub fn current_page(&self) -> String {
        self.stack
            .visible_child_name()
            .map(|name| name.to_string())
            .unwrap_or_default()
    }

    /// Whether keyboard focus is somewhere on the Queue's page (and not in the inspector, the sidebar or the header), for the
    /// tests.
    #[doc(hidden)]
    pub fn focus_is_on_page(&self) -> bool {
        gtk::prelude::GtkWindowExt::focus(&self.window)
            .is_some_and(|focus| focus.is_ancestor(&self.toasts))
    }

    /// What libadwaita does when the dimmed page behind the overlay is clicked: it hides the sidebar itself.
    #[doc(hidden)]
    pub fn hide_inspector_as_libadwaita_does(&self) {
        self.inspector.set_show_sidebar(false);
    }

    /// The job the inspector shows, if it is open.
    #[doc(hidden)]
    pub fn detail_open(&self) -> Option<i64> {
        self.inspector
            .shows_sidebar()
            .then(|| self.selected.get())
            .flatten()
    }

    #[doc(hidden)]
    pub fn detail(&self) -> &Rc<Detail> {
        &self.detail
    }

    /// Replaces how the desktop is asked, so a test sees the requests instead of a file manager opening.
    #[doc(hidden)]
    pub fn set_desktop(&self, handler: desktop::Handler) {
        *self.desktop_hook.borrow_mut() = Some(handler);
    }

    /// Asks the desktop: open a file, show it in the file manager, copy text.
    pub fn desktop(self: &Rc<Self>, request: Request) {
        if let Some(handler) = self.desktop_hook.borrow().as_ref() {
            handler(request);
            return;
        }
        let shell = Rc::downgrade(self);
        desktop::perform(self.window.upcast_ref(), request, move |text| {
            if let Some(shell) = shell.upgrade() {
                shell.toast(&text);
            }
        });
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

    fn new_row(self: &Rc<Self>, job: &Job, group: usize) -> JobRow {
        let row = JobRow::new(job, group);
        for (entry, (command, _, _)) in row.actions.iter().zip(ROW_ACTIONS) {
            let (weak, id) = (Rc::downgrade(self), job.id);
            entry.button.connect_clicked(move |button| {
                if let Some(shell) = weak.upgrade() {
                    shell.run_job_action(button, command, id);
                }
            });
        }
        let (weak, id) = (Rc::downgrade(self), job.id);
        row.open_log.connect_clicked(move |_| {
            if let Some(shell) = weak.upgrade() {
                shell.open_log_of(id);
            }
        });
        // The context menu: a secondary click, a long press, the Menu key or Shift+F10.
        for name in [
            "details", "learning", "log", "next", "last", "start", "cancel",
        ] {
            let action = gio::SimpleAction::new(name, None);
            let (weak, id) = (Rc::downgrade(self), job.id);
            action.connect_activate(move |_, _| {
                if let Some(shell) = weak.upgrade() {
                    shell.menu_action(name, id);
                }
            });
            row.menu_actions.add_action(&action);
        }
        let click = gtk::GestureClick::builder()
            .button(gdk::BUTTON_SECONDARY)
            .build();
        let (weak, id) = (Rc::downgrade(self), job.id);
        click.connect_pressed(move |gesture, _, x, y| {
            if let Some(shell) = weak.upgrade() {
                gesture.set_state(gtk::EventSequenceState::Claimed);
                shell.popup_menu(id, Some((x, y)));
            }
        });
        row.row.add_controller(click);
        let press = gtk::GestureLongPress::new();
        let (weak, id) = (Rc::downgrade(self), job.id);
        press.connect_pressed(move |gesture, x, y| {
            if let Some(shell) = weak.upgrade() {
                // The release that follows must not also open the detail.
                gesture.set_state(gtk::EventSequenceState::Claimed);
                shell.popup_menu(id, Some((x, y)));
            }
        });
        row.row.add_controller(press);
        let keys = gtk::ShortcutController::new();
        for trigger in ["Menu", "<Shift>F10"] {
            let (weak, id) = (Rc::downgrade(self), job.id);
            keys.add_shortcut(gtk::Shortcut::new(
                gtk::ShortcutTrigger::parse_string(trigger),
                Some(gtk::CallbackAction::new(move |_, _| {
                    if let Some(shell) = weak.upgrade() {
                        shell.popup_menu(id, None);
                    }
                    glib::Propagation::Stop
                })),
            ));
        }
        row.row.add_controller(keys);
        row
    }

    /// Pops the row's menu up, built from Go's action state now: only the actions Go shows are in it.
    pub fn popup_menu(&self, id: i64, at: Option<(f64, f64)>) {
        let last = self.last.borrow();
        let Some(job) = last
            .as_ref()
            .and_then(|snapshot| snapshot.jobs.iter().find(|job| job.id == id))
        else {
            return;
        };
        let rows = self.rows.borrow();
        let Some(row) = rows.get(&id) else { return };
        let menu = job_menu(job);
        let locked = self.actions_locked();
        // An item is live only when Go allows the action now; the window being busy or offline turns every one off.
        set_menu_enabled(row, job, locked);
        row.menu.set_menu_model(Some(&menu));
        row.menu.set_pointing_to(
            at.map(|(x, y)| gdk::Rectangle::new(x as i32, y as i32, 1, 1))
                .as_ref(),
        );
        row.menu.popup();
    }

    /// Whether the menu item `name` of job `id` is live, for the tests.
    #[doc(hidden)]
    pub fn menu_item_enabled(&self, id: i64, name: &str) -> bool {
        self.rows
            .borrow()
            .get(&id)
            .and_then(|row| row.menu_actions.lookup_action(name))
            .is_some_and(|action| action.is_enabled())
    }

    /// Told whenever the split view's `collapsed` or `show-sidebar` changes (collapsed, shown); for a test that records
    /// the order of events.
    #[doc(hidden)]
    pub fn on_inspector_change(self: &Rc<Self>, hook: Box<dyn Fn(bool, bool)>) {
        let hook = Rc::new(hook);
        for property in ["collapsed", "show-sidebar"] {
            let (weak, hook) = (Rc::downgrade(self), hook.clone());
            self.inspector
                .connect_notify_local(Some(property), move |split, _| {
                    if weak.upgrade().is_some() {
                        hook(split.is_collapsed(), split.shows_sidebar());
                    }
                });
        }
    }

    /// Where focus is and why, for a test that cannot say: the focused widget and its parents, the split view and the
    /// widget the window remembers.
    #[doc(hidden)]
    pub fn focus_diagnostics(&self) -> String {
        let focus = gtk::prelude::GtkWindowExt::focus(&self.window);
        format!(
            "focus: {}; window active {} focus-visible {}; inspector collapsed {} shows-sidebar {} selected {:?}; focus being restored: {} (pending {}, cancelled {}, {} handler(s)); the opening still wants Done to take focus: {}",
            describe_widget(focus.as_ref()),
            self.window.property::<bool>("is-active"),
            self.window.property::<bool>("focus-visible"),
            self.inspector.is_collapsed(),
            self.inspector.shows_sidebar(),
            self.selected.get(),
            describe_widget(self.restore_target.upgrade().as_ref()),
            self.restore_pending.get(),
            self.restore_cancelled.get(),
            self.restore_handlers.get(),
            self.detail.pending_focus_target(),
        )
    }

    /// The row widget of job `id`, to see that a tick or a reading reuses it.
    #[doc(hidden)]
    pub fn row_widget(&self, id: i64) -> Option<gtk::ListBoxRow> {
        self.rows.borrow().get(&id).map(|row| row.row.clone())
    }

    /// The visible trailing buttons of job `id`'s row as (label, icon, tooltip), for the tests.
    #[doc(hidden)]
    pub fn row_button_states(
        &self,
        id: i64,
    ) -> Vec<(Option<String>, Option<String>, Option<String>)> {
        let rows = self.rows.borrow();
        let Some(row) = rows.get(&id) else {
            return Vec::new();
        };
        row.actions
            .iter()
            .map(|entry| &entry.button)
            .chain(std::iter::once(&row.open_log))
            .filter(|button| button.is_visible())
            .map(|button| {
                (
                    button.label().map(|l| l.to_string()),
                    button.icon_name().map(|i| i.to_string()),
                    button.tooltip_text().map(|t| t.to_string()),
                )
            })
            .collect()
    }

    /// What a screen reader is told for job `id`'s row, for the tests.
    #[doc(hidden)]
    pub fn row_name(&self, id: i64) -> Option<String> {
        self.rows.borrow().get(&id).map(|row| row.accessible_name())
    }

    /// The labels of the context menu's items, in order, for the tests.
    #[doc(hidden)]
    pub fn menu_labels(&self, id: i64) -> Vec<String> {
        let last = self.last.borrow();
        last.as_ref()
            .and_then(|snapshot| snapshot.jobs.iter().find(|job| job.id == id))
            .map(|job| menu_item_labels(&job_menu(job)))
            .unwrap_or_default()
    }

    /// Runs what a menu item says for job `id`.
    #[doc(hidden)]
    pub fn menu_action(self: &Rc<Self>, name: &str, id: i64) {
        match name {
            "details" => self.open_detail(id),
            "learning" => self.show(Page::Learning),
            "log" => self.open_log_of(id),
            "next" | "last" | "start" | "cancel" => {
                let command: &'static str = match name {
                    "next" => "next",
                    "last" => "last",
                    "start" => "start",
                    _ => "cancel",
                };
                let from = self
                    .rows
                    .borrow()
                    .get(&id)
                    .map(|row| row.row.clone().upcast::<gtk::Widget>());
                if let Some(from) = from {
                    self.run_job_action(&from, command, id);
                }
            }
            _ => {}
        }
    }

    fn open_log_of(self: &Rc<Self>, id: i64) {
        let path = self
            .last
            .borrow()
            .as_ref()
            .and_then(|snapshot| snapshot.jobs.iter().find(|job| job.id == id))
            .map(|job| job.log_path.clone())
            .filter(|path| !path.is_empty());
        if let Some(path) = path {
            self.desktop(Request::Open(path.into()));
        }
    }

    /// Sends the action with Go's confirmation for job `id`, read from the latest reading.
    fn run_job_action(
        self: &Rc<Self>,
        from: &impl IsA<gtk::Widget>,
        command: &'static str,
        id: i64,
    ) {
        // Go's `enabled` is the permission: a visible action it refuses (Move to end at a lane's end, Start while a drain
        // runs) sends nothing, from a button or from the menu.
        let allowed = self
            .last
            .borrow()
            .as_ref()
            .and_then(|snapshot| snapshot.jobs.iter().find(|job| job.id == id))
            .is_some_and(|job| match command {
                "next" => job.actions.next.enabled,
                "last" => job.actions.last.enabled,
                "start" => job.actions.start.enabled,
                "cancel" => job.actions.cancel.enabled,
                _ => false,
            });
        if !allowed {
            return;
        }
        let confirm = self.rows.borrow().get(&id).and_then(|row| {
            let at = match command {
                "next" => 0,
                "start" => 1,
                "cancel" => 2,
                // Move to end has no button and no confirmation.
                _ => return None,
            };
            row.actions[at].confirm.borrow().clone()
        });
        self.act(from, command, id, confirm, command == "cancel");
    }

    fn apply_sensitivity(&self) {
        let allowed = !self.offline.get();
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
        from: &impl IsA<gtk::Widget>,
        command: &'static str,
        id: i64,
        confirm: Option<Confirmation>,
        destructive: bool,
    ) {
        if self.busy.get() {
            self.toast("The queue is still applying the last change.");
            return;
        }
        if self.offline.get() {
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
        self.sent.set(self.sent.get() + 1);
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
            shell.refresh();
        });
    }
}

/// Every window-controls widget below `widget` (the close, minimize and maximize buttons live in them).
fn collect_end_controls(widget: &gtk::Widget, found: &mut Vec<gtk::Widget>) {
    if widget.type_().name() == "GtkWindowControls" {
        found.push(widget.clone());
    }
    let mut child = widget.first_child();
    while let Some(current) = child {
        collect_end_controls(&current, found);
        child = current.next_sibling();
    }
}

/// The width, in sp, below which the navigation pane collapses. Beside the page it needs its least width (180 sp) and the page
/// its own (`MINIMUM_WIDTH`, 360 px): narrower than that sum the two overflow the window, so the pane collapses before.
const NAVIGATION_COLLAPSES_BELOW: f64 = 560.0;

/// The window width, in sp, below which the inspector overlays the page instead of sitting beside it.
const INSPECTOR_OVERLAY_BELOW: f64 = 1100.0;

/// The queue page's width, in pixels, below which the rows' buttons drop their words (the Mac's
/// `ClickableRow.labelledActionsWidth`).
const LABELLED_ACTIONS_WIDTH: i32 = 560;

/// The window's least size: libadwaita recommends 360 px wide and 294 px high so an adaptive window fits a phone.
const MINIMUM_WIDTH: i32 = 360;
const MINIMUM_HEIGHT: i32 = 294;

/// Switches a row's menu items on or off by Go's `enabled` flag of each action; all off while `locked`.
fn set_menu_enabled(row: &JobRow, job: &Job, locked: bool) {
    for (name, state) in [
        ("next", &job.actions.next),
        ("last", &job.actions.last),
        ("start", &job.actions.start),
        ("cancel", &job.actions.cancel),
    ] {
        if let Some(action) = row
            .menu_actions
            .lookup_action(name)
            .and_then(|action| action.downcast::<gio::SimpleAction>().ok())
        {
            action.set_enabled(!locked && state.enabled);
        }
    }
}

/// How many waiting jobs show before the fold (the Mac's `QueueJobList.waitingPreview`).
const WAITING_PREVIEW: usize = 5;

/// The row's context menu in the Mac's order and words: Show details, Open learned workload, Open log, then the actions
/// Go shows.
fn job_menu(job: &Job) -> gio::Menu {
    let menu = gio::Menu::new();
    let first = gio::Menu::new();
    first.append(Some("Show details"), Some("job.details"));
    if job.resources.as_ref().is_some_and(|r| r.learning.is_some()) {
        first.append(Some("Open learned workload"), Some("job.learning"));
    }
    if !job.log_path.is_empty() {
        first.append(Some("Open log"), Some("job.log"));
    }
    menu.append_section(None, &first);
    let second = gio::Menu::new();
    for (visible, label, action) in [
        (job.actions.next.visible, "Run next", "job.next"),
        (job.actions.last.visible, "Move to end", "job.last"),
        (job.actions.start.visible, "Start now…", "job.start"),
        (job.actions.cancel.visible, "Cancel job…", "job.cancel"),
    ] {
        if visible {
            second.append(Some(label), Some(action));
        }
    }
    if second.n_items() > 0 {
        menu.append_section(None, &second);
    }
    menu
}

fn menu_item_labels(menu: &gio::Menu) -> Vec<String> {
    let mut labels = Vec::new();
    for section in 0..menu.n_items() {
        if let Some(links) = menu.item_link(section, "section") {
            for item in 0..links.n_items() {
                if let Some(label) = links.item_attribute_value(item, "label", None) {
                    labels.push(label.get::<String>().unwrap_or_default());
                }
            }
        }
    }
    labels
}

/// What one empty list shows: a symbol, a title, a sentence and, for Running, the command to copy.
fn build_empty(me: &Rc<RefCell<std::rc::Weak<Shell>>>) -> Empty {
    let icon = gtk::Image::builder()
        .pixel_size(16)
        .valign(gtk::Align::Start)
        .css_classes([style::tone_class(Tone::Neutral).as_str()])
        .accessible_role(gtk::AccessibleRole::Presentation)
        .build();
    let title = gtk::Label::builder()
        .css_classes(["heading"])
        .xalign(0.0)
        .build();
    let message = gtk::Label::builder()
        .css_classes(["caption", style::tone_class(Tone::Neutral).as_str()])
        .xalign(0.0)
        .wrap(true)
        .build();
    let command = gtk::Label::builder()
        .label(SNIPPET)
        .css_classes(["caption", "monospace"])
        .selectable(true)
        .build();
    let copy = gtk::Button::builder()
        .icon_name("edit-copy-symbolic")
        .css_classes(["flat", "circular"])
        .tooltip_text("Copy command")
        .build();
    copy.update_property(&[gtk::accessible::Property::Label("Copy command")]);
    let me = me.clone();
    copy.connect_clicked(move |_| {
        if let Some(shell) = me.borrow().upgrade() {
            shell.desktop(Request::Copy(SNIPPET.to_string()));
        }
    });
    let snippet = gtk::Box::builder()
        .spacing(4)
        .halign(gtk::Align::Start)
        .build();
    snippet.append(&command);
    snippet.append(&copy);
    let text = gtk::Box::builder()
        .orientation(gtk::Orientation::Vertical)
        .spacing(4)
        .hexpand(true)
        .build();
    text.append(&title);
    text.append(&message);
    text.append(&snippet);
    let widget = gtk::Box::builder()
        .spacing(12)
        .margin_top(10)
        .margin_bottom(10)
        .margin_start(12)
        .margin_end(12)
        .build();
    widget.append(&icon);
    widget.append(&text);
    Empty {
        widget,
        icon,
        title,
        message,
        snippet,
    }
}

/// A widget in words: its type, name, label and the chain of parents up to the window, with the state that decides
/// whether it can hold focus. For the tests' failure messages.
#[doc(hidden)]
pub fn describe_widget(widget: Option<&gtk::Widget>) -> String {
    let Some(widget) = widget else {
        return "none".into();
    };
    let label = widget
        .downcast_ref::<gtk::Button>()
        .and_then(|b| b.label().map(|l| l.to_string()))
        .or_else(|| {
            widget
                .downcast_ref::<gtk::Label>()
                .map(|l| l.label().to_string())
        })
        .or_else(|| widget.tooltip_text().map(|t| t.to_string()))
        .unwrap_or_default();
    let mut chain = Vec::new();
    let mut parent = widget.parent();
    while let Some(p) = parent {
        chain.push(format!("{}({})", p.type_().name(), p.widget_name()));
        parent = p.parent();
    }
    format!(
        "{}({}) label {:?} [sensitive {} visible {} mapped {} focusable {} can-target {}] in {}",
        widget.type_().name(),
        widget.widget_name(),
        label,
        widget.is_sensitive(),
        widget.is_visible(),
        widget.is_mapped(),
        widget.is_focusable(),
        widget.can_target(),
        chain.join(" < ")
    )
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
    i32::try_from(Page::all().position(|p| p == page).unwrap_or(0)).unwrap_or(0)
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

/// The Settings heading: a label announced as a heading.
fn heading_label() -> gtk::Label {
    gtk::Label::builder()
        .label(SETTINGS_HEADING)
        .xalign(0.0)
        .margin_top(12)
        .margin_bottom(4)
        .margin_start(12)
        .accessible_role(gtk::AccessibleRole::Heading)
        .css_classes(["heading", style::tone_class(Tone::Neutral).as_str()])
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
