//! The System page and the Queue page's host meters: the machine's memory and CPU as the scheduler sees them, the swap
//! brake, the apps using the most while it is short, and the queue-length advice (the Mac's `SystemSection` and
//! `HostMeters`). Go decides every word, tone and number it publishes (ADR 0014); the shell spells the numbers and lays them
//! out. The static words are the Mac's, from `systemPage` and `queueControls` in `native/tests/fixtures/ui-copy.json`, in
//! this platform's words (`words::platform`); the Linux tests compare what the widgets show with that file.

use crate::model::{Advice, Hog, List, Scheduler, Snapshot, Tone};
use crate::style;
use crate::words;
use adw::prelude::*;
use gtk::glib;
use std::cell::{Cell, RefCell};
use std::rc::Rc;

/// The Mac's words, as `ui-copy.json` has them (`{}` is where a number goes).
pub mod copy {
    pub const UNAVAILABLE: [&str; 3] = [
        "Resource monitoring unavailable",
        "The queue cannot be read right now.",
        "Update the queue controller to enable resource monitoring.",
    ];
    pub const RESOURCES: &str = "Resources";
    pub const MEMORY: &str = "Memory";
    pub const CPU: &str = "CPU";
    pub const MEMORY_LEGEND: &str = "Queue jobs {} · other apps {} · {} free of {}";
    pub const CPU_LEGEND: &str = "Queue jobs {} · other apps {} · {} cores";
    pub const SWAP_LINE: &str = "Swap {} used · disk {} free{}";
    pub const COLLECTING: &str = " · collecting rates";
    pub const HOST_UNAVAILABLE: &str = "Host measurements unavailable.";
    pub const SCHEDULER_NOW: &str = "Scheduler now";
    pub const SWAP_BRAKE: &str = "Swap brake";
    pub const OVER_HEADROOM_LINK: &str = "Lower the limit or the headroom in Scheduling";
    pub const HOGS_TITLE: &str = "Using the most";
    pub const HOGS_SUBTITLE: &str = "Listed while the Mac is short of memory or CPU";
    pub const HOGS_NONE: [&str; 2] = [
        "Nothing to point at",
        "The Mac has room, so no app is named.",
    ];
    pub const HOGS_UNNAMED: [&str; 2] = [
        "No single app stands out",
        "The Mac is short, but no one app is large enough to name.",
    ];
    pub const HOG_DETAIL: &str = "{} · {} · {}";
    pub const PROCESS: [&str; 2] = ["process", "processes"];
    pub const ADVICE_TITLE: &str = "Queue advice";
    pub const ADVICE_SUBTITLE: &str = "From the last 7 days at the current limit";
    pub const ADVICE_SIGNALS: &str =
        "{} finished jobs · at the limit {} of the time · {} waiting · {}";
    pub const KILL: &str = "kill";
    pub const ADVICE_OTHER_APPS: &str = "The pressure came from other apps, not the queue. The apps using the most are below while the Mac is short.";
    pub const ADVICE_ONLY: &str = "Advice only; nothing changes by itself.";
    pub const ADVICE_LINK: &str = "Change the limit in Scheduling";
    pub const ADVICE_READING: &str = "Reading the advice…";
    pub const ADVICE_NONE: &str = "No advice yet. Use Refresh to read it.";
    pub const HOST_FREE: &str = "{} free";
    pub const HOST_PRESSURE: &str = " · {}";
    pub const METERS_UNAVAILABLE: &str = "Resource monitoring unavailable. Update the queue controller to enable scheduling controls.";

    /// The queue controls above the lists (`queueControls`): the banners, the Drain menu, the error and the footer.
    pub mod controls {
        pub const RESUME: [&str; 4] = [
            "Resume",
            "Resuming…",
            "Resume queue",
            "Resume automatic starts for waiting jobs.",
        ];
        pub const UNDRAIN: [&str; 4] = [
            "Stop draining",
            "Remove drain",
            "Remove drain file",
            "Accept new jobs again now. A paused queue stays paused.",
        ];
        pub const LEGACY: &str = "The shared job slot has no valid owner record, so jobs cannot start. Inspect it before clearing anything.";
        pub const DRAIN: [&str; 5] = [
            "Drain",
            "Close intake for",
            "Restart the drain for",
            "Drain queue",
            "Hold new jobs back for a while, for example before an update or a restart. Queued and running jobs continue, and intake reopens on its own when the time is up.",
        ];
        pub const DRAIN_BANNER: [&str; 3] =
            ["Draining until {}. {}", "an unknown time", "tomorrow {}"];
        pub const ERROR: [&str; 3] = [
            "Queue unavailable",
            "Connection interrupted",
            "Showing the last received queue. Actions are disabled.",
        ];
        /// The notes button's help ("{detail} Opens System.") and its accessibility hint.
        pub const NOTES: [&str; 2] = ["{} Opens System.", "Opens System"];
        /// The page shown while the queue is read (the first) or cannot be (the second), and what to do about it.
        pub const UNREADABLE: [&str; 3] = [
            "Connecting to queue",
            "Cannot load the queue",
            "Use Refresh to reconnect to agent-heavy.",
        ];
        pub const FOOTER: [&str; 3] = ["Updating queue…", "Last change {}", "Connecting…"];
    }

    /// The chip a hog's category shows (the Mac's `HogRow.categoryName`).
    pub fn category(category: crate::model::HogCategory) -> &'static str {
        use crate::model::HogCategory::*;
        match category {
            Containers => "Containers",
            Simulators => "Simulators",
            Agents => "Agents",
            Browsers => "Browsers",
            Ides => "Editors",
            Queue => "Queue jobs",
            Other => "App",
        }
    }
}

/// What the advice read has said so far (the Mac's `QueueSettingsStore`: the advice, whether it is reading, its error).
pub struct AdviceView<'a> {
    /// Changes with each read, so an error that is still there after another read is told again.
    pub event: u64,
    pub advice: Option<&'a Advice>,
    pub reading: bool,
    pub error: Option<&'a str>,
}

pub(crate) fn label(classes: &[&str]) -> gtk::Label {
    gtk::Label::builder()
        .css_classes(classes.to_vec())
        .xalign(0.0)
        .wrap(true)
        // A word longer than the line (a command, a path, a token in a suggestion) is broken where it must be, not left to make
        // the page as wide as it is: a wrapping label's least width is its longest word's unless it may break inside one.
        .wrap_mode(gtk::pango::WrapMode::WordChar)
        .build()
}

/// A small secondary line (the Mac's caption in its secondary color).
pub(crate) fn caption() -> gtk::Label {
    label(&["caption", "numeric", &style::tone_class(Tone::Neutral)])
}

fn link(text: &str) -> gtk::Button {
    let button = gtk::Button::builder()
        .label(text)
        .css_classes(["link", "aq-link", "caption"])
        .halign(gtk::Align::Start)
        .build();
    // A link button's label hugs the left edge: no centered text inside a wider button.
    if let Some(child) = button.child().and_then(|c| c.downcast::<gtk::Label>().ok()) {
        child.set_xalign(0.0);
        child.set_wrap(true);
    }
    button
}

/// Whether this GTK takes the error-message relation as the list of accessibles gtk4-rs sends. From 4.16 it does. GTK 4.14
/// (libadwaita 1.5) types the relation as a single reference, so each list logs a GLib-GObject critical there and is kept by
/// no widget, and its AT-SPI backend reads the relation as a list anyway: it is left out on 4.14. The test harness counts
/// criticals, so a change of either side shows.
pub fn keeps_error_message() -> bool {
    gtk::minor_version() >= 16
}

/// Whether there is no real accessible context behind this widget: none at all, or GTK's fallback (`GtkTestATContext`). GTK uses the fallback whenever no
/// accessibility backend made a context, for example when there is no accessibility bus, and in the test harness. On every
/// GTK release from 4.14 up to at least 4.24.2 that context has no `announce` function, so `gtk_accessible_announce` on a
/// widget whose context is realized (a focused one) calls a null pointer and ends the app. Upstream gave `GtkATContext` a
/// default on main only (no gtk-4-* branch has it, 4.24.2 included): GTK commit 209d46ff, "a11y: Give GtkATContext a default announce"
/// (merge request !10839), verified on gitlab.gnome.org by the independent review.
/// shortcut: detects the fallback by its type name, drop it when the oldest GTK the packages allow has that default.
pub fn announce_is_skipped(on: &impl IsA<gtk::Widget>) -> bool {
    use gtk::glib::translate::{ToGlibPtr, from_glib_full};
    let accessible = on.as_ref().upcast_ref::<gtk::Accessible>();
    // SAFETY: `gtk_accessible_get_at_context` returns a new reference to the context, or NULL when GTK makes none (`GTK_A11Y=none`),
    // which `Option` takes; the wrapper `at_context()` would panic on NULL.
    let context: Option<gtk::ATContext> = unsafe {
        from_glib_full(gtk::ffi::gtk_accessible_get_at_context(
            accessible.to_glib_none().0,
        ))
    };
    context.is_none_or(|context| context.type_().name() == "GtkTestATContext")
}

/// Names a widget for a screen reader. `GtkButton`, `GtkToggleButton`, `GtkLinkButton`, `GtkDropDown` and the Adwaita rows are
/// labelled by their own label through a `labelled-by` relation, and that relation outranks the label property in the name a screen
/// reader gets (seen on GTK 4.14, Ubuntu 24.04): setting only the property left every row's button named "Cancel" where "Cancel
/// job 7" was meant. So the relation goes first; it is no-op on a widget that has none.
pub trait AccessibleName: IsA<gtk::Accessible> {
    fn accessible_name(&self, name: &str) {
        self.reset_relation(gtk::AccessibleRelation::LabelledBy);
        self.update_property(&[gtk::accessible::Property::Label(name)]);
    }
}

impl<T: IsA<gtk::Accessible>> AccessibleName for T {}

/// The one way this app asks a screen reader to say something. Where GTK has no accessibility backend there is no screen
/// reader to tell, so the call is left out (see `announce_is_skipped`); the visible text is shown either way.
pub(crate) fn announce(
    on: &impl IsA<gtk::Widget>,
    text: &str,
    priority: gtk::AccessibleAnnouncementPriority,
) {
    if !announce_is_skipped(on) {
        on.as_ref().announce(text, priority);
    }
}

/// A sentence in a tone with its icon and, optionally, a link under it that leads to where it can be acted on.
pub(crate) struct Notice {
    pub(crate) root: gtk::Box,
    pub(crate) text: gtk::Label,
    link: Option<gtk::Button>,
    /// What `report` last said, the control it marked invalid, and every sentence it announced (the tests read them: GTK
    /// offers no getter).
    about: RefCell<Option<glib::WeakRef<gtk::Widget>>>,
    announced: RefCell<Vec<String>>,
    /// The priority of the last announcement, for the tests.
    announced_priority: Cell<Option<gtk::AccessibleAnnouncementPriority>>,
    /// The event (a refusal, a failed read) last announced: a sentence is announced once per event, so two refusals in a row
    /// that read the same are both heard.
    announced_event: Cell<Option<u64>>,
    /// How urgently a screen reader says it: a failure at once, good news when it is free.
    priority: gtk::AccessibleAnnouncementPriority,
}

impl Notice {
    pub(crate) fn new(tone: Tone, link_text: Option<&str>) -> Self {
        Self::with_icon("dialog-warning-symbolic", tone, link_text)
    }

    pub(crate) fn with_icon(icon_name: &str, tone: Tone, link_text: Option<&str>) -> Self {
        let icon = gtk::Image::builder()
            .icon_name(icon_name)
            .valign(gtk::Align::Start)
            .css_classes([style::tone_class(tone).as_str()])
            .accessible_role(gtk::AccessibleRole::Presentation)
            .build();
        let text = label(&[&style::tone_class(tone)]);
        text.set_selectable(true);
        text.set_hexpand(true);
        let column = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .spacing(4)
            .hexpand(true)
            .build();
        column.append(&text);
        let link = link_text.map(link);
        if let Some(link) = &link {
            column.append(link);
        }
        let root = gtk::Box::builder().spacing(8).visible(false).build();
        root.append(&icon);
        root.append(&column);
        Self {
            root,
            text,
            link,
            about: RefCell::default(),
            announced: RefCell::default(),
            announced_priority: Cell::new(None),
            announced_event: Cell::new(None),
            priority: gtk::AccessibleAnnouncementPriority::High,
        }
    }

    /// Announces at this priority instead of the failure's.
    pub(crate) fn announcing(mut self, priority: gtk::AccessibleAnnouncementPriority) -> Self {
        self.priority = priority;
        self
    }

    pub(crate) fn show(&self, text: Option<&str>) {
        self.root.set_visible(text.is_some());
        if let Some(text) = text {
            self.text.set_label(text);
        }
    }

    /// Shows a refusal or a failure and tells assistive technology: a sentence of an `event` not yet announced is announced at once, and the
    /// control it is about (when it names one) is marked invalid with this sentence as its error message, so a screen reader
    /// hears why a value came back, where focus stays, and not only that a line appeared at the foot of the page. `None`
    /// clears all of it.
    pub(crate) fn report(&self, text: Option<&str>, about: Option<&gtk::Widget>, event: u64) {
        self.show(text);
        let marked = self.about.take().and_then(|weak| weak.upgrade());
        if let Some(old) = marked.filter(|old| text.is_none() || Some(old) != about) {
            old.remove_css_class("error");
            old.reset_state(gtk::AccessibleState::Invalid);
            if keeps_error_message() {
                old.reset_relation(gtk::AccessibleRelation::ErrorMessage);
            }
        }
        let (Some(text), Some(about)) = (text, about) else {
            if let (Some(text), None) = (text, about) {
                self.announce(self.root.upcast_ref(), event, text);
            }
            return;
        };
        about.add_css_class("error");
        about.update_state(&[gtk::accessible::State::Invalid(
            gtk::AccessibleInvalidState::True,
        )]);
        if keeps_error_message() {
            about.update_relation(&[gtk::accessible::Relation::ErrorMessage(&[self
                .text
                .upcast_ref::<gtk::Accessible>(
            )])]);
        }
        *self.about.borrow_mut() = Some(about.downgrade());
        self.announce(about, event, text);
    }

    /// GTK drops an announcement from a widget that is not on screen (its accessible has no connection), so one from a
    /// page that is not shown waits: the event stays unannounced, and the next update of the page, once it is shown, says it.
    fn announce(&self, on: &gtk::Widget, event: u64, text: &str) {
        if on.is_mapped() && self.announced_event.replace(Some(event)) != Some(event) {
            announce(on, text, self.priority);
            self.announced.borrow_mut().push(text.to_string());
            self.announced_priority.set(Some(self.priority));
        }
    }

    /// The sentences announced so far, for the tests.
    #[doc(hidden)]
    pub(crate) fn announced(&self) -> Vec<String> {
        self.announced.borrow().clone()
    }

    /// How urgently the last sentence was announced, for the tests.
    #[doc(hidden)]
    pub(crate) fn announced_priority(&self) -> Option<gtk::AccessibleAnnouncementPriority> {
        self.announced_priority.get()
    }
}

/// One resource as a bar: the queue's share, other apps' share and the free rest, with a mark where the headroom starts
/// (the Mac's `CapacityMeter`).
struct Meter {
    root: gtk::Box,
    state: gtk::Label,
    headroom: gtk::Label,
    legend: gtk::Label,
    all: gtk::ProgressBar,
    queue: gtk::ProgressBar,
    mark: gtk::ProgressBar,
    /// The three bars stacked, for the tests that look at what is drawn.
    overlay: gtk::Overlay,
    title: gtk::Label,
    /// The name and the value text last set on the progress bar (GTK has no getter for them), for the tests.
    spoken: RefCell<(String, String)>,
    name: &'static str,
}

impl Meter {
    fn new(name: &'static str) -> Self {
        let bar = |class: &str| {
            gtk::ProgressBar::builder()
                .css_classes([class])
                .valign(gtk::Align::Center)
                .build()
        };
        let (all, queue, mark) = (
            bar("aq-meter-all"),
            bar("aq-meter-queue"),
            bar("aq-meter-mark"),
        );
        // One of the three is the meter a screen reader finds, and it is a progress bar: GtkAccessibleRange is what gives an
        // accessible its value (GTK 4.10 and later), which a plain box with a meter role never did. The other two draw only.
        let overlay = gtk::Overlay::builder()
            .child(&all)
            .css_classes(["aq-meter"])
            .build();
        overlay.add_overlay(&queue);
        overlay.add_overlay(&mark);
        let title = gtk::Label::builder()
            .label(name)
            .css_classes(["heading"])
            .build();
        let state = gtk::Label::builder()
            .css_classes(["caption-heading"])
            .visible(false)
            .build();
        let headroom = gtk::Label::builder()
            .css_classes([
                "caption",
                "numeric",
                style::tone_class(Tone::Neutral).as_str(),
            ])
            .hexpand(true)
            .halign(gtk::Align::End)
            // The title, the pressure word and this add up to more than the 360 px window has; this is the one that gives.
            .wrap(true)
            .wrap_mode(gtk::pango::WrapMode::WordChar)
            .xalign(1.0)
            .justify(gtk::Justification::Right)
            .build();
        let header = gtk::Box::builder().spacing(8).build();
        header.append(&title);
        header.append(&state);
        header.append(&headroom);
        let legend = caption();
        let root = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .spacing(4)
            .build();
        // What the bar's name and value text say is what the words beside it say: they are not read twice.
        for widget in [
            title.upcast_ref::<gtk::Widget>(),
            state.upcast_ref(),
            headroom.upcast_ref(),
            legend.upcast_ref(),
            queue.upcast_ref(),
            mark.upcast_ref(),
        ] {
            widget.update_state(&[gtk::accessible::State::Hidden(true)]);
        }
        root.append(&header);
        root.append(&overlay);
        root.append(&legend);
        Self {
            root,
            state,
            headroom,
            legend,
            all,
            queue,
            mark,
            overlay,
            title,
            spoken: RefCell::default(),
            name,
        }
    }

    fn set(
        &self,
        queue: f64,
        other: f64,
        headroom: Option<(&str, f64)>,
        legend: &str,
        state: Option<(&str, Tone)>,
    ) {
        let clamp = |value: f64| value.clamp(0.0, 1.0);
        let queue = clamp(queue);
        let other = clamp(other).min(1.0 - queue);
        self.queue.set_fraction(queue);
        self.all.set_fraction(queue + other);
        self.mark.set_visible(headroom.is_some());
        self.headroom.set_visible(headroom.is_some());
        if let Some((text, share)) = headroom {
            self.mark.set_fraction(1.0 - clamp(share));
            self.headroom.set_label(text);
        }
        self.legend.set_label(legend);
        self.state.set_visible(state.is_some());
        if let Some((word, tone)) = state {
            self.state.set_label(word);
            style::set_tone(&self.state, tone);
        }
        let name: String = [
            Some(self.name),
            state.map(|(word, _)| word),
            Some(legend),
            headroom.map(|(text, _)| text),
        ]
        .into_iter()
        .flatten()
        .collect::<Vec<_>>()
        .join(". ");
        // The bar already reports its own fraction as its value; the words add the name and what the value means. After
        // `set_fraction` above: gtkprogressbar.c resets the value text whenever the fraction changes.
        self.all.update_property(&[
            gtk::accessible::Property::Label(&name),
            gtk::accessible::Property::ValueText(legend),
        ]);
        *self.spoken.borrow_mut() = (name, legend.to_string());
    }
}

/// A status page keeps its whole height. Its own scroller reports a least height of about 54 px (libadwaita 1.5), and a page that
/// is taller than the window gives each child its least: the empty list under "Using the most", on any machine that has room, was
/// squeezed to the top half of its icon, with its words gone. Without scrolling of its own its least height is its natural one.
fn whole(page: &adw::StatusPage) {
    fn walk(widget: &gtk::Widget) {
        if let Some(scroller) = widget.downcast_ref::<gtk::ScrolledWindow>() {
            scroller.set_policy(gtk::PolicyType::Never, gtk::PolicyType::Never);
        }
        let mut child = widget.first_child();
        while let Some(c) = child {
            walk(&c);
            child = c.next_sibling();
        }
    }
    walk(page.upcast_ref());
}

/// An app or category using much of the machine, with what to do about it (the Mac's `HogRow`). Rows open nothing.
fn hog_row(hog: &Hog) -> (gtk::ListBoxRow, String) {
    let name = gtk::Label::builder()
        .label(&hog.name)
        .css_classes(["heading"])
        .xalign(0.0)
        .wrap(true)
        .hexpand(true)
        .build();
    let chip = gtk::Label::builder()
        .label(copy::category(hog.category))
        .css_classes(["caption", "aq-tag"])
        .valign(gtk::Align::Center)
        .build();
    let numbers = words::fill(
        copy::HOG_DETAIL,
        &[
            words::gibibytes(hog.memory_bytes),
            words::cores(hog.cpu_cores),
            words::plural(hog.processes, copy::PROCESS[0], copy::PROCESS[1]),
        ],
    );
    let detail = gtk::Label::builder()
        .label(&numbers)
        .css_classes([
            "caption",
            "numeric",
            style::tone_class(Tone::Neutral).as_str(),
        ])
        .valign(gtk::Align::Center)
        // The name, the kind and these numbers add up to more than a 360 px window has: the numbers are what wrap.
        .wrap(true)
        .wrap_mode(gtk::pango::WrapMode::WordChar)
        .xalign(1.0)
        .justify(gtk::Justification::Right)
        .build();
    let top = gtk::Box::builder().spacing(8).build();
    top.append(&name);
    top.append(&chip);
    top.append(&detail);
    let column = gtk::Box::builder()
        .orientation(gtk::Orientation::Vertical)
        .spacing(4)
        .margin_top(8)
        .margin_bottom(8)
        .margin_start(12)
        .margin_end(12)
        .build();
    column.append(&top);
    let mut spoken = vec![
        hog.name.clone(),
        copy::category(hog.category).to_string(),
        numbers,
    ];
    if let Some(suggestion) = hog.suggestion.as_deref().filter(|text| !text.is_empty()) {
        let line = label(&["caption", &style::tone_class(Tone::Neutral)]);
        line.set_label(suggestion);
        line.set_selectable(true);
        column.append(&line);
        spoken.push(suggestion.to_string());
    }
    let row = gtk::ListBoxRow::builder()
        .child(&column)
        .activatable(false)
        .selectable(false)
        .build();
    let spoken = spoken.join(", ");
    row.accessible_name(&spoken);
    (row, spoken)
}

/// The System page.
pub struct System {
    pub page: adw::PreferencesPage,
    unavailable: adw::PreferencesGroup,
    unavailable_page: adw::StatusPage,
    resources: adw::PreferencesGroup,
    memory: Meter,
    cpu: Meter,
    swap_line: gtk::Label,
    host_missing: gtk::Label,
    brake: adw::ActionRow,
    brake_list: gtk::ListBox,
    now_list: gtk::ListBox,
    brake_word: gtk::Label,
    now: adw::ActionRow,
    notice_group: adw::PreferencesGroup,
    over_headroom: Notice,
    hogs_group: adw::PreferencesGroup,
    hog_list: gtk::ListBox,
    hog_empty: adw::StatusPage,
    hogs_shown: RefCell<String>,
    /// What a screen reader says for each hog row, in order.
    hog_spoken: RefCell<Vec<String>>,
    advice_group: adw::PreferencesGroup,
    advice_head: gtk::Box,
    advice_word: gtk::Label,
    advice_reason: gtk::Label,
    advice_signals: gtk::Label,
    advice_other: gtk::Label,
    advice_foot: gtk::Box,
    advice_missing: gtk::Label,
    error_group: adw::PreferencesGroup,
    error: Notice,
    /// Whether the last reading had a scheduler: the groups follow it.
    has_scheduler: Cell<bool>,
}

impl System {
    pub fn new(open_scheduling: Rc<dyn Fn()>) -> Rc<Self> {
        let page = adw::PreferencesPage::new();
        // The page's own line under its title, as the Mac's page header has it.
        page.set_description(crate::pages::Page::System.subtitle());
        let group = |title: &str, description: &str| {
            let group = adw::PreferencesGroup::builder().title(title).build();
            if !description.is_empty() {
                group.set_description(Some(&words::platform(description)));
            }
            group
        };
        let status = |icon: &str, title: &str, message: &str| {
            let page = adw::StatusPage::builder()
                .icon_name(icon)
                .title(title)
                .description(words::platform(message))
                .css_classes(["compact"])
                .build();
            whole(&page);
            page
        };

        let unavailable_page = status(
            "computer-symbolic",
            copy::UNAVAILABLE[0],
            copy::UNAVAILABLE[2],
        );
        let unavailable = group("", "");
        unavailable.add(&unavailable_page);
        unavailable.set_visible(false);

        let resources = group(copy::RESOURCES, "");
        let (memory, cpu) = (Meter::new(copy::MEMORY), Meter::new(copy::CPU));
        let swap_line = caption();
        let host_missing = label(&["callout", &style::tone_class(Tone::Neutral)]);
        host_missing.set_label(copy::HOST_UNAVAILABLE);
        host_missing.set_visible(false);
        let brake = adw::ActionRow::builder()
            .title(copy::SWAP_BRAKE)
            .activatable(false)
            .visible(false)
            .build();
        brake.set_subtitle_selectable(true);
        let brake_word = gtk::Label::builder()
            .css_classes(["caption-heading"])
            .valign(gtk::Align::Center)
            // Beside the row's title and reason in a 360 px window: wraps before it pushes the row past the edge.
            .wrap(true)
            .wrap_mode(gtk::pango::WrapMode::WordChar)
            .xalign(1.0)
            .justify(gtk::Justification::Right)
            .build();
        brake.add_suffix(&brake_word);
        let now = adw::ActionRow::builder()
            .title(copy::SCHEDULER_NOW)
            .activatable(false)
            .visible(false)
            .build();
        now.add_css_class(&style::tone_class(Tone::Caution));
        let list = || {
            gtk::ListBox::builder()
                .selection_mode(gtk::SelectionMode::None)
                .css_classes(["boxed-list"])
                .visible(false)
                .build()
        };
        let (brake_list, now_list) = (list(), list());
        brake_list.append(&brake);
        now_list.append(&now);
        let body = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .spacing(14)
            .build();
        // The Mac's order: the meters, the swap brake, the swap line, and the scheduler's word on this moment.
        for widget in [
            memory.root.upcast_ref::<gtk::Widget>(),
            cpu.root.upcast_ref(),
            brake_list.upcast_ref(),
            swap_line.upcast_ref(),
            host_missing.upcast_ref(),
            now_list.upcast_ref(),
        ] {
            body.append(widget);
        }
        resources.add(&body);

        let notice_group = group("", "");
        let over_headroom = Notice::new(Tone::Caution, Some(copy::OVER_HEADROOM_LINK));
        notice_group.add(&over_headroom.root);
        if let Some(link) = &over_headroom.link {
            let open = open_scheduling.clone();
            link.connect_clicked(move |_| open());
        }

        let hogs_group = group(copy::HOGS_TITLE, copy::HOGS_SUBTITLE);
        let hog_list = gtk::ListBox::builder()
            .selection_mode(gtk::SelectionMode::None)
            .css_classes(["boxed-list"])
            .visible(false)
            .build();
        let hog_empty = status("object-select-symbolic", "", "");
        hogs_group.add(&hog_list);
        hogs_group.add(&hog_empty);

        let advice_group = group(copy::ADVICE_TITLE, copy::ADVICE_SUBTITLE);
        let advice_word = label(&["heading"]);
        let advice_reason = label(&["body"]);
        advice_reason.set_hexpand(true);
        let advice_head = gtk::Box::builder().spacing(8).build();
        advice_head.append(&advice_word);
        advice_head.append(&advice_reason);
        let advice_signals = caption();
        let advice_other = caption();
        advice_other.set_label(&words::platform(copy::ADVICE_OTHER_APPS));
        let only = caption();
        only.set_label(copy::ADVICE_ONLY);
        let advice_link = link(copy::ADVICE_LINK);
        let open = open_scheduling.clone();
        advice_link.connect_clicked(move |_| open());
        let advice_foot = gtk::Box::builder().spacing(4).build();
        advice_foot.append(&only);
        advice_foot.append(&advice_link);
        let advice_missing = label(&["callout", &style::tone_class(Tone::Neutral)]);
        let advice_body = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .spacing(8)
            .build();
        for widget in [
            advice_head.upcast_ref::<gtk::Widget>(),
            advice_signals.upcast_ref(),
            advice_other.upcast_ref(),
            advice_foot.upcast_ref(),
            advice_missing.upcast_ref(),
        ] {
            advice_body.append(widget);
        }
        advice_group.add(&advice_body);

        let error_group = group("", "");
        let error = Notice::new(Tone::Caution, None);
        error_group.add(&error.root);

        for group in [
            &unavailable,
            &resources,
            &notice_group,
            &hogs_group,
            &advice_group,
            &error_group,
        ] {
            page.add(group);
        }
        Rc::new(Self {
            page,
            unavailable,
            unavailable_page,
            resources,
            memory,
            cpu,
            swap_line,
            host_missing,
            brake,
            brake_list,
            now_list,
            brake_word,
            now,
            notice_group,
            over_headroom,
            hogs_group,
            hog_list,
            hog_empty,
            hogs_shown: RefCell::default(),
            hog_spoken: RefCell::default(),
            advice_group,
            advice_head,
            advice_word,
            advice_reason,
            advice_signals,
            advice_other,
            advice_foot,
            advice_missing,
            error_group,
            error,
            has_scheduler: Cell::new(false),
        })
    }

    /// Shows one reading and the advice read so far, in place: only the hog list is rebuilt, and only when it changed.
    pub fn update(&self, snapshot: Option<&Snapshot>, advice: &AdviceView) {
        let scheduler = snapshot.and_then(|snapshot| snapshot.scheduler.as_ref());
        self.has_scheduler.set(scheduler.is_some());
        let mac = |text: &str| words::platform(text);
        match scheduler {
            Some(scheduler) => {
                if let Some(snapshot) = snapshot {
                    self.resources_update(snapshot, scheduler);
                }
                self.hogs_update(scheduler.hogs.as_deref());
                self.advice_update(advice);
            }
            None => {
                // The Mac's empty state: the queue cannot be read, or its controller is too old.
                let message = if snapshot.is_none() {
                    copy::UNAVAILABLE[1]
                } else {
                    copy::UNAVAILABLE[2]
                };
                self.unavailable_page.set_title(copy::UNAVAILABLE[0]);
                self.unavailable_page.set_description(Some(&mac(message)));
            }
        }
        self.unavailable.set_visible(scheduler.is_none());
        // The notice group follows Go's text, which `over_headroom_update` has just applied.
        for group in [&self.resources, &self.hogs_group, &self.advice_group] {
            group.set_visible(scheduler.is_some());
        }
        if scheduler.is_none() {
            self.notice_group.set_visible(false);
        }
        // The group is shown before the sentence is announced from it: a hidden group is not on screen for GTK.
        self.error_group.set_visible(advice.error.is_some());
        self.error.report(advice.error, None, advice.event);
    }

    fn resources_update(&self, snapshot: &Snapshot, scheduler: &Scheduler) {
        // Go's words are text: a group's description and a row's subtitle parse markup, so a `<` or `&` is escaped.
        self.resources
            .set_description(Some(&crate::agents::escape(&scheduler.summary)));
        let Some(host) = scheduler.host.as_ref() else {
            for widget in [
                self.memory.root.upcast_ref::<gtk::Widget>(),
                self.cpu.root.upcast_ref(),
                self.swap_line.upcast_ref(),
            ] {
                widget.set_visible(false);
            }
            self.host_missing.set_visible(true);
            // The swap brake is part of the host's measurements, as on the Mac; the scheduler's word is not.
            self.brake_list.set_visible(false);
            self.now_update(scheduler);
            self.over_headroom_update(scheduler);
            return;
        };
        for widget in [
            self.memory.root.upcast_ref::<gtk::Widget>(),
            self.cpu.root.upcast_ref(),
            self.swap_line.upcast_ref(),
        ] {
            widget.set_visible(true);
        }
        self.host_missing.set_visible(false);
        let observed: Vec<_> = snapshot
            .jobs
            .iter()
            .filter(|job| job.list == List::Running)
            .filter_map(|job| job.resources.as_ref()?.observed.as_ref())
            .collect();
        let total = host.total_memory_bytes.max(1.0);
        let queue_memory: f64 = observed.iter().map(|o| o.memory_bytes).sum();
        let used = host.total_memory_bytes - host.available_memory_bytes;
        let other_memory = (used - queue_memory).max(0.0);
        let pressure = scheduler
            .pressure
            .as_ref()
            .map(|p| (p.word.as_str(), p.tone));
        let headroom = scheduler.headroom.as_ref();
        self.memory.set(
            queue_memory / total,
            other_memory / total,
            headroom.map(|h| (h.memory_label.as_str(), h.memory_share)),
            &words::fill(
                copy::MEMORY_LEGEND,
                &[
                    words::gibibytes(queue_memory),
                    words::gibibytes(other_memory),
                    words::gibibytes(host.available_memory_bytes),
                    words::gibibytes(host.total_memory_bytes),
                ],
            ),
            pressure,
        );
        let cores = host.cpu_cores.max(1.0);
        let queue_cpu: f64 = observed.iter().map(|o| o.cpu_cores).sum();
        let other_cpu = (host.cpu_busy_cores - queue_cpu).max(0.0);
        self.cpu.set(
            queue_cpu / cores,
            other_cpu / cores,
            headroom.map(|h| (h.cpu_label.as_str(), h.cpu_share)),
            &words::fill(
                copy::CPU_LEGEND,
                &[
                    words::cores(queue_cpu),
                    words::cores(other_cpu),
                    format!("{}", host.cpu_cores as i64),
                ],
            ),
            None,
        );
        self.swap_line.set_label(&words::fill(
            copy::SWAP_LINE,
            &[
                words::gibibytes(host.swap_used_bytes),
                words::gibibytes(host.disk_free_bytes),
                if host.complete == Some(false) {
                    copy::COLLECTING.to_string()
                } else {
                    String::new()
                },
            ],
        ));
        self.brake_update(scheduler);
        self.now_update(scheduler);
        self.over_headroom_update(scheduler);
    }

    fn brake_update(&self, scheduler: &Scheduler) {
        let state = scheduler
            .brake_state
            .as_ref()
            .filter(|s| !s.word.is_empty());
        self.brake_list.set_visible(state.is_some());
        self.brake.set_visible(state.is_some());
        if let Some(state) = state {
            self.brake
                .set_subtitle(&crate::agents::escape(&state.detail));
            self.brake_word.set_label(&state.word);
            style::set_tone(&self.brake_word, state.tone);
        }
    }

    /// Only while the controller is unavailable or still collecting: otherwise the brake and the notice say it. Labelled, so the
    /// controller's word on this moment is not read as the 7-day advice.
    fn now_update(&self, scheduler: &Scheduler) {
        let reason = (!scheduler.available && !scheduler.reason.is_empty())
            .then_some(scheduler.reason.as_str());
        self.now_list.set_visible(reason.is_some());
        self.now.set_visible(reason.is_some());
        if let Some(reason) = reason {
            self.now.set_subtitle(&crate::agents::escape(reason));
        }
    }

    fn over_headroom_update(&self, scheduler: &Scheduler) {
        let text = scheduler.over_headroom_text.as_deref().map(|template| {
            words::over_headroom_notice(template, scheduler.over_headroom_values.as_ref())
        });
        self.over_headroom.show(text.as_deref());
        self.notice_group.set_visible(text.is_some());
    }

    fn hogs_update(&self, hogs: Option<&[Hog]>) {
        let key = format!("{hogs:?}");
        if *self.hogs_shown.borrow() == key {
            return;
        }
        *self.hogs_shown.borrow_mut() = key;
        while let Some(row) = self.hog_list.first_child() {
            self.hog_list.remove(&row);
        }
        let named = hogs.is_some_and(|hogs| !hogs.is_empty());
        self.hog_list.set_visible(named);
        self.hog_empty.set_visible(!named);
        let mut spoken = Vec::new();
        for hog in hogs.unwrap_or_default() {
            let (row, name) = hog_row(hog);
            self.hog_list.append(&row);
            spoken.push(name);
        }
        *self.hog_spoken.borrow_mut() = spoken;
        if !named {
            // Nothing is published while the machine has room; an empty list means it is short and no app is large enough.
            let (title, message) = if hogs.is_none() {
                (copy::HOGS_NONE[0], copy::HOGS_NONE[1])
            } else {
                (copy::HOGS_UNNAMED[0], copy::HOGS_UNNAMED[1])
            };
            self.hog_empty.set_title(title);
            self.hog_empty
                .set_description(Some(&words::platform(message)));
        }
    }

    /// The empty list's status page, for the tests that look at its height.
    #[doc(hidden)]
    pub fn hogs_empty_page(&self) -> gtk::Widget {
        self.hog_empty.clone().upcast()
    }

    fn advice_update(&self, view: &AdviceView) {
        let Some(advice) = view.advice else {
            for widget in [
                self.advice_head.upcast_ref::<gtk::Widget>(),
                self.advice_signals.upcast_ref(),
                self.advice_other.upcast_ref(),
                self.advice_foot.upcast_ref(),
            ] {
                widget.set_visible(false);
            }
            self.advice_missing.set_visible(true);
            self.advice_missing.set_label(if view.reading {
                copy::ADVICE_READING
            } else {
                copy::ADVICE_NONE
            });
            return;
        };
        self.advice_missing.set_visible(false);
        self.advice_head.set_visible(true);
        self.advice_signals.set_visible(true);
        self.advice_foot.set_visible(true);
        self.advice_word.set_label(&advice.word);
        style::set_tone(&self.advice_word, advice.tone);
        self.advice_reason.set_label(&advice.reason);
        let signals = &advice.signals;
        self.advice_signals.set_label(&words::fill(
            copy::ADVICE_SIGNALS,
            &[
                signals.finished_jobs.to_string(),
                words::percent(signals.full_share),
                words::duration(signals.wait_seconds),
                words::plural(signals.kills, copy::KILL, &format!("{}s", copy::KILL)),
            ],
        ));
        self.advice_other.set_visible(advice.other_apps_pressure);
    }

    /// The sentences announced to assistive technology so far, for the tests.
    #[doc(hidden)]
    pub fn announced(&self) -> Vec<String> {
        self.error.announced()
    }

    /// The labels the page shows, in order, for the tests: hidden ones are left out.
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

    /// Every label of the page, shown or not, for the failure message of a test that expects words on it.
    #[doc(hidden)]
    pub fn all_text(&self) -> String {
        fn visit(widget: &gtk::Widget, depth: usize, out: &mut String) {
            let label = widget
                .downcast_ref::<gtk::Label>()
                .map(|l| l.label().to_string())
                .unwrap_or_default();
            out.push_str(&format!(
                "{}{} visible={} {label:?}\n",
                "  ".repeat(depth),
                widget.type_().name(),
                widget.is_visible()
            ));
            let mut child = widget.first_child();
            while let Some(c) = child {
                visit(&c, depth + 1, out);
                child = c.next_sibling();
            }
        }
        let mut out = String::new();
        visit(self.page.upcast_ref(), 0, &mut out);
        out
    }

    /// The memory and CPU bars as drawn (the stacked bars), for the tests that look at pixels.
    #[doc(hidden)]
    pub fn meter_bars(&self) -> [gtk::Widget; 2] {
        [&self.memory, &self.cpu].map(|meter| meter.overlay.clone().upcast())
    }

    /// The accessible names set on the page's meters (the memory's, then the CPU's), as the code set them.
    #[doc(hidden)]
    pub fn meter_names(&self) -> Vec<String> {
        [&self.memory, &self.cpu]
            .iter()
            .map(|meter| meter.spoken.borrow().0.clone())
            .collect()
    }

    /// The value text set on each meter's progress bar.
    #[doc(hidden)]
    pub fn meter_value_texts(&self) -> Vec<String> {
        [&self.memory, &self.cpu]
            .iter()
            .map(|meter| meter.spoken.borrow().1.clone())
            .collect()
    }

    /// The progress bars a screen reader finds as the meters, and the widgets hidden from it because the bar's name and value say
    /// what they say.
    #[doc(hidden)]
    pub fn meter_accessibles(&self) -> (Vec<gtk::ProgressBar>, Vec<gtk::Widget>) {
        let bars = [&self.memory, &self.cpu]
            .map(|meter| meter.all.clone())
            .to_vec();
        let hidden = [&self.memory, &self.cpu]
            .iter()
            .flat_map(|meter| {
                [
                    meter.title.clone().upcast::<gtk::Widget>(),
                    meter.state.clone().upcast(),
                    meter.headroom.clone().upcast(),
                    meter.legend.clone().upcast(),
                    meter.queue.clone().upcast(),
                    meter.mark.clone().upcast(),
                ]
            })
            .collect();
        (bars, hidden)
    }

    /// What the meters draw: (queue, queue and other apps, the headroom mark) fractions of each.
    #[doc(hidden)]
    pub fn meter_fractions(&self) -> [(f64, f64, Option<f64>); 2] {
        [&self.memory, &self.cpu].map(|meter| {
            (
                meter.queue.fraction(),
                meter.all.fraction(),
                meter.mark.is_visible().then(|| meter.mark.fraction()),
            )
        })
    }

    /// The hog rows' accessible names, in order.
    #[doc(hidden)]
    pub fn hog_names(&self) -> Vec<String> {
        self.hog_spoken.borrow().clone()
    }

    #[doc(hidden)]
    pub fn groups_shown(&self) -> Vec<(&'static str, bool)> {
        vec![
            ("unavailable", self.unavailable.is_visible()),
            ("resources", self.resources.is_visible()),
            ("notice", self.notice_group.is_visible()),
            ("hogs", self.hogs_group.is_visible()),
            ("advice", self.advice_group.is_visible()),
            ("error", self.error_group.is_visible()),
        ]
    }

    /// The link buttons by their words, so a test can click them.
    #[doc(hidden)]
    pub fn link(&self, text: &str) -> Option<gtk::Button> {
        fn find(widget: &gtk::Widget, text: &str) -> Option<gtk::Button> {
            if let Some(button) = widget.downcast_ref::<gtk::Button>()
                && button.label().as_deref() == Some(text)
            {
                return Some(button.clone());
            }
            let mut child = widget.first_child();
            while let Some(c) = child {
                if let Some(found) = find(&c, text) {
                    return Some(found);
                }
                child = c.next_sibling();
            }
            None
        }
        find(self.page.upcast_ref(), text)
    }
}

/// The Queue page's meters: memory and CPU as thin bars with the pressure as the memory's color, and the app using the most
/// while the machine is short (the Mac's `HostMeters`).
pub struct HostMeters {
    pub root: gtk::Box,
    flow: gtk::FlowBox,
    memory_bar: gtk::ProgressBar,
    free: gtk::Label,
    pressure: gtk::Label,
    cpu_load: gtk::Label,
    cpu_bar: gtk::ProgressBar,
    top: gtk::Label,
    unavailable: gtk::Label,
    spoken: RefCell<String>,
}

impl HostMeters {
    pub fn new() -> Self {
        let secondary = style::tone_class(Tone::Neutral);
        let small = |extra: &[&str]| {
            let mut classes = vec!["caption", "numeric", secondary.as_str()];
            classes.extend_from_slice(extra);
            gtk::Label::builder().css_classes(classes).build()
        };
        let bar = || {
            gtk::ProgressBar::builder()
                .valign(gtk::Align::Center)
                .hexpand(true)
                .width_request(40)
                .accessible_role(gtk::AccessibleRole::Presentation)
                .build()
        };
        let (memory_bar, cpu_bar) = (bar(), bar());
        let pair = |title: &str, bar: &gtk::ProgressBar, tail: &[&gtk::Label], class: &str| {
            let cell = gtk::Box::builder().spacing(8).css_classes([class]).build();
            let name = small(&[]);
            name.set_label(title);
            cell.append(&name);
            cell.append(bar);
            for label in tail {
                cell.append(*label);
            }
            cell
        };
        let (free, pressure, cpu_load) = (small(&[]), small(&["caption-heading"]), small(&[]));
        pressure.set_visible(false);
        let tail = gtk::Box::builder().build();
        tail.append(&free);
        tail.append(&pressure);
        let memory_bar_box = pair(crate::system::copy::MEMORY, &memory_bar, &[], "aq-bar");
        memory_bar_box.append(&tail);
        let cpu_box = pair(
            crate::system::copy::CPU,
            &cpu_bar,
            &[&cpu_load],
            "aq-bar-accent",
        );
        cpu_box.add_css_class("aq-bar");
        let flow = gtk::FlowBox::builder()
            .selection_mode(gtk::SelectionMode::None)
            .min_children_per_line(1)
            .max_children_per_line(2)
            .column_spacing(24)
            .row_spacing(4)
            .homogeneous(false)
            .build();
        flow.append(&memory_bar_box);
        flow.append(&cpu_box);
        // The wrappers a flow box makes are no tab stops: there is nothing in them to act on.
        for at in 0..2 {
            if let Some(child) = flow.child_at_index(at) {
                child.set_focusable(false);
            }
        }
        let top = small(&[]);
        top.set_halign(gtk::Align::Start);
        top.set_visible(false);
        let unavailable = small(&[]);
        unavailable.set_label(copy::METERS_UNAVAILABLE);
        unavailable.set_wrap(true);
        unavailable.set_xalign(0.0);
        unavailable.set_visible(false);
        let root = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .spacing(4)
            .accessible_role(gtk::AccessibleRole::Group)
            .visible(false)
            .build();
        // The root says it all in one name; the bars and words under it are not read again.
        flow.update_state(&[gtk::accessible::State::Hidden(true)]);
        top.update_state(&[gtk::accessible::State::Hidden(true)]);
        root.append(&flow);
        root.append(&top);
        root.append(&unavailable);
        Self {
            root,
            flow,
            memory_bar,
            free,
            pressure,
            cpu_load,
            cpu_bar,
            top,
            unavailable,
            spoken: RefCell::default(),
        }
    }

    /// Shows one reading; with no snapshot at all it shows nothing, and with one that has no scheduler it says so.
    pub fn update(&self, snapshot: Option<&Snapshot>) {
        let scheduler = snapshot.and_then(|snapshot| snapshot.scheduler.as_ref());
        self.unavailable
            .set_visible(snapshot.is_some() && scheduler.is_none());
        let host = scheduler.and_then(|scheduler| scheduler.host.as_ref());
        self.flow.set_visible(host.is_some());
        self.root
            .set_visible(snapshot.is_some() && (host.is_some() || scheduler.is_none()));
        let (Some(scheduler), Some(host)) = (scheduler, host) else {
            self.top.set_visible(false);
            return;
        };
        let pressure = scheduler.pressure.as_ref();
        let tone = pressure.map_or(Tone::Neutral, |p| p.tone);
        self.memory_bar
            .set_fraction(1.0 - host.available_memory_bytes / host.total_memory_bytes.max(1.0));
        // The bar takes its colour from its own node: a tone on its cell is not inherited by the progress node.
        style::set_tone(&self.memory_bar, tone);
        self.free.set_label(&words::fill(
            copy::HOST_FREE,
            &[words::gibibytes(host.available_memory_bytes)],
        ));
        let shown = pressure.filter(|p| p.tone != Tone::Positive);
        self.pressure.set_visible(shown.is_some());
        if let Some(p) = shown {
            self.pressure
                .set_label(&words::fill(copy::HOST_PRESSURE, &[p.word.to_lowercase()]));
            style::set_tone(&self.pressure, p.tone);
        }
        self.cpu_bar
            .set_fraction(host.cpu_busy_cores / host.cpu_cores.max(1.0));
        self.cpu_load
            .set_label(&words::cpu_load(host.cpu_busy_cores, host.cpu_cores as i64));
        let first = scheduler.hogs.as_deref().and_then(<[Hog]>::first);
        self.top.set_visible(first.is_some());
        if let Some(hog) = first {
            self.top.set_label(&words::top_app(hog));
        }
        let spoken: Vec<String> = [
            Some(words::host_summary(host, pressure.map(|p| p.word.as_str()))),
            first.map(words::top_app),
            Some(scheduler.reason.clone()),
        ]
        .into_iter()
        .flatten()
        .filter(|part| !part.is_empty())
        .collect();
        let spoken = spoken.join(". ");
        self.root.accessible_name(&spoken);
        *self.spoken.borrow_mut() = spoken;
    }

    #[doc(hidden)]
    pub fn shown_text(&self) -> Vec<String> {
        let mut out = Vec::new();
        fn visit(widget: &gtk::Widget, out: &mut Vec<String>) {
            if !widget.is_visible() {
                return;
            }
            if let Some(label) = widget.downcast_ref::<gtk::Label>() {
                out.push(label.label().to_string());
            }
            let mut child = widget.first_child();
            while let Some(c) = child {
                visit(&c, out);
                child = c.next_sibling();
            }
        }
        visit(self.root.upcast_ref(), &mut out);
        out
    }

    /// What a screen reader says for the meters.
    #[doc(hidden)]
    pub fn spoken(&self) -> String {
        self.spoken.borrow().clone()
    }

    /// The memory bar's fraction, and the CPU's.
    #[doc(hidden)]
    pub fn fractions(&self) -> (f64, f64) {
        (self.memory_bar.fraction(), self.cpu_bar.fraction())
    }
}

impl Default for HostMeters {
    fn default() -> Self {
        Self::new()
    }
}
