//! The main window: an `AdwNavigationSplitView` with the nine pages (spec section 1). The Queue
//! page renders Go's status as it is; the other pages are placeholders in `AdwPreferencesPage`s.
//! Click rule (ADR 0008): actions are trailing buttons; each one's visibility, state and
//! confirmation text come from Go's action state.
//!
//! Refreshing is single-flight and updates rows in place by job id, so a read that lands while a
//! row has focus never replaces the row, and a screen reader keeps its place.

use crate::agents::{self, Agents};
use crate::assist::{self, Backend};
use crate::assist_dialog::Assist;
use crate::autostart::{self, LoginItem};
use crate::client::{
    Client, ClientError, Headroom, QueueAction, parse_advice, parse_settings, parse_status,
};
use crate::desktop::{self, Request};
use crate::detail::{Detail, Hooks};
use crate::general::{self, General};
use crate::learning::Backend as LearningBackend;
use crate::learning_page::LearningPage;
use crate::model::{Action, Advice, Job, List, Settings, Snapshot, Tone};
use crate::pages::{Page, SETTINGS_HEADING};
use crate::permissions::{self, Permissions};
use crate::phone::{self, Phone};
use crate::report::{self, Computer};
use crate::rows::{
    Confirmation, JobRow, MOVES, PAUSE_MENU, RESUME_MENU, ROW_BUTTONS, SelectionBar,
};
use crate::scheduling::{self, Pickers, Scheduling};
use crate::setup::Packager;
use crate::setup_page::{self, SetupWindow};
use crate::style;
use crate::system::copy::controls as controls_copy;
use crate::system::{AdviceView, HostMeters, System, announce};
use crate::updates::{self, Updates};
use crate::window_state;
use crate::words::{self, Clock};
use adw::prelude::*;
use gtk::{gdk, gio, glib};
use std::cell::{Cell, RefCell};
use std::collections::{HashMap, HashSet};
use std::rc::Rc;

/// Where status comes from: the real controller, or a recorded reading for screenshots and tests.
#[derive(Clone)]
pub enum Source {
    Live(Client),
    /// A recorded status, and optionally the recorded advice and the recorded headroom that go with it.
    Fixture(Vec<u8>, Option<Vec<u8>>, Option<Vec<u8>>),
}

impl Source {
    pub fn read(&self) -> Result<Snapshot, ClientError> {
        match self {
            Source::Live(client) => client.status(),
            Source::Fixture(bytes, ..) => parse_status(bytes),
        }
    }

    /// The queue-length advice: Go's, or the recorded one; a recording without advice has none yet.
    pub fn read_advice(&self) -> Result<Option<Advice>, ClientError> {
        match self {
            Source::Live(client) => client.advice().map(Some),
            Source::Fixture(_, advice, _) => advice.as_deref().map(parse_advice).transpose(),
        }
    }

    /// The headroom and the range Go accepts for it: Go's, or the recorded one; a recording without it has none.
    pub fn read_settings(&self) -> Result<Option<Settings>, ClientError> {
        match self {
            Source::Live(client) => client.settings().map(Some),
            Source::Fixture(_, _, settings) => settings.as_deref().map(parse_settings).transpose(),
        }
    }

    /// What Go says of each agent's instruction file: Go's, or the recording a capture was given.
    pub fn read_agents(
        &self,
        recorded: Option<&[u8]>,
    ) -> Result<Option<agents::Status>, ClientError> {
        match (self, recorded) {
            (_, Some(bytes)) => agents::parse(bytes).map(Some),
            (Source::Live(client), None) => client.agents_status().map(Some),
            (Source::Fixture(..), None) => Ok(None),
        }
    }

    /// What Go says of phone access: Go's, or the recording a capture was given. A recorded window with no recording has none.
    pub fn read_phone(
        &self,
        recorded: Option<&[u8]>,
        check_firewall: bool,
    ) -> Result<Option<phone::Status>, ClientError> {
        match (self, recorded) {
            (_, Some(bytes)) => phone::parse(bytes).map(Some),
            (Source::Live(client), None) => client.phone_status(check_firewall).map(Some),
            (Source::Fixture(..), None) => Ok(None),
        }
    }

    /// What Go says of this build and, unless `installed_only`, of the newest one the signed feed names: Go's answer, or the
    /// recording a capture was given. A recording with nothing to compare is an untracked build, which fetches nothing.
    pub fn read_updates(
        &self,
        installed_only: bool,
        recorded: Option<&[u8]>,
    ) -> Result<updates::Report, ClientError> {
        match (self, recorded) {
            (_, Some(bytes)) => updates::parse(bytes),
            (Source::Live(client), None) => client.update_check(installed_only),
            (Source::Fixture(..), None) => updates::parse(
                br#"{"schemaVersion":1,"state":"untracked","version":null,"build":null,"latest":null}"#,
            ),
        }
    }

    /// Where the update preference is kept: only a live app keeps one.
    pub fn update_store(&self) -> updates::Store {
        match self {
            Source::Live(_) => updates::Store::for_this_user(),
            Source::Fixture(..) => updates::Store::none(),
        }
    }

    /// The login item: this app's own autostart entry, or, for a recording, one that only remembers.
    pub fn login_item(&self) -> LoginItem {
        match self {
            Source::Live(_) => LoginItem::for_this_app(),
            Source::Fixture(..) => LoginItem::recorded(autostart::State {
                status: autostart::Status::NotRegistered,
                can_enable: true,
            }),
        }
    }
}

/// What runs once after the headroom has been read.
pub type AfterRead = Box<dyn FnOnce(&Rc<Shell>)>;

/// Whether a change of the limit or the mode is on its way, or has been answered and waits for the next reading, which is
/// what the pickers then show (the Mac's `pendingLimit`).
#[derive(Clone, Copy, PartialEq, Eq)]
enum Picking {
    Idle,
    InFlight,
    Landed,
}

fn headroom_index(key: Headroom) -> usize {
    match key {
        Headroom::Memory => 0,
        Headroom::Cpu => 1,
    }
}

/// Told what a scheduled update check decided about the notification.
pub type UpdateHook = Box<dyn Fn(updates::Outcome)>;

/// Told when Go has recorded a choice about phone access, so the helper supervisor starts or stops the service.
pub type PhoneHook = Box<dyn Fn(bool)>;

/// Opens the desktop's notification settings; the words of a failure come back.
pub type SettingsOpener = Box<dyn Fn(permissions::Desktop) -> Result<(), String>>;

/// Seconds between the reads of the Phone access page while it is shown (the Mac's five).
const PHONE_POLL_SECONDS: u32 = 5;

/// One tick of a timer that holds its subject weakly: it runs `tick` while the subject lives and ends the timer when it does not.
pub fn poll_step<T>(subject: &std::rc::Weak<T>, tick: impl FnOnce(&Rc<T>)) -> glib::ControlFlow {
    match subject.upgrade() {
        Some(subject) => {
            tick(&subject);
            glib::ControlFlow::Continue
        }
        None => glib::ControlFlow::Break,
    }
}

/// Told of each reading.
pub type ReadingHook = Box<dyn Fn(&Snapshot)>;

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

/// The Queue page's notices and controls, as widgets, for the tests.
#[doc(hidden)]
pub struct Controls<'a> {
    pub paused: &'a adw::Banner,
    pub drain: &'a adw::Banner,
    pub legacy: &'a gtk::Label,
    pub drain_button: &'a gtk::MenuButton,
    pub notes: &'a gtk::Button,
    pub notes_text: &'a gtk::Label,
    pub resume_name: String,
    pub drain_name: String,
    pub footer: &'a gtk::Label,
    pub footer_dot: &'a gtk::Box,
    pub error: &'a adw::Banner,
    pub unreadable: &'a adw::StatusPage,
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

/// What the Copy button next to it says it did (Linux-only words: the Mac's component copies without a word).
pub const COMMAND_COPIED: &str = "Command copied";

type Then = Box<dyn FnOnce(&Rc<Shell>)>;

/// An open confirmation and what it asks about.
struct Question {
    dialog: adw::AlertDialog,
    command: &'static str,
    id: i64,
    words: Confirmation,
    destructive: bool,
    /// Why it cannot be answered now: the queue could not be read, or Go no longer allows the action.
    note: Option<String>,
    /// A replacement takes a press on its answer only once it has been shown and no pointer button is held, so that a press
    /// begun on the old words never counts for the new ones. The first one a person opened is both from the start.
    shown: bool,
    armed: bool,
}

/// The Mac's words for a question about a job that left the queue (`QueueStore.swift`).
const JOB_GONE: &str =
    "This job is no longer in the current queue. Return to the queue to see its latest status.";

/// Told the tray's update line.
pub type LineHook = Box<dyn Fn(Option<String>)>;

/// Copies the crash report; `false` when it could not.
pub type CopyHook = Box<dyn Fn(&str) -> bool>;

/// Stands in for the browser: opens an address, or says why not.
pub type OpenHook = Box<dyn Fn(&str) -> Result<(), String>>;

pub struct Shell {
    /// Where a crash waits to be offered.
    crash_store: RefCell<report::Store>,
    /// How the report is copied, when a test or capture replaces the clipboard.
    crash_copy: RefCell<Option<CopyHook>>,
    /// What opens the issue form, when a test replaces the browser.
    form_opener: RefCell<Option<OpenHook>>,
    /// The crash on disk has been put to the person in this run, and nothing has undone that.
    crash_offered: Cell<bool>,
    /// The prompt, or its failed-copy warning, while it is open.
    crash_dialog: RefCell<Option<adw::AlertDialog>>,
    /// A capture waits for the prompt.
    crash_wanted: Cell<bool>,
    /// What `after_dialog` still has to run.
    after_dialog: RefCell<Option<Then>>,
    /// Where the window's size is kept.
    window_store: RefCell<window_state::Store>,
    /// The number beside Queue in the sidebar, and what its row is called.
    badge: gtk::Label,
    badge_name: RefCell<String>,
    selection: SelectionBar,
    /// The waiting jobs picked to move together.
    picked: RefCell<HashSet<i64>>,
    /// The picked jobs the bar stands for, in the queue's order.
    selection_shown: RefCell<Vec<i64>>,
    /// The jobs just moved, and the first read that can show them moved: the keyboard goes with them.
    follow: RefCell<Option<(u32, Vec<i64>)>>,
    /// The confirmation that is open.
    question: RefCell<Option<Question>>,
    /// Whether a pointer button or a finger is down on the window.
    pointer_down: Cell<bool>,
    queue_scroll: gtk::ScrolledWindow,
    pub window: adw::ApplicationWindow,
    pub sidebar: gtk::ListBox,
    pub split: adw::NavigationSplitView,
    stack: gtk::Stack,
    content: adw::NavigationPage,
    toasts: adw::ToastOverlay,
    /// The Queue page's header bar, kept for the overflow diagnostics (`layout_chain`).
    content_bar: adw::HeaderBar,
    banner: adw::Banner,
    summary: gtk::Box,
    word: gtk::Label,
    counts: gtk::Label,
    /// The scheduler's notes beside the counts: they open System, where they are explained.
    notes: gtk::Button,
    notes_text: gtk::Label,
    drain_button: gtk::MenuButton,
    drain_menu: gio::Menu,
    /// The choices the Drain menu was built from, and the window actions made for them.
    drain_key: RefCell<String>,
    drain_names: RefCell<Vec<String>>,
    drain_banner: adw::Banner,
    /// What a screen reader says for the banners' buttons, which libadwaita gives no accessible name of their own.
    resume_name: RefCell<String>,
    drain_name: RefCell<String>,
    legacy: gtk::Label,
    meters: HostMeters,
    footer_dot: gtk::Box,
    footer_text: gtk::Label,
    system: Rc<System>,
    /// Learning: the groups and a group's detail, and what a capture or a test recorded in place of Go.
    learning: Rc<LearningPage>,
    learning_recording: RefCell<Option<(Vec<u8>, Vec<u8>)>>,
    advice: RefCell<Option<Advice>>,
    advice_error: RefCell<Option<String>>,
    advice_reading: Cell<bool>,
    advice_reads: Cell<u32>,
    /// Settings > Scheduling and the Queue page's pickers, and what they were last given to show.
    scheduling: Rc<Scheduling>,
    pickers: Rc<Pickers>,
    picking: Cell<Picking>,
    settings: RefCell<Option<Settings>>,
    /// Why the headroom could not be read, and why a change of it was not saved or was refused: kept apart, so reading it
    /// again after a failed save does not hide the failure.
    settings_error: RefCell<Option<String>>,
    save_error: RefCell<Option<String>>,
    /// The headroom that error is about.
    error_about: Cell<Option<Headroom>>,
    /// Counts the refusals and failures of the Scheduling page, and of the login switch: each is announced once.
    error_events: Cell<u64>,
    login_events: Cell<u64>,
    settings_notice: RefCell<Option<String>>,
    settings_reading: Cell<bool>,
    settings_again: Cell<bool>,
    settings_reads: Cell<u32>,
    /// Run once, when the headroom has been read (a capture types into a row then).
    after_settings: RefCell<Option<AfterRead>>,
    /// A headroom is on its way to Go, or its rows hold what the person chose until the reading that confirms it.
    writing: Cell<bool>,
    holding: Cell<bool>,
    /// The value each headroom (memory, CPU) was last asked for and has not been sent yet.
    wanted: [Cell<Option<i64>>; 2],
    headroom_sent: RefCell<Vec<(Headroom, i64)>>,
    /// Settings > Agents: what Go said of each agent's instruction file, and the change that is on its way.
    agents: Rc<Agents>,
    agents_state: RefCell<agents::State>,
    /// A recorded answer a capture shows instead of asking Go.
    agents_recording: RefCell<Option<Vec<u8>>>,
    agents_reads: Cell<u32>,
    toasts_shown: RefCell<Vec<String>>,
    copy_announced: RefCell<Vec<String>>,
    agents_sent: RefCell<Vec<(String, String)>>,
    /// System > Ask agent: the header button (the System page only, and only where something can answer), what a capture or a
    /// test recorded in place of Go and the harness, and the dialog that is open.
    ask_agent: gtk::Button,
    assist_recording: RefCell<Option<(Vec<u8>, Vec<u8>)>>,
    assist: RefCell<std::rc::Weak<Assist>>,
    /// A capture asked for the dialog once the window is shown, and it is not open yet.
    assist_wanted: Cell<bool>,
    /// Settings > Phone access: what Go said of phone access, and the change that is on its way.
    phone: Rc<Phone>,
    phone_state: RefCell<phone::State>,
    phone_recording: RefCell<Option<Vec<u8>>>,
    phone_reads: Cell<u32>,
    /// A read is on its way, and the number of changes begun: an answer that was read before a change began is stale.
    phone_reading: Cell<bool>,
    /// A read with a firewall check was asked for while another was on its way.
    phone_check_pending: Cell<bool>,
    /// The read on its way asks the firewall again.
    phone_reading_checks: Cell<bool>,
    phone_epoch: Cell<u64>,
    /// The controller commands this window sent (`enable`, `disable`, `configure`), for the tests.
    phone_sent: RefCell<Vec<String>>,
    /// Told after Go has recorded the choice, so the helper supervisor starts or stops the phone service.
    pub on_phone_access: RefCell<Option<PhoneHook>>,
    /// The setup window: its own window, shown by `--setup`, by a refusal that stands, and when a person opens the app over one.
    setup: Rc<SetupWindow>,
    /// Settings > Permissions: what this session offers (the notification service, the tray host) and how it is told.
    permissions: Rc<Permissions>,
    permissions_env: RefCell<permissions::Environment>,
    permissions_recorded: Cell<bool>,
    permissions_reads: Cell<u32>,
    /// The bus the notification service is looked for on: the session's, unless a test names another.
    notifications_bus: RefCell<Option<gio::DBusConnection>>,
    /// How the desktop's notification settings are opened: the real launcher, or a test's.
    settings_opener: RefCell<SettingsOpener>,
    /// Settings > About and updates: what Go said of this build and of the newest one, and the choice about automatic checks.
    updates: Rc<Updates>,
    updates_state: RefCell<updates::State>,
    updates_recording: RefCell<Option<Vec<u8>>>,
    updates_store: RefCell<updates::Store>,
    updates_reads: Cell<u32>,
    updates_checks: Cell<u32>,
    /// Scheduled checks run only once the app starts them (`start_update_schedule`): a capture or a test never reaches the network.
    updates_scheduled: Cell<bool>,
    /// Told what a scheduled check decided about the notification.
    pub on_update: RefCell<Option<UpdateHook>>,
    /// Settings > General: the login item as the autostart entry says it is now.
    general: Rc<General>,
    login: RefCell<LoginItem>,
    login_state: RefCell<Option<autostart::State>>,
    login_error: RefCell<Option<String>>,
    login_reading: Cell<bool>,
    login_changing: Cell<bool>,
    login_reads: Cell<u32>,
    login_sent: RefCell<Vec<bool>>,
    resuming: Cell<bool>,
    /// When the last read arrived: the footer's "Last change".
    last_change: Cell<Option<f64>>,
    /// The changes to the queue itself that were sent, for the tests.
    queue_sent: RefCell<Vec<QueueAction>>,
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
    /// Told that a read failed: what the last reading said is old.
    pub on_unreadable: RefCell<Option<Box<dyn Fn()>>>,
    /// Told the tray's update line each time the updates state changes.
    pub on_update_line: RefCell<Option<LineHook>>,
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
        // Running plus waiting beside Queue, as the Mac's sidebar badge: none for an empty queue. The row's accessible name
        // says it, so the number itself is decoration.
        let badge = gtk::Label::builder()
            .css_classes([
                "caption",
                "numeric",
                style::tone_class(Tone::Neutral).as_str(),
            ])
            .halign(gtk::Align::End)
            .hexpand(true)
            .visible(false)
            .accessible_role(gtk::AccessibleRole::Presentation)
            .build();
        if let Some(content) = sidebar
            .row_at_index(index_of(Page::Queue))
            .and_then(|row| row.child())
            .and_downcast::<gtk::Box>()
        {
            content.append(&badge);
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
        let menu = crate::commands::primary_menu();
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
        // Go's words in a banner are text: a `<` or `&` in a failure is shown, not parsed.
        banner.set_use_markup(false);
        banner.set_button_label(Some(controls_copy::RESUME[0]));
        let drain_banner = adw::Banner::new("");
        // Go's words in a banner are text: a `<` or `&` in a failure is shown, not parsed.
        drain_banner.set_use_markup(false);
        let legacy = gtk::Label::builder()
            .label(controls_copy::LEGACY)
            .css_classes(["callout", style::tone_class(Tone::Neutral).as_str()])
            .xalign(0.0)
            .wrap(true)
            .visible(false)
            .build();
        let word = gtk::Label::builder().css_classes(["title-3"]).build();
        let counts = gtk::Label::builder()
            .css_classes([style::tone_class(Tone::Neutral)])
            .xalign(0.0)
            .build();
        // The notes the scheduler adds (the floor over the headroom, the swap brake): one button that opens System.
        let notes_text = gtk::Label::builder()
            .css_classes(["caption-heading"])
            .wrap(true)
            .xalign(0.0)
            .build();
        style::set_tone(&notes_text, Tone::Caution);
        let notes_row = gtk::Box::builder().spacing(4).build();
        notes_row.append(&notes_text);
        notes_row.append(
            &gtk::Image::builder()
                .icon_name("go-next-symbolic")
                .pixel_size(12)
                .accessible_role(gtk::AccessibleRole::Presentation)
                .build(),
        );
        let notes = gtk::Button::builder()
            .css_classes(["flat"])
            .child(&notes_row)
            .valign(gtk::Align::Center)
            .visible(false)
            .build();
        let drain_menu = gio::Menu::new();
        let drain_button = gtk::MenuButton::builder()
            .label(controls_copy::DRAIN[0])
            .menu_model(&drain_menu)
            .always_show_arrow(true)
            .tooltip_text(controls_copy::DRAIN[4])
            .halign(gtk::Align::Start)
            .visible(false)
            .build();
        drain_button.update_property(&[gtk::accessible::Property::Label(controls_copy::DRAIN[3])]);
        let summary = gtk::Box::builder()
            .orientation(gtk::Orientation::Horizontal)
            .spacing(12)
            .visible(false)
            .build();
        summary.append(&word);
        summary.append(&counts);
        // What can be done sits on a row of its own under the status, with the notes that open System: a wrapping flow box
        // here mis-measured its height on GTK 4.14 and drew the notes over Drain.
        let actions_row = gtk::Box::builder().spacing(12).build();
        actions_row.append(&drain_button);
        actions_row.append(&notes);
        let meters = HostMeters::new();
        let error_page = adw::StatusPage::builder()
            .icon_name("network-offline-symbolic")
            .title(controls_copy::UNREADABLE[1])
            .description(controls_copy::UNREADABLE[2])
            .visible(false)
            .build();
        let error_banner = adw::Banner::new("");
        // Go's words in a banner are text: a `<` or `&` in a failure is shown, not parsed.
        error_banner.set_use_markup(false);
        // The Mac's order: what failed to load, then the paused, drain and legacy notices.
        queue_box.append(&error_banner);
        queue_box.append(&banner);
        queue_box.append(&drain_banner);
        queue_box.append(&legacy);
        queue_box.append(&error_page);
        let me: Rc<RefCell<std::rc::Weak<Shell>>> = Rc::new(RefCell::new(std::rc::Weak::new()));
        // What the person asks for on the Scheduling page and the Queue page's pickers goes to the window once it exists.
        let hooks = scheduling::Hooks {
            limit: Rc::new({
                let me = me.clone();
                move |limit| {
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.queue_action(QueueAction::Limit(limit));
                    }
                }
            }),
            mode: Rc::new({
                let me = me.clone();
                move |mode| {
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.queue_action(QueueAction::Scheduling(mode));
                    }
                }
            }),
            headroom: Rc::new({
                let me = me.clone();
                move |key, percent| {
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.save_headroom(key, percent);
                    }
                }
            }),
            rejected: Rc::new({
                let me = me.clone();
                move |key| {
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.reject_headroom(key);
                    }
                }
            }),
        };
        let pickers = Pickers::new(&hooks);
        let scheduling = Scheduling::new(&hooks);
        let general = General::new(Rc::new({
            let me = me.clone();
            move |enabled| {
                if let Some(shell) = me.borrow().upgrade() {
                    shell.set_login(enabled);
                }
            }
        }));
        let updates = Updates::new(updates::Hooks {
            check: Rc::new({
                let me = me.clone();
                move || {
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.check_updates(false);
                    }
                }
            }),
            automatic: Rc::new({
                let me = me.clone();
                move |on| {
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.set_automatic_updates(on);
                    }
                }
            }),
            open: Rc::new({
                let me = me.clone();
                move |url| {
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.desktop(Request::OpenUri(url));
                    }
                }
            }),
        });
        let phone = Phone::new(phone::Hooks {
            enable: Rc::new({
                let me = me.clone();
                move |on| {
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.set_phone_enabled(on);
                    }
                }
            }),
            save: Rc::new({
                let me = me.clone();
                move |password| {
                    me.borrow()
                        .upgrade()
                        .is_some_and(|shell| shell.save_phone_password(password))
                }
            }),
            copy: Rc::new({
                let me = me.clone();
                move |text, done| {
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.copy(text, done);
                    }
                }
            }),
            open: Rc::new({
                let me = me.clone();
                move |url| {
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.desktop(Request::OpenUri(url));
                    }
                }
            }),
            reveal: Rc::new({
                let me = me.clone();
                move |path| {
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.desktop(Request::Reveal(path.into()));
                    }
                }
            }),
        });
        let setup = SetupWindow::new(
            app,
            true,
            Packager::this_system(),
            setup_page::Hooks {
                desktop: Rc::new({
                    let me = me.clone();
                    move |request, parent, failed| {
                        if let Some(shell) = me.borrow().upgrade() {
                            shell.desktop_from(parent, request, move |text| failed(text));
                        }
                    }
                }),
            },
        );
        let permissions = Permissions::new(permissions::Hooks {
            act: Rc::new({
                let me = me.clone();
                move |action| {
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.permissions_act(action);
                    }
                }
            }),
        });
        let agents = Agents::new(
            Rc::new({
                let me = me.clone();
                move |runner: &str, enabled: bool| {
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.change_agent(runner, enabled);
                    }
                }
            }),
            Rc::new({
                let me = me.clone();
                move |text: String| {
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.copy(text, agents::copy::COPIED);
                    }
                }
            }),
        );
        actions_row.insert_child_after(&pickers.hint, Some(&drain_button));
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
            .vexpand(true)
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
        // The controls above the lists (the status, the notes, Drain and the host meters) and the footer line below them stay
        // in place while the lists scroll, as on the Mac; each is as wide as the lists.
        let controls = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .spacing(8)
            .margin_top(12)
            .margin_bottom(12)
            .margin_start(12)
            .margin_end(12)
            .build();
        // Stacked as on the Mac, so the controls fit beside an open inspector: the status, then what can be done, then the meters.
        controls.append(&summary);
        controls.append(&pickers.root);
        controls.append(&actions_row);
        controls.append(&meters.root);
        let footer_dot = gtk::Box::builder()
            .css_classes(["aq-dot"])
            .valign(gtk::Align::Center)
            .accessible_role(gtk::AccessibleRole::Presentation)
            .build();
        let footer_text = gtk::Label::builder()
            .css_classes(["caption", style::tone_class(Tone::Neutral).as_str()])
            .xalign(0.0)
            .wrap(true)
            .hexpand(true)
            .build();
        let footer = gtk::Box::builder()
            .spacing(8)
            .margin_top(6)
            .margin_bottom(6)
            .margin_start(12)
            .margin_end(12)
            .build();
        footer.append(&footer_dot);
        footer.append(&footer_text);
        let clamped =
            |child: &gtk::Box| adw::Clamp::builder().maximum_size(960).child(child).build();
        let queue_page = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .build();
        queue_page.append(&clamped(&controls));
        queue_page.append(&gtk::Separator::new(gtk::Orientation::Horizontal));
        queue_page.append(&queue_scroll);
        let selection = SelectionBar::new();
        queue_page.append(&selection.refused);
        queue_page.append(&selection.widget);
        queue_page.append(&gtk::Separator::new(gtk::Orientation::Horizontal));
        queue_page.append(&clamped(&footer));
        let queue_bin = adw::BreakpointBin::builder()
            .child(&queue_page)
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
        // A mention of the Scheduling page opens it, as on the Mac.
        let open_scheduling: Rc<dyn Fn()> = Rc::new({
            let me = me.clone();
            move || {
                if let Some(shell) = me.borrow().upgrade() {
                    shell.show(Page::Scheduling);
                    shell.split.set_show_content(true);
                }
            }
        });
        let system = System::new(open_scheduling);
        let learning = LearningPage::new();
        stack.add_named(&system.page, Some(Page::System.title()));
        stack.add_named(&learning.widget, Some(Page::Learning.title()));
        stack.add_named(&general.page, Some(Page::General.title()));
        stack.add_named(&scheduling.page, Some(Page::Scheduling.title()));
        stack.add_named(&agents.page, Some(Page::Agents.title()));
        stack.add_named(&phone.page, Some(Page::PhoneAccess.title()));
        stack.add_named(&updates.page, Some(Page::Updates.title()));
        stack.add_named(&permissions.page, Some(Page::Permissions.title()));
        for page in Page::all().filter(|page| {
            !matches!(
                page,
                Page::Queue
                    | Page::Learning
                    | Page::System
                    | Page::General
                    | Page::Scheduling
                    | Page::Agents
                    | Page::PhoneAccess
                    | Page::Updates
                    | Page::Permissions
            )
        }) {
            stack.add_named(&placeholder(page), Some(page.title()));
        }
        let toasts = adw::ToastOverlay::new();
        toasts.set_child(Some(&stack));
        // The page is clipped to its own allocation: GTK widgets draw outside it by default, and on libadwaita 1.5 the page then
        // showed at the foot of the inspector that overlays it (the narrow job detail capture on Ubuntu 24.04).
        toasts.set_overflow(gtk::Overflow::Hidden);
        stack.set_overflow(gtk::Overflow::Hidden);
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
                move |id| {
                    if let Some(shell) = me.borrow().upgrade() {
                        shell.open_learning(&id);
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
        // The Mac's AssistButton sits in the System page's header, beside Refresh.
        let ask_agent = gtk::Button::builder()
            .label(assist::copy::TITLE)
            .tooltip_text(assist::copy::HELP)
            .action_name("win.ask-agent")
            .visible(false)
            .build();
        let content_bar = adw::HeaderBar::new();
        content_bar.pack_end(&refresh);
        content_bar.pack_end(&ask_agent);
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
            .title(Page::Queue.title())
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
        overlay.add_setter(&learning.widget, "collapsed", Some(&true.to_value()));
        window.add_breakpoint(overlay);
        // The pane's least width is in sp and the page's in px, so the condition holds below either: at a text scale under 1 the
        // sp value is the smaller one and the two would overflow between them.
        let narrow = adw::Breakpoint::new(adw::BreakpointCondition::new_or(
            adw::BreakpointCondition::new_length(
                adw::BreakpointConditionLengthType::MaxWidth,
                NAVIGATION_COLLAPSES_BELOW,
                adw::LengthUnit::Sp,
            ),
            adw::BreakpointCondition::new_length(
                adw::BreakpointConditionLengthType::MaxWidth,
                NAVIGATION_COLLAPSES_BELOW,
                adw::LengthUnit::Px,
            ),
        ));
        narrow.add_setter(&split, "collapsed", Some(&true.to_value()));
        narrow.add_setter(&inspector, "collapsed", Some(&true.to_value()));
        narrow.add_setter(&learning.widget, "collapsed", Some(&true.to_value()));
        window.add_breakpoint(narrow);
        style::follow_appearance(&window);
        // The last crash is offered when the window comes on screen, after what brought it there has also opened the setup
        // window, if it does.
        let mapped = me.clone();
        window.connect_map(move |_| {
            let me = mapped.clone();
            glib::idle_add_local_once(move || {
                if let Some(shell) = me.borrow().upgrade() {
                    shell.offer_crash();
                }
            });
        });
        let setup_closed = me.clone();
        setup.window.connect_visible_notify(move |window| {
            if let Some(shell) = setup_closed.borrow().upgrade() {
                // The two never cover each other: the setup window takes the prompt away, and gives it back.
                if window.is_visible() {
                    shell.withdraw_crash();
                } else {
                    shell.offer_crash();
                }
            }
        });
        let window_store = match source {
            Source::Live(_) => window_state::Store::for_this_user(),
            Source::Fixture(..) => window_state::Store::none(),
        };
        if let Some(state) = window_store.load() {
            window_state::restore(&window, state);
        }
        // Closing the window never stops the queue or the app: it hides (spec section 2, app presence).
        let closing = me.clone();
        window.connect_close_request(move |window| {
            if let Some(shell) = closing.borrow().upgrade() {
                shell.save_window_state();
            }
            window.set_visible(false);
            glib::Propagation::Stop
        });

        let shell = Rc::new(Self {
            crash_store: RefCell::new(match source {
                Source::Live(_) => report::Store::for_this_user(),
                Source::Fixture(..) => report::Store::none(),
            }),
            crash_copy: RefCell::default(),
            crash_wanted: Cell::new(false),
            form_opener: RefCell::default(),
            crash_offered: Cell::new(false),
            crash_dialog: RefCell::default(),
            after_dialog: RefCell::default(),
            window_store: RefCell::new(window_store),
            badge,
            badge_name: RefCell::default(),
            selection,

            picked: RefCell::default(),

            selection_shown: RefCell::default(),
            follow: RefCell::default(),
            question: RefCell::default(),
            pointer_down: Cell::new(false),
            queue_scroll,
            window,
            sidebar,
            split,
            stack,
            content,
            toasts,
            content_bar,
            banner,
            summary,
            word,
            counts,
            notes,
            notes_text,
            drain_button,
            drain_menu,
            drain_key: RefCell::default(),
            drain_names: RefCell::default(),
            drain_banner,
            resume_name: RefCell::default(),
            drain_name: RefCell::default(),
            legacy,
            meters,
            footer_dot,
            footer_text,
            system,
            learning,
            learning_recording: RefCell::default(),
            advice: RefCell::default(),
            advice_error: RefCell::default(),
            advice_reading: Cell::new(false),
            advice_reads: Cell::new(0),
            scheduling,
            pickers,
            picking: Cell::new(Picking::Idle),
            settings: RefCell::default(),
            settings_error: RefCell::default(),
            save_error: RefCell::default(),
            error_about: Cell::new(None),
            error_events: Cell::new(0),
            login_events: Cell::new(0),
            settings_notice: RefCell::default(),
            settings_reading: Cell::new(false),
            settings_again: Cell::new(false),
            settings_reads: Cell::new(0),
            after_settings: RefCell::new(None),
            writing: Cell::new(false),
            holding: Cell::new(false),
            wanted: [Cell::new(None), Cell::new(None)],
            headroom_sent: RefCell::default(),
            updates_store: RefCell::new(source.update_store()),
            updates_state: RefCell::new(updates::State {
                preference: source.update_store().load(),
                ..updates::State::default()
            }),
            ask_agent,
            assist_recording: RefCell::default(),
            assist: RefCell::default(),
            assist_wanted: Cell::new(false),
            phone,
            phone_state: RefCell::default(),
            phone_recording: RefCell::default(),
            phone_reads: Cell::new(0),
            phone_reading: Cell::new(false),
            phone_check_pending: Cell::new(false),
            phone_reading_checks: Cell::new(false),
            phone_epoch: Cell::new(0),
            phone_sent: RefCell::default(),
            on_phone_access: RefCell::new(None),
            setup,
            permissions,
            permissions_env: RefCell::new(permissions::this_session()),
            permissions_recorded: Cell::new(false),
            permissions_reads: Cell::new(0),
            notifications_bus: RefCell::new(None),
            settings_opener: RefCell::new(Box::new(permissions::open_notification_settings)),
            updates,
            updates_recording: RefCell::default(),
            updates_reads: Cell::new(0),
            updates_checks: Cell::new(0),
            updates_scheduled: Cell::new(false),
            on_update: RefCell::new(None),
            agents,
            agents_state: RefCell::default(),
            agents_recording: RefCell::default(),
            agents_reads: Cell::new(0),
            toasts_shown: RefCell::default(),
            copy_announced: RefCell::default(),
            agents_sent: RefCell::default(),
            general,
            login: RefCell::new(source.login_item()),
            login_state: RefCell::default(),
            login_error: RefCell::default(),
            login_reading: Cell::new(false),
            login_changing: Cell::new(false),
            login_reads: Cell::new(0),
            login_sent: RefCell::default(),
            resuming: Cell::new(false),
            last_change: Cell::new(None),
            queue_sent: RefCell::default(),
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
            on_unreadable: RefCell::new(None),
            on_update_line: RefCell::new(None),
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
        crate::overlay::on_hidden_by_the_page(
            &shell.inspector,
            {
                let weak = weak.clone();
                move || {
                    weak.upgrade().is_some_and(|shell| {
                        shell.selected.get().is_some() && !shell.hiding_inspector.get()
                    })
                }
            },
            move || {
                if let Some(shell) = weak.upgrade() {
                    shell.close_detail();
                }
            },
        );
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
        shell.banner.connect_button_clicked(move |_| {
            if let Some(shell) = weak.upgrade() {
                shell.queue_action(QueueAction::Resume);
            }
        });
        let weak = Rc::downgrade(&shell);
        shell.drain_banner.connect_button_clicked(move |_| {
            if let Some(shell) = weak.upgrade() {
                shell.queue_action(QueueAction::Undrain);
            }
        });
        let weak = Rc::downgrade(&shell);
        shell.notes.connect_clicked(move |_| {
            if let Some(shell) = weak.upgrade() {
                shell.show(Page::System);
                shell.split.set_show_content(true);
            }
        });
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
            if let (Some(shell), Some(row)) = (weak.upgrade(), row)
                && let Some(page) =
                    Page::all().find(|page| page.title() == row.widget_name().as_str())
            {
                shell.show(page);
                shell.split.set_show_content(true);
            }
        });
        if let Some(row) = shell.sidebar.row_at_index(0) {
            shell.sidebar.select_row(Some(&row));
        }
        let weak = Rc::downgrade(&shell);
        let action = gtk::gio::SimpleAction::new("refresh", None);
        let button = refresh.clone();
        action.connect_activate(move |action, _| {
            if let Some(shell) = weak.upgrade() {
                shell.refresh();
                // The advice and the headroom are read on request, not with every poll: Refresh is the request. The login item
                // is a page of its own, as on the Mac.
                let page = Page::all().find(|page| page.title() == shell.current_page());
                match page {
                    Some(Page::General) => shell.read_login(),
                    Some(Page::Agents) => shell.read_agents(),
                    Some(Page::PhoneAccess) => shell.read_phone(),
                    Some(Page::Updates) => shell.read_updates(),
                    Some(Page::Permissions) => shell.read_permissions(),
                    Some(Page::Learning) => shell.learning.reload(),
                    Some(Page::Queue | Page::System | Page::Scheduling) => {
                        *shell.save_error.borrow_mut() = None;
                        shell.read_advice();
                        shell.read_settings();
                    }
                    _ => {}
                }
                shell.show_refreshing(action, &button);
            }
        });
        shell.window.add_action(&action);
        let weak = Rc::downgrade(&shell);
        let ask = gtk::gio::SimpleAction::new("ask-agent", None);
        ask.connect_activate(move |_, _| {
            if let Some(shell) = weak.upgrade() {
                shell.open_assist();
            }
        });
        shell.window.add_action(&ask);
        // Another tool may have changed the autostart entry while this window was in the background.
        let weak = Rc::downgrade(&shell);
        shell.window.connect_is_active_notify(move |window| {
            if let (true, Some(shell)) = (window.is_active(), weak.upgrade())
                && shell.current_page() == Page::General.title()
            {
                shell.read_login();
            }
        });
        let weak = Rc::downgrade(&shell);
        shell.selection.clear.connect_clicked(move |_| {
            if let Some(shell) = weak.upgrade() {
                shell.picked.borrow_mut().clear();
                shell.selection.refused.set_visible(false);
                shell.resync_selection();
            }
        });
        for (button, (command, ..)) in shell.selection.moves.iter().zip(MOVES) {
            let weak = Rc::downgrade(&shell);
            button.connect_clicked(move |_| {
                if let Some(shell) = weak.upgrade() {
                    shell.move_picked(command);
                }
            });
        }
        // Seen before any widget takes it: an open question's replacement waits for the release.
        let pointer = gtk::EventControllerLegacy::new();
        pointer.set_propagation_phase(gtk::PropagationPhase::Capture);
        let weak = Rc::downgrade(&shell);
        pointer.connect_event(move |_, event| {
            let down = match event.event_type() {
                gdk::EventType::ButtonPress | gdk::EventType::TouchBegin => Some(true),
                gdk::EventType::ButtonRelease
                | gdk::EventType::TouchEnd
                | gdk::EventType::TouchCancel => Some(false),
                _ => None,
            };
            if let (Some(down), Some(shell)) = (down, weak.upgrade()) {
                shell.pointer_pressed(down);
            }
            glib::Propagation::Proceed
        });
        shell.window.add_controller(pointer);
        // The Mac's accessibility labels and help for the banner buttons.
        shell.name_banner_button(
            &shell.banner,
            &shell.resume_name,
            controls_copy::RESUME[2],
            controls_copy::RESUME[3],
        );
        shell.name_banner_button(
            &shell.drain_banner,
            &shell.drain_name,
            controls_copy::UNDRAIN[0],
            controls_copy::UNDRAIN[3],
        );
        shell.update_footer();
        shell.update_system(None);
        shell.learning.set_backend(shell.learning_backend());
        shell
    }

    /// Refresh shows it is working, and is off, until the page it was pressed on has read, as the Mac's header button is.
    fn show_refreshing(self: &Rc<Self>, action: &gio::SimpleAction, button: &gtk::Button) {
        if !self.page_reading() {
            return;
        }
        // An insensitive button loses the keyboard: it is given back when the read ends.
        let focused = button.has_focus();
        action.set_enabled(false);
        button.set_child(Some(&gtk::Spinner::builder().spinning(true).build()));
        button.update_property(&[gtk::accessible::Property::Label(&format!(
            "Refreshing {}",
            self.current_page()
        ))]);
        let (shell, action, button) = (Rc::downgrade(self), action.clone(), button.clone());
        // Looked at with each frame the spinner draws: the reads end in many places, and this is one.
        self.window.add_tick_callback(move |_, _| {
            if shell.upgrade().is_some_and(|shell| shell.page_reading()) {
                return glib::ControlFlow::Continue;
            }
            action.set_enabled(true);
            button.set_icon_name("view-refresh-symbolic");
            button.update_property(&[gtk::accessible::Property::Label("Refresh")]);
            if focused && button.root().is_some_and(|root| root.focus().is_none()) {
                button.grab_focus();
            }
            glib::ControlFlow::Break
        });
    }

    /// Whether the page on screen is still reading.
    fn page_reading(&self) -> bool {
        let queue = self.refreshing.get() || self.busy.get();
        match Page::all().find(|page| page.title() == self.current_page()) {
            Some(Page::Queue) => queue,
            Some(Page::System | Page::Scheduling) => {
                queue || self.advice_reading.get() || self.settings_reading.get()
            }
            Some(Page::General) => self.login_reading.get() || self.login_changing.get(),
            Some(Page::Learning) => self.learning.in_flight(),
            Some(Page::Agents) => self.agents_state.borrow().busy != agents::Busy::No,
            Some(Page::PhoneAccess) => self.phone_in_flight(),
            Some(Page::Updates) => self.updates_state.borrow().busy != updates::Busy::No,
            _ => false,
        }
    }

    fn sync_badge(&self, queue: &crate::model::Queue) {
        let jobs = queue.running + queue.waiting;
        self.badge.set_label(&jobs.to_string());
        self.badge.set_visible(jobs > 0);
        let Some(row) = self.sidebar.row_at_index(index_of(Page::Queue)) else {
            return;
        };
        let title = Page::Queue.title();
        let name = if jobs > 0 {
            format!("{title}, {}", queue.active_text)
        } else {
            title.to_string()
        };
        row.update_property(&[gtk::accessible::Property::Label(&name)]);
        *self.badge_name.borrow_mut() = name;
    }

    /// An entry from outside the window leaves no question up over what it shows (the Mac's `navigation.decline`).
    pub fn decline_question(&self) {
        if let Some(question) = self.question.take() {
            self.dismiss(question.dialog);
        }
    }

    /// Closes a dialog nobody answers any more. libadwaita 1.5 ignores a close until the dialog's second frame, which
    /// would leave one just presented on screen with dead buttons, so it is asked again at each frame until it goes.
    fn dismiss(&self, dialog: adw::AlertDialog) {
        dialog.force_close();
        if self.window.visible_dialog().as_ref() != Some(dialog.upcast_ref()) {
            return;
        }
        self.window.add_tick_callback(move |window, _| {
            if window.visible_dialog().as_ref() != Some(dialog.upcast_ref()) {
                return glib::ControlFlow::Break;
            }
            dialog.force_close();
            glib::ControlFlow::Continue
        });
    }

    /// The page, not the sidebar, on a window too narrow for both: GTK says nothing when the selected row is chosen again.
    pub fn show_content(&self) {
        self.split.set_show_content(true);
    }

    #[doc(hidden)]
    pub fn content_shown(&self) -> bool {
        self.split.shows_content()
    }

    #[doc(hidden)]
    pub fn show_sidebar_only(&self) {
        self.split.set_show_content(false);
    }

    /// Runs `then` once the dialog over the window has closed, as a closing dialog gives the keyboard back to where it
    /// was. Only what was asked for last runs.
    fn after_dialog(self: &Rc<Self>, then: impl FnOnce(&Rc<Self>) + 'static) {
        let Some(dialog) = self.window.visible_dialog() else {
            return then(self);
        };
        if self.after_dialog.replace(Some(Box::new(then))).is_some() {
            return;
        }
        let shell = Rc::downgrade(self);
        dialog.connect_closed(move |_| {
            let shell = shell.clone();
            glib::idle_add_local_once(move || {
                if let Some(shell) = shell.upgrade()
                    && let Some(then) = shell.after_dialog.take()
                {
                    shell.after_dialog(then);
                }
            });
        });
    }

    /// Brings the Finished list into view, its first row with the keyboard (the Mac's `showFinished`).
    pub fn reveal_finished(self: &Rc<Self>) {
        self.after_dialog(Self::show_finished);
    }

    fn show_finished(self: &Rc<Self>) {
        let Some(group) = self.groups.get(2) else {
            return;
        };
        // A detail over the page would cover the list, and the page behind it takes no focus.
        if self.inspector.is_collapsed() && self.selected.get().is_some() {
            self.close_detail();
        }
        self.cancel_restore();
        if let Some(row) = self.lists.get(2).and_then(|list| list.row_at_index(0)) {
            row.grab_focus();
        }
        self.scroll_to_after_layout(group.clone().upcast());
    }

    #[doc(hidden)]
    pub fn queue_row_name(&self) -> String {
        self.badge_name.borrow().clone()
    }

    /// Keeps the window's size for the next start.
    pub fn save_window_state(&self) {
        let state = window_state::of(&self.window);
        if let Err(why) = self.window_store.borrow().save(state) {
            eprintln!("agent-queue: the window's size could not be saved: {why}");
        }
    }

    /// Opens the window from `store` and keeps it there, for the tests.
    #[doc(hidden)]
    pub fn use_window_store(&self, store: window_state::Store) {
        if let Some(state) = store.load() {
            window_state::restore(&self.window, state);
        }
        *self.window_store.borrow_mut() = store;
    }

    /// Gives the button inside an `AdwBanner` (which has no API for it) an accessible name and a tooltip, and remembers the name.
    fn name_banner_button(
        &self,
        banner: &adw::Banner,
        spoken: &RefCell<String>,
        name: &str,
        help: &str,
    ) {
        fn find(widget: &gtk::Widget) -> Option<gtk::Button> {
            if let Some(button) = widget.downcast_ref::<gtk::Button>() {
                return Some(button.clone());
            }
            let mut child = widget.first_child();
            while let Some(c) = child {
                if let Some(found) = find(&c) {
                    return Some(found);
                }
                child = c.next_sibling();
            }
            None
        }
        if let Some(button) = find(banner.upcast_ref()) {
            button.update_property(&[gtk::accessible::Property::Label(name)]);
            button.set_tooltip_text(Some(help));
        }
        *spoken.borrow_mut() = name.to_string();
    }

    pub fn show(self: &Rc<Self>, page: Page) {
        self.stack.set_visible_child_name(page.title());
        // What a page shows is read as it comes on screen, as on the Mac (`arrived(at:)`): the advice and the headroom for the
        // pages that show them (the Queue page's hint, System, Scheduling), the login item for General. The Queue page the
        // window starts on is read by whoever shows the window.
        match page {
            Page::System | Page::Scheduling => {
                *self.save_error.borrow_mut() = None;
                self.read_advice();
                self.read_settings();
            }
            Page::Queue if self.window.is_visible() => {
                self.read_advice();
                self.read_settings();
            }
            Page::General => self.read_login(),
            Page::Learning => self.learning.arrived(),
            Page::Agents => self.read_agents(),
            Page::PhoneAccess => self.read_phone(),
            Page::Updates => self.read_updates(),
            Page::Permissions => self.read_permissions(),
            _ => {}
        }
        self.content.set_title(page.title());
        // The overview and Alt-Tab name the page, as the Mac's Window menu does.
        self.window.set_title(Some(page.title()));
        self.ask_agent
            .set_visible(page == Page::System && self.assist_backend().is_some());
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
        self.toasts_shown.borrow_mut().push(text.to_string());
        // A sentence, not markup: a desktop's error text can hold `&` and `<`.
        self.toasts
            .add_toast(adw::Toast::builder().title(text).use_markup(false).build());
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
                    cancel_confirm: row.actions[4]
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
        // With nothing received yet the page says it is connecting, as the Mac's does while it reads.
        if self.last.borrow().is_none() {
            self.error_page.set_icon_name(Some("view-refresh-symbolic"));
            self.error_page.set_title(controls_copy::UNREADABLE[0]);
            self.error_page.set_visible(true);
        }
        let (shell, source) = (Rc::clone(self), self.source.clone());
        let read = self.reads.get();
        glib::spawn_future_local(async move {
            let result = gtk::gio::spawn_blocking(move || source.read()).await;
            match result {
                Ok(Ok(snapshot)) => {
                    shell.render(snapshot);
                    shell.follow_moved(read);
                }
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
        self.sync_badge(queue);
        self.last_change.set(Some(now));
        self.render_controls(&snapshot, now);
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
        self.sync_question(Some(&snapshot));
        // Before focus is given back: a checkbox that hides here is not a widget to return to.
        self.sync_selection(&snapshot);
        if moved_focus.is_some() || neighbour.is_some() {
            self.cancel_restore();
        }
        if let Some((id, widget)) = moved_focus {
            if !(widget.is_visible() && widget.grab_focus())
                && let Some(row) = self.rows.borrow().get(&id)
            {
                row.row.grab_focus();
            }
        } else if let Some(next) = neighbour
            && next.parent().is_some()
        {
            next.grab_focus();
        }
        if let Some(id) = self.selected.get()
            && let Some(job) = snapshot.jobs.iter().find(|job| job.id == id)
        {
            self.detail.show(job);
        }
        self.apply_selection();
        if let Some(hook) = self.on_reading.borrow().as_ref() {
            hook(&snapshot);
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
                ("pause", &job.actions.pause),
                ("resume", &job.actions.resume),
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

    fn set_picked(&self, id: i64, on: bool) {
        let changed = if on {
            self.picked.borrow_mut().insert(id)
        } else {
            self.picked.borrow_mut().remove(&id)
        };
        // A checkbox set by `sync_selection` already matches, and changes nothing here.
        if changed {
            self.selection.refused.set_visible(false);
            self.resync_selection();
            // The checkbox says it is checked; the bar that counts it is elsewhere on the page.
            let count = self.selection_shown.borrow().len();
            if count > 0 && self.window.is_mapped() {
                let text = selected_text(count);
                announce(
                    &self.window,
                    &text,
                    gtk::AccessibleAnnouncementPriority::Low,
                );
                self.copy_announced.borrow_mut().push(text);
            }
        }
    }

    fn keyboard_is_with(&self, ids: &[i64]) -> bool {
        let Some(focus) = gtk::prelude::GtkWindowExt::focus(&self.window) else {
            return false;
        };
        focus.is_ancestor(&self.selection.widget)
            || ids.iter().any(|id| {
                self.rows.borrow().get(id).is_some_and(|row| {
                    focus == *row.row.upcast_ref::<gtk::Widget>() || focus.is_ancestor(&row.row)
                })
            })
    }

    /// After the reading that shows a move: focus to the first moved job, out from behind the fold and scrolled into view,
    /// unless the person has gone elsewhere meanwhile.
    fn follow_moved(self: &Rc<Self>, read: u32) {
        if self.follow.borrow().as_ref().is_none_or(|f| read < f.0) {
            return;
        }
        let Some((_, ids)) = self.follow.take() else {
            return;
        };
        let focus = gtk::prelude::GtkWindowExt::focus(&self.window);
        let on_fold = focus.as_ref() == Some(self.fold.upcast_ref());
        if focus.is_some() && !on_fold && !self.keyboard_is_with(&ids) {
            return;
        }
        // In the queue's order, which the reading now has.
        let first = self.last.borrow().as_ref().and_then(|snapshot| {
            snapshot
                .jobs
                .iter()
                .find(|job| job.list == List::Waiting && ids.contains(&job.id))
                .map(|job| job.id)
        });
        let Some((id, hidden)) = first.and_then(|id| {
            let rows = self.rows.borrow();
            rows.get(&id).map(|row| (id, !row.row.is_visible()))
        }) else {
            return;
        };
        if hidden {
            self.show_all_waiting.set(true);
            self.apply_fold();
        }
        let rows = self.rows.borrow();
        let Some(row) = rows.get(&id) else { return };
        let target: gtk::Widget = if row.pick.is_visible() {
            row.pick.clone().upcast()
        } else {
            row.row.clone().upcast()
        };
        self.cancel_restore();
        target.grab_focus();
        self.scroll_to_after_layout(row.row.clone().upcast());
    }

    /// Rows that just moved or appeared have no place until the next frame is laid out.
    fn scroll_to_after_layout(&self, widget: gtk::Widget) {
        let Some(clock) = self.window.frame_clock() else {
            return;
        };
        let scroll = self.queue_scroll.clone();
        let handler: Rc<RefCell<Option<glib::SignalHandlerId>>> = Rc::default();
        let own = handler.clone();
        *handler.borrow_mut() = Some(clock.connect_after_paint(move |clock| {
            if let Some(id) = own.borrow_mut().take() {
                clock.disconnect(id);
            }
            if let Some(content) = scroll.child()
                && let Some(bounds) = widget.compute_bounds(&content)
            {
                // The bounds are in the viewport, which has the scroll taken off already.
                let adjustment = scroll.vadjustment();
                let top = adjustment.value() + f64::from(bounds.y());
                adjustment.clamp_page(top, top + f64::from(bounds.height()));
            }
        }));
        self.window.queue_draw();
        clock.request_phase(gdk::FrameClockPhase::AFTER_PAINT);
    }

    /// The scrolled lists, for the tests.
    #[doc(hidden)]
    pub fn queue_scroll(&self) -> &gtk::ScrolledWindow {
        &self.queue_scroll
    }

    /// The bar of the picked jobs, for the tests.
    #[doc(hidden)]
    pub fn selection_bar(&self) -> &SelectionBar {
        &self.selection
    }

    /// The checkbox of job `id`'s row, for the tests.
    #[doc(hidden)]
    pub fn pick_box(&self, id: i64) -> Option<gtk::CheckButton> {
        self.rows.borrow().get(&id).map(|row| row.pick.clone())
    }

    /// Picks jobs from the start (`--pick`, a capture).
    pub fn preselect(&self, ids: &[i64]) {
        self.picked.borrow_mut().extend(ids);
        self.resync_selection();
    }

    fn resync_selection(&self) {
        if let Some(snapshot) = self.last.borrow().as_ref() {
            self.sync_selection(snapshot);
        }
    }

    /// The checkboxes and the bar follow the reading: a job that no longer waits leaves the selection.
    fn sync_selection(&self, snapshot: &Snapshot) {
        let waiting: Vec<&Job> = snapshot
            .jobs
            .iter()
            .filter(|job| job.list == List::Waiting)
            .collect();
        // One waiting job has nowhere to move. Which job may move is Go's word.
        let pickable: Vec<i64> = waiting
            .iter()
            .filter(|job| waiting.len() > 1 && job.actions.next.enabled)
            .map(|job| job.id)
            .collect();
        self.picked.borrow_mut().retain(|id| pickable.contains(id));
        let focus = gtk::prelude::GtkWindowExt::focus(&self.window);
        for (id, row) in self.rows.borrow().iter() {
            let on = pickable.contains(id);
            if !on && focus.as_ref() == Some(row.pick.upcast_ref()) {
                self.cancel_restore();
                row.row.grab_focus();
            }
            row.pick.set_visible(on);
            // Read first: setting the checkbox calls back into `set_picked`.
            let active = self.picked.borrow().contains(id);
            row.pick.set_active(active);
        }
        let selection: Vec<i64> = pickable
            .into_iter()
            .filter(|id| self.picked.borrow().contains(id))
            .collect();
        let before = self.selection_shown.replace(selection.clone());
        if selection.is_empty() {
            // The bar goes: focus that is in it goes back to the jobs it stood for.
            if focus.is_some_and(|f| f.is_ancestor(&self.selection.widget)) {
                self.cancel_restore();
                self.focus_job(&before);
            }
        } else {
            self.selection
                .count
                .set_label(&selected_text(selection.len()));
        }
        if selection.is_empty() {
            self.selection.refused.set_visible(false);
        }
        self.selection.widget.set_revealed(!selection.is_empty());
    }

    /// The checkbox or row of the first of `ids` on screen, else the fold's button, else any row.
    fn focus_job(&self, ids: &[i64]) {
        let rows = self.rows.borrow();
        let shown = ids
            .iter()
            .filter_map(|id| rows.get(id))
            .find(|row| row.row.is_visible());
        if let Some(row) = shown {
            if row.pick.is_visible() {
                row.pick.grab_focus();
            } else {
                row.row.grab_focus();
            }
        } else if self.fold.is_visible() {
            self.fold.grab_focus();
        } else if let Some(row) = [1, 0, 2]
            .into_iter()
            .find_map(|group: usize| self.lists[group].row_at_index(0))
        {
            row.grab_focus();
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
            self.selection.set_compact(compact);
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

    /// While the inspector overlays the page, the page behind it takes no focus (`overlay::sync_inert`).
    fn sync_page_focusable(&self) {
        crate::overlay::sync_inert(&self.inspector, &self.toasts);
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

    /// Whether the last reading has the job: a notification can outlive it.
    pub fn has_job(&self, id: i64) -> bool {
        self.last
            .borrow()
            .as_ref()
            .is_some_and(|snapshot| snapshot.jobs.iter().any(|job| job.id == id))
    }

    /// Shows the job's detail in the inspector.
    pub fn open_detail(self: &Rc<Self>, id: i64) {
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
        self.after_dialog(|shell| {
            if shell.selected.get().is_some() {
                shell.detail.focus_done();
            }
        });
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
    pub fn escape(self: &Rc<Self>) -> bool {
        if self.current_page() == Page::Learning.title() {
            return self.learning.close();
        }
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

    /// What is wrong with the layout if it does not fit the window: the navigation split view has less width than it needs, so
    /// its content overflows (as at a width between the pane and the page fitting). `None` when it fits.
    #[doc(hidden)]
    pub fn layout_overflows(&self) -> Option<String> {
        let (width, needed) = (
            self.split.width(),
            self.split.measure(gtk::Orientation::Horizontal, -1).0,
        );
        // libadwaita 1.5 squeezes the content page to nothing when the split view has less than it needs, instead of pushing the
        // header bar's controls past the window's edge, so the split view's own width is the measure.
        (needed > width).then(|| {
            format!(
                "the split view needs {needed} px and has {width} (window {}, collapsed {})",
                self.window.width(),
                self.split.is_collapsed()
            )
        })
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

    /// For a debug capture: paints the inspector's opaque widget magenta, so whatever shows on top of it in the capture is drawn
    /// above the inspector, and where the magenta stops is where the inspector's own paint stops.
    #[doc(hidden)]
    pub fn probe_inspector(&self) {
        let provider = gtk::CssProvider::new();
        provider.load_from_string(".background.aq-probe { background-color: #ff00ff; }");
        gtk::style_context_add_provider_for_display(
            &gtk::prelude::WidgetExt::display(&self.window),
            &provider,
            gtk::STYLE_PROVIDER_PRIORITY_USER,
        );
        self.detail().widget.add_css_class("aq-probe");
    }

    /// The page area (the stack of pages), for the check that it lies inside the window.
    #[doc(hidden)]
    pub fn page_area(&self) -> gtk::Widget {
        self.stack.clone().upcast()
    }

    /// For a debug capture: hides the Queue page behind the inspector, to show what remains is the inspector's own.
    #[doc(hidden)]
    pub fn hide_page_for_debug(&self) {
        self.stack.set_visible(false);
    }

    /// For the "before" capture of a page this window now builds: the page is swapped for the placeholder the scaffold showed in
    /// its place, from the same builder, so the PR that replaces the placeholder can show both from one run.
    #[doc(hidden)]
    pub fn show_placeholder_for_debug(&self, page: Page) {
        if let Some(built) = self.stack.child_by_name(page.title()) {
            self.stack.remove(&built);
        }
        self.stack.add_named(&placeholder(page), Some(page.title()));
        self.stack.set_visible_child_name(page.title());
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
        let shell = Rc::downgrade(self);
        self.desktop_from(self.window.upcast_ref(), request, move |text| {
            if let Some(shell) = shell.upgrade() {
                shell.toast(&text);
            }
        });
    }

    /// The same for another window of the app (the setup window), which is told of a failure in its own words.
    pub fn desktop_from(
        &self,
        parent: &gtk::Window,
        request: Request,
        failed: impl Fn(String) + 'static,
    ) {
        if let Some(handler) = self.desktop_hook.borrow().as_ref() {
            handler(request);
            return;
        }
        desktop::perform(parent, request, failed);
    }

    #[doc(hidden)]
    pub fn render_error(self: &Rc<Self>, message: &str) {
        if let Some(hook) = self.on_unreadable.borrow().as_ref() {
            hook();
        }
        if self.last.borrow().is_some() {
            // The rows stay as last received, with their actions off, as on the Mac.
            self.offline.set(true);
            self.error_banner.set_title(&format!(
                "{}. {message} {}",
                controls_copy::ERROR[1],
                controls_copy::ERROR[2]
            ));
            self.error_banner.set_revealed(true);
            // The notes are the controller's word on a reading that could not be refreshed.
            self.show_notes(false);
            self.apply_sensitivity();
            self.update_footer();
            self.landed();
            self.update_scheduling(None);
            self.sync_question(None);
            return;
        }
        // With nothing received yet the read still failed: the footer's dot says so, as on the Mac (`store.error != nil`).
        self.offline.set(true);
        self.error_page
            .set_icon_name(Some("network-offline-symbolic"));
        self.error_page.set_title(controls_copy::UNREADABLE[1]);
        self.error_page.set_visible(true);
        self.error_banner
            .set_title(&format!("{}. {message}", controls_copy::ERROR[0]));
        self.error_banner.set_revealed(true);
        self.apply_sensitivity();
        self.update_footer();
        self.landed();
        self.update_scheduling(None);
    }

    /// The controls above the lists and the System page, from one reading: the notes that open System, the drain notices
    /// and menu, the legacy notice, the host meters, the footer line and the System page itself.
    fn render_controls(self: &Rc<Self>, snapshot: &Snapshot, now: f64) {
        let queue = &snapshot.queue;
        self.banner.set_button_label(Some(if self.resuming.get() {
            controls_copy::RESUME[1]
        } else {
            controls_copy::RESUME[0]
        }));
        let notes: Vec<_> = snapshot
            .scheduler
            .iter()
            .flat_map(|scheduler| scheduler.notes.iter())
            .collect();
        self.show_notes(!notes.is_empty());
        let text = notes
            .iter()
            .map(|note| note.text.as_str())
            .collect::<Vec<_>>()
            .join(" · ");
        let detail = notes
            .iter()
            .map(|note| note.detail.as_str())
            .collect::<Vec<_>>()
            .join(" ");
        self.notes_text.set_label(&text);
        self.notes
            .set_tooltip_text(Some(&words::fill(controls_copy::NOTES[0], &[detail])));
        self.notes.update_property(&[
            gtk::accessible::Property::Label(&text),
            gtk::accessible::Property::Description(controls_copy::NOTES[1]),
        ]);
        match queue
            .actions
            .as_ref()
            .filter(|actions| actions.undrain.visible)
        {
            Some(actions) => {
                self.drain_banner.set_title(&words::drain_banner(
                    queue.drain_until.as_deref(),
                    queue.drain_error.as_deref(),
                    &actions.drain.effect,
                    now,
                    words::Style::platform(),
                ));
                let problem = usize::from(queue.drain_error.is_some());
                self.drain_banner
                    .set_button_label(Some(controls_copy::UNDRAIN[problem]));
                // Stop draining, or Remove drain file: the Mac's accessibility label for each.
                self.name_banner_button(
                    &self.drain_banner,
                    &self.drain_name,
                    [controls_copy::UNDRAIN[0], controls_copy::UNDRAIN[2]][problem],
                    controls_copy::UNDRAIN[3],
                );
                self.drain_banner.set_revealed(true);
            }
            None => self.drain_banner.set_revealed(false),
        }
        self.legacy.set_visible(queue.legacy_occupied);
        self.sync_drain(queue);
        self.meters.update(Some(snapshot));
        self.update_footer();
        self.update_system(Some(snapshot));
        // A change of the limit or the mode that was answered shows what the queue now reports.
        self.landed();
        self.update_scheduling(Some(snapshot));
    }

    /// The Drain menu holds Go's choices, each its own window action so that one Go refuses is off; it is rebuilt only when
    /// they change.
    fn sync_drain(self: &Rc<Self>, queue: &crate::model::Queue) {
        let Some(actions) = queue
            .actions
            .as_ref()
            .filter(|actions| actions.drain.visible)
        else {
            self.drain_button.set_visible(false);
            return;
        };
        let key = format!(
            "{}|{}",
            queue.drain_until.is_some(),
            actions
                .drain
                .choices
                .iter()
                .map(|choice| format!("{}:{}:{}", choice.value, choice.label, choice.enabled))
                .collect::<Vec<_>>()
                .join(",")
        );
        if *self.drain_key.borrow() != key {
            for name in self.drain_names.borrow().iter() {
                self.window.remove_action(name);
            }
            self.drain_menu.remove_all();
            let section = gio::Menu::new();
            let mut names = Vec::new();
            for choice in &actions.drain.choices {
                let name = format!("drain-{}", choice.value);
                let action = gio::SimpleAction::new(&name, None);
                action.set_enabled(choice.enabled);
                let (weak, minutes) = (Rc::downgrade(self), choice.value);
                action.connect_activate(move |_, _| {
                    if let Some(shell) = weak.upgrade() {
                        shell.queue_action(QueueAction::Drain(minutes));
                    }
                });
                self.window.add_action(&action);
                section.append(Some(&choice.label), Some(&format!("win.{name}")));
                names.push(name);
            }
            // Durations count from now, so a new choice replaces the current end time.
            let heading = if queue.drain_until.is_none() {
                controls_copy::DRAIN[1]
            } else {
                controls_copy::DRAIN[2]
            };
            self.drain_menu.append_section(Some(heading), &section);
            *self.drain_names.borrow_mut() = names;
            *self.drain_key.borrow_mut() = key;
        }
        self.drain_button.set_visible(true);
        self.drain_button
            .set_sensitive(!self.offline.get() && actions.drain.enabled);
    }

    /// The footer line: what the queue is doing about a change, when it last changed, or that it is still connecting; its dot
    /// is green while reads succeed and orange once one fails.
    fn update_footer(&self) {
        style::set_tone(
            &self.footer_dot,
            if self.offline.get() {
                Tone::Caution
            } else {
                Tone::Positive
            },
        );
        let text = if self.busy.get() {
            controls_copy::FOOTER[0].to_string()
        } else if let Some(at) = self.last_change.get() {
            let time = gtk::glib::DateTime::from_unix_local(at as i64)
                .map(|time| words::Style::platform().short_time(&time))
                .unwrap_or_default();
            words::fill(controls_copy::FOOTER[1], &[time])
        } else {
            controls_copy::FOOTER[2].to_string()
        };
        self.footer_text.set_label(&text);
    }

    /// The notes button shows only while the scheduler has notes.
    fn show_notes(&self, on: bool) {
        self.notes.set_visible(on);
    }

    fn set_busy(&self, busy: bool) {
        self.busy.set(busy);
        self.update_footer();
    }

    /// Shows the System page from a reading (the last one when none is given) and the advice read so far.
    fn update_system(&self, snapshot: Option<&Snapshot>) {
        let advice = self.advice.borrow();
        let error = self.advice_error.borrow();
        let view = AdviceView {
            advice: advice.as_ref(),
            reading: self.advice_reading.get(),
            error: error.as_deref(),
            event: u64::from(self.advice_reads.get()),
        };
        match snapshot {
            Some(snapshot) => self.system.update(Some(snapshot), &view),
            None => self.system.update(self.last.borrow().as_ref(), &view),
        }
    }

    /// Reads the queue-length advice off the main thread, one read at a time. The System page shows it; it asks for it when it
    /// opens and when Refresh is pressed, where the Mac's settings store does.
    pub fn read_advice(self: &Rc<Self>) {
        if self.advice_reading.replace(true) {
            return;
        }
        self.advice_reads.set(self.advice_reads.get() + 1);
        self.update_system(None);
        let (shell, source) = (Rc::clone(self), self.source.clone());
        glib::spawn_future_local(async move {
            let result = gtk::gio::spawn_blocking(move || source.read_advice()).await;
            match result {
                Ok(Ok(advice)) => {
                    if advice.is_some() {
                        *shell.advice.borrow_mut() = advice;
                    }
                    *shell.advice_error.borrow_mut() = None;
                }
                Ok(Err(error)) => {
                    *shell.advice_error.borrow_mut() = Some(words::fill(
                        scheduling::copy::READ_FAILED[1],
                        &[error.to_string()],
                    ));
                    shell.error_events.set(shell.error_events.get() + 1);
                }
                Err(_) => {
                    *shell.advice_error.borrow_mut() = Some(words::fill(
                        scheduling::copy::READ_FAILED[1],
                        &["The advice reader stopped unexpectedly.".into()],
                    ));
                    shell.error_events.set(shell.error_events.get() + 1);
                }
            }
            shell.advice_reading.set(false);
            shell.update_system(None);
            shell.update_scheduling(None);
        });
    }

    /// Shows Scheduling and the Queue page's pickers from a reading (the last one when none is given) and what has been read
    /// of the headroom and the advice.
    fn update_scheduling(&self, snapshot: Option<&Snapshot>) {
        let (last, settings, advice) = (
            self.last.borrow(),
            self.settings.borrow(),
            self.advice.borrow(),
        );
        let (notice, error) = (self.settings_notice.borrow(), self.scheduling_error());
        let view = scheduling::View {
            snapshot: snapshot.or(last.as_ref()),
            settings: settings.as_ref(),
            advice: advice.as_ref(),
            reading: self.settings_reading.get(),
            error: error.as_deref(),
            error_event: self.error_events.get(),
            error_about: self
                .error_about
                .get()
                .filter(|_| self.save_error.borrow().is_some()),
            notice: notice.as_deref(),
            offline: self.offline.get(),
            changing: self.picking.get() != Picking::Idle,
            saving: self.holding.get(),
        };
        self.scheduling.update(&view);
        self.pickers.update(&view);
    }

    /// What failed to read or save, the Mac's one error line: the headroom's and the advice's, together.
    fn scheduling_error(&self) -> Option<String> {
        let parts: Vec<String> = [
            self.save_error.borrow().clone(),
            self.settings_error.borrow().clone(),
            self.advice_error.borrow().clone(),
        ]
        .into_iter()
        .flatten()
        .collect();
        (!parts.is_empty()).then(|| parts.join(" "))
    }

    /// A change of the limit or the mode that was answered is shown by the next reading, whatever it says.
    fn landed(&self) {
        if self.picking.get() == Picking::Landed {
            self.picking.set(Picking::Idle);
        }
    }

    /// Reads the headroom and the range Go accepts for it off the main thread, one read at a time; a request that comes
    /// while one is on its way is served by one more, so what a save changed is what shows.
    pub fn read_settings(self: &Rc<Self>) {
        if self.settings_reading.replace(true) {
            self.settings_again.set(true);
            return;
        }
        self.settings_reads.set(self.settings_reads.get() + 1);
        self.update_scheduling(None);
        let (shell, source) = (Rc::clone(self), self.source.clone());
        glib::spawn_future_local(async move {
            let result = gtk::gio::spawn_blocking(move || source.read_settings()).await;
            let failed = |why: String| Some(words::fill(scheduling::copy::READ_FAILED[0], &[why]));
            match result {
                Ok(Ok(settings)) => {
                    if settings.is_some() {
                        *shell.settings.borrow_mut() = settings;
                    }
                    *shell.settings_error.borrow_mut() = None;
                }
                Ok(Err(error)) => {
                    *shell.settings_error.borrow_mut() = failed(error.to_string());
                    shell.error_events.set(shell.error_events.get() + 1);
                }
                Err(_) => {
                    *shell.settings_error.borrow_mut() =
                        failed("The headroom reader stopped unexpectedly.".into());
                    shell.error_events.set(shell.error_events.get() + 1);
                }
            }
            shell.settings_reading.set(false);
            if shell.settings_again.replace(false) {
                shell.read_settings();
                return;
            }
            // Its rows show what Go says once nothing of the person's is waiting to be sent.
            if !shell.writing.get() {
                shell.holding.set(false);
            }
            shell.update_scheduling(None);
            let after = shell.after_settings.borrow_mut().take();
            if let Some(after) = after {
                after(&shell);
            }
        });
    }

    /// Runs `then` once the headroom has been read.
    pub fn once_settings_read(&self, then: AfterRead) {
        *self.after_settings.borrow_mut() = Some(then);
    }

    /// A headroom the person chose, inside the range Go published. Saves go one at a time and a newer value for the same
    /// headroom replaces one that has not been sent, so holding a key down is not a queue of writes.
    pub fn save_headroom(self: &Rc<Self>, key: Headroom, percent: i64) {
        let inside = self
            .settings
            .borrow()
            .as_ref()
            .is_some_and(|s| (s.range.min..=s.range.max).contains(&percent));
        if !inside {
            self.reject_headroom(key);
            return;
        }
        self.holding.set(true);
        self.wanted[headroom_index(key)].set(Some(percent));
        if !self.writing.replace(true) {
            *self.save_error.borrow_mut() = None;
            *self.settings_notice.borrow_mut() = None;
            self.save_next();
        }
    }

    fn save_next(self: &Rc<Self>) {
        let next = [Headroom::Memory, Headroom::Cpu]
            .into_iter()
            .find_map(|key| self.wanted[headroom_index(key)].take().map(|p| (key, p)));
        let Some((key, percent)) = next else {
            // Everything asked for was sent: Go's reading says what is now set.
            self.writing.set(false);
            self.read_settings();
            return;
        };
        self.headroom_sent.borrow_mut().push((key, percent));
        self.sent.set(self.sent.get() + 1);
        let (shell, source) = (Rc::clone(self), self.source.clone());
        glib::spawn_future_local(async move {
            let result = gtk::gio::spawn_blocking(move || match source {
                Source::Live(client) => client.set_headroom(key, percent),
                Source::Fixture(..) => Err(ClientError::Unavailable(
                    "A recorded status cannot change the queue.".into(),
                )),
            })
            .await;
            match result {
                Ok(Ok(message)) => {
                    *shell.settings_notice.borrow_mut() = Some(message);
                    shell.save_next();
                }
                failure => {
                    let why = match failure {
                        Ok(Err(error)) => error.to_string(),
                        _ => "The save stopped unexpectedly.".into(),
                    };
                    // What was waiting behind it is dropped: the person sees Go's value again and chooses anew.
                    for wanted in &shell.wanted {
                        wanted.set(None);
                    }
                    *shell.settings_notice.borrow_mut() = None;
                    *shell.save_error.borrow_mut() =
                        Some(words::fill(scheduling::copy::SAVE_FAILED, &[why]));
                    shell.error_about.set(Some(key));
                    shell.error_events.set(shell.error_events.get() + 1);
                    shell.writing.set(false);
                    shell.read_settings();
                }
            }
        });
    }

    /// A headroom typed outside Go's range, or as no number: Go's own sentence says why, and nothing is sent.
    pub fn reject_headroom(self: &Rc<Self>, key: Headroom) {
        let text = self.settings.borrow().as_ref().map(|settings| match key {
            Headroom::Memory => settings.range.memory_error.clone(),
            Headroom::Cpu => settings.range.cpu_error.clone(),
        });
        if text.is_some() {
            *self.save_error.borrow_mut() = text;
            self.error_about.set(Some(key));
            self.error_events.set(self.error_events.get() + 1);
            *self.settings_notice.borrow_mut() = None;
        }
        self.update_scheduling(None);
    }

    /// The headroom changes that were asked for and sent, for the tests.
    #[doc(hidden)]
    pub fn headroom_sent(&self) -> Vec<(Headroom, i64)> {
        self.headroom_sent.borrow().clone()
    }

    #[doc(hidden)]
    pub fn settings_reads(&self) -> u32 {
        self.settings_reads.get()
    }

    #[doc(hidden)]
    pub fn settings_in_flight(&self) -> bool {
        self.settings_reading.get() || self.writing.get() || self.holding.get()
    }

    /// Reads the login item off the main thread: the autostart entry as it is now, which another tool may have changed.
    pub fn read_login(self: &Rc<Self>) {
        // A change reads it back itself.
        if self.login_changing.get() || self.login_reading.replace(true) {
            return;
        }
        self.login_reads.set(self.login_reads.get() + 1);
        let (shell, login) = (Rc::clone(self), self.login.borrow().clone());
        glib::spawn_future_local(async move {
            let state = gtk::gio::spawn_blocking(move || login.read()).await.ok();
            if state.is_some() {
                *shell.login_state.borrow_mut() = state;
            }
            shell.login_reading.set(false);
            shell.update_login();
        });
    }

    /// The switch on General: writes or removes the autostart entry, then shows what is on disk. A second change while one is
    /// being written is refused and the switch goes back to what the entry says.
    pub fn set_login(self: &Rc<Self>, enabled: bool) {
        if self.login_changing.replace(true) {
            self.update_login();
            return;
        }
        *self.login_error.borrow_mut() = None;
        self.login_sent.borrow_mut().push(enabled);
        let (shell, login) = (Rc::clone(self), self.login.borrow().clone());
        glib::spawn_future_local(async move {
            let result = gtk::gio::spawn_blocking(move || {
                let outcome = login.set(enabled);
                (outcome, login.read())
            })
            .await;
            match result {
                Ok((outcome, state)) => {
                    if let Err(why) = outcome {
                        *shell.login_error.borrow_mut() =
                            Some(words::fill(general::copy::CHANGE_FAILED, &[why]));
                        shell.login_events.set(shell.login_events.get() + 1);
                    }
                    *shell.login_state.borrow_mut() = Some(state);
                }
                Err(_) => {
                    *shell.login_error.borrow_mut() = Some(words::fill(
                        general::copy::CHANGE_FAILED,
                        &["The login item writer stopped unexpectedly.".into()],
                    ));
                    shell.login_events.set(shell.login_events.get() + 1);
                }
            }
            shell.login_changing.set(false);
            shell.update_login();
        });
    }

    fn update_login(&self) {
        let (state, error) = (self.login_state.borrow(), self.login_error.borrow());
        self.general.update(&general::View {
            state: state.as_ref(),
            error: error.as_deref(),
            error_event: self.login_events.get(),
        });
    }

    /// Reads what Go says of each agent's instruction file off the main thread, as the Mac's `refresh()` does: one operation at
    /// a time, so a read that comes while a change is on its way is dropped (the change's own answer is the newer reading).
    pub fn read_agents(self: &Rc<Self>) {
        if self.agents_state.borrow().busy != agents::Busy::No {
            return;
        }
        self.agents_state.borrow_mut().busy = agents::Busy::Reading;
        self.agents_reads.set(self.agents_reads.get() + 1);
        self.update_agents();
        let (shell, source, recorded) = (
            Rc::clone(self),
            self.source.clone(),
            self.agents_recording.borrow().clone(),
        );
        glib::spawn_future_local(async move {
            let result =
                gtk::gio::spawn_blocking(move || source.read_agents(recorded.as_deref())).await;
            {
                let mut state = shell.agents_state.borrow_mut();
                match result {
                    Ok(Ok(status)) => {
                        if status.is_some() {
                            state.status = status;
                        }
                        state.error = None;
                        state.error_about = None;
                    }
                    failure => {
                        state.error = Some(match failure {
                            Ok(Err(error)) => error.to_string(),
                            _ => "The agent reader stopped unexpectedly.".into(),
                        });
                        state.error_about = None;
                        state.error_event += 1;
                    }
                }
                state.busy = agents::Busy::No;
            }
            shell.update_agents();
        });
    }

    /// Installs or removes the queue's instructions for one agent, as the Mac's switch does when it is turned. A change is one
    /// at a time, and Go's answer replaces what the page shows; a failure is told in Go's words and the files are read again,
    /// because the change may have been made in part.
    pub fn change_agent(self: &Rc<Self>, runner: &str, enable: bool) {
        let shown = {
            let state = self.agents_state.borrow();
            let status = state.status.as_ref();
            match &state.pending {
                Some((id, on)) if id == runner => Some(*on),
                _ => status
                    .and_then(|s| s.runners.iter().find(|r| r.id == runner))
                    .map(|r| r.configured),
            }
        };
        if self.agents_state.borrow().busy != agents::Busy::No {
            // Go is working on one: the switches are off, so a different position arriving now is a programmatic or
            // assistive-technology activation. It is told, not dropped, and the switch goes back to what the page shows. A
            // notification that carries the position the page already shows is not a new change: without ignoring it the page
            // told "Updating…" twice for one refusal on libadwaita 1.5 and 1.7, in local runs (the source of the second notification is not
            // pinned down; `live_changes` asserts the sentence is told exactly once).
            if shown != Some(enable) {
                self.agents.refuse_while_busy();
                self.update_agents();
            }
            return;
        }
        let allowed = {
            let state = self.agents_state.borrow();
            state.status.as_ref().is_some_and(|s| {
                s.runners
                    .iter()
                    .any(|r| r.id == runner && r.error.is_none())
            })
        };
        if !allowed {
            // The switch goes back to what is installed.
            self.update_agents();
            return;
        }
        let action = if enable { "install" } else { "remove" };
        {
            let mut state = self.agents_state.borrow_mut();
            state.busy = agents::Busy::Changing;
            state.pending = Some((runner.to_string(), enable));
            state.notice = None;
            state.error = None;
            state.error_about = None;
        }
        self.agents_sent
            .borrow_mut()
            .push((action.to_string(), runner.to_string()));
        self.update_agents();
        let (shell, source, recorded, id) = (
            Rc::clone(self),
            self.source.clone(),
            self.agents_recording.borrow().clone(),
            runner.to_string(),
        );
        glib::spawn_future_local(async move {
            let asked = id.clone();
            let result = gtk::gio::spawn_blocking(move || match &source {
                Source::Live(client) => client.agents_change(action, &asked),
                Source::Fixture(..) => Err(ClientError::Unavailable(
                    "A recorded status cannot change the queue.".into(),
                )),
            })
            .await;
            match result {
                Ok(Ok(status)) => {
                    let mut state = shell.agents_state.borrow_mut();
                    state.status = Some(status);
                    state.notice = Some(agents::copy::SAVED.to_string());
                    state.notice_event += 1;
                }
                failure => {
                    let why = match failure {
                        Ok(Err(error)) => error.to_string(),
                        _ => "The change stopped unexpectedly.".into(),
                    };
                    // A change before it may have been made: read the files again before offering a retry. The switches show
                    // what is installed, not what failed to save.
                    let source = shell.source.clone();
                    let latest =
                        gtk::gio::spawn_blocking(move || source.read_agents(recorded.as_deref()))
                            .await;
                    let mut state = shell.agents_state.borrow_mut();
                    if let Ok(Ok(Some(latest))) = latest {
                        state.status = Some(latest);
                    }
                    state.error = Some(words::fill(agents::copy::RETRY, &[why]));
                    state.error_about = Some(id);
                    state.error_event += 1;
                }
            }
            {
                let mut state = shell.agents_state.borrow_mut();
                state.busy = agents::Busy::No;
                state.pending = None;
            }
            shell.update_agents();
        });
    }

    fn update_agents(&self) {
        self.agents.update(&self.agents_state.borrow().view());
    }

    /// Reads what Go says of phone access off the main thread, as the Mac's `refresh()` does. Only the first read, with nothing
    /// to show yet, holds the page ("Loading status…"); a poll or a Refresh changes nothing on the page until it answers. One
    /// read at a time, and none while a change is on its way: that change's own answer is the newer reading.
    /// The page opening or Refresh also has Go ask the host firewall again (the owner may have opened the port since); a poll does not.
    pub fn read_phone(self: &Rc<Self>) {
        self.read_phone_with(true);
    }

    fn read_phone_with(self: &Rc<Self>, check_firewall: bool) {
        if self.phone_state.borrow().busy == phone::Busy::Changing {
            return;
        }
        if self.phone_reading.replace(true) {
            // A read is on its way. A firewall check asked for meanwhile (Refresh during a poll) is not lost: one follows it, unless the
            // read on its way is a check itself (the page opening selects its row, which opens it twice).
            if check_firewall && !self.phone_reading_checks.get() {
                self.phone_check_pending.set(true);
            }
            return;
        }
        self.phone_reading_checks.set(check_firewall);
        let first = self.phone_state.borrow().status.is_none();
        if first {
            self.phone_state.borrow_mut().busy = phone::Busy::Reading;
        }
        self.phone_reads.set(self.phone_reads.get() + 1);
        self.update_phone();
        let (shell, source, recorded, epoch) = (
            Rc::clone(self),
            self.source.clone(),
            self.phone_recording.borrow().clone(),
            self.phone_epoch.get(),
        );
        glib::spawn_future_local(async move {
            let result = gtk::gio::spawn_blocking(move || {
                source.read_phone(recorded.as_deref(), check_firewall)
            })
            .await;
            {
                let mut state = shell.phone_state.borrow_mut();
                // A change that began after this read was asked for has the newer answer.
                if shell.phone_epoch.get() == epoch {
                    match result {
                        Ok(Ok(status)) => {
                            if status.is_some() {
                                state.status = status;
                            }
                            state.error = None;
                        }
                        failure => {
                            state.error = Some(match failure {
                                Ok(Err(error)) => phone::words(&error),
                                _ => phone::copy::READER_STOPPED.into(),
                            });
                        }
                    }
                }
                if state.busy == phone::Busy::Reading {
                    state.busy = phone::Busy::No;
                }
            }
            shell.phone_reading.set(false);
            shell.update_phone();
            if shell.phone_check_pending.replace(false) {
                shell.read_phone_with(true);
            }
        });
    }

    /// One tick of the poll: read, but only while the window is shown on this page (a read already on its way is not repeated).
    pub fn poll_phone(self: &Rc<Self>) {
        if self.window.is_visible() && self.current_page() == Page::PhoneAccess.title() {
            self.read_phone_with(false);
        }
    }

    /// Reads phone access every five seconds while its page is on screen, as the Mac's store does. The app starts this; a capture
    /// or a test reads when it asks to.
    pub fn start_phone_poll(self: &Rc<Self>) {
        let weak = Rc::downgrade(self);
        glib::timeout_add_seconds_local(PHONE_POLL_SECONDS, move || {
            poll_step(&weak, Shell::poll_phone)
        });
    }

    /// What a change of phone access does, once Go answers: its answer replaces what the page shows and the helper supervisor is
    /// told (the Mac's `supervisor?.start(.remote)` and `stop`); a failure is told in Go's words.
    fn begin_phone_change(self: &Rc<Self>, command: &str) {
        {
            let mut state = self.phone_state.borrow_mut();
            state.busy = phone::Busy::Changing;
            state.notice = None;
            state.error_about_password = false;
        }
        self.phone_epoch.set(self.phone_epoch.get() + 1);
        self.phone_sent.borrow_mut().push(command.to_string());
        self.update_phone();
    }

    fn end_phone_change(self: &Rc<Self>, apply: impl FnOnce(&mut phone::State)) {
        {
            let mut state = self.phone_state.borrow_mut();
            apply(&mut state);
            state.busy = phone::Busy::No;
            state.pending = None;
        }
        self.phone_epoch.set(self.phone_epoch.get() + 1);
        self.update_phone();
    }

    fn phone_told(&self, enabled: bool) {
        if let Some(hook) = self.on_phone_access.borrow().as_ref() {
            hook(enabled);
        }
    }

    /// Turns phone access on or off, as the Mac's switch does: with a password saved, and one change at a time.
    pub fn set_phone_enabled(self: &Rc<Self>, enabled: bool) {
        let (busy, shown, allowed) = {
            let state = self.phone_state.borrow();
            let status = state.status.as_ref();
            (
                state.busy == phone::Busy::Changing,
                state.pending.or(status.map(|s| s.enabled)),
                status.is_some_and(|s| !enabled || s.configured),
            )
        };
        if busy {
            // The switch is off while Go works, so a different position arriving now is a programmatic or assistive-technology
            // activation: it is told, not dropped, and the switch goes back to what the page shows.
            if shown != Some(enabled) {
                self.phone.refuse_while_busy();
                self.update_phone();
            }
            return;
        }
        if !allowed || shown == Some(enabled) {
            self.update_phone();
            return;
        }
        self.phone_state.borrow_mut().pending = Some(enabled);
        self.begin_phone_change(if enabled { "enable" } else { "disable" });
        let (shell, source) = (Rc::clone(self), self.source.clone());
        glib::spawn_future_local(async move {
            let result = gtk::gio::spawn_blocking(move || match &source {
                Source::Live(client) => client.phone_enabled(enabled),
                Source::Fixture(..) => Err(ClientError::Unavailable(phone::copy::RECORDED.into())),
            })
            .await;
            match result {
                Ok(Ok(status)) => {
                    shell.phone_told(enabled);
                    shell.end_phone_change(|state| {
                        state.status = Some(status);
                        state.error = None;
                        state.notice = Some(
                            if enabled {
                                phone::copy::ENABLED
                            } else {
                                phone::copy::DISABLED
                            }
                            .to_string(),
                        );
                    });
                }
                failure => {
                    let why = match failure {
                        Ok(Err(error)) => phone::words(&error),
                        _ => phone::copy::CHANGE_STOPPED.into(),
                    };
                    shell.end_phone_change(|state| state.error = Some(why));
                }
            }
        });
    }

    /// Saves the password, and enables phone access with it unless access is on already (the Mac's `configure`). Go decides what a
    /// password may be and says why when it refuses one. True when the window took it; the page then empties its field.
    pub fn save_phone_password(self: &Rc<Self>, password: String) -> bool {
        let enable = {
            let state = self.phone_state.borrow();
            if state.busy == phone::Busy::Changing || password.is_empty() {
                return false;
            }
            !state.status.as_ref().is_some_and(|s| s.enabled)
        };
        self.phone_state.borrow_mut().error = None;
        self.begin_phone_change("configure");
        let (shell, source) = (Rc::clone(self), self.source.clone());
        glib::spawn_future_local(async move {
            // An error carries what was saved, if anything was: a refused password saved nothing, and a failed enable did not undo
            // the password.
            type Saved = (Option<phone::Status>, ClientError);
            let result =
                gtk::gio::spawn_blocking(move || -> Result<(phone::Status, bool), Saved> {
                    match &source {
                        Source::Live(client) => {
                            let saved = client.phone_configure(&password).map_err(|e| (None, e))?;
                            if enable {
                                client
                                    .phone_enabled(true)
                                    .map(|status| (status, true))
                                    .map_err(|e| (Some(saved), e))
                            } else {
                                Ok((saved, false))
                            }
                        }
                        Source::Fixture(..) => {
                            Err((None, ClientError::Unavailable(phone::copy::RECORDED.into())))
                        }
                    }
                })
                .await;
            match result {
                Ok(Ok((status, enabled))) => {
                    if enabled {
                        shell.phone_told(true);
                    }
                    shell.end_phone_change(|state| {
                        state.status = Some(status);
                        state.error = None;
                        state.notice = Some(
                            if enabled {
                                phone::copy::SAVED_ENABLED
                            } else {
                                phone::copy::UPDATED
                            }
                            .to_string(),
                        );
                    });
                }
                failure => {
                    // Never reflect an accidentally echoed password into the page.
                    let (saved, why, about) = match failure {
                        Ok(Err((saved, error))) => {
                            // What the controller printed was scrubbed once, off this thread, before it got here.
                            let about = matches!(error, ClientError::PasswordRefused(_));
                            (saved, phone::words(&error), about)
                        }
                        _ => (None, phone::copy::CHANGE_STOPPED.into(), false),
                    };
                    shell.end_phone_change(|state| {
                        // Only a password Go refused is about the password field: not a deadline, a missing controller or a
                        // worker that stopped.
                        state.error_about_password = about;
                        if saved.is_some() {
                            state.status = saved;
                        }
                        state.error = Some(why);
                    });
                }
            }
        });
        true
    }

    fn update_phone(&self) {
        let mut state = self.phone_state.borrow_mut();
        state.settle_events();
        self.phone.update(&state.view());
    }

    /// Reads what this session offers for the Permissions page: the desktop and its settings program now, the notification service
    /// as the bus answers. A recorded session stays as recorded. The tray host is told by `set_tray_host`.
    pub fn read_permissions(self: &Rc<Self>) {
        self.permissions_reads.set(self.permissions_reads.get() + 1);
        if self.permissions_recorded.get() || matches!(self.source, Source::Fixture(..)) {
            self.update_permissions();
            return;
        }
        {
            let fresh = permissions::this_session();
            let mut env = self.permissions_env.borrow_mut();
            env.desktop = fresh.desktop;
            env.settings = fresh.settings;
        }
        self.update_permissions();
        let shell = Rc::clone(self);
        glib::spawn_future_local(async move {
            let bus = shell.notifications_bus.borrow().clone();
            let up = match bus {
                Some(connection) => permissions::notifications_on(&connection).await,
                None => permissions::notifications_available().await,
            };
            shell.permissions_env.borrow_mut().notifications = Some(up);
            shell.update_permissions();
        });
    }

    /// The tray host is there or gone: the Permissions page says what that means for closing the window.
    pub fn set_tray_host(&self, up: bool) {
        if !self.permissions_recorded.get() {
            self.permissions_env.borrow_mut().tray = Some(up);
            self.update_permissions();
        }
    }

    fn update_permissions(&self) {
        self.permissions.update(&self.permissions_env.borrow());
    }

    fn permissions_act(self: &Rc<Self>, action: permissions::Action) {
        match action {
            permissions::Action::OpenNotificationSettings => {
                let desktop = self.permissions_env.borrow().desktop;
                let opened = (*self.settings_opener.borrow())(desktop);
                if let Err(why) = opened {
                    self.toast(&words::fill(permissions::copy::OPEN_FAILED, &[why]));
                }
            }
            permissions::Action::OpenExtensionPage => {
                self.desktop(Request::OpenUri(permissions::copy::EXTENSION_URL.into()))
            }
        }
    }

    /// Reads this build's version and number, as the page opens: Go's `update-check --installed`, no network. One operation at a
    /// time, as the Mac's `refreshInstalled` is.
    pub fn read_updates(self: &Rc<Self>) {
        if self.updates_state.borrow().busy != updates::Busy::No {
            return;
        }
        self.updates_state.borrow_mut().busy = updates::Busy::Reading;
        self.updates_reads.set(self.updates_reads.get() + 1);
        self.update_updates();
        let (shell, source, recorded) = (
            Rc::clone(self),
            self.source.clone(),
            self.updates_recording.borrow().clone(),
        );
        glib::spawn_future_local(async move {
            let result =
                gtk::gio::spawn_blocking(move || source.read_updates(true, recorded.as_deref()))
                    .await;
            {
                let mut state = shell.updates_state.borrow_mut();
                match result {
                    Ok(Ok(report)) => state.apply_read(report),
                    failure => {
                        state.error = Some(failure_text(failure));
                        state.error_event += 1;
                    }
                }
                state.busy = updates::Busy::No;
            }
            shell.update_updates();
        });
    }

    /// Asks Go whether a newer build exists: **Check for Updates…**, or the daily check when the person has allowed it. The
    /// attempt is recorded when it starts, so a failing network is tried again tomorrow and not every hour. Only a scheduled
    /// check can send the notification (a person who pressed the button is looking at the answer).
    pub fn check_updates(self: &Rc<Self>, scheduled: bool) {
        if self.updates_state.borrow().busy != updates::Busy::No {
            return;
        }
        {
            let mut state = self.updates_state.borrow_mut();
            state.busy = updates::Busy::Checking;
            state.preference.last_checked = updates::now();
            self.save_updates_preference(&state.preference);
        }
        self.updates_checks.set(self.updates_checks.get() + 1);
        self.update_updates();
        let (shell, source, recorded) = (
            Rc::clone(self),
            self.source.clone(),
            self.updates_recording.borrow().clone(),
        );
        glib::spawn_future_local(async move {
            let result =
                gtk::gio::spawn_blocking(move || source.read_updates(false, recorded.as_deref()))
                    .await;
            let outcome = {
                let mut state = shell.updates_state.borrow_mut();
                state.busy = updates::Busy::No;
                match result {
                    Ok(Ok(report)) => {
                        let outcome = if scheduled {
                            Some(updates::after_scheduled_check(
                                &report,
                                &mut state.preference,
                            ))
                        } else {
                            updates::after_button_check(&report)
                        };
                        state.apply_read(report);
                        shell.save_updates_preference(&state.preference);
                        outcome
                    }
                    failure => {
                        state.error =
                            Some(words::fill(updates::copy::FAILED, &[failure_text(failure)]));
                        state.error_event += 1;
                        None
                    }
                }
            };
            shell.update_updates();
            if let (Some(outcome), Some(hook)) = (outcome, shell.on_update.borrow().as_ref()) {
                hook(outcome);
            }
        });
    }

    /// The switch for the daily check. It is off until the person allows it, and is kept across restarts; a choice that cannot be
    /// saved is told and not made.
    pub fn set_automatic_updates(self: &Rc<Self>, on: bool) {
        {
            let mut state = self.updates_state.borrow_mut();
            if state.preference.automatic == on {
                return;
            }
            state.preference.automatic = on;
            if let Err(why) = self.updates_store.borrow().save(&state.preference) {
                state.preference.automatic = !on;
                state.error = Some(words::fill(updates::copy::SAVE_FAILED, &[why]));
                state.error_event += 1;
            } else {
                state.error = None;
            }
        }
        self.update_updates();
        // Turning checks off says the person no longer wants update notices: one still showing goes too.
        if !on
            && self.updates_state.borrow().error.is_none()
            && let Some(hook) = self.on_update.borrow().as_ref()
        {
            hook(updates::Outcome::Withdraw);
        }
        self.update_tick();
    }

    /// Runs the scheduled check when it is due and nothing is on its way.
    pub fn update_tick(self: &Rc<Self>) {
        if self.updates_scheduled.get()
            && updates::due(&self.updates_state.borrow().preference, updates::now())
        {
            self.check_updates(true);
        }
    }

    /// Starts the daily schedule: a check now if one is due (the app has run before), then the clock is looked at every hour.
    pub fn start_update_schedule(self: &Rc<Self>) {
        self.updates_scheduled.set(true);
        self.update_tick();
        let weak = Rc::downgrade(self);
        glib::timeout_add_seconds_local(3600, move || match weak.upgrade() {
            Some(shell) => {
                shell.update_tick();
                glib::ControlFlow::Continue
            }
            None => glib::ControlFlow::Break,
        });
    }

    fn save_updates_preference(&self, preference: &updates::Preference) {
        if let Err(why) = self.updates_store.borrow().save(preference) {
            eprintln!("agent-queue: cannot save the update preference: {why}");
        }
    }

    fn update_updates(&self) {
        let state = self.updates_state.borrow();
        let view = state.view();
        self.updates.update(&view);
        if let Some(hook) = self.on_update_line.borrow().as_ref() {
            hook(updates::available_title(view.checked));
        }
    }

    /// Shows a recorded answer of `update-check` instead of asking Go (a capture, a test).
    pub fn set_updates_recording(&self, bytes: Vec<u8>) {
        *self.updates_recording.borrow_mut() = Some(bytes);
    }

    /// Another preference file, for the tests: the state it holds is read as the app starts.
    #[doc(hidden)]
    pub fn set_update_store(&self, store: updates::Store) {
        self.updates_state.borrow_mut().preference = store.load();
        *self.updates_store.borrow_mut() = store;
        self.update_updates();
    }

    #[doc(hidden)]
    pub fn updates_page(&self) -> &Rc<Updates> {
        &self.updates
    }

    #[doc(hidden)]
    pub fn updates_preference(&self) -> updates::Preference {
        self.updates_state.borrow().preference.clone()
    }

    /// The reads and the checks asked of Go, and whether one is on its way, for the tests.
    #[doc(hidden)]
    pub fn updates_counts(&self) -> (u32, u32, bool) {
        (
            self.updates_reads.get(),
            self.updates_checks.get(),
            self.updates_state.borrow().busy != updates::Busy::No,
        )
    }

    /// Puts text on the clipboard and says so with `done`, as the GNOME HIG asks for a copy that shows nothing itself: a toast,
    /// and for a screen reader the sentence, unless libadwaita 1.6 or later, whose toast overlay announces each toast itself.
    pub fn copy(self: &Rc<Self>, text: String, done: &str) {
        self.desktop(Request::Copy(text));
        self.say(done);
    }

    /// A toast, and the sentence for a screen reader where the toast does not announce itself (libadwaita before 1.6).
    fn say(&self, done: &str) {
        self.toast(done);
        if adw::minor_version() < 6 && self.window.is_mapped() {
            announce(
                &self.window,
                done,
                gtk::AccessibleAnnouncementPriority::Medium,
            );
            self.copy_announced.borrow_mut().push(done.to_string());
        }
    }

    /// The sentences the toasts showed, for the tests.
    #[doc(hidden)]
    pub fn toasts_shown(&self) -> Vec<String> {
        self.toasts_shown.borrow().clone()
    }

    /// What a copy announced itself (none where libadwaita's toast overlay does), for the tests.
    #[doc(hidden)]
    pub fn copy_announced(&self) -> Vec<String> {
        self.copy_announced.borrow().clone()
    }

    /// What answers Ask agent: Go and the harness, or what a capture or a test recorded. A recorded window with no recording has
    /// nothing to ask, so it has no Ask agent.
    fn assist_backend(&self) -> Option<Backend> {
        match &self.source {
            Source::Live(client) => Some(Backend::Live(client.clone())),
            Source::Fixture(..) => self
                .assist_recording
                .borrow()
                .clone()
                .map(|(prepared, answer)| Backend::Recorded { prepared, answer }),
        }
    }

    /// Shows the recorded answers of `assist prepare` and `assist parse` instead of asking Go and running a harness (a capture, a
    /// test): Ask agent then shows the report and the suggestions, and applies nothing.
    pub fn set_assist_recording(&self, prepared: Vec<u8>, answer: Vec<u8>) {
        *self.assist_recording.borrow_mut() = Some((prepared, answer));
        self.ask_agent.set_visible(
            self.current_page() == Page::System.title() && self.assist_backend().is_some(),
        );
    }

    /// Opens Ask agent over the window (the System page's button), and asks Go for the report. Nothing is sent to a harness
    /// until the operator clicks Send.
    pub fn open_assist(self: &Rc<Self>) -> Option<Rc<Assist>> {
        let assist = Assist::new(self.assist_backend()?);
        assist.present(&self.window);
        *self.assist.borrow_mut() = Rc::downgrade(&assist);
        Some(assist)
    }

    /// The dialog that is open, if any.
    pub fn assist_dialog(&self) -> Option<Rc<Assist>> {
        self.assist.borrow().upgrade().filter(|a| !a.is_closed())
    }

    /// Whether Ask agent has a step on its way (Go, the harness), for the captures and the tests to wait on.
    pub fn assist_in_flight(&self) -> bool {
        self.assist_wanted.get() || self.assist_dialog().is_some_and(|a| a.in_flight())
    }

    /// A capture's way to Ask agent: opens the dialog once the window is on screen and, with `send`, clicks Send once the report
    /// is there (the recorded harness answers at once).
    pub fn open_assist_when_shown(self: &Rc<Self>, send: bool) {
        self.assist_wanted.set(true);
        let weak = Rc::downgrade(self);
        self.window.add_tick_callback(move |window, _| {
            if !window.is_mapped() {
                return glib::ControlFlow::Continue;
            }
            if let Some(shell) = weak.upgrade() {
                shell.assist_wanted.set(false);
                if let (Some(assist), true) = (shell.open_assist(), send) {
                    assist.send_after_prepare();
                }
            }
            glib::ControlFlow::Break
        });
    }

    /// The header button, for the tests.
    #[doc(hidden)]
    pub fn ask_agent_button(&self) -> &gtk::Button {
        &self.ask_agent
    }

    /// Shows a recorded answer of `agent-remote status` instead of asking Go (a capture, a test).
    pub fn set_phone_recording(&self, bytes: Vec<u8>) {
        *self.phone_recording.borrow_mut() = Some(bytes);
    }

    /// Shows a recorded session instead of asking this one (a capture, a test).
    pub fn set_permissions_recording(&self, env: permissions::Environment) {
        *self.permissions_env.borrow_mut() = env;
        self.permissions_recorded.set(true);
        self.update_permissions();
    }

    /// Looks for the notification service on this bus instead of the session's, for the tests.
    #[doc(hidden)]
    pub fn set_notifications_bus(&self, connection: gio::DBusConnection) {
        *self.notifications_bus.borrow_mut() = Some(connection);
    }

    /// Another way to open the desktop's notification settings, for the tests.
    #[doc(hidden)]
    pub fn set_settings_opener(
        &self,
        opener: Box<dyn Fn(permissions::Desktop) -> Result<(), String>>,
    ) {
        *self.settings_opener.borrow_mut() = opener;
    }

    #[doc(hidden)]
    pub fn phone_page(&self) -> &Rc<Phone> {
        &self.phone
    }

    /// The controller commands sent for phone access (`enable`, `disable`, `configure`), for the tests.
    #[doc(hidden)]
    pub fn phone_sent(&self) -> Vec<String> {
        self.phone_sent.borrow().clone()
    }

    /// How many reads of phone access this window has started, for the tests.
    #[doc(hidden)]
    pub fn phone_reads(&self) -> u32 {
        self.phone_reads.get()
    }

    /// Whether a read or a change of phone access is on its way, for the tests.
    #[doc(hidden)]
    pub fn phone_in_flight(&self) -> bool {
        self.phone_reading.get() || self.phone_state.borrow().busy != phone::Busy::No
    }

    /// Report a Problem: GitHub's form in the browser, with what the app and this computer are.
    pub fn report_problem(self: &Rc<Self>) {
        self.open_form(report::problem_url(&Computer::this()), |_, _| {});
    }

    /// Opens the issue form. A failure is said with the reason first and the plain address to copy, as the link itself is
    /// too long to read.
    fn open_form(self: &Rc<Self>, url: String, then: impl FnOnce(&Rc<Self>, bool) + 'static) {
        let weak = Rc::downgrade(self);
        let done = move |result: Result<(), String>| {
            let Some(shell) = weak.upgrade() else { return };
            then(&shell, result.is_ok());
            let Err(why) = result else { return };
            let dialog = adw::AlertDialog::new(
                Some(report::copy::NOT_OPENED),
                Some(&words::fill(
                    report::copy::NOT_OPENED_BODY,
                    &[why.trim_end_matches('.').to_string()],
                )),
            );
            let address = gtk::Label::builder()
                .label(report::ISSUES_URL)
                .selectable(true)
                .wrap(true)
                .wrap_mode(gtk::pango::WrapMode::WordChar)
                .build();
            address.update_property(&[gtk::accessible::Property::Label(report::copy::ADDRESS)]);
            dialog.set_extra_child(Some(&address));
            dialog.add_response("close", report::copy::CLOSE);
            dialog.set_close_response("close");
            shell.present_after_question(dialog);
        };
        match self.form_opener.borrow().as_ref() {
            Some(open) => done(open(&url)),
            None => desktop::open_uri(self.window.upcast_ref(), &url, done),
        }
    }

    /// Says a failed opening, never over an open question: presenting it would drop the question.
    fn present_after_question(self: &Rc<Self>, dialog: adw::AlertDialog) {
        let question = self.question.borrow().as_ref().map(|q| q.dialog.clone());
        let Some(question) = question else {
            return self.present_on_safe_button(&dialog, "close");
        };
        let shell = Rc::downgrade(self);
        let waiting = Cell::new(Some(dialog));
        question.connect_closed(move |_| {
            let (shell, dialog) = (shell.clone(), waiting.take());
            glib::idle_add_local_once(move || {
                if let Some((shell, dialog)) = shell.upgrade().zip(dialog) {
                    shell.present_after_question(dialog);
                }
            });
        });
    }

    /// An `AdwAlertDialog` gives no button the keyboard by itself: it starts on `safe`.
    fn present_on_safe_button(&self, dialog: &adw::AlertDialog, safe: &str) {
        dialog.set_default_response(Some(safe));
        dialog.present(Some(&self.window));
        if let Some(button) = dialog.default_widget() {
            button.grab_focus();
        }
    }

    /// Offers the last crash on the open window: never in a background start, which shows none, and never over the setup
    /// window or another dialog, which leave it for the next time. It stays on offer until the person declines it or the
    /// form has opened.
    pub fn offer_crash(self: &Rc<Self>) {
        if self.crash_offered.get()
            || !self.window.is_mapped()
            || self.setup.window.is_visible()
            || self.window.visible_dialog().is_some()
        {
            return;
        }
        let Some(crash) = self.crash_store.borrow().pending() else {
            return;
        };
        self.crash_offered.set(true);
        let computer = Computer::this();
        let dialog =
            adw::AlertDialog::new(Some(report::copy::TITLE), Some(report::copy::EXPLANATION));
        let text = gtk::TextView::builder()
            .editable(false)
            .monospace(true)
            .wrap_mode(gtk::WrapMode::WordChar)
            .build();
        text.buffer().set_text(&crash.summary(&computer));
        text.update_property(&[gtk::accessible::Property::Label(report::copy::SUMMARY)]);
        dialog.set_extra_child(Some(
            &gtk::ScrolledWindow::builder()
                .min_content_height(160)
                .child(&text)
                .build(),
        ));
        dialog.add_response("later", report::copy::NOT_NOW);
        dialog.add_response("report", report::copy::REPORT);
        dialog.set_response_appearance("report", adw::ResponseAppearance::Suggested);
        dialog.set_default_response(Some("report"));
        dialog.set_close_response("later");
        let shell = Rc::downgrade(self);
        dialog.connect_response(None, move |dialog, response| {
            // A dialog that was withdrawn no longer speaks for the person.
            let Some(shell) = shell
                .upgrade()
                .filter(|shell| shell.take_crash_dialog(dialog))
            else {
                return;
            };
            if response == "report" {
                shell.report_crash(&crash, &computer);
            } else {
                shell.crash_store.borrow().settle();
            }
        });
        *self.crash_dialog.borrow_mut() = Some(dialog.clone());
        dialog.present(Some(&self.window));
        self.crash_wanted.set(false);
    }

    /// Whether `dialog` is the open crash dialog, which it then no longer is.
    fn take_crash_dialog(&self, dialog: &adw::AlertDialog) -> bool {
        let open = self.crash_dialog.borrow().as_ref() == Some(dialog);
        if open {
            self.crash_dialog.take();
        }
        open
    }

    /// Takes the prompt off the window without an answer: it is offered again.
    fn withdraw_crash(&self) {
        if let Some(dialog) = self.crash_dialog.take() {
            self.crash_offered.set(false);
            self.dismiss(dialog);
        }
    }

    /// Offers the crash in `store` and has a capture wait for the prompt.
    pub fn capture_crash(&self, store: report::Store) {
        self.crash_wanted.set(true);
        self.use_crash_store(store);
    }

    pub fn crash_in_flight(&self) -> bool {
        self.crash_wanted.get()
    }

    fn report_crash(self: &Rc<Self>, crash: &report::Crash, computer: &Computer) {
        let text = crash.report(computer);
        let copied = match self.crash_copy.borrow().as_ref() {
            Some(copy) => copy(&text),
            None => self
                .window
                .clipboard()
                .set_content(Some(&gdk::ContentProvider::for_value(&text.to_value())))
                .is_ok(),
        };
        let url = crash.url(computer, copied);
        // A form that did not open leaves the crash on offer, for the next time the window opens.
        let opened = |shell: &Rc<Self>, opened: bool| {
            if opened {
                shell.crash_store.borrow().settle();
            } else {
                shell.crash_offered.set(false);
            }
        };
        if copied {
            self.open_form(url, opened);
            return;
        }
        // Said before the form opens: a paste into it would otherwise post what the clipboard held before.
        let dialog = adw::AlertDialog::new(
            Some(report::copy::NOT_COPIED),
            Some(report::copy::NOT_COPIED_BODY),
        );
        dialog.add_response("later", report::copy::NOT_NOW);
        dialog.add_response("open", report::copy::OPEN_FORM);
        dialog.set_close_response("later");
        let shell = Rc::downgrade(self);
        dialog.connect_response(None, move |dialog, response| {
            // A dialog that was withdrawn no longer speaks for the person.
            let Some(shell) = shell
                .upgrade()
                .filter(|shell| shell.take_crash_dialog(dialog))
            else {
                return;
            };
            if response == "open" {
                shell.open_form(url.clone(), opened);
            } else {
                shell.crash_store.borrow().settle();
            }
        });
        *self.crash_dialog.borrow_mut() = Some(dialog.clone());
        self.present_on_safe_button(&dialog, "later");
    }

    /// Reads the crash to offer from `store`, and copies with `copy`, for the tests and the captures.
    #[doc(hidden)]
    pub fn use_crash_store(&self, store: report::Store) {
        *self.crash_store.borrow_mut() = store;
    }

    #[doc(hidden)]
    pub fn set_form_opener(&self, open: OpenHook) {
        *self.form_opener.borrow_mut() = Some(open);
    }

    #[doc(hidden)]
    pub fn set_crash_copy(&self, copy: CopyHook) {
        *self.crash_copy.borrow_mut() = Some(copy);
    }

    /// The setup window (`--setup`, a standing refusal): the page of what is wrong with the installation.
    pub fn setup_window(&self) -> &Rc<SetupWindow> {
        &self.setup
    }

    #[doc(hidden)]
    pub fn permissions_page(&self) -> &Rc<Permissions> {
        &self.permissions
    }

    /// How many times the Permissions page has been read, for the tests.
    #[doc(hidden)]
    pub fn permissions_reads(&self) -> u32 {
        self.permissions_reads.get()
    }

    /// Shows a recorded answer instead of asking Go (a capture, a test).
    pub fn set_agents_recording(&self, bytes: Vec<u8>) {
        *self.agents_recording.borrow_mut() = Some(bytes);
    }

    #[doc(hidden)]
    pub fn agents_page(&self) -> &Rc<Agents> {
        &self.agents
    }

    /// The changes asked for and sent, as (action, runner), for the tests.
    #[doc(hidden)]
    pub fn agents_sent(&self) -> Vec<(String, String)> {
        self.agents_sent.borrow().clone()
    }

    #[doc(hidden)]
    pub fn agents_reads(&self) -> u32 {
        self.agents_reads.get()
    }

    #[doc(hidden)]
    pub fn agents_in_flight(&self) -> bool {
        self.agents_state.borrow().busy != agents::Busy::No
    }

    /// Another login item, for the tests: the file system a test made, or a recorded one.
    #[doc(hidden)]
    pub fn set_login_item(&self, item: LoginItem) {
        *self.login.borrow_mut() = item;
        *self.login_state.borrow_mut() = None;
        *self.login_error.borrow_mut() = None;
        self.update_login();
    }

    #[doc(hidden)]
    pub fn login_in_flight(&self) -> bool {
        self.login_reading.get() || self.login_changing.get()
    }

    #[doc(hidden)]
    pub fn login_reads(&self) -> u32 {
        self.login_reads.get()
    }

    /// The login changes that were asked for and sent, for the tests.
    #[doc(hidden)]
    pub fn login_sent(&self) -> Vec<bool> {
        self.login_sent.borrow().clone()
    }

    #[doc(hidden)]
    pub fn general_page(&self) -> &Rc<General> {
        &self.general
    }

    #[doc(hidden)]
    pub fn scheduling_page(&self) -> &Rc<Scheduling> {
        &self.scheduling
    }

    #[doc(hidden)]
    pub fn pickers(&self) -> &Rc<Pickers> {
        &self.pickers
    }

    /// Resume, Stop draining or a drain for a while: Go's `enabled` is the permission, as for a job's actions.
    pub fn queue_action(self: &Rc<Self>, action: QueueAction) {
        self.change_queue(action, false);
    }

    /// The same from the tray, which the window may be closed behind: what refuses it brings the window up to say so. A
    /// tray host is there, so this is not background mode, where the spec sends notifications.
    pub fn queue_action_from_tray(self: &Rc<Self>, action: QueueAction) {
        self.change_queue(action, true);
    }

    fn refused(&self, why: &str, from_tray: bool) {
        self.toast(why);
        // Closed, minimized or behind other windows: present() covers all three.
        if from_tray {
            self.window.present();
        }
    }

    fn change_queue(self: &Rc<Self>, action: QueueAction, from_tray: bool) {
        let allowed = self
            .last
            .borrow()
            .as_ref()
            .and_then(|snapshot| snapshot.queue.actions.as_ref())
            .is_some_and(|actions| match &action {
                QueueAction::Resume => actions.resume.enabled,
                QueueAction::Undrain => actions.undrain.enabled,
                QueueAction::Limit(limit) => {
                    actions.limit.enabled
                        && actions
                            .limit
                            .choices
                            .iter()
                            .any(|choice| choice.value == *limit && choice.enabled)
                }
                QueueAction::Scheduling(mode) => {
                    actions.scheduling.enabled
                        && actions
                            .scheduling
                            .choices
                            .iter()
                            .any(|choice| choice.value == *mode && choice.enabled)
                }
                QueueAction::Drain(minutes) => {
                    actions.drain.enabled
                        && actions
                            .drain
                            .choices
                            .iter()
                            .any(|choice| choice.value == *minutes && choice.enabled)
                }
            });
        // A picker that was moved to a choice that was refused goes back to what the queue reports.
        if !allowed {
            self.update_scheduling(None);
            return;
        }
        if self.busy.get() {
            self.refused("The queue is still applying the last change.", from_tray);
            self.update_scheduling(None);
            return;
        }
        if self.offline.get() {
            if from_tray {
                self.refused(controls_copy::ERROR[1], from_tray);
            }
            self.update_scheduling(None);
            return;
        }
        let picks = matches!(action, QueueAction::Limit(_) | QueueAction::Scheduling(_));
        if picks {
            self.picking.set(Picking::InFlight);
        }
        self.queue_sent.borrow_mut().push(action.clone());
        if action == QueueAction::Resume {
            self.resuming.set(true);
            self.banner.set_button_label(Some(controls_copy::RESUME[1]));
        }
        self.set_busy(true);
        self.sent.set(self.sent.get() + 1);
        let (shell, source) = (Rc::clone(self), self.source.clone());
        glib::spawn_future_local(async move {
            let result = gtk::gio::spawn_blocking(move || match source {
                Source::Live(client) => client.queue_action(&action),
                Source::Fixture(..) => Err(ClientError::Unavailable(
                    "A recorded status cannot change the queue.".into(),
                )),
            })
            .await;
            match result {
                Ok(Ok(message)) => shell.toast(&message),
                Ok(Err(error)) => shell.refused(&error.to_string(), from_tray),
                Err(_) => shell.refused("The action stopped unexpectedly.", from_tray),
            }
            shell.resuming.set(false);
            shell
                .banner
                .set_button_label(Some(controls_copy::RESUME[0]));
            if shell.picking.get() == Picking::InFlight {
                shell.picking.set(Picking::Landed);
            }
            shell.set_busy(false);
            shell.refresh();
        });
    }

    /// The changes to the queue itself that were asked for and sent, for the tests.
    #[doc(hidden)]
    pub fn queue_actions_sent(&self) -> Vec<QueueAction> {
        self.queue_sent.borrow().clone()
    }

    #[doc(hidden)]
    pub fn advice_reads(&self) -> u32 {
        self.advice_reads.get()
    }

    #[doc(hidden)]
    pub fn advice_in_flight(&self) -> bool {
        self.advice_reading.get()
    }

    /// The Queue page's notices and controls, for the tests: the paused and drain banners, the legacy notice, the Drain
    /// button, the notes button and the footer's words.
    #[doc(hidden)]
    pub fn controls(&self) -> Controls<'_> {
        Controls {
            paused: &self.banner,
            drain: &self.drain_banner,
            legacy: &self.legacy,
            drain_button: &self.drain_button,
            notes: &self.notes,
            notes_text: &self.notes_text,
            resume_name: self.resume_name.borrow().clone(),
            drain_name: self.drain_name.borrow().clone(),
            footer: &self.footer_text,
            footer_dot: &self.footer_dot,
            error: &self.error_banner,
            unreadable: &self.error_page,
        }
    }

    /// The Drain menu as the person sees it: its heading, then its choices.
    #[doc(hidden)]
    pub fn drain_menu_words(&self) -> (Option<String>, Vec<String>) {
        let heading = self
            .drain_menu
            .item_attribute_value(0, "label", None)
            .and_then(|value| value.str().map(str::to_string));
        let items = self
            .drain_menu
            .item_link(0, "section")
            .map(|section| {
                (0..section.n_items())
                    .filter_map(|at| section.item_attribute_value(at, "label", None))
                    .filter_map(|value| value.str().map(str::to_string))
                    .collect()
            })
            .unwrap_or_default();
        (heading, items)
    }

    #[doc(hidden)]
    pub fn system_page(&self) -> &Rc<System> {
        &self.system
    }

    #[doc(hidden)]
    pub fn host_meters(&self) -> &HostMeters {
        &self.meters
    }

    fn new_row(self: &Rc<Self>, job: &Job, group: usize) -> JobRow {
        let row = JobRow::new(job, group);
        for (entry, (command, _, _, _)) in row.actions.iter().zip(ROW_BUTTONS) {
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
        let (weak, id) = (Rc::downgrade(self), job.id);
        row.pick.connect_toggled(move |pick| {
            if let Some(shell) = weak.upgrade() {
                shell.set_picked(id, pick.is_active());
            }
        });
        // The context menu: a secondary click, a long press, the Menu key or Shift+F10.
        for name in [
            "details", "learning", "log", "next", "last", "start", "pause", "resume", "cancel",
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
            "learning" => self.open_learning_of(id),
            "log" => self.open_log_of(id),
            "next" | "last" | "start" | "pause" | "resume" | "cancel" => {
                let command: &'static str = match name {
                    "next" => "next",
                    "last" => "last",
                    "start" => "start",
                    "pause" => "pause-job",
                    "resume" => "resume-job",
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

    /// Opens the learned workload a job's learning names, as the Mac's "Open learned workload" does.
    fn open_learning_of(self: &Rc<Self>, id: i64) {
        let group = self
            .last
            .borrow()
            .as_ref()
            .and_then(|snapshot| snapshot.jobs.iter().find(|job| job.id == id))
            .and_then(|job| job.resources.as_ref())
            .and_then(|resources| resources.learning.as_ref())
            .map(|learning| learning.id.clone());
        if let Some(group) = group {
            self.open_learning(&group);
        }
    }

    /// Shows the learned workload with this id on the Learning page (a job's link).
    pub fn open_learning(self: &Rc<Self>, id: &str) {
        self.show(Page::Learning);
        self.learning.open(id);
    }

    /// The Learning page, for the tests and the captures.
    #[doc(hidden)]
    pub fn learning(&self) -> Rc<LearningPage> {
        Rc::clone(&self.learning)
    }

    /// What answers the Learning page: Go, or what a capture or a test recorded. A recorded window with no recording has
    /// nothing to read.
    fn learning_backend(&self) -> Option<LearningBackend> {
        match &self.source {
            Source::Live(client) => Some(LearningBackend::Live(client.clone())),
            Source::Fixture(..) => self
                .learning_recording
                .borrow()
                .clone()
                .map(|(catalog, detail)| LearningBackend::Recorded { catalog, detail }),
        }
    }

    /// Shows what `profiles list` and `profiles show` printed instead of asking Go (a capture, a test).
    pub fn set_learning_recording(&self, catalog: Vec<u8>, detail: Vec<u8>) {
        *self.learning_recording.borrow_mut() = Some((catalog, detail));
        self.learning.set_backend(self.learning_backend());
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
        let confirm = self.last.borrow().as_ref().and_then(|snapshot| {
            let job = snapshot.jobs.iter().find(|job| job.id == id)?;
            let enabled = action_of(job, command)?.enabled;
            enabled.then(|| confirmation(job, command))
        });
        let Some(confirm) = confirm else {
            return;
        };
        self.act(from, command, id, confirm, command == "cancel");
    }

    fn apply_sensitivity(&self) {
        let allowed = !self.offline.get();
        // The queue's own controls follow the row buttons: off while the last read failed.
        self.banner.set_sensitive(allowed);
        if !allowed && self.selection.moves.iter().any(|button| button.has_focus()) {
            self.selection.clear.grab_focus();
        }
        for button in &self.selection.moves {
            button.set_sensitive(allowed);
        }
        self.drain_banner.set_sensitive(allowed);
        // Go's own refusal of Drain is applied with each reading (`sync_drain`); only a failed read turns it off here.
        if !allowed {
            self.drain_button.set_sensitive(false);
        }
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
        let words = (title, body, decline, accept);
        self.ask(from.upcast_ref(), command, id, words, destructive, true);
    }

    /// Opens the confirmation in Go's words. It follows the job: `sync_question` changes it when what Go says changes.
    /// `answerable` is false for a replacement, which arms itself once shown (`arm_when_shown`).
    fn ask(
        self: &Rc<Self>,
        from: &gtk::Widget,
        command: &'static str,
        id: i64,
        words: Confirmation,
        destructive: bool,
        answerable: bool,
    ) {
        let (title, body, decline, accept) = &words;
        let dialog = adw::AlertDialog::new(Some(title), Some(body));
        dialog.add_response("decline", decline);
        dialog.add_response("accept", accept);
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
        dialog.set_response_enabled("accept", answerable);
        let shell = Rc::clone(self);
        dialog.connect_response(None, move |dialog, response| {
            // A dialog that was replaced no longer speaks for the person.
            let current = shell
                .question
                .borrow()
                .as_ref()
                .is_some_and(|question| question.dialog == *dialog);
            if !current {
                return;
            }
            let Some(question) = shell.question.take() else {
                return;
            };
            if response != "accept"
                || shell.offline.get()
                || !question.armed
                || question.note.is_some()
            {
                return;
            }
            if shell.busy.get() {
                shell.toast("The queue is still applying the last change.");
                return;
            }
            shell.send(command, id);
        });
        *self.question.borrow_mut() = Some(Question {
            dialog: dialog.clone(),
            command,
            id,
            words,
            destructive,
            note: None,
            shown: false,
            armed: answerable,
        });
        dialog.present(Some(from));
        // The dialog gives no button the keyboard by itself: it starts on the safe one.
        if let Some(button) = dialog.default_widget() {
            button.grab_focus();
        }
        self.arm_when_shown(dialog);
    }

    /// Shown is when the safe button is on screen and has stayed in one place for two painted frames: the dialog has
    /// finished opening. Then a replacement's answer is armed, or as soon as the pointer is released.
    fn arm_when_shown(self: &Rc<Self>, dialog: adw::AlertDialog) {
        let Some(clock) = self.window.frame_clock() else {
            return;
        };
        let weak = Rc::downgrade(self);
        let handler: Rc<RefCell<Option<glib::SignalHandlerId>>> = Rc::default();
        let own = handler.clone();
        let last: Cell<Option<gtk::graphene::Rect>> = Cell::new(None);
        *handler.borrow_mut() = Some(clock.connect_after_paint(move |clock| {
            let shell = weak.upgrade();
            let open = shell.as_ref().is_some_and(|shell| {
                shell
                    .question
                    .borrow()
                    .as_ref()
                    .is_some_and(|question| question.dialog == dialog)
            });
            if let Some(shell) = shell.filter(|_| open) {
                let now = dialog
                    .default_widget()
                    .filter(|button| button.is_mapped())
                    .and_then(|button| button.compute_bounds(&shell.window))
                    .filter(|bounds| bounds.width() > 0.0);
                if now.is_none() || last.replace(now) != now {
                    shell.window.queue_draw();
                    clock.request_phase(gdk::FrameClockPhase::AFTER_PAINT);
                    return;
                }
                if let Some(question) = shell.question.borrow_mut().as_mut() {
                    question.shown = true;
                }
                shell.try_arm();
            }
            if let Some(id) = own.borrow_mut().take() {
                clock.disconnect(id);
            }
        }));
        self.window.queue_draw();
        clock.request_phase(gdk::FrameClockPhase::AFTER_PAINT);
    }

    /// A pointer button or a finger went down or up on the window.
    #[doc(hidden)]
    pub fn pointer_pressed(&self, down: bool) {
        self.pointer_down.set(down);
        if !down {
            self.try_arm();
        }
    }

    /// Whether the open question has been shown, for the tests.
    #[doc(hidden)]
    pub fn question_shown(&self) -> bool {
        self.question.borrow().as_ref().is_some_and(|q| q.shown)
    }

    fn try_arm(&self) {
        if self.pointer_down.get() {
            return;
        }
        if let Some(question) = self.question.borrow_mut().as_mut() {
            question.armed |= question.shown;
        }
        self.enable_answer();
    }

    fn enable_answer(&self) {
        let Some((dialog, on)) = self
            .question
            .borrow()
            .as_ref()
            .map(|q| (q.dialog.clone(), q.armed && q.note.is_none()))
        else {
            return;
        };
        dialog.set_response_enabled("accept", on);
        // A button that turns off under the keyboard would leave it nowhere.
        if !on && let Some(button) = dialog.default_widget() {
            button.grab_focus();
        }
    }

    fn tell(&self, text: String, priority: gtk::AccessibleAnnouncementPriority) {
        if self.window.is_mapped() {
            announce(&self.window, &text, priority);
            self.copy_announced.borrow_mut().push(text);
        }
    }

    /// An open question is always about what Go says now; `None` is a read that failed. New words come in a new dialog, on
    /// its safe button, so that a press aimed at the old one reaches nothing. When the action cannot be taken the question
    /// stays, says why and its answer is off.
    fn sync_question(self: &Rc<Self>, snapshot: Option<&Snapshot>) {
        let Some((dialog, command, id)) = self
            .question
            .borrow()
            .as_ref()
            .map(|q| (q.dialog.clone(), q.command, q.id))
        else {
            return;
        };
        // Dismissed, and still closing: libadwaita answers only once it has closed. It must not come back.
        if self.window.visible_dialog().as_ref() != Some(dialog.upcast_ref()) {
            self.question.take();
            return;
        }
        let (words, note) = match snapshot {
            None => (None, Some(self.error_banner.title().to_string())),
            Some(snapshot) => match snapshot.jobs.iter().find(|job| job.id == id) {
                None => (None, Some(JOB_GONE.to_string())),
                Some(job) => {
                    let action = action_of(job, command).unwrap_or(&job.actions.cancel);
                    let words = confirmation(job, command);
                    let note = (!action.enabled).then(|| {
                        action
                            .reason
                            .clone()
                            .filter(|reason| !reason.is_empty())
                            .unwrap_or_else(|| JOB_GONE.to_string())
                    });
                    (words, note)
                }
            },
        };
        let replaced = words.filter(|words| {
            self.question
                .borrow()
                .as_ref()
                .is_some_and(|q| q.words != *words)
        });
        if let Some(words) = replaced {
            let text = format!("{} {}", words.0, words.1);
            if self.question_shown() {
                let Some(old) = self.question.take() else {
                    return;
                };
                old.dialog.force_close();
                self.ask(
                    self.window.clone().upcast_ref(),
                    command,
                    id,
                    words,
                    old.destructive,
                    false,
                );
            } else {
                // libadwaita 1.5 opens a dialog on its second frame, and until then closing it does nothing: it would stay
                // under a replacement. Nothing of it has been seen or pressed, so it takes the new words itself.
                dialog.set_heading(Some(&words.0));
                dialog.set_body(&words.1);
                dialog.set_response_label("decline", &words.2);
                dialog.set_response_label("accept", &words.3);
                if let Some(question) = self.question.borrow_mut().as_mut() {
                    question.words = words;
                    question.note = None;
                    question.armed = false;
                }
                self.enable_answer();
            }
            self.tell(text, gtk::AccessibleAnnouncementPriority::High);
        }
        let changed = self.question.borrow_mut().as_mut().and_then(|q| {
            (q.note != note).then(|| {
                q.note.clone_from(&note);
                (q.dialog.clone(), q.words.1.clone())
            })
        });
        if let Some((dialog, body)) = changed {
            match &note {
                Some(note) => {
                    dialog.set_body(&format!("{body}\n\n{note}"));
                    self.tell(note.clone(), gtk::AccessibleAnnouncementPriority::High);
                }
                None => dialog.set_body(&body),
            }
            self.enable_answer();
        }
    }

    fn send(self: &Rc<Self>, command: &'static str, id: i64) {
        self.submit(command, vec![id], false);
    }

    /// Moves the picked jobs in one change; the selection stays when that fails.
    fn move_picked(self: &Rc<Self>, command: &'static str) {
        if self.busy.get() {
            self.toast("The queue is still applying the last change.");
            return;
        }
        let ids = self.selection_shown.borrow().clone();
        if self.offline.get() || ids.is_empty() {
            return;
        }
        self.selection.refused.set_visible(false);
        self.submit(command, ids, true);
    }

    fn submit(self: &Rc<Self>, command: &'static str, ids: Vec<i64>, picked: bool) {
        self.set_busy(true);
        self.sent.set(self.sent.get() + 1);
        let (shell, source) = (Rc::clone(self), self.source.clone());
        glib::spawn_future_local(async move {
            let sent = ids.clone();
            let result = gtk::gio::spawn_blocking(move || match source {
                Source::Live(client) => client.jobs_action(command, &sent),
                Source::Fixture(..) => Err(ClientError::Unavailable(
                    "A recorded status cannot change the queue.".into(),
                )),
            })
            .await;
            let moved = matches!(result, Ok(Ok(_)));
            let message = match result {
                Ok(Ok(message)) => message,
                Ok(Err(error)) => error.to_string(),
                Err(_) => "The action stopped unexpectedly.".into(),
            };
            if picked && moved {
                let here = shell.keyboard_is_with(&ids);
                shell.picked.borrow_mut().retain(|id| !ids.contains(id));
                shell.resync_selection();
                if here {
                    // The read asked for below is the first that started after the move.
                    *shell.follow.borrow_mut() = Some((shell.reads.get() + 1, ids));
                }
            }
            if picked {
                if !moved {
                    shell.selection.refused.set_label(&message);
                    shell.selection.refused.set_visible(true);
                }
                shell.say(&message);
            } else {
                shell.toast(&message);
            }
            shell.set_busy(false);
            shell.refresh();
        });
    }
}

/// The width, in sp and in px, below which the navigation pane collapses. Beside the page it needs its least width (180 sp)
/// and the page its own (`MINIMUM_WIDTH`, 360 px): narrower than that sum the two overflow the window, so the pane collapses
/// before, and the unit that gives the larger width decides.
const NAVIGATION_COLLAPSES_BELOW: f64 = 560.0;

/// The window width, in sp, below which the inspector overlays the page instead of sitting beside it.
const INSPECTOR_OVERLAY_BELOW: f64 = 1100.0;

/// The queue page's width, in pixels, below which the rows' buttons drop their words (the Mac's
/// `ClickableRow.labelledActionsWidth`).
const LABELLED_ACTIONS_WIDTH: i32 = 560;

/// The window's least size: libadwaita recommends 360 px wide and 294 px high so an adaptive window fits a phone.
const MINIMUM_WIDTH: i32 = 360;
const MINIMUM_HEIGHT: i32 = 294;

/// Go's action for one of the job commands.
fn action_of<'a>(job: &'a Job, command: &str) -> Option<&'a Action> {
    let actions = &job.actions;
    Some(match command {
        "next" => &actions.next,
        "last" => &actions.last,
        "start" => &actions.start,
        "pause-job" => &actions.pause,
        "resume-job" => &actions.resume,
        "cancel" => &actions.cancel,
        _ => return None,
    })
}

/// Go's confirmation for `command` on `job`, naming the job as the Mac's question does; none when Go asks nothing.
fn confirmation(job: &Job, command: &str) -> Option<Confirmation> {
    let c = action_of(job, command)?.confirm.as_ref()?;
    Some((
        c.title.clone(),
        words::question_body(job, &c.body),
        c.decline.clone(),
        c.action.clone(),
    ))
}

/// The bar's count, in the Mac's words.
fn selected_text(count: usize) -> String {
    format!("{count} selected")
}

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
        (job.actions.pause.visible, PAUSE_MENU, "job.pause"),
        (job.actions.resume.visible, RESUME_MENU, "job.resume"),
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
            shell.copy(SNIPPET.to_string(), COMMAND_COPIED);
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

/// What a failed read or check says: the client's words, or that the reader stopped.
fn failure_text(
    result: Result<Result<updates::Report, ClientError>, impl std::fmt::Debug>,
) -> String {
    match result {
        Ok(Err(error)) => error.to_string(),
        _ => "The update checker stopped unexpectedly.".into(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// The timers that hold their subject weakly run while it lives and end with it, so a closed window is not read for ever.
    #[test]
    fn a_poll_ticks_while_its_subject_lives_and_ends_with_it() {
        let subject = Rc::new(std::cell::Cell::new(0_u32));
        let weak = Rc::downgrade(&subject);
        let tick = |s: &Rc<std::cell::Cell<u32>>| s.set(s.get() + 1);
        assert_eq!(poll_step(&weak, tick), glib::ControlFlow::Continue);
        assert_eq!(poll_step(&weak, tick), glib::ControlFlow::Continue);
        assert_eq!(subject.get(), 2);
        drop(subject);
        assert_eq!(
            poll_step(&weak, |_| panic!("a dead subject is not ticked")),
            glib::ControlFlow::Break
        );
    }
}
