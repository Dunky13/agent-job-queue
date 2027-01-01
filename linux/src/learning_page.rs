//! The Learning page: the learned workload groups, filtered and searched, and a group's estimate, runs, parameters,
//! workloads and history in the window's inspector (the Mac's `LearningSection`, `LearningInspector` and `LearningDetailView`).
//! Go decides and words everything it can (`learning.rs`); this file lays it out and keeps the state of what is on screen.
//! The list sits beside the group, which overlays it when the window is narrow (spec section 2, Inspector).
//!
//! Reads overlap on purpose: the controls stay usable while one is on its way, so keyboard focus is never taken from the person.
//! Every request is built from what was last *asked*, not what was last answered; one read of the list and one of a group
//! run at a time, the newest request of each waits for it, and an answer that is not for the newest request is dropped. A
//! search or a page step among a group's workloads asked while another read runs is not sent, as on the Mac.

use crate::client::ClientError;
use crate::learning::{self, Backend, Catalog, Detail, Filter, PAGE_SIZE, Profile, copy};
use crate::model::Tone;
use crate::style;
use crate::system::AccessibleName;
use crate::system::{Notice, announce, caption, label};
use crate::words;
use adw::prelude::*;
use gtk::{gio, glib};
use std::cell::{Cell, RefCell};
use std::collections::HashMap;
use std::rc::Rc;

mod changes;
pub use changes::ChangeControls;

/// What a read that ended in a panic says.
const READER_STOPPED: &str = "The reader stopped unexpectedly.";

type Answer<T> = Result<Result<T, ClientError>, Box<dyn std::any::Any + Send>>;

/// One read of the list: the page, the search and the filters it is for, and whether an open group stays open.
#[derive(Clone)]
struct Listing {
    offset: i64,
    query: String,
    filter: Filter,
    keep_selection: bool,
    /// Set when the read only shows what a change did (whether it was applied): no group opens or closes for it, and what the
    /// change said stays.
    after: Option<bool>,
    /// The group selections made so far: a group opened while the read ran stays open.
    generation: u64,
}

#[derive(Default)]
struct State {
    catalog: Option<Catalog>,
    /// What the list on screen answers: the filters and the search.
    filter: Filter,
    submitted: String,
    /// The newest request, answered or not. Every new request starts from it, so one made while another is on its way
    /// keeps what the person chose before it.
    asked: Option<Listing>,
    /// The request waiting for the read that is on its way; only the newest is kept.
    queued: Option<Listing>,
    loading: bool,
    /// What the last read of the list or of a group said, apart: an answer touches only its own.
    list_error: Option<String>,
    list_events: u64,
    detail: Option<Detail>,
    selected: Option<String>,
    /// The group was opened by the page, not chosen: a narrow window gives the list back.
    automatic: bool,
    detail_loading: bool,
    /// A process is reading a group; the newest selection waits for it.
    group_reading: bool,
    group_error: Option<String>,
    group_events: u64,
    members_loading: bool,
    member_error: Option<String>,
    member_events: u64,
    /// Each selection and each read of workloads takes the next number, so an answer for an earlier one is dropped.
    select_generation: u64,
    member_generation: u64,
    /// What a merge will take, a change on its way, what the last one said (a refusal stays until the person acts or a later
    /// change is applied; a read never clears it), and the group a workload was split out of.
    merge: crate::learning_change::Selection,
    mutating: bool,
    change_error: Option<String>,
    change_events: u64,
    ok: Option<String>,
    ok_events: u64,
    ungrouped_from: Option<(String, String)>,
}

pub struct LearningPage {
    pub widget: adw::OverlaySplitView,
    /// The list's page, which takes no focus while the group covers it.
    content: gtk::Box,
    search: gtk::SearchEntry,
    significant: gtk::ToggleButton,
    drops: [gtk::DropDown; 3],
    /// A change the page makes itself to a control is not the person's.
    syncing: Cell<bool>,
    error: Notice,
    list: gtk::ListBox,
    rows: RefCell<Vec<(String, gtk::ListBoxRow)>>,
    /// What each row was last drawn from, so a row is drawn again only when its group changed, and each row's add button.
    shown: RefCell<HashMap<String, Profile>>,
    toggles: RefCell<Vec<(String, gtk::ToggleButton)>>,
    changes: changes::Changes,
    empty: adw::StatusPage,
    spinner: gtk::Spinner,
    previous: gtk::Button,
    next: gtk::Button,
    page_label: gtk::Label,
    // The group beside the list.
    title: gtk::Label,
    close: gtk::Button,
    group_notice: Notice,
    summary: gtk::Label,
    confidence: gtk::Label,
    tags: gtk::FlowBox,
    controller: gtk::Label,
    body: gtk::Box,
    /// The group's content, hidden while there is none to show.
    scroll: gtk::ScrolledWindow,
    status: adw::StatusPage,
    reload: gtk::Button,
    member_search: gtk::SearchEntry,
    member_previous: gtk::Button,
    member_next: gtk::Button,
    member_bar: gtk::Box,
    member_notice: Notice,
    workloads_count: gtk::Label,
    members: gtk::Box,
    estimate: gtk::Box,
    runs: gtk::Grid,
    parameters: gtk::Box,
    variants: gtk::Expander,
    variants_box: gtk::Box,
    recent: gtk::Expander,
    recent_box: gtk::Box,
    state: RefCell<State>,
    backend: RefCell<Option<Backend>>,
    /// The row that opened the group, so closing it gives focus back.
    opener: RefCell<Option<String>>,
    wants_focus: Cell<bool>,
    announced: RefCell<Vec<String>>,
    failures: RefCell<Vec<String>>,
    successes: RefCell<Vec<String>>,
    /// The newest failure of each kind (list, group, workloads, change, result) that was told to a screen reader.
    told: [Cell<u64>; 5],
    /// The buttons that act on the group on screen: on while a change can be made, off otherwise, set in one place.
    gated: RefCell<Vec<gtk::Widget>>,
    reads: Cell<u32>,
}

fn heading(text: &str) -> gtk::Label {
    gtk::Label::builder()
        .label(text)
        .xalign(0.0)
        .css_classes(["heading"])
        .accessible_role(gtk::AccessibleRole::Heading)
        .build()
}

/// A tag as a rounded chip, shortened in the middle as the Queue's are (the full text is its tooltip); a significant parameter
/// is also bold, so it never reads by color alone.
fn tag_label(text: &str, significant: bool) -> gtk::Label {
    let tag = gtk::Label::builder()
        .label(text)
        .css_classes(["caption", "aq-tag"])
        .valign(gtk::Align::Center)
        .ellipsize(gtk::pango::EllipsizeMode::Middle)
        .max_width_chars(40)
        .tooltip_text(text)
        .build();
    if significant {
        tag.add_css_class("aq-tag-accent");
        tag.add_css_class("aq-tag-significant");
        tag.set_tooltip_text(Some(&format!("{text}\n{}", copy::SIGNIFICANT_TAG_HELP)));
        tag.accessible_name(&copy::SIGNIFICANT_PARAMETER.replace("{}", text));
    }
    tag
}

fn chip(text: &str, significant: bool) -> gtk::FlowBoxChild {
    let child = gtk::FlowBoxChild::new();
    child.set_child(Some(&tag_label(text, significant)));
    // Chips are read, not operated: they are no stop for the keyboard.
    child.set_focusable(false);
    child
}

fn chips(into: &gtk::FlowBox, tags: &[(String, bool)]) {
    into.remove_all();
    for (text, significant) in tags {
        into.append(&chip(text, *significant));
    }
    into.set_visible(!tags.is_empty());
}

fn flow() -> gtk::FlowBox {
    gtk::FlowBox::builder()
        .selection_mode(gtk::SelectionMode::None)
        .homogeneous(false)
        .column_spacing(4)
        .row_spacing(4)
        .max_children_per_line(12)
        // Not `halign` start: a flow box's natural width is its widest child's, so a start-aligned one is given that much and wraps
        // every chip onto its own line, while its height was measured for one line at the width of the row (see the Queue's tags).
        .focusable(false)
        .build()
}

fn secondary() -> String {
    style::tone_class(Tone::Neutral)
}

fn vertical(spacing: i32) -> gtk::Box {
    gtk::Box::builder()
        .orientation(gtk::Orientation::Vertical)
        .spacing(spacing)
        .build()
}

fn clear(container: &impl IsA<gtk::Widget>) {
    while let Some(old) = container.first_child() {
        old.unparent();
    }
}

fn named(widget: &impl IsA<gtk::Accessible>, name: &str) {
    widget.accessible_name(name);
}

fn icon_button(icon: &str, name: &str) -> gtk::Button {
    let button = gtk::Button::builder()
        .icon_name(icon)
        .tooltip_text(name)
        .css_classes(["flat"])
        .valign(gtk::Align::Center)
        .build();
    named(&button, name);
    button
}

/// Shows a choice shortened at the end, with the whole of it as its tooltip, so a long project name cannot widen the filters.
fn shortened(drop: &gtk::DropDown) {
    let factory = gtk::SignalListItemFactory::new();
    factory.connect_setup(|_, item| {
        if let Some(item) = item.downcast_ref::<gtk::ListItem>() {
            item.set_child(Some(
                &gtk::Label::builder()
                    .xalign(0.0)
                    .ellipsize(gtk::pango::EllipsizeMode::End)
                    .max_width_chars(28)
                    .build(),
            ));
        }
    });
    factory.connect_bind(|_, item| {
        let Some(item) = item.downcast_ref::<gtk::ListItem>() else {
            return;
        };
        let text = item
            .item()
            .and_downcast::<gtk::StringObject>()
            .map(|s| s.string());
        if let (Some(text), Some(child)) = (text, item.child().and_downcast::<gtk::Label>()) {
            child.set_label(&text);
            child.set_tooltip_text(Some(&text));
        }
    });
    drop.set_factory(Some(&factory));
}

fn dropdown(any: &str, options: &[String], name: &str) -> gtk::DropDown {
    let model = gtk::StringList::new(&[]);
    model.append(any);
    for option in options {
        model.append(option);
    }
    let drop = gtk::DropDown::builder().model(&model).build();
    drop.set_tooltip_text(Some(name));
    named(&drop, name);
    shortened(&drop);
    drop
}

impl LearningPage {
    pub fn new() -> Rc<Self> {
        let search = gtk::SearchEntry::builder()
            .placeholder_text(copy::SEARCH)
            .tooltip_text(copy::SEARCH_HELP)
            .hexpand(true)
            .build();
        named(&search, copy::SEARCH);
        let significant = gtk::ToggleButton::builder()
            .label(copy::SIGNIFICANT)
            .tooltip_text(copy::SIGNIFICANT_HELP)
            .build();
        named(&significant, copy::SIGNIFICANT_NAME);
        let tools: Vec<String> = learning::TOOLS
            .iter()
            .map(|t| learning::tool_name(t))
            .collect();
        let confidences: Vec<String> = learning::CONFIDENCES
            .iter()
            .map(|c| learning::confidence_name(c))
            .collect();
        let project_drop = dropdown(copy::ANY_PROJECT, &[], copy::PROJECT_FILTER);
        let tool_drop = dropdown(copy::ANY_TOOL, &tools, copy::TOOL_FILTER);
        let confidence_drop = dropdown(copy::ANY_CONFIDENCE, &confidences, copy::CONFIDENCE_FILTER);
        let first = gtk::Box::builder().spacing(8).build();
        first.append(&search);
        first.append(&significant);
        let second = gtk::Box::builder().spacing(8).build();
        for drop in [&project_drop, &tool_drop, &confidence_drop] {
            second.append(drop);
        }
        let filters = vertical(8);
        filters.set_margin_top(12);
        filters.set_margin_bottom(12);
        filters.set_margin_start(12);
        filters.set_margin_end(12);
        filters.append(&first);
        filters.append(&second);

        let changes = changes::Changes::new();
        let error = Notice::new(Tone::Critical, None);
        error.root.set_margin_start(12);
        error.root.set_margin_end(12);
        error.root.set_margin_bottom(8);
        let list = gtk::ListBox::builder()
            .selection_mode(gtk::SelectionMode::None)
            .css_classes(["boxed-list"])
            .activate_on_single_click(true)
            .build();
        named(&list, "Learned workload groups");
        let empty = adw::StatusPage::builder()
            .icon_name("document-properties-symbolic")
            .css_classes(["compact"])
            .visible(false)
            .build();
        let spinner = gtk::Spinner::new();
        spinner.set_tooltip_text(Some(copy::LOADING));
        named(&spinner, copy::LOADING);
        spinner.set_visible(false);
        let previous = icon_button("go-previous-symbolic", copy::PREVIOUS_PAGE);
        let next = icon_button("go-next-symbolic", copy::NEXT_PAGE);
        let page_label = caption();
        page_label.set_hexpand(true);
        page_label.set_xalign(0.5);
        let pager = gtk::Box::builder().spacing(8).build();
        pager.set_margin_top(6);
        pager.set_margin_bottom(6);
        pager.set_margin_start(12);
        pager.set_margin_end(12);
        for widget in [
            previous.upcast_ref::<gtk::Widget>(),
            page_label.upcast_ref(),
            spinner.upcast_ref(),
            next.upcast_ref(),
        ] {
            pager.append(widget);
        }
        let rows_box = vertical(0);
        rows_box.set_margin_start(12);
        rows_box.set_margin_end(12);
        rows_box.set_margin_bottom(12);
        rows_box.append(&list);
        rows_box.append(&empty);
        rows_box.append(&changes.hint);
        let scroll = gtk::ScrolledWindow::builder()
            .child(
                &adw::Clamp::builder()
                    .maximum_size(960)
                    .child(&rows_box)
                    .build(),
            )
            .hscrollbar_policy(gtk::PolicyType::Never)
            .vexpand(true)
            .build();
        let intro = caption();
        intro.set_label(crate::pages::Page::Learning.subtitle());
        intro.set_margin_top(12);
        intro.set_margin_start(12);
        intro.set_margin_end(12);
        let content = vertical(0);
        content.append(&intro);
        content.append(
            &adw::Clamp::builder()
                .maximum_size(960)
                .child(&filters)
                .build(),
        );
        content.append(&changes.bar);
        content.append(&error.root);
        content.append(&changes.change_error.root);
        content.append(&changes.ok.root);
        content.append(&scroll);
        content.append(&gtk::Separator::new(gtk::Orientation::Horizontal));
        content.append(
            &adw::Clamp::builder()
                .maximum_size(960)
                .child(&pager)
                .build(),
        );

        // The group: its name and Close stay on screen whatever the group is doing.
        let title = gtk::Label::builder()
            .xalign(0.0)
            .wrap(true)
            .wrap_mode(gtk::pango::WrapMode::WordChar)
            .selectable(true)
            .hexpand(true)
            .css_classes(["title-3"])
            .build();
        let close = icon_button("window-close-symbolic", copy::CLOSE);
        let group_notice = Notice::new(Tone::Critical, None);
        let summary = caption();
        let confidence = label(&["caption-heading"]);
        let tags = flow();
        let controller = caption();
        controller.set_selectable(true);
        let status = adw::StatusPage::builder()
            .icon_name("dialog-warning-symbolic")
            .css_classes(["compact"])
            .visible(false)
            .vexpand(true)
            .build();
        let top = gtk::Box::builder().spacing(8).build();
        // Padding, not margins: the pane is given no width while it is hidden, and a margin would then make the box negative.
        top.add_css_class("aq-pane-head");
        top.append(&title);
        top.append(&close);
        group_notice.root.add_css_class("aq-pane-notice");
        let facts = gtk::Box::builder().spacing(8).build();
        facts.append(&confidence);
        facts.append(&summary);
        let estimate = vertical(4);
        let runs = gtk::Grid::builder()
            .column_spacing(14)
            .row_spacing(4)
            .build();
        let parameters = vertical(10);
        let member_search = gtk::SearchEntry::builder()
            .placeholder_text(copy::FIND_WORKLOAD)
            .hexpand(true)
            .build();
        named(&member_search, copy::FIND_WORKLOAD);
        let member_previous = icon_button("go-previous-symbolic", copy::PREVIOUS_WORKLOADS);
        let member_next = icon_button("go-next-symbolic", copy::NEXT_WORKLOADS);
        let member_bar = gtk::Box::builder().spacing(4).visible(false).build();
        for widget in [
            member_search.upcast_ref::<gtk::Widget>(),
            member_previous.upcast_ref(),
            member_next.upcast_ref(),
        ] {
            member_bar.append(widget);
        }
        let member_notice = Notice::new(Tone::Critical, None);
        let members = vertical(8);
        let variants_box = vertical(4);
        let recent_box = vertical(6);
        let variants = gtk::Expander::builder().child(&variants_box).build();
        let recent = gtk::Expander::builder().child(&recent_box).build();
        let body = vertical(16);
        body.add_css_class("aq-pane-body");
        let section = |text: &str, content: &gtk::Widget| {
            let group = vertical(6);
            group.append(&heading(text));
            group.append(content);
            group
        };
        // The Workloads heading says how many match, as the Mac's does.
        let workloads_count = caption();
        workloads_count.set_hexpand(true);
        workloads_count.set_xalign(1.0);
        let workloads_head = gtk::Box::builder().spacing(8).build();
        workloads_head.append(&heading(copy::WORKLOADS));
        workloads_head.append(&workloads_count);
        let workloads = vertical(6);
        workloads.append(&workloads_head);
        workloads.append(&member_bar);
        workloads.append(&member_notice.root);
        workloads.append(&members);
        for widget in [
            facts.upcast_ref::<gtk::Widget>(),
            tags.upcast_ref(),
            controller.upcast_ref(),
            section(&words::platform(copy::ESTIMATE), estimate.upcast_ref()).upcast_ref(),
            section(copy::RUNS, runs.upcast_ref()).upcast_ref(),
            section(copy::PARAMETERS, parameters.upcast_ref()).upcast_ref(),
            workloads.upcast_ref(),
            changes.corrections.upcast_ref(),
            variants.upcast_ref(),
            recent.upcast_ref(),
            changes.footer.upcast_ref(),
        ] {
            body.append(widget);
        }
        let scrolled = gtk::ScrolledWindow::builder()
            .child(&body)
            .hscrollbar_policy(gtk::PolicyType::Never)
            .vexpand(true)
            .build();
        let reload = gtk::Button::builder()
            .child(
                &adw::ButtonContent::builder()
                    .icon_name("view-refresh-symbolic")
                    .label(copy::RELOAD)
                    .build(),
            )
            .css_classes(["flat"])
            .tooltip_text(copy::RELOAD_HELP)
            .halign(gtk::Align::End)
            .margin_end(12)
            .margin_bottom(8)
            .build();
        named(&reload, copy::RELOAD);
        let side = vertical(0);
        side.add_css_class("background");
        side.set_accessible_role(gtk::AccessibleRole::Group);
        for widget in [
            top.upcast_ref::<gtk::Widget>(),
            changes.back.upcast_ref(),
            group_notice.root.upcast_ref(),
            changes.group_change_error.root.upcast_ref(),
            changes.group_ok.root.upcast_ref(),
            status.upcast_ref(),
            scrolled.upcast_ref(),
            reload.upcast_ref(),
        ] {
            side.append(widget);
        }
        side.update_relation(&[gtk::accessible::Relation::LabelledBy(&[title
            .upcast_ref::<gtk::Accessible>(
        )])]);

        let widget = adw::OverlaySplitView::builder()
            .content(&content)
            .sidebar(&side)
            .sidebar_position(gtk::PackType::End)
            .show_sidebar(false)
            .pin_sidebar(true)
            .enable_hide_gesture(false)
            .enable_show_gesture(false)
            .min_sidebar_width(360.0)
            .max_sidebar_width(520.0)
            .sidebar_width_fraction(0.4)
            .build();
        let me = Rc::new(Self {
            widget,
            content,
            search,
            significant,
            drops: [project_drop, tool_drop, confidence_drop],
            syncing: Cell::new(false),
            error,
            list,
            rows: RefCell::default(),
            shown: RefCell::default(),
            toggles: RefCell::default(),
            changes,
            empty,
            spinner,
            previous,
            next,
            page_label,
            title,
            close,
            group_notice,
            summary,
            confidence,
            tags,
            controller,
            body: side,
            scroll: scrolled,
            status,
            reload,
            member_search,
            member_previous,
            member_next,
            member_bar,
            member_notice,
            workloads_count,
            members,
            estimate,
            runs,
            parameters,
            variants,
            variants_box,
            recent,
            recent_box,
            state: RefCell::default(),
            backend: RefCell::new(None),
            opener: RefCell::new(None),
            wants_focus: Cell::new(false),
            announced: RefCell::default(),
            failures: RefCell::default(),
            successes: RefCell::default(),
            told: std::array::from_fn(|_| Cell::new(0)),
            gated: RefCell::default(),
            reads: Cell::new(0),
        });
        me.connect();
        me.render_detail();
        me.render_list();
        me.render_changes();
        me
    }

    fn connect(self: &Rc<Self>) {
        self.connect_changes();
        self.install_actions();
        let weak = Rc::downgrade(self);
        let with = move |f: fn(&Rc<LearningPage>)| {
            let weak = weak.clone();
            move || {
                if let Some(page) = weak.upgrade() {
                    f(&page);
                }
            }
        };
        self.search.connect_activate({
            let go = with(Self::submit_search);
            move |_| go()
        });
        self.significant.connect_toggled({
            let go = with(Self::filters_changed);
            move |_| go()
        });
        for drop in &self.drops {
            drop.connect_selected_notify({
                let go = with(Self::filters_changed);
                move |_| go()
            });
        }
        self.previous.connect_clicked({
            let go = with(|page| page.step(-1));
            move |_| go()
        });
        self.next.connect_clicked({
            let go = with(|page| page.step(1));
            move |_| go()
        });
        self.close.connect_clicked({
            let go = with(|page| {
                page.close();
            });
            move |_| go()
        });
        self.reload.connect_clicked({
            let go = with(|page| {
                let selected = page.state.borrow().selected.clone();
                if let Some(id) = selected {
                    page.select(&id, false);
                }
            });
            move |_| go()
        });
        self.list.connect_row_activated({
            let weak = Rc::downgrade(self);
            move |_, row| {
                if let Some(page) = weak.upgrade() {
                    page.opened_from(row.widget_name().as_str());
                }
            }
        });
        self.member_search.connect_activate({
            let go = with(|page| {
                let query = learning::search_text(page.member_search.text().as_str());
                page.load_members(0, query);
            });
            move |_| go()
        });
        self.member_previous.connect_clicked({
            let go = with(|page| page.step_members(-1));
            move |_| go()
        });
        self.member_next.connect_clicked({
            let go = with(|page| page.step_members(1));
            move |_| go()
        });
        // A group the page opened takes focus once it is on screen, and only once.
        self.body.connect_map({
            let weak = Rc::downgrade(self);
            move |_| {
                if let Some(page) = weak.upgrade()
                    && page.wants_focus.replace(false)
                {
                    page.close.grab_focus();
                }
            }
        });
        // The page behind the pane takes no focus while the pane covers it, and a click on the dimmed page closes the group
        // as Close does (the same handling as the Queue's job detail).
        crate::overlay::keep_inert(&self.widget, &self.content);
        crate::overlay::keep_pane_inert(&self.widget);
        crate::overlay::on_hidden_by_the_page(
            &self.widget,
            {
                let weak = Rc::downgrade(self);
                move || {
                    weak.upgrade()
                        .is_some_and(|page| page.state.borrow().selected.is_some())
                }
            },
            {
                let weak = Rc::downgrade(self);
                move || {
                    if let Some(page) = weak.upgrade() {
                        page.close();
                    }
                }
            },
        );
        // A window that becomes narrow gives the list back when the group was opened by the page, not chosen.
        self.widget.connect_collapsed_notify({
            let weak = Rc::downgrade(self);
            move |split| {
                if let Some(page) = weak.upgrade() {
                    let (automatic, busy) = {
                        let state = page.state.borrow();
                        (state.automatic && state.selected.is_some(), state.mutating)
                    };
                    if split.is_collapsed() && automatic {
                        // Typed corrections and a change on its way are the person's: the group stays open over the list.
                        if busy || page.has_unsaved() {
                            page.state.borrow_mut().automatic = false;
                        } else {
                            let kept = page.notices();
                            page.clear_selection();
                            page.keep_notices(kept);
                        }
                    }
                }
            }
        });
    }

    /// What answers the page: Go, or a recording. Without one it has nothing to read.
    pub fn set_backend(&self, backend: Option<Backend>) {
        *self.backend.borrow_mut() = backend;
    }

    /// The page comes on screen: its first reading, and again while there is no list, as on the Mac. It keeps its place otherwise.
    pub fn arrived(self: &Rc<Self>) {
        let first = {
            let state = self.state.borrow();
            state.catalog.is_none() && !state.loading && !state.mutating
        };
        if first {
            self.list_read(0, String::new(), Filter::default(), false, None);
        }
    }

    /// Refresh: the list on screen again with its search and filters, as the Mac does; the open group stays as it is (Reload
    /// Group reads that).
    pub fn reload(self: &Rc<Self>) {
        let (offset, query, filter) = self.wanted();
        self.list_read(offset, query, filter, true, None);
    }

    /// Shows this group, as a job's link asks (the Mac's `show(.learning, profileID:)`).
    pub fn open(self: &Rc<Self>, id: &str) {
        self.arrived();
        *self.opener.borrow_mut() = None;
        self.select(id, true);
    }

    /// Whether a read or a request to Go is on its way, for the captures and the tests.
    #[doc(hidden)]
    pub fn in_flight(&self) -> bool {
        let state = self.state.borrow();
        state.loading
            || state.detail_loading
            || state.members_loading
            || state.group_reading
            || state.mutating
            || state.queued.is_some()
    }

    fn collapsed(&self) -> bool {
        self.widget.is_collapsed()
    }

    // ---- The list ------------------------------------------------------------------------------------------------

    /// The page, the search and the filters the list answers or, when a newer request was asked, that one.
    fn wanted(&self) -> (i64, String, Filter) {
        let state = self.state.borrow();
        match &state.asked {
            Some(asked) => (asked.offset, asked.query.clone(), asked.filter.clone()),
            None => (
                state.catalog.as_ref().map_or(0, |c| c.offset),
                state.submitted.clone(),
                state.filter.clone(),
            ),
        }
    }

    fn submit_search(self: &Rc<Self>) {
        let query = learning::search_text(self.search.text().as_str());
        let (_, _, filter) = self.wanted();
        self.list_read(0, query, filter, true, None);
    }

    fn current_filter(&self) -> Filter {
        // The first choice of each menu is "any".
        let index = |drop: &gtk::DropDown| (drop.selected() as usize).checked_sub(1);
        Filter {
            project: index(&self.drops[0]).and_then(|_| {
                self.drops[0]
                    .selected_item()
                    .and_downcast::<gtk::StringObject>()
                    .map(|s| s.string().to_string())
            }),
            tool: index(&self.drops[1])
                .and_then(|i| learning::TOOLS.get(i))
                .map(|t| (*t).to_string()),
            confidence: index(&self.drops[2])
                .and_then(|i| learning::CONFIDENCES.get(i))
                .map(|c| (*c).to_string()),
            significant: self.significant.is_active(),
        }
    }

    fn filters_changed(self: &Rc<Self>) {
        if self.syncing.get() {
            return;
        }
        let next = self.current_filter();
        let (_, query, filter) = self.wanted();
        if next != filter {
            self.list_read(0, query, next, true, None);
        }
    }

    /// Previous and Next. A step asked while the page before it is still being read waits for the person to see that page.
    fn step(self: &Rc<Self>, direction: i64) {
        if self.state.borrow().loading {
            return;
        }
        let (offset, query, filter) = self.wanted();
        self.list_read(
            (offset + direction * PAGE_SIZE).max(0),
            query,
            filter,
            false,
            None,
        );
    }

    fn list_read(
        self: &Rc<Self>,
        offset: i64,
        query: String,
        filter: Filter,
        keep: bool,
        after: Option<bool>,
    ) {
        // Reads that would replace the page are not available while a change runs, as on the Mac; the controls are off then.
        if self.state.borrow().mutating {
            return;
        }
        let request = Listing {
            offset,
            query,
            filter,
            keep_selection: keep,
            after,
            generation: self.state.borrow().select_generation,
        };
        {
            let mut state = self.state.borrow_mut();
            state.asked = Some(request.clone());
            if state.loading {
                state.queued = Some(request);
                drop(state);
                self.sync_controls();
                return;
            }
            state.loading = true;
            state.list_error = None;
        }
        self.reads.set(self.reads.get() + 1);
        self.sync_controls();
        self.render_status();
        let Some(backend) = self.backend.borrow().clone() else {
            let mut state = self.state.borrow_mut();
            state.loading = false;
            state.catalog = None;
            state.asked = None;
            drop(state);
            self.render_status();
            return;
        };
        let page = Rc::clone(self);
        glib::spawn_future_local(async move {
            let asked = request.clone();
            let result = gio::spawn_blocking(move || {
                backend.catalog(asked.offset, &asked.query, &asked.filter)
            })
            .await;
            page.list_arrived(request, result);
        });
    }

    fn list_arrived(self: &Rc<Self>, request: Listing, result: Answer<Catalog>) {
        let mut open = None;
        let newer = {
            let mut state = self.state.borrow_mut();
            state.loading = false;
            let newer = state.queued.take();
            // An answer that is not for the newest request is dropped; the newest is read next.
            if newer.is_none() {
                match result {
                    Ok(Ok(catalog)) => {
                        // A group opened while this read ran stays open.
                        let first = catalog.profiles.first().map(|p| p.id.clone());
                        // A list that is read again (Refresh) leaves the group open or closed as the person has it; a first list
                        // or a page opens one, and so does a new search or filter when no group is open, as on the Mac. Nothing
                        // opens or closes while a change runs: the group on screen is the one it is about.
                        let new_ask =
                            request.query != state.submitted || request.filter != state.filter;
                        if request.after.is_none()
                            && !state.mutating
                            && (!request.keep_selection
                                || state.catalog.is_none()
                                || (new_ask && state.selected.is_none()))
                            && state.select_generation == request.generation
                        {
                            open = Some(first);
                        }
                        state.catalog = Some(catalog);
                        state.submitted = request.query;
                        state.filter = request.filter;
                        // The page on screen is the page Go answered (it may be an earlier one), so steps count from it.
                        state.asked = None;
                    }
                    failed => {
                        // After a change that was applied the list is "saved, but could not refresh".
                        let words = if request.after == Some(true) {
                            copy::REFRESH_FAILED
                        } else {
                            copy::LOAD_FAILED
                        };
                        let why = match failed {
                            Ok(Err(error)) => error.to_string(),
                            _ => READER_STOPPED.to_string(),
                        };
                        state.list_error = Some(words.replace("{}", &why));
                        state.list_events += 1;
                        state.asked = None;
                    }
                }
            }
            newer
        };
        if let Some(next) = newer {
            self.list_read(
                next.offset,
                next.query,
                next.filter,
                next.keep_selection,
                next.after,
            );
            return;
        }
        self.sync_controls();
        self.render_list();
        self.render_status();
        self.announce_list();
        match open {
            // A wide window shows the first group beside the list, as the Mac does; a narrow one would cover the list with it.
            Some(Some(id)) if !self.collapsed() => {
                // A read does not take away what a change said, unless another group replaces the one it was about.
                let kept = self.kept_notices();
                if self.select(&id, false) {
                    self.state.borrow_mut().automatic = true;
                }
                self.keep_notices(kept);
            }
            Some(_) => {
                let kept = self.kept_notices();
                self.clear_selection();
                self.keep_notices(kept);
            }
            None => {}
        }
    }

    /// Puts the controls to what the list was asked for (or answers, when the ask failed), so a filter that was refused does not
    /// stay shown.
    fn sync_controls(&self) {
        self.syncing.set(true);
        let (_, _, filter) = self.wanted();
        let mut options = self
            .state
            .borrow()
            .catalog
            .as_ref()
            .map(|c| c.projects.clone())
            .unwrap_or_default();
        if let Some(project) = filter.project.as_ref().filter(|p| !options.contains(p)) {
            options.push(project.clone());
        }
        if let Some(model) = self.drops[0].model().and_downcast::<gtk::StringList>() {
            let wanted: Vec<String> = std::iter::once(copy::ANY_PROJECT.to_string())
                .chain(options.iter().cloned())
                .collect();
            let have: Vec<String> = (0..model.n_items())
                .filter_map(|i| model.string(i).map(|s| s.to_string()))
                .collect();
            if wanted != have {
                let refs: Vec<&str> = wanted.iter().map(String::as_str).collect();
                model.splice(0, model.n_items(), &refs);
            }
        }
        let position = |list: &[&str], value: &Option<String>| {
            value
                .as_ref()
                .and_then(|v| list.iter().position(|x| x == v))
                .map_or(0, |i| u32::try_from(i + 1).unwrap_or(0))
        };
        self.drops[0].set_selected(
            filter
                .project
                .as_ref()
                .and_then(|p| options.iter().position(|o| o == p))
                .map_or(0, |i| u32::try_from(i + 1).unwrap_or(0)),
        );
        self.drops[1].set_selected(position(&learning::TOOLS, &filter.tool));
        self.drops[2].set_selected(position(&learning::CONFIDENCES, &filter.confidence));
        self.significant.set_active(filter.significant);
        self.syncing.set(false);
    }

    fn render_list(self: &Rc<Self>) {
        let (profiles, selected) = {
            let state = self.state.borrow();
            (
                state
                    .catalog
                    .as_ref()
                    .map(|c| c.profiles.clone())
                    .unwrap_or_default(),
                state.selected.clone(),
            )
        };
        // Focus stays on the row it was on when the list is read again.
        let focused = self
            .rows
            .borrow()
            .iter()
            .find(|(_, row)| row.has_focus() || row.focus_child().is_some())
            .map(|(id, _)| id.clone());
        let same = {
            let rows = self.rows.borrow();
            rows.len() == profiles.len()
                && rows.iter().zip(&profiles).all(|((id, _), p)| *id == p.id)
        };
        if same {
            let rows = self.rows.borrow().clone();
            for ((_, row), profile) in rows.iter().zip(&profiles) {
                if self.shown.borrow().get(&profile.id) != Some(profile) {
                    self.fill_row(row, profile);
                    self.shown
                        .borrow_mut()
                        .insert(profile.id.clone(), profile.clone());
                }
            }
        } else {
            self.shown.borrow_mut().clear();
            self.list.remove_all();
            let mut rows = Vec::new();
            for profile in &profiles {
                let row = gtk::ListBoxRow::builder()
                    .activatable(true)
                    .tooltip_text(copy::SHOW_GROUP)
                    .css_classes(["aq-group-row"])
                    .build();
                self.fill_row(&row, profile);
                self.shown
                    .borrow_mut()
                    .insert(profile.id.clone(), profile.clone());
                row.set_widget_name(&profile.id);
                self.row_menu(&row);
                self.list.append(&row);
                rows.push((profile.id.clone(), row));
            }
            *self.rows.borrow_mut() = rows;
        }
        for (id, row) in self.rows.borrow().iter() {
            let on = selected.as_deref() == Some(id.as_str());
            if on {
                row.add_css_class("aq-selected");
            } else {
                row.remove_css_class("aq-selected");
            }
            row.update_state(&[gtk::accessible::State::Selected(Some(on))]);
        }
        if let Some(id) = focused
            && let Some((_, row)) = self.rows.borrow().iter().find(|(r, _)| *r == id)
        {
            row.grab_focus();
        }
    }

    fn fill_row(self: &Rc<Self>, row: &gtk::ListBoxRow, profile: &Profile) {
        let name = gtk::Label::builder()
            .label(&profile.label)
            .xalign(0.0)
            .hexpand(true)
            .wrap(true)
            .wrap_mode(gtk::pango::WrapMode::WordChar)
            .css_classes(["heading"])
            .build();
        let confidence = gtk::Label::builder()
            .label(&profile.confidence_text)
            .css_classes([
                "caption-heading",
                style::tone_class(profile.confidence_tone).as_str(),
            ])
            .valign(gtk::Align::Start)
            .build();
        let top = gtk::Box::builder().spacing(8).build();
        top.append(&name);
        top.append(&confidence);
        let tags = flow();
        chips(&tags, &Self::tags_of(profile));
        let line = caption();
        line.set_label(&learning::group_line(profile, words::Style::platform()));
        let column = vertical(4);
        column.set_hexpand(true);
        column.append(&top);
        column.append(&tags);
        column.append(&line);
        // The add button trails the row: the Mac's way into a merge, which a click on the row does not take.
        let content = gtk::Box::builder()
            .spacing(8)
            .margin_top(10)
            .margin_bottom(10)
            .margin_start(12)
            .margin_end(12)
            .build();
        content.append(&column);
        content.append(&self.group_toggle(profile));
        row.set_child(Some(&content));
        let mut spoken = vec![profile.label.clone(), profile.confidence_text.clone()];
        spoken.extend(profile.tags());
        spoken.extend(
            profile
                .significant_features
                .iter()
                .map(|f| copy::SIGNIFICANT_PARAMETER.replace("{}", f)),
        );
        spoken.push(learning::group_line(profile, words::Style::platform()));
        named(row, &spoken.join(", "));
    }

    fn tags_of(profile: &Profile) -> Vec<(String, bool)> {
        profile
            .tags()
            .into_iter()
            .map(|t| (t, false))
            .chain(
                profile
                    .significant_features
                    .iter()
                    .map(|f| (f.clone(), true)),
            )
            .collect()
    }

    fn opened_from(self: &Rc<Self>, id: &str) {
        *self.opener.borrow_mut() = Some(id.to_string());
        self.select(id, true);
    }

    /// Tells a screen reader a failure once, when it is on screen to be told from (GTK drops what a hidden page says, so the
    /// page's next draw tells it).
    fn tell(&self, on: &impl IsA<gtk::Widget>, text: &str, kind: usize, event: u64) {
        if event > self.told[kind].get() && on.is_mapped() {
            self.told[kind].set(event);
            announce(on, text, gtk::AccessibleAnnouncementPriority::High);
            self.failures.borrow_mut().push(text.to_string());
        }
    }

    fn render_status(self: &Rc<Self>) {
        let state = self.state.borrow();
        let empty = state.catalog.as_ref().is_none_or(|c| c.profiles.is_empty());
        let filtered = !state.submitted.is_empty() || !state.filter.is_empty();
        self.list.set_visible(!empty);
        self.spinner.set_visible(state.loading);
        self.spinner.set_spinning(state.loading);
        // The list says it failed only when there is no list: with one, the last good list stays and the notice says why.
        let failed = state.catalog.is_none() && state.list_error.is_some();
        self.empty.set_visible(empty && !state.loading);
        if failed {
            self.empty.set_icon_name(Some("dialog-error-symbolic"));
            self.empty
                .set_title(copy::LOAD_FAILED.trim_end_matches("{}").trim());
            let raw = state
                .list_error
                .as_deref()
                .and_then(|e| e.strip_prefix(copy::LOAD_FAILED.trim_end_matches("{}")))
                .map_or(String::new(), |e| crate::agents::escape(e.trim()));
            self.empty.set_description(Some(&raw));
        } else {
            let words = if filtered {
                copy::NO_MATCH
            } else {
                copy::NOTHING
            };
            self.empty
                .set_icon_name(Some("document-properties-symbolic"));
            self.empty.set_title(words[0]);
            self.empty.set_description(Some(words[1]));
        }
        let (label, offset, count, total) =
            state
                .catalog
                .as_ref()
                .map_or((copy::NO_WORKLOADS.to_string(), 0, 0, 0), |c| {
                    (
                        learning::page_label(c),
                        c.offset,
                        i64::try_from(c.profiles.len()).unwrap_or(0),
                        c.total,
                    )
                });
        self.page_label.set_label(&label);
        // A button that turns itself off while it has focus hands focus to its neighbour.
        let (had_previous, had_next) = (self.previous.has_focus(), self.next.has_focus());
        self.previous.set_sensitive(offset > 0 && total > 0);
        self.next.set_sensitive(offset + count < total);
        if had_next && !self.next.is_sensitive() {
            self.previous.grab_focus();
        }
        if had_previous && !self.previous.is_sensitive() {
            self.next.grab_focus();
        }
        let (error, event) = (state.list_error.clone(), state.list_events);
        drop(state);
        // With no list the status page says it; the notice would say it a second time.
        self.error.show(error.as_deref().filter(|_| !failed));
        if let Some(text) = error {
            if failed {
                self.tell(&self.empty, &text, 0, event);
            } else {
                self.tell(&self.error.root, &text, 0, event);
            }
        }
        self.render_changes();
    }

    fn announce_list(&self) {
        let state = self.state.borrow();
        let Some(catalog) = state
            .catalog
            .as_ref()
            .filter(|_| state.list_error.is_none())
        else {
            return;
        };
        let text = if catalog.profiles.is_empty() {
            let filtered = !state.submitted.is_empty() || !state.filter.is_empty();
            (if filtered {
                copy::NO_MATCH[0]
            } else {
                copy::NOTHING[0]
            })
            .to_string()
        } else {
            learning::page_label(catalog)
        };
        announce(
            &self.list,
            &text,
            gtk::AccessibleAnnouncementPriority::Medium,
        );
        self.announced.borrow_mut().push(text);
    }

    // ---- A group -------------------------------------------------------------------------------------------------

    /// Opens a group. The group already open stays on screen while it is read again, so refreshing it does not take the person's
    /// place from them.
    fn select(self: &Rc<Self>, id: &str, focus: bool) -> bool {
        // Not while a change runs: the group on screen is the one the change is about. The person is told, not left to wonder.
        if self.state.borrow().mutating {
            self.refuse(copy::OPEN_WHEN_DONE.into());
            return false;
        }
        {
            let mut state = self.state.borrow_mut();
            let same = state.selected.as_deref() == Some(id) && state.detail.is_some();
            state.select_generation += 1;
            state.member_generation += 1;
            state.members_loading = false;
            state.selected = Some(id.to_string());
            if !same {
                state.detail = None;
            }
            state.detail_loading = true;
            state.group_error = None;
            state.member_error = None;
            state.automatic = false;
            // The person chose: what the last change said is theirs to have read.
            state.change_error = None;
            state.ok = None;
            state.ungrouped_from = None;
        }
        self.member_search.set_text("");
        crate::overlay::set_pane_shown(&self.widget, true);
        self.focus_close(focus);
        self.render_list();
        self.render_detail();
        self.read_group();
        true
    }

    /// What the last change said, to be put back after something that a read did and that would clear it.
    fn notices(&self) -> (Option<String>, Option<String>) {
        let state = self.state.borrow();
        (state.change_error.clone(), state.ok.clone())
    }

    /// What to put back after a read changed the group on screen: what a change asked from the list said (no group was open), and
    /// nothing when a group was, because a sentence about its edits does not go with another group.
    fn kept_notices(&self) -> (Option<String>, Option<String>) {
        if self.is_open() {
            (None, None)
        } else {
            self.notices()
        }
    }

    fn keep_notices(&self, (error, ok): (Option<String>, Option<String>)) {
        {
            let mut state = self.state.borrow_mut();
            state.change_error = error;
            state.ok = ok;
        }
        self.render_changes();
    }

    /// Puts focus on Close because the person opened the group: at once when it is on screen, else on its first map.
    fn focus_close(&self, wanted: bool) {
        if wanted {
            let taken = self.close.is_mapped() && self.close.grab_focus();
            self.wants_focus.set(!taken);
        }
    }

    /// Reads the group selected now. One read runs at a time (a process each), and the one that finishes reads again if the
    /// selection moved on meanwhile.
    fn read_group(self: &Rc<Self>) {
        let (id, generation) = {
            let mut state = self.state.borrow_mut();
            let Some(id) = state.selected.clone().filter(|_| state.detail_loading) else {
                return;
            };
            if state.group_reading {
                return;
            }
            state.group_reading = true;
            (id, state.select_generation)
        };
        let Some(backend) = self.backend.borrow().clone() else {
            let mut state = self.state.borrow_mut();
            state.group_reading = false;
            state.detail_loading = false;
            drop(state);
            self.render_detail();
            return;
        };
        let page = Rc::clone(self);
        glib::spawn_future_local(async move {
            let asked = id.clone();
            let result = gio::spawn_blocking(move || backend.detail(&asked, None)).await;
            page.group_arrived(generation, result);
        });
    }

    fn group_arrived(self: &Rc<Self>, generation: u64, result: Answer<Detail>) {
        let mut fresh = false;
        {
            let mut state = self.state.borrow_mut();
            state.group_reading = false;
            if state.select_generation != generation {
                drop(state);
                return self.read_group();
            }
            state.detail_loading = false;
            match result {
                Ok(Ok(detail)) => {
                    state.group_error = None;
                    state.detail = Some(detail);
                    fresh = true;
                }
                Ok(Err(error)) => {
                    state.group_error = Some(copy::GROUP_FAILED.replace("{}", &error.to_string()));
                    state.group_events += 1;
                }
                Err(_) => {
                    state.group_error = Some(copy::GROUP_FAILED.replace("{}", READER_STOPPED));
                    state.group_events += 1;
                }
            }
        }
        // The fields take the group's name and minimums, as on the Mac whenever a group is read.
        if fresh && let Some(detail) = self.state.borrow().detail.clone() {
            self.restore_draft(&detail);
        }
        self.render_detail();
        if let Some(detail) = self.state.borrow().detail.as_ref() {
            let text = format!(
                "{}, {}",
                detail.profile.label, detail.profile.confidence_text
            );
            announce(
                &self.title,
                &text,
                gtk::AccessibleAnnouncementPriority::Medium,
            );
            self.announced.borrow_mut().push(text);
        }
    }

    /// Closes the group: Escape, its Close button, or a click on the dimmed list. Whether one was open tells the shortcut to
    /// stop there.
    pub fn close(self: &Rc<Self>) -> bool {
        let (open, mutating) = {
            let state = self.state.borrow();
            (state.selected.is_some(), state.mutating)
        };
        if !open {
            return false;
        }
        // The group a change is about stays until the change is answered (the Mac's Close does nothing then); a pane that
        // libadwaita hid on a click on the list comes back.
        if mutating {
            crate::overlay::set_pane_shown(&self.widget, true);
            return true;
        }
        let opener = self.opener.borrow().clone();
        self.clear_selection();
        let focus = opener.and_then(|id| {
            self.rows
                .borrow()
                .iter()
                .find(|(r, _)| *r == id)
                .map(|(_, row)| row.clone())
        });
        match focus {
            Some(row) => {
                row.grab_focus();
            }
            None => {
                self.search.grab_focus();
            }
        }
        true
    }

    /// Whether a group is open, for Escape.
    pub fn is_open(&self) -> bool {
        self.state.borrow().selected.is_some()
    }

    fn clear_selection(self: &Rc<Self>) {
        {
            let mut state = self.state.borrow_mut();
            state.select_generation += 1;
            state.member_generation += 1;
            state.selected = None;
            state.detail = None;
            state.detail_loading = false;
            state.members_loading = false;
            state.group_error = None;
            state.automatic = false;
            state.change_error = None;
            state.ok = None;
            state.ungrouped_from = None;
        }
        self.clear_draft();
        self.wants_focus.set(false);
        *self.opener.borrow_mut() = None;
        self.widget.set_show_sidebar(false);
        self.render_list();
        self.render_detail();
    }

    fn render_detail(self: &Rc<Self>) {
        let focus = self.focus_name();
        self.draw_detail();
        self.render_changes();
        self.restore_focus(focus.as_deref());
    }

    fn draw_detail(self: &Rc<Self>) {
        let state = self.state.borrow();
        let selected = state.selected.is_some();
        self.reload.set_visible(selected);
        let (error, event) = (state.group_error.clone(), state.group_events);
        self.group_notice.show(error.as_deref());
        let Some(detail) = state.detail.as_ref() else {
            let (loading, failed) = (state.detail_loading, error.is_some());
            drop(state);
            self.title.set_label("");
            self.scroll.set_visible(false);
            self.status.set_visible(selected);
            let busy = loading && !failed;
            let words = if busy {
                (copy::LOADING_GROUP, "")
            } else {
                (copy::UNAVAILABLE[0], copy::UNAVAILABLE[1])
            };
            self.status.set_icon_name(Some(if busy {
                "document-properties-symbolic"
            } else {
                "dialog-warning-symbolic"
            }));
            self.status.set_title(words.0);
            self.status
                .set_description((!words.1.is_empty()).then_some(words.1));
            if let Some(text) = error {
                self.tell(&self.group_notice.root, &text, 1, event);
            }
            return;
        };
        self.status.set_visible(false);
        self.scroll.set_visible(true);
        let profile = &detail.profile;
        self.title.set_label(&profile.label);
        self.confidence.set_label(&profile.confidence_text);
        for tone in [Tone::Neutral, Tone::Positive, Tone::Caution, Tone::Critical] {
            self.confidence.remove_css_class(&style::tone_class(tone));
        }
        self.confidence
            .add_css_class(&style::tone_class(profile.confidence_tone));
        self.summary.set_label(&words::platform(
            &copy::WORKLOADS_VARIANTS
                .replacen("{}", &learning::plural(profile.member_count, "workload"), 1)
                .replacen("{}", &learning::plural(profile.variant_count, "variant"), 1),
        ));
        chips(&self.tags, &Self::tags_of(profile));
        self.controller.set_label(&detail.controller_text);
        self.controller
            .set_visible(!detail.controller_text.is_empty());

        clear(&self.estimate);
        let line = |text: String| {
            let l = label(&["callout", "numeric"]);
            l.set_label(&text);
            l.set_selectable(true);
            l
        };
        let note = |text: &str| {
            let l = label(&["caption", secondary().as_str()]);
            l.set_label(&words::platform(text));
            l
        };
        if let Some(prediction) = &detail.prediction {
            self.estimate
                .append(&line(learning::estimate_line(prediction)));
            let basis = label(&["caption", secondary().as_str()]);
            basis.set_label(&learning::estimate_basis(
                prediction.confidence,
                Some(prediction.family_samples),
            ));
            self.estimate.append(&basis);
        } else {
            let none = label(&["callout", secondary().as_str()]);
            none.set_label(&words::platform(copy::NO_ESTIMATE));
            self.estimate.append(&none);
        }
        self.estimate.append(&note(
            &copy::MINIMUMS
                .replacen(
                    "{}",
                    &profile
                        .memory_floor_bytes
                        .map_or_else(|| copy::AUTOMATIC.to_string(), learning::memory_floor),
                    1,
                )
                .replacen(
                    "{}",
                    &profile
                        .cpu_floor_cores
                        .map_or_else(|| copy::AUTOMATIC.to_string(), learning::cpu_floor),
                    1,
                ),
        ));

        self.fill_runs(detail);
        self.fill_parameters(detail);
        let (member_error, member_event) = (state.member_error.clone(), state.member_events);
        self.fill_members(detail, member_error.as_deref());
        self.fill_history(detail);
        drop(state);
        if let Some(text) = member_error {
            self.tell(&self.member_notice.root, &text, 2, member_event);
        }
        if let Some(text) = error {
            self.tell(&self.group_notice.root, &text, 1, event);
        }
    }

    fn fill_runs(&self, detail: &Detail) {
        clear(&self.runs);
        let profile = &detail.profile;
        let mut rows = vec![
            (copy::SUCCESSFUL, profile.success_count.to_string()),
            (copy::INCOMPLETE, profile.incomplete_count.to_string()),
            (
                copy::PEAK_MEMORY,
                words::gibibytes(profile.peak_memory_bytes as f64),
            ),
            (copy::PEAK_CPU, words::cores(profile.peak_cpu_cores)),
        ];
        if let Some(last) = profile.last_run_at {
            rows.push((
                copy::LAST_RUN,
                learning::date(last, words::Style::platform()),
            ));
        }
        for (row, (name, value)) in (0..).zip(rows) {
            let key = label(&["callout", secondary().as_str()]);
            key.set_label(name);
            let shown = label(&["callout", "numeric"]);
            shown.set_label(&value);
            shown.set_selectable(true);
            shown.set_hexpand(true);
            // A screen reader names each value by its key.
            shown.update_relation(&[gtk::accessible::Relation::LabelledBy(&[
                key.upcast_ref::<gtk::Accessible>()
            ])]);
            self.runs.attach(&key, 0, row, 1, 1);
            self.runs.attach(&shown, 1, row, 1, 1);
        }
    }

    fn fill_parameters(self: &Rc<Self>, detail: &Detail) {
        clear(&self.parameters);
        self.gated.borrow_mut().clear();
        let help = label(&["caption", secondary().as_str()]);
        help.set_label(copy::PARAMETERS_HELP);
        self.parameters.append(&help);
        if detail.significance.is_empty() {
            let none = label(&["caption", secondary().as_str()]);
            none.set_label(copy::NO_PARAMETERS);
            self.parameters.append(&none);
        }
        for finding in &detail.significance {
            let tag = tag_label(&finding.feature, finding.significant);
            let word = label(&["caption-heading"]);
            word.set_label(learning::finding_word(finding));
            let top = gtk::Box::builder().spacing(8).build();
            top.append(&tag);
            top.append(&word);
            let sentence = label(&["caption", secondary().as_str()]);
            sentence.set_label(&learning::finding(finding));
            let cell = vertical(4);
            cell.set_hexpand(true);
            cell.append(&top);
            cell.append(&sentence);
            // One thing to a screen reader: the parameter, its state and what it does.
            cell.set_accessible_role(gtk::AccessibleRole::Group);
            named(
                &cell,
                &format!(
                    "{}, {}. {}",
                    finding.feature,
                    learning::finding_word(finding),
                    learning::finding(finding)
                ),
            );
            let line = gtk::Box::builder().spacing(8).build();
            line.append(&cell);
            line.append(&self.pin_buttons(finding));
            self.parameters.append(&line);
        }
    }

    fn fill_members(self: &Rc<Self>, detail: &Detail, error: Option<&str>) {
        let page = &detail.member_page;
        self.workloads_count
            .set_label(&learning::workloads_count(detail));
        self.member_bar
            .set_visible(page.total > page.limit || !page.query.is_empty());
        let shown = i64::try_from(detail.members.len()).unwrap_or(0);
        // The buttons stay on during a read (a second one is ignored), and one that turns itself off while it has focus hands
        // focus to the other, so paging by keyboard keeps its place.
        let (had_previous, had_next) = (
            self.member_previous.has_focus(),
            self.member_next.has_focus(),
        );
        self.member_previous.set_sensitive(page.offset > 0);
        self.member_next
            .set_sensitive(page.offset + shown < page.total);
        if had_next && !self.member_next.is_sensitive() {
            self.member_previous.grab_focus();
        }
        if had_previous && !self.member_previous.is_sensitive() {
            self.member_next.grab_focus();
        }
        self.member_notice.show(error);
        // Each redraw makes its own add buttons; the old ones are gone with their rows.
        self.changes.member_toggles.borrow_mut().clear();
        clear(&self.members);
        for member in &detail.members {
            let cell = vertical(2);
            cell.set_hexpand(true);
            let name = label(&["callout"]);
            name.set_label(&member.label);
            cell.append(&name);
            let line = [member.project.as_str(), member.executable.as_str()]
                .iter()
                .filter(|s| !s.is_empty())
                .copied()
                .collect::<Vec<_>>()
                .join(" · ");
            let facts = label(&["caption", secondary().as_str()]);
            facts.set_label(&line);
            cell.append(&facts);
            let significant: Vec<&String> = detail.profile.significant_features.iter().collect();
            if !member.features.is_empty() {
                let tags = flow();
                let list: Vec<(String, bool)> = member
                    .features
                    .iter()
                    .map(|f| (f.clone(), significant.contains(&f)))
                    .collect();
                chips(&tags, &list);
                cell.append(&tags);
            }
            let stats = label(&["caption", "numeric", secondary().as_str()]);
            stats.set_label(&learning::member_line(member));
            cell.append(&stats);
            cell.set_accessible_role(gtk::AccessibleRole::Group);
            named(
                &cell,
                &format!(
                    "{}, {}, {}",
                    member.label,
                    line,
                    learning::member_line(member)
                ),
            );
            // A workload opens nothing further, so it is not a button: its actions trail it, and its menu says the same.
            let row = gtk::Box::builder().spacing(4).build();
            row.append(&cell);
            row.append(&self.member_actions(detail, member));
            self.member_row_menu(&row, &member.family);
            self.members.append(&row);
        }
        if detail.members.is_empty() {
            let none = label(&["caption", secondary().as_str()]);
            none.set_label(copy::NO_WORKLOAD_MATCH);
            self.members.append(&none);
        }
    }

    fn fill_history(&self, detail: &Detail) {
        self.variants.set_label(Some(&format!(
            "{} ({})",
            copy::VARIANTS,
            detail.variants.len()
        )));
        self.recent.set_label(Some(&format!(
            "{} ({})",
            copy::RECENT_RUNS,
            detail.runs.len()
        )));
        clear(&self.variants_box);
        for variant in &detail.variants {
            let l = label(&["caption", secondary().as_str()]);
            l.set_label(&learning::variant_line(detail, variant));
            self.variants_box.append(&l);
        }
        let truncated = |what: &str| {
            let l = label(&["caption", secondary().as_str()]);
            l.set_label(&copy::TRUNCATED.replace("{}", what));
            l
        };
        if detail.truncated.variants {
            self.variants_box.append(&truncated("variants"));
        }
        clear(&self.recent_box);
        for run in &detail.runs {
            let (first, second) = learning::run_lines(detail, run, words::Style::platform());
            let cell = vertical(2);
            let top = label(&["caption-heading"]);
            top.set_label(&first);
            let bottom = label(&["caption", "numeric", secondary().as_str()]);
            bottom.set_label(&second);
            cell.append(&top);
            cell.append(&bottom);
            cell.set_accessible_role(gtk::AccessibleRole::Group);
            named(&cell, &format!("{first}, {second}"));
            self.recent_box.append(&cell);
        }
        if detail.runs.is_empty() {
            let none = label(&["caption", secondary().as_str()]);
            none.set_label(copy::NO_RUNS);
            self.recent_box.append(&none);
        }
        if detail.truncated.runs {
            self.recent_box.append(&truncated("runs"));
        }
    }

    // ---- The workloads of a group ---------------------------------------------------------------------------------

    /// The previous or next page of the workloads on screen: their search is the one Go answered, not what was typed since.
    fn step_members(self: &Rc<Self>, direction: i64) {
        let (offset, query) = {
            let state = self.state.borrow();
            let Some(detail) = state.detail.as_ref() else {
                return;
            };
            (
                detail.member_page.offset + direction * detail.member_page.limit,
                detail.member_page.query.clone(),
            )
        };
        self.load_members(offset.max(0), query);
    }

    fn load_members(self: &Rc<Self>, offset: i64, query: String) {
        let (id, revision, generation) = {
            let mut state = self.state.borrow_mut();
            let Some(detail) = state.detail.as_ref() else {
                return;
            };
            if state.detail_loading || state.members_loading || state.loading {
                return;
            }
            if !learning::search_is_valid(&query, &detail.rules) {
                let words = detail.rules.search_invalid.clone();
                state.member_error = Some(words);
                state.member_events += 1;
                drop(state);
                self.render_detail();
                return;
            }
            let (id, revision) = (detail.profile.id.clone(), detail.revision);
            state.member_generation += 1;
            state.members_loading = true;
            state.member_error = None;
            (id, revision, state.member_generation)
        };
        self.render_detail();
        let Some(backend) = self.backend.borrow().clone() else {
            self.state.borrow_mut().members_loading = false;
            return;
        };
        let page = Rc::clone(self);
        glib::spawn_future_local(async move {
            let (asked, text) = (id.clone(), query.clone());
            let result =
                gio::spawn_blocking(move || backend.detail(&asked, Some((&text, offset)))).await;
            page.members_arrived(generation, &id, revision, (&query, offset), result);
        });
    }

    fn members_arrived(
        self: &Rc<Self>,
        generation: u64,
        id: &str,
        revision: i64,
        asked: (&str, i64),
        result: Answer<Detail>,
    ) {
        let mut shown = None;
        {
            let mut state = self.state.borrow_mut();
            if state.member_generation != generation {
                return;
            }
            state.members_loading = false;
            let failure = match result {
                Ok(Ok(next)) if next.profile.id != id || next.revision != revision => {
                    Some(copy::MEMBERS_CHANGED.to_string())
                }
                Ok(Ok(next))
                    if next.member_page.offset != asked.1 || next.member_page.query != asked.0 =>
                {
                    Some(copy::MEMBERS_WRONG_PAGE.to_string())
                }
                Ok(Ok(next)) => {
                    shown = (!next.members.is_empty()).then(|| {
                        format!(
                            "{}–{} of {}",
                            next.member_page.offset + 1,
                            next.member_page.offset
                                + i64::try_from(next.members.len()).unwrap_or(0),
                            next.member_page.total
                        )
                    });
                    state.detail = Some(next);
                    None
                }
                Ok(Err(error)) => Some(error.to_string()),
                Err(_) => Some(READER_STOPPED.to_string()),
            };
            if failure.is_some() {
                state.member_events += 1;
            }
            state.member_error = failure;
        }
        self.render_detail();
        // A new page of workloads is told like a new page of groups.
        if let Some(text) = shown {
            announce(
                &self.members,
                &text,
                gtk::AccessibleAnnouncementPriority::Medium,
            );
            self.announced.borrow_mut().push(text);
        }
    }

    // ---- For the tests and the captures -----------------------------------------------------------------------------

    /// The sentences announced so far.
    #[doc(hidden)]
    pub fn announced(&self) -> Vec<String> {
        self.announced.borrow().clone()
    }

    /// The failures told to a screen reader so far.
    #[doc(hidden)]
    pub fn failures_announced(&self) -> Vec<String> {
        self.failures.borrow().clone()
    }

    /// How many reads of the list were started.
    #[doc(hidden)]
    pub fn reads(&self) -> u32 {
        self.reads.get()
    }

    /// The id of the group that is open.
    #[doc(hidden)]
    pub fn selected(&self) -> Option<String> {
        self.state.borrow().selected.clone()
    }

    /// The group on screen, as Go read it.
    #[doc(hidden)]
    pub fn detail(&self) -> Option<Detail> {
        self.state.borrow().detail.clone()
    }

    /// The list as Go read it.
    #[doc(hidden)]
    pub fn catalog(&self) -> Option<Catalog> {
        self.state.borrow().catalog.clone()
    }

    /// The rows of the list, in order, with their widgets.
    #[doc(hidden)]
    pub fn row_widgets(&self) -> Vec<(String, gtk::ListBoxRow)> {
        self.rows.borrow().clone()
    }

    /// The list's error, if one shows beside it.
    #[doc(hidden)]
    pub fn error_shown(&self) -> Option<String> {
        self.error
            .root
            .is_visible()
            .then(|| self.error.text.label().to_string())
    }

    /// The group's error, if one shows in its pane.
    #[doc(hidden)]
    pub fn group_error_shown(&self) -> Option<String> {
        self.group_notice
            .root
            .is_visible()
            .then(|| self.group_notice.text.label().to_string())
    }

    /// Whether the list's page can take focus (it cannot while a group covers it).
    #[doc(hidden)]
    pub fn content_can_focus(&self) -> bool {
        self.content.can_focus()
    }

    /// The controls, for the tests.
    #[doc(hidden)]
    pub fn controls(&self) -> LearningControls<'_> {
        LearningControls {
            search: &self.search,
            significant: &self.significant,
            project: &self.drops[0],
            tool: &self.drops[1],
            confidence: &self.drops[2],
            previous: &self.previous,
            next: &self.next,
            close: &self.close,
            reload: &self.reload,
            member_search: &self.member_search,
            member_previous: &self.member_previous,
            member_next: &self.member_next,
            list: &self.list,
            empty: &self.empty,
            sidebar: &self.body,
            status: &self.status,
            page_label: &self.page_label,
            recent: &self.recent,
            variants: &self.variants,
            summary: &self.summary,
            workloads_count: &self.workloads_count,
        }
    }
}

/// The page's controls as widgets, for the tests.
#[doc(hidden)]
pub struct LearningControls<'a> {
    pub search: &'a gtk::SearchEntry,
    pub significant: &'a gtk::ToggleButton,
    pub project: &'a gtk::DropDown,
    pub tool: &'a gtk::DropDown,
    pub confidence: &'a gtk::DropDown,
    pub previous: &'a gtk::Button,
    pub next: &'a gtk::Button,
    pub close: &'a gtk::Button,
    pub reload: &'a gtk::Button,
    pub member_search: &'a gtk::SearchEntry,
    pub member_previous: &'a gtk::Button,
    pub member_next: &'a gtk::Button,
    pub list: &'a gtk::ListBox,
    pub empty: &'a adw::StatusPage,
    pub sidebar: &'a gtk::Box,
    pub status: &'a adw::StatusPage,
    pub page_label: &'a gtk::Label,
    pub recent: &'a gtk::Expander,
    pub variants: &'a gtk::Expander,
    pub summary: &'a gtk::Label,
    pub workloads_count: &'a gtk::Label,
}
