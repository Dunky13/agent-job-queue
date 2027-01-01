//! The Learning page's changes: the merge selection and its confirmation, split, reset, the corrections of a group's name and
//! minimums, and the pins of its parameters (the Mac's `LearningSelectionBar`, `LearningConfirmSheet` and the corrections and
//! parameters of `LearningDetailView`). Each change goes through the operation Go already has, with the revision of the answer it
//! was made on: a change made elsewhere since is refused by Go and shown in Go's words, never overwritten, and the person's edits
//! stay in their fields. A merge, a split and a reset ask first; the keyboard reaches every one of them by a button or the row's
//! menu, where the Mac also offers dragging.
//!
//! What a refusal says stays until the person acts (opens a group, reads it again, closes it) or a later change is applied: no
//! read clears it. While a change runs, the reads that would replace the page are not available and their controls are off.

use super::*;
use crate::learning::{Member, Pin, Rules};
use crate::learning_change::{self as change, Change, Draft, Item, Selection, Unit};

/// The widgets of the changes, built once and placed by `LearningPage::new`.
pub(super) struct Changes {
    /// The bar above the list: what a merge will take, Clear and Merge….
    pub bar: gtk::Box,
    pub bar_text: gtk::Label,
    pub clear: gtk::Button,
    pub merge: gtk::Button,
    /// The line under the list that says how a merge starts.
    pub hint: gtk::Label,
    /// What a change said, beside the list and in the group, where only one of them shows (see `place_notices`).
    pub ok: Notice,
    pub change_error: Notice,
    pub group_ok: Notice,
    pub group_change_error: Notice,
    /// "Back to <group>", after a workload was split out of it.
    pub back: gtk::Button,
    pub corrections: adw::PreferencesGroup,
    pub name: adw::EntryRow,
    pub memory: adw::EntryRow,
    pub unit: gtk::DropDown,
    pub cpu: adw::EntryRow,
    pub save: gtk::Button,
    pub working: gtk::Spinner,
    pub footer: gtk::Box,
    pub reset: gtk::Button,
    pub confirming: RefCell<Option<adw::AlertDialog>>,
    pub unit_now: Cell<Unit>,
    /// The menu that is open, dropped when it closes.
    pub popup: RefCell<Option<gtk::PopoverMenu>>,
    /// Each workload's add button, so the selection can mark them without drawing the group again.
    pub member_toggles: RefCell<Vec<(String, gtk::ToggleButton)>>,
}

fn flat(label: &str) -> gtk::Button {
    let button = gtk::Button::builder()
        .label(label)
        .css_classes(["flat"])
        .valign(gtk::Align::Center)
        .build();
    named(&button, label);
    button
}

impl Changes {
    pub fn new() -> Self {
        let bar_text = label(&["callout"]);
        bar_text.set_hexpand(true);
        bar_text.set_wrap(false);
        bar_text.set_ellipsize(gtk::pango::EllipsizeMode::End);
        let clear = gtk::Button::builder().label(copy::CLEAR).build();
        let merge = gtk::Button::builder()
            .label(copy::MERGE_BUTTON)
            .css_classes(["suggested-action"])
            .tooltip_text("Choose the group to keep and merge the rest of the selection into it")
            .build();
        named(&clear, copy::CLEAR);
        named(&merge, copy::MERGE_BUTTON);
        clear.set_widget_name("bar-clear");
        merge.set_widget_name("bar-merge");
        let bar = gtk::Box::builder()
            .spacing(8)
            .visible(false)
            .css_classes(["aq-selection-bar"])
            .margin_start(12)
            .margin_end(12)
            .margin_bottom(8)
            .build();
        let mark = gtk::Image::builder()
            .icon_name("object-select-symbolic")
            .accessible_role(gtk::AccessibleRole::Presentation)
            .build();
        for widget in [
            mark.upcast_ref::<gtk::Widget>(),
            bar_text.upcast_ref(),
            clear.upcast_ref(),
            merge.upcast_ref(),
        ] {
            bar.append(widget);
        }
        let hint = caption();
        hint.set_label(copy::MERGE_HINT);
        hint.set_margin_top(8);
        hint.set_xalign(0.0);
        let ok = |side: &Notice| {
            side.root.set_margin_start(12);
            side.root.set_margin_end(12);
            side.root.set_margin_bottom(8);
        };
        let done = || {
            Notice::with_icon("object-select-symbolic", Tone::Positive, None)
                .announcing(gtk::AccessibleAnnouncementPriority::Medium)
        };
        let (ok_list, change_error) = (done(), Notice::new(Tone::Critical, None));
        ok(&ok_list);
        ok(&change_error);
        let (group_ok, group_change_error) = (done(), Notice::new(Tone::Critical, None));
        for notice in [&group_ok, &group_change_error] {
            notice.root.add_css_class("aq-pane-notice");
        }
        let back = gtk::Button::builder()
            .css_classes(["link", "aq-link", "caption"])
            .halign(gtk::Align::Start)
            .margin_start(18)
            .visible(false)
            .build();
        let name = adw::EntryRow::builder().title(copy::NAME).build();
        let memory = adw::EntryRow::builder().title(copy::MINIMUM_RAM).build();
        let cpu = adw::EntryRow::builder().title(copy::MINIMUM_CPU).build();
        for (row, field, words) in [
            (&name, "field-name", copy::NAME),
            (&memory, "field-memory", copy::MINIMUM_RAM),
            (&cpu, "field-cpu", copy::MINIMUM_CPU),
        ] {
            row.set_widget_name(field);
            named(row, words);
        }
        let unit = gtk::DropDown::from_strings(&["GiB", "MiB"]);
        unit.set_valign(gtk::Align::Center);
        named(&unit, copy::RAM_UNIT);
        unit.set_tooltip_text(Some(copy::RAM_UNIT));
        unit.set_widget_name("field-unit");
        memory.add_suffix(&unit);
        let cores = label(&["caption", secondary().as_str()]);
        cores.set_label("cores");
        cores.set_valign(gtk::Align::Center);
        cpu.add_suffix(&cores);
        let corrections = adw::PreferencesGroup::builder()
            .title(copy::CORRECTIONS)
            .build();
        corrections.set_description(Some(copy::MINIMUMS_NOTE));
        for row in [&name, &memory, &cpu] {
            corrections.add(row);
        }
        let save = gtk::Button::builder().label(copy::SAVE).build();
        named(&save, copy::SAVE);
        save.set_widget_name("save");
        let working = gtk::Spinner::new();
        working.set_visible(false);
        named(&working, "Applying the change…");
        let save_row = gtk::Box::builder().spacing(8).margin_top(6).build();
        save_row.append(&save);
        save_row.append(&working);
        corrections.add(&save_row);
        let reset = gtk::Button::builder()
            .label(copy::RESET_BUTTON)
            .css_classes(["destructive-action"])
            .halign(gtk::Align::Start)
            .build();
        named(&reset, copy::RESET_BUTTON);
        reset.set_widget_name("reset");
        let footer = gtk::Box::builder().spacing(8).build();
        footer.append(&reset);
        Self {
            bar,
            bar_text,
            clear,
            merge,
            hint,
            ok: ok_list,
            change_error,
            group_ok,
            group_change_error,
            back,
            corrections,
            name,
            memory,
            unit,
            cpu,
            save,
            working,
            footer,
            reset,
            confirming: RefCell::default(),
            unit_now: Cell::new(Unit::Gib),
            popup: RefCell::default(),
            member_toggles: RefCell::default(),
        }
    }
}

/// An item of a row's menu: its words, the action it runs and the group or workload it is about.
struct Entry {
    label: &'static str,
    action: &'static str,
    target: String,
}

/// What a merge says it will do, with the items it takes: the text the question shows and the text it changes to when another
/// group is chosen to keep (one function, so the two cannot differ from what is sent).
fn merge_text(reviewed: &Selection, kept: &Item) -> String {
    let mut lines = vec![copy::MERGE_EFFECT.replace("{}", &kept.label), String::new()];
    for item in reviewed.items() {
        let note = if item.identity == kept.identity {
            copy::KEPT
        } else if reviewed.moves_with_its_group(item) {
            copy::MOVES_WITH_GROUP
        } else {
            ""
        };
        lines.push(format!(
            "{}: {}{note}",
            if item.is_group {
                copy::GROUP
            } else {
                copy::WORKLOAD
            },
            item.label
        ));
    }
    lines.join("\n")
}

impl LearningPage {
    /// Whether a change can be made now: a group is on screen and nothing is reading or changing it. A read of the list does not
    /// count: it never replaces the group (a group chosen meanwhile is read by its own request, which does), and turning the
    /// buttons off for it would take keyboard focus from the one that has it.
    pub(super) fn can_save(&self) -> bool {
        let state = self.state.borrow();
        !state.mutating && !state.members_loading && !state.detail_loading && state.detail.is_some()
    }

    /// Whether the fields hold corrections that were not saved.
    pub(super) fn has_unsaved(&self) -> bool {
        let state = self.state.borrow();
        state
            .detail
            .as_ref()
            .is_some_and(|detail| self.with_draft(|draft| change::is_unsaved(detail, draft)))
    }

    fn can_merge(&self) -> bool {
        let state = self.state.borrow();
        !state.detail_loading
            && !state.mutating
            && !state.members_loading
            && !state.merge.is_empty()
    }

    /// Go's limits and sentences, from the list or the group on screen.
    fn rules(&self) -> Option<Rules> {
        let state = self.state.borrow();
        state
            .catalog
            .as_ref()
            .map(|c| c.rules.clone())
            .or_else(|| state.detail.as_ref().map(|d| d.rules.clone()))
    }

    pub(super) fn connect_changes(self: &Rc<Self>) {
        let c = &self.changes;
        let weak = Rc::downgrade(self);
        let on = |f: fn(&Rc<LearningPage>)| {
            let weak = weak.clone();
            move |_: &gtk::Button| {
                if let Some(page) = weak.upgrade() {
                    f(&page);
                }
            }
        };
        c.clear.connect_clicked(on(|page| {
            if page.state.borrow().mutating {
                return;
            }
            // Focus goes to the first group that was picked, since the bar it was on is gone.
            let first = page
                .state
                .borrow()
                .merge
                .items()
                .first()
                .map(|item| item.source_group.clone());
            page.state.borrow_mut().merge.clear();
            page.render_changes();
            if let Some(id) = first {
                page.focus_row(&id);
            }
        }));
        c.merge.connect_clicked(on(|page| page.ask_merge(None)));
        c.save.connect_clicked(on(Self::save));
        c.reset.connect_clicked(on(Self::ask_reset));
        c.back.connect_clicked(on(|page| {
            let from = page.state.borrow().ungrouped_from.clone();
            if let Some((id, _)) = from {
                page.select(&id, false);
            }
        }));
        for row in [&c.name, &c.memory, &c.cpu] {
            row.connect_entry_activated({
                let weak = Rc::downgrade(self);
                move |_| {
                    if let Some(page) = weak.upgrade() {
                        page.save();
                    }
                }
            });
        }
        // The outcome of a change is told where the person is looking: again when the pane comes or goes, the window changes
        // width, or the place it is in comes on screen.
        let place = {
            let weak = Rc::downgrade(self);
            move || {
                if let Some(page) = weak.upgrade() {
                    page.place_notices();
                }
            }
        };
        self.widget.connect_show_sidebar_notify({
            let place = place.clone();
            move |_| place()
        });
        self.widget.connect_collapsed_notify({
            let place = place.clone();
            move |_| place()
        });
        for notice in [&c.ok, &c.change_error, &c.group_ok, &c.group_change_error] {
            let place = place.clone();
            notice.root.connect_map(move |_| place());
        }
        // A unit that changes rewrites the memory field in the new unit, as the Mac's picker does; a field that is not a number
        // is left as it is.
        c.unit.connect_selected_notify({
            let weak = Rc::downgrade(self);
            move |drop| {
                let Some(page) = weak.upgrade() else { return };
                let unit = Unit::ALL[drop.selected().min(1) as usize];
                let before = page.changes.unit_now.replace(unit);
                let moved = page.state.borrow().detail.as_ref().and_then(|detail| {
                    change::switch_unit(detail, page.changes.memory.text().as_str(), before, unit)
                });
                if before != unit
                    && let Some(text) = moved
                {
                    page.changes.memory.set_text(&text);
                }
            }
        });
    }

    fn focus_row(&self, id: &str) {
        if !self.widget.is_mapped() {
            return;
        }
        if let Some((_, row)) = self.rows.borrow().iter().find(|(r, _)| r == id) {
            row.grab_focus();
        }
    }

    // ---- The selection -------------------------------------------------------------------------------------------

    pub(super) fn group_item(&self, profile: &Profile) -> Item {
        let revision = self
            .state
            .borrow()
            .catalog
            .as_ref()
            .map_or(0, |c| c.revision);
        Item::group(&profile.id, &profile.label, revision)
    }

    fn member_item(detail: &Detail, member: &Member) -> Item {
        Item::workload(
            &member.family,
            &member.label,
            &detail.profile.id,
            detail.revision,
        )
    }

    /// Adds the item to the merge, or takes it out. A click that cannot be taken now (a change is on its way, or Go's
    /// sentence refuses the item) leaves the button as the selection says it is.
    pub(super) fn toggle(self: &Rc<Self>, item: &Item) {
        // A list being read does not stop a click: each item carries its own revision, and Go refuses one that went stale. Only
        // a change on its way does, and its buttons are off then.
        let busy = self.state.borrow().mutating;
        if let (false, Some(rules)) = (busy, self.rules()) {
            let result = self.state.borrow_mut().merge.toggle(item, &rules);
            if let Err(sentence) = result {
                self.refuse(sentence);
            }
        }
        self.render_changes();
    }

    /// Draws everything that depends on the state of the page, in one place: the bar, the add buttons, the buttons that act on
    /// the group, the controls of the list that a change turns off, the back link and the notices. It runs whenever any part of
    /// the state changes, whatever order the answers arrive in.
    pub(super) fn render_changes(&self) {
        let c = &self.changes;
        let (summary, empty, picked, mutating, back) = {
            let state = self.state.borrow();
            (
                state.merge.summary(),
                state.merge.is_empty(),
                state.merge.items().iter().map(Item::id).collect::<Vec<_>>(),
                state.mutating,
                state
                    .ungrouped_from
                    .clone()
                    .filter(|(id, _)| state.detail.as_ref().is_some_and(|d| d.profile.id != *id)),
            )
        };
        let (can, can_merge) = (self.can_save(), self.can_merge());
        c.bar.set_visible(!empty);
        c.bar_text.set_label(&summary);
        c.merge.set_sensitive(can_merge);
        c.clear.set_sensitive(!mutating);
        c.save.set_sensitive(can);
        c.reset.set_sensitive(can);
        c.corrections.set_sensitive(!mutating);
        c.working.set_visible(mutating);
        c.working.set_spinning(mutating);
        // The buttons that act on the group are on while a change can be made.
        for widget in self.gated.borrow().iter() {
            widget.set_sensitive(can);
        }
        // A change on its way turns off what would read over it, as the Mac's filter bar and pager are.
        for widget in [
            self.search.upcast_ref::<gtk::Widget>(),
            self.significant.upcast_ref(),
            self.drops[0].upcast_ref(),
            self.drops[1].upcast_ref(),
            self.drops[2].upcast_ref(),
            self.reload.upcast_ref(),
        ] {
            widget.set_sensitive(!mutating);
        }
        if mutating {
            self.previous.set_sensitive(false);
            self.next.set_sensitive(false);
        }
        for (id, toggle) in self.toggles.borrow().iter() {
            let on = picked.contains(&format!("group:{id}"));
            toggle.set_active(on);
            toggle.set_sensitive(!mutating);
            Self::mark_toggle(toggle, on);
        }
        for (family, toggle) in c.member_toggles.borrow().iter() {
            let on = picked.contains(&format!("workload:{family}"));
            toggle.set_active(on);
            toggle.set_sensitive(!mutating);
            Self::mark_toggle(toggle, on);
        }
        match back {
            Some((_, label)) => {
                let words = copy::BACK.replace("{}", &label);
                c.back.set_label(&words);
                named(&c.back, &words);
                c.back.set_visible(true);
            }
            None => c.back.set_visible(false),
        }
        self.place_notices();
    }

    pub(super) fn mark_toggle(toggle: &gtk::ToggleButton, on: bool) {
        let words = if on {
            copy::REMOVE_FROM_MERGE
        } else {
            copy::ADD_TO_MERGE
        };
        toggle.set_icon_name(if on {
            "object-select-symbolic"
        } else {
            "list-add-symbolic"
        });
        toggle.set_tooltip_text(Some(words));
        named(toggle, words);
    }

    /// What a change said shows where the person is looking: beside the list, or in the group when a narrow window covers the
    /// list. Only the shown one is told to a screen reader, so a sentence is heard once, and a success has its own count so two
    /// in a row are both heard.
    fn place_notices(&self) {
        let c = &self.changes;
        let (error, ok, errors, oks) = {
            let state = self.state.borrow();
            (
                state.change_error.clone(),
                state.ok.clone(),
                state.change_events,
                state.ok_events,
            )
        };
        // Where the person is looking: the group's pane when it covers the list, else the list's side.
        let in_group = self.widget.shows_sidebar() && self.collapsed();
        let (error_at, ok_at) = if in_group {
            (&c.group_change_error, &c.group_ok)
        } else {
            (&c.change_error, &c.ok)
        };
        let (error_off, ok_off) = if in_group {
            (&c.change_error, &c.ok)
        } else {
            (&c.group_change_error, &c.group_ok)
        };
        error_off.show(None);
        ok_off.show(None);
        error_at.show(error.as_deref());
        ok_at.show(ok.as_deref());
        if let Some(text) = error {
            self.tell(&error_at.root, &text, 3, errors);
        }
        if let Some(text) = ok {
            self.tell_ok(&ok_at.root, &text, oks);
        }
    }

    /// A success is told at a lower urgency than a failure, and is not counted as one.
    fn tell_ok(&self, on: &impl IsA<gtk::Widget>, text: &str, event: u64) {
        if event > self.told[4].get() && on.is_mapped() {
            self.told[4].set(event);
            announce(on, text, gtk::AccessibleAnnouncementPriority::Medium);
            self.successes.borrow_mut().push(text.to_string());
        }
    }

    // ---- The buttons of a row ------------------------------------------------------------------------------------

    /// A group row's add button.
    pub(super) fn group_toggle(self: &Rc<Self>, profile: &Profile) -> gtk::ToggleButton {
        let toggle = gtk::ToggleButton::builder()
            .valign(gtk::Align::Center)
            .css_classes(["flat", "circular"])
            .build();
        let on = self
            .state
            .borrow()
            .merge
            .contains(&self.group_item(profile));
        toggle.set_active(on);
        Self::mark_toggle(&toggle, on);
        let (weak, id, profile) = (Rc::downgrade(self), profile.id.clone(), profile.clone());
        toggle.connect_clicked(move |_| {
            if let Some(page) = weak.upgrade() {
                let item = page.group_item(&profile);
                page.toggle(&item);
            }
        });
        let mut toggles = self.toggles.borrow_mut();
        toggles.retain(|(_, t)| t.parent().is_some());
        toggles.push((id, toggle.clone()));
        drop(toggles);
        toggle
    }

    /// A workload's add and split buttons.
    pub(super) fn member_actions(self: &Rc<Self>, detail: &Detail, member: &Member) -> gtk::Box {
        let item = Self::member_item(detail, member);
        let picked = self.state.borrow().merge.contains(&item);
        let toggle = gtk::ToggleButton::builder()
            .valign(gtk::Align::Center)
            .css_classes(["flat", "circular"])
            .active(picked)
            .build();
        Self::mark_toggle(&toggle, picked);
        toggle.set_widget_name(&format!("member-pick:{}", member.family));
        self.changes
            .member_toggles
            .borrow_mut()
            .push((member.family.clone(), toggle.clone()));
        let weak = Rc::downgrade(self);
        toggle.connect_clicked({
            let (weak, item) = (weak.clone(), item.clone());
            move |_| {
                if let Some(page) = weak.upgrade() {
                    page.toggle(&item);
                }
            }
        });
        let actions = gtk::Box::builder()
            .spacing(2)
            .valign(gtk::Align::Start)
            .build();
        actions.append(&toggle);
        if detail.profile.member_count > 1 {
            let split = gtk::Button::builder()
                .icon_name("go-top-symbolic")
                .css_classes(["flat", "circular"])
                .valign(gtk::Align::Center)
                .tooltip_text(copy::SPLIT_OUT)
                .build();
            named(&split, copy::SPLIT_OUT);
            split.set_widget_name(&format!("member-split:{}", member.family));
            self.gated.borrow_mut().push(split.clone().upcast());
            let (weak, family, label) = (weak, member.family.clone(), member.label.clone());
            split.connect_clicked(move |_| {
                if let Some(page) = weak.upgrade() {
                    page.ask_split(&family, &label);
                }
            });
            actions.append(&split);
        }
        actions
    }

    /// A parameter's buttons: pin it or ignore it, or let the runs decide again.
    pub(super) fn pin_buttons(
        self: &Rc<Self>,
        finding: &crate::learning::Significance,
    ) -> gtk::Box {
        let row = gtk::Box::builder()
            .spacing(4)
            .valign(gtk::Align::Start)
            .build();
        let choices: &[(&str, &str, Option<Pin>)] = match finding.pinned {
            Some(Pin::Ignored) => &[(copy::STOP_IGNORING, copy::UNPIN_HELP, None)],
            Some(Pin::Significant) => &[(copy::UNPIN, copy::UNPIN_HELP, None)],
            None => &[
                (copy::PIN, copy::PIN_HELP, Some(Pin::Significant)),
                (copy::IGNORE, copy::IGNORE_HELP, Some(Pin::Ignored)),
            ],
        };
        for (index, (text, help, pin)) in choices.iter().enumerate() {
            let button = flat(text);
            button.add_css_class("caption");
            button.set_tooltip_text(Some(help));
            // The accessible name says which parameter, which the button's own word does not.
            named(&button, &format!("{text} {}", finding.feature));
            // Named by its place, so focus goes to the parameter's first button again after it changed from Pin to Unpin.
            button.set_widget_name(&format!("pin:{}:{index}", finding.feature));
            self.gated.borrow_mut().push(button.clone().upcast());
            let (weak, feature, pin) = (Rc::downgrade(self), finding.feature.clone(), *pin);
            button.connect_clicked(move |_| {
                if let Some(page) = weak.upgrade() {
                    page.pin(&feature, pin);
                }
            });
            row.append(&button);
        }
        row
    }

    // ---- The menu ------------------------------------------------------------------------------------------------

    /// Opens a menu with a secondary click, a long press, the Menu key or Shift+F10, as the Queue's rows do.
    fn menu_triggers(
        self: &Rc<Self>,
        on: &impl IsA<gtk::Widget>,
        open: impl Fn(&Rc<LearningPage>, Option<(f64, f64)>) + Clone + 'static,
    ) {
        let weak = Rc::downgrade(self);
        let click = gtk::GestureClick::builder()
            .button(gtk::gdk::BUTTON_SECONDARY)
            .build();
        click.connect_pressed({
            let (weak, open) = (weak.clone(), open.clone());
            move |gesture, _, x, y| {
                if let Some(page) = weak.upgrade() {
                    gesture.set_state(gtk::EventSequenceState::Claimed);
                    open(&page, Some((x, y)));
                }
            }
        });
        on.add_controller(click);
        let press = gtk::GestureLongPress::new();
        press.connect_pressed({
            let (weak, open) = (weak.clone(), open.clone());
            move |gesture, x, y| {
                if let Some(page) = weak.upgrade() {
                    gesture.set_state(gtk::EventSequenceState::Claimed);
                    open(&page, Some((x, y)));
                }
            }
        });
        on.add_controller(press);
        let keys = gtk::ShortcutController::new();
        for trigger in ["Menu", "<Shift>F10"] {
            let (weak, open) = (weak.clone(), open.clone());
            keys.add_shortcut(gtk::Shortcut::new(
                gtk::ShortcutTrigger::parse_string(trigger),
                Some(gtk::CallbackAction::new(move |_, _| {
                    if let Some(page) = weak.upgrade() {
                        open(&page, None);
                    }
                    glib::Propagation::Stop
                })),
            ));
        }
        on.add_controller(keys);
    }

    /// A press on a row with these keys held: with Ctrl it picks the row for a merge, or drops it, as the Mac's
    /// Command-click does. Answers whether the press was taken, so a plain click still opens the group.
    fn pick_click(self: &Rc<Self>, item: Option<Item>, state: gtk::gdk::ModifierType) -> bool {
        match item {
            Some(item) if state.contains(gtk::gdk::ModifierType::CONTROL_MASK) => {
                self.toggle(&item);
                true
            }
            _ => false,
        }
    }

    /// Hands a primary press on `on` to `pick_click`, before the row or the list hears it. A press on one of the row's own
    /// buttons stays the button's.
    fn pick_triggers(
        self: &Rc<Self>,
        on: &impl IsA<gtk::Widget>,
        item: impl Fn(&Rc<LearningPage>) -> Option<Item> + 'static,
    ) {
        let weak = Rc::downgrade(self);
        let click = gtk::GestureClick::builder()
            .button(gtk::gdk::BUTTON_PRIMARY)
            .propagation_phase(gtk::PropagationPhase::Capture)
            .build();
        click.connect_pressed(move |gesture, _, x, y| {
            let on_button = gesture
                .widget()
                .and_then(|row| row.pick(x, y, gtk::PickFlags::DEFAULT))
                .is_some_and(|hit| {
                    hit.is::<gtk::Button>() || hit.ancestor(gtk::Button::static_type()).is_some()
                });
            if let Some(page) = weak.upgrade()
                && !on_button
                && page.pick_click(item(&page), gesture.current_event_state())
            {
                gesture.set_state(gtk::EventSequenceState::Claimed);
            }
        });
        on.add_controller(click);
    }

    pub(super) fn row_menu(self: &Rc<Self>, row: &gtk::ListBoxRow) {
        let id = row.widget_name().to_string();
        self.pick_triggers(row, move |page| page.menu_group(&id));
        let weak = row.downgrade();
        self.menu_triggers(row, move |page, at| {
            if let Some(row) = weak.upgrade() {
                page.group_menu(&row, at);
            }
        });
    }

    pub(super) fn member_row_menu(self: &Rc<Self>, row: &gtk::Box, family: &str) {
        let picked = family.to_string();
        self.pick_triggers(row, move |page| page.menu_member(&picked));
        let (weak, family) = (row.downgrade(), family.to_string());
        self.menu_triggers(row, move |page, at| {
            if let Some(row) = weak.upgrade() {
                page.member_menu(row.upcast_ref(), &family, at);
            }
        });
    }

    /// The context menu of a group's row.
    pub(super) fn group_menu(self: &Rc<Self>, row: &gtk::ListBoxRow, at: Option<(f64, f64)>) {
        let id = row.widget_name().to_string();
        let (picked, others) = {
            let state = self.state.borrow();
            let Some(catalog) = state.catalog.as_ref() else {
                return;
            };
            let Some(profile) = catalog.profiles.iter().find(|p| p.id == id) else {
                return;
            };
            let item = Item::group(&profile.id, &profile.label, catalog.revision);
            let picked = state.merge.contains(&item);
            let others = state.merge.items().iter().any(|i| i.id() != item.id());
            (picked, others)
        };
        let mut entries = vec![
            Entry {
                label: copy::SHOW_GROUP_ITEM,
                action: "show",
                target: id.clone(),
            },
            Entry {
                label: if picked {
                    copy::REMOVE_ITEM
                } else {
                    copy::ADD_ITEM
                },
                action: "toggle",
                target: id.clone(),
            },
        ];
        if others {
            entries.push(Entry {
                label: copy::MERGE_INTO_ITEM,
                action: "merge-into",
                target: id,
            });
        }
        self.popup(row.upcast_ref(), &entries, at);
    }

    /// The same for a workload.
    pub(super) fn member_menu(
        self: &Rc<Self>,
        on: &gtk::Widget,
        family: &str,
        at: Option<(f64, f64)>,
    ) {
        let (picked, many) = {
            let state = self.state.borrow();
            let Some(detail) = state.detail.as_ref() else {
                return;
            };
            let Some(member) = detail.members.iter().find(|m| m.family == family) else {
                return;
            };
            (
                state.merge.contains(&Self::member_item(detail, member)),
                detail.profile.member_count > 1,
            )
        };
        let mut entries = vec![Entry {
            label: if picked {
                copy::REMOVE_ITEM
            } else {
                copy::ADD_ITEM
            },
            action: "toggle-member",
            target: family.into(),
        }];
        if many {
            entries.push(Entry {
                label: copy::SPLIT_ITEM,
                action: "split",
                target: family.into(),
            });
        }
        self.popup(on, &entries, at);
    }

    fn popup(self: &Rc<Self>, on: &gtk::Widget, entries: &[Entry], at: Option<(f64, f64)>) {
        let menu = gio::Menu::new();
        for entry in entries {
            let item = gio::MenuItem::new(Some(entry.label), None);
            item.set_action_and_target_value(
                Some(&format!("learning.{}", entry.action)),
                Some(&entry.target.to_variant()),
            );
            menu.append_item(&item);
        }
        let popover = gtk::PopoverMenu::from_model(Some(&menu));
        popover.set_has_arrow(false);
        popover.set_halign(gtk::Align::Start);
        popover.set_parent(on);
        popover.set_pointing_to(
            at.map(|(x, y)| gtk::gdk::Rectangle::new(x as i32, y as i32, 1, 1))
                .as_ref(),
        );
        let weak = Rc::downgrade(self);
        popover.connect_closed(move |popover| {
            // Taken off its row once it is gone, but not inside its own signal.
            let popover = popover.clone();
            if let Some(page) = weak.upgrade() {
                let mut open = page.changes.popup.borrow_mut();
                if open.as_ref() == Some(&popover) {
                    open.take();
                }
            }
            glib::idle_add_local_once(move || popover.unparent());
        });
        popover.popup();
        if let Some(old) = self.changes.popup.replace(Some(popover)) {
            old.popdown();
        }
    }

    /// The actions the menus run.
    pub(super) fn install_actions(self: &Rc<Self>) {
        let group = gio::SimpleActionGroup::new();
        let add = |name: &str, run: fn(&Rc<LearningPage>, &str)| {
            let action = gio::SimpleAction::new(name, Some(glib::VariantTy::STRING));
            let weak = Rc::downgrade(self);
            action.connect_activate(move |_, target| {
                if let (Some(page), Some(target)) = (weak.upgrade(), target.and_then(|t| t.str())) {
                    run(&page, target);
                }
            });
            group.add_action(&action);
        };
        add("show", |page, id| page.opened_from(id));
        add("toggle", |page, id| {
            if let Some(item) = page.menu_group(id) {
                page.toggle(&item);
            }
        });
        add("merge-into", |page, id| {
            if let Some(item) = page.menu_group(id) {
                if !page.state.borrow().merge.contains(&item) {
                    page.toggle(&item);
                }
                if page.state.borrow().merge.contains(&item) {
                    page.ask_merge(Some(id.to_string()));
                }
            }
        });
        add("toggle-member", |page, family| {
            if let Some(item) = page.menu_member(family) {
                page.toggle(&item);
            }
        });
        add("split", |page, family| {
            let label = page.state.borrow().detail.as_ref().and_then(|d| {
                d.members
                    .iter()
                    .find(|m| m.family == family)
                    .map(|m| m.label.clone())
            });
            if let Some(label) = label {
                page.ask_split(family, &label);
            }
        });
        self.widget.insert_action_group("learning", Some(&group));
    }

    fn menu_group(&self, id: &str) -> Option<Item> {
        self.state.borrow().catalog.as_ref().and_then(|c| {
            c.profiles
                .iter()
                .find(|p| p.id == id)
                .map(|p| Item::group(id, &p.label, c.revision))
        })
    }

    /// A workload of the group on screen, for the menu and for Ctrl+click.
    fn menu_member(&self, family: &str) -> Option<Item> {
        self.state.borrow().detail.as_ref().and_then(|d| {
            d.members
                .iter()
                .find(|m| m.family == family)
                .map(|m| Self::member_item(d, m))
        })
    }

    // ---- Asking first --------------------------------------------------------------------------------------------

    fn ask(
        self: &Rc<Self>,
        title: &str,
        body: &str,
        accept: &str,
        destructive: bool,
    ) -> adw::AlertDialog {
        let dialog = adw::AlertDialog::new(Some(title), Some(body));
        dialog.add_response("cancel", copy::CANCEL);
        dialog.add_response("accept", accept);
        dialog.set_response_appearance(
            "accept",
            if destructive {
                adw::ResponseAppearance::Destructive
            } else {
                adw::ResponseAppearance::Suggested
            },
        );
        // Destructive is never the default button (spec section 2); a change that shares learning asks the same care.
        dialog.set_default_response(Some("cancel"));
        dialog.set_close_response("cancel");
        dialog
    }

    fn present(self: &Rc<Self>, dialog: &adw::AlertDialog) {
        *self.changes.confirming.borrow_mut() = Some(dialog.clone());
        // A question closes before it answers: libadwaita gives focus back to the button that asked and then says `closed`, and
        // only then the response. A redraw may have replaced that button, so focus goes to the control of the same name.
        let from = self.focus_name();
        dialog.connect_closed({
            let weak = Rc::downgrade(self);
            move |_| {
                if let Some(page) = weak.upgrade() {
                    page.restore_focus(from.as_deref());
                }
            }
        });
        dialog.connect_response(None, {
            let weak = Rc::downgrade(self);
            move |_, _| {
                if let Some(page) = weak.upgrade() {
                    page.changes.confirming.borrow_mut().take();
                }
            }
        });
        dialog.present(Some(&self.widget));
    }

    /// The question before a merge: which group to keep, and what happens, with the selection as it was reviewed.
    pub(super) fn ask_merge(self: &Rc<Self>, preset: Option<String>) {
        if !self.can_merge() {
            return;
        }
        let reviewed = self.state.borrow().merge.clone();
        let targets: Vec<Item> = reviewed.targets().into_iter().cloned().collect();
        let count = i64::try_from(
            reviewed
                .items()
                .iter()
                .filter(|item| !reviewed.moves_with_its_group(item))
                .count(),
        )
        .unwrap_or(0);
        let title = copy::MERGE_TITLE.replace("{}", &learning::plural(count, "item"));
        if targets.is_empty() {
            let dialog = self.ask(&title, copy::MERGE_NEEDS_TARGET, copy::MERGE, false);
            dialog.set_response_enabled("accept", false);
            self.present(&dialog);
            return;
        }
        let keep = preset
            .and_then(|id| targets.iter().position(|t| t.identity == id))
            .unwrap_or(0);
        let dialog = self.ask(
            &title,
            &merge_text(&reviewed, &targets[keep]),
            copy::MERGE,
            false,
        );
        let names: Vec<&str> = targets.iter().map(|t| t.label.as_str()).collect();
        let chooser = gtk::DropDown::from_strings(&names);
        chooser.set_selected(u32::try_from(keep).unwrap_or(0));
        named(&chooser, copy::KEEP);
        chooser.set_tooltip_text(Some(copy::KEEP));
        let row = gtk::Box::builder().spacing(8).build();
        row.append(&gtk::Label::new(Some(copy::KEEP)));
        row.append(&chooser);
        dialog.set_extra_child(Some(&row));
        chooser.connect_selected_notify({
            let (dialog, targets, reviewed) = (dialog.clone(), targets.clone(), reviewed.clone());
            move |chooser| {
                if let Some(kept) = targets.get(chooser.selected() as usize) {
                    dialog.set_body(&merge_text(&reviewed, kept));
                }
            }
        });
        dialog.connect_response(Some("accept"), {
            let (weak, chooser) = (Rc::downgrade(self), chooser.clone());
            move |_, _| {
                if let Some(page) = weak.upgrade()
                    && let Some(kept) = targets.get(chooser.selected() as usize)
                {
                    page.merge_reviewed(&reviewed, &kept.identity);
                }
            }
        });
        self.present(&dialog);
    }

    /// The merge, refused if the selection changed under the question or the corrections are unsaved. A confirmed question always
    /// sends or says why not.
    fn merge_reviewed(self: &Rc<Self>, reviewed: &Selection, target: &str) {
        let Some(rules) = self.rules() else {
            return self.refuse(copy::BUSY.into());
        };
        if !self.can_merge() {
            return self.refuse(if self.state.borrow().merge.is_empty() {
                rules.need_other
            } else {
                copy::BUSY.into()
            });
        }
        let current = self.state.borrow().merge.clone();
        if self.has_unsaved() {
            return self.refuse(rules.draft_unsaved);
        }
        if current != *reviewed {
            return self.refuse(rules.selection_changed);
        }
        match change::combine(&current, target, &rules) {
            Ok(change) => self.mutate(change, None),
            Err(sentence) => self.refuse(sentence),
        }
    }

    pub(super) fn ask_split(self: &Rc<Self>, family: &str, label: &str) {
        if !self.can_save() {
            return;
        }
        let (source, revision) = {
            let state = self.state.borrow();
            let Some(detail) = state.detail.as_ref() else {
                return;
            };
            (detail.profile.id.clone(), detail.revision)
        };
        let dialog = self.ask(
            copy::SPLIT_TITLE,
            &copy::SPLIT_BODY.replace("{}", label),
            copy::SPLIT,
            false,
        );
        let (weak, family) = (Rc::downgrade(self), family.to_string());
        dialog.connect_response(Some("accept"), move |_, _| {
            if let Some(page) = weak.upgrade() {
                page.confirmed(&source, revision, |detail| {
                    change::split(detail, &family).map(|change| {
                        let returns =
                            Some((detail.profile.id.clone(), detail.profile.label.clone()));
                        (change, returns)
                    })
                });
            }
        });
        self.present(&dialog);
    }

    pub(super) fn ask_reset(self: &Rc<Self>) {
        if !self.can_save() {
            return;
        }
        let (source, revision) = {
            let state = self.state.borrow();
            let Some(detail) = state.detail.as_ref() else {
                return;
            };
            (detail.profile.id.clone(), detail.revision)
        };
        let dialog = self.ask(copy::RESET_TITLE, copy::RESET_BODY, copy::RESET, true);
        let weak = Rc::downgrade(self);
        dialog.connect_response(Some("accept"), move |_, _| {
            if let Some(page) = weak.upgrade() {
                page.confirmed(&source, revision, |detail| {
                    Some((change::reset(detail), None))
                });
            }
        });
        self.present(&dialog);
    }

    /// Sends a confirmed change only if the group is still the one, at the revision, the question was asked about; else says why
    /// not, in Go's sentence from the list's rules or the group's.
    fn confirmed(
        self: &Rc<Self>,
        source: &str,
        revision: i64,
        make: impl FnOnce(&Detail) -> Option<(Change, Option<(String, String)>)>,
    ) {
        let rules = self.rules();
        let (still, detail) = {
            let state = self.state.borrow();
            (
                state.selected.as_deref() == Some(source)
                    && state
                        .detail
                        .as_ref()
                        .is_some_and(|d| d.revision == revision),
                state.detail.clone(),
            )
        };
        if !still {
            return self.refuse(rules.map_or_else(|| copy::BUSY.into(), |r| r.workload_changed));
        }
        if !self.can_save() {
            return self.refuse(copy::BUSY.into());
        }
        match detail.and_then(|d| make(&d)) {
            Some((change, returns)) => self.mutate(change, returns),
            None => self.refuse(rules.map_or_else(|| copy::BUSY.into(), |r| r.workload_changed)),
        }
    }

    /// Shows a sentence for a change that was refused before it was sent. It stays until the person acts or a change is applied.
    pub(super) fn refuse(self: &Rc<Self>, sentence: String) {
        {
            let mut state = self.state.borrow_mut();
            state.change_error = Some(sentence);
            state.ok = None;
            state.change_events += 1;
        }
        self.render_changes();
    }

    // ---- Corrections and pins ----------------------------------------------------------------------------------

    fn with_draft<T>(&self, f: impl FnOnce(&Draft) -> T) -> T {
        let c = &self.changes;
        let (name, memory, cpu) = (c.name.text(), c.memory.text(), c.cpu.text());
        f(&Draft {
            label: &name,
            memory: &memory,
            cpu: &cpu,
            unit: c.unit_now.get(),
        })
    }

    /// The fields take the group's name and minimums, as the Mac's draft does whenever a group is read or changed.
    pub(super) fn restore_draft(&self, detail: &Detail) {
        let c = &self.changes;
        let (label, memory, cpu) = change::draft_of(detail, c.unit_now.get());
        c.name.set_text(&label);
        c.memory.set_text(&memory);
        c.cpu.set_text(&cpu);
    }

    pub(super) fn clear_draft(&self) {
        for row in [&self.changes.name, &self.changes.memory, &self.changes.cpu] {
            row.set_text("");
        }
    }

    pub(super) fn save(self: &Rc<Self>) {
        if !self.can_save() {
            return;
        }
        let made = {
            let state = self.state.borrow();
            let Some(detail) = state.detail.as_ref() else {
                return;
            };
            self.with_draft(|draft| change::edit(detail, draft))
        };
        match made {
            Ok(change) => self.mutate(change, None),
            Err(sentence) => self.refuse(sentence),
        }
    }

    fn pin(self: &Rc<Self>, feature: &str, pin: Option<Pin>) {
        if !self.can_save() {
            return;
        }
        let made = self
            .state
            .borrow()
            .detail
            .as_ref()
            .and_then(|detail| change::pin(detail, feature, pin));
        if let Some(change) = made {
            self.mutate(change, None);
        }
    }

    // ---- Sending a change ----------------------------------------------------------------------------------------

    /// Sends the change and reads Go's answer, the group after it. One at a time; the selection, the open group and the list
    /// follow the answer, and a refusal leaves the person's fields as they were.
    fn mutate(self: &Rc<Self>, change: Change, returns: Option<(String, String)>) {
        let (original, selection_generation) = {
            let mut state = self.state.borrow_mut();
            if state.mutating {
                return;
            }
            state.mutating = true;
            // The person is working in this group now: a narrower window does not close it for them.
            state.automatic = false;
            state.member_generation += 1;
            state.members_loading = false;
            (state.selected.clone(), state.select_generation)
        };
        let focus = self.focus_name();
        self.render_status();
        self.render_detail();
        let Some(backend) = self.backend.borrow().clone() else {
            self.state.borrow_mut().mutating = false;
            self.render_changes();
            return;
        };
        let page = Rc::clone(self);
        glib::spawn_future_local(async move {
            let sent = change.clone();
            let result = gio::spawn_blocking(move || backend.change(&sent)).await;
            page.mutated(
                &change,
                returns,
                (original, selection_generation),
                focus,
                result,
            );
        });
    }

    fn mutated(
        self: &Rc<Self>,
        change: &Change,
        returns: Option<(String, String)>,
        before: (Option<String>, u64),
        focus: Option<String>,
        result: Answer<Detail>,
    ) {
        let mut applied = false;
        let mut shown = None;
        {
            let mut state = self.state.borrow_mut();
            state.mutating = false;
            match result {
                Ok(Ok(answer)) if change.accepts(&answer) => {
                    state.merge.clear();
                    state.change_error = None;
                    applied = true;
                    // The group the person was looking at when they asked is still the one they are looking at.
                    if state.selected == before.0 && state.select_generation == before.1 {
                        if change.moves_selection {
                            state.selected = Some(answer.profile.id.clone());
                        }
                        state.ok = answer.message.clone();
                        state.ok_events += 1;
                        match returns {
                            Some(group) => state.ungrouped_from = Some(group),
                            None if change.operation == "combine" => state.ungrouped_from = None,
                            None => {}
                        }
                        shown = Some(answer.clone());
                        state.detail = Some(answer);
                    }
                }
                Ok(Ok(_)) => {
                    state.ok = None;
                    state.change_error = Some(copy::OTHER_WORKLOAD.into());
                    state.change_events += 1;
                }
                Ok(Err(error)) => {
                    state.ok = None;
                    state.change_error =
                        Some(copy::CONFIRM_FAILED.replace("{}", &error.to_string()));
                    state.change_events += 1;
                }
                Err(_) => {
                    state.ok = None;
                    state.change_error = Some(copy::CONFIRM_FAILED.replace("{}", READER_STOPPED));
                    state.change_events += 1;
                }
            }
        }
        // A merge asked from the list opens the group that was kept, as the Mac does; it covers a narrow window's list, so its
        // pane takes focus and the result is told there.
        let opened = shown.is_some() && !self.widget.shows_sidebar();
        if opened {
            self.widget.set_show_sidebar(true);
            *self.opener.borrow_mut() = Some(change.id.clone());
        }
        if let Some(detail) = shown {
            self.restore_draft(&detail);
            // Go answers with the first page of workloads: the search box says so too.
            self.member_search.set_text(&detail.member_page.query);
        }
        self.render_status();
        self.render_list();
        self.render_detail();
        // After a merge the group that was kept is where focus belongs; a bar that was on screen is gone.
        if applied && change.operation == "combine" {
            if opened && self.collapsed() {
                self.focus_close(true);
            } else {
                self.focus_row(&change.id);
            }
        } else {
            self.restore_focus(focus.as_deref());
        }
        // The list is read again after a change, whatever the answer: it may have been applied even when it was not confirmed.
        let (offset, query, filter) = self.wanted();
        self.list_read(offset, query, filter, true, Some(applied));
    }

    // ---- Keeping focus -------------------------------------------------------------------------------------------

    /// The name of the control that has focus in the group, so a redraw can give focus back to the same one: the focused widget
    /// itself or the nearest ancestor of it that has a name of its own (a field's text sits inside its row).
    pub(super) fn focus_name(&self) -> Option<String> {
        let mut widget = self
            .body
            .root()
            .and_downcast::<gtk::Window>()
            .and_then(|window| gtk::prelude::GtkWindowExt::focus(&window))?;
        loop {
            if widget.widget_name() != widget.type_().name() && !widget.widget_name().is_empty() {
                return widget
                    .is_ancestor(&self.body)
                    .then(|| widget.widget_name().to_string());
            }
            widget = widget.parent()?;
            if widget == *self.body.upcast_ref::<gtk::Widget>() {
                return None;
            }
        }
    }

    pub(super) fn restore_focus(&self, name: Option<&str>) {
        // Not into a page the person has left while a change ran.
        let Some(name) = name.filter(|_| self.widget.is_mapped()) else {
            return;
        };
        let mut names = vec![name.to_string()];
        // A parameter that was ignored has its one button, the first, where the second was.
        if let Some((feature, _)) = name.strip_prefix("pin:").and_then(|n| n.rsplit_once(':')) {
            names.push(format!("pin:{feature}:0"));
        }
        for wanted in &names {
            if let Some(widget) = find_named(self.body.upcast_ref(), wanted, true) {
                widget.grab_focus();
                return;
            }
        }
        // A workload that left the group takes its buttons with it: focus goes to the link back, or to Close.
        if name.starts_with("member-") {
            if self.changes.back.is_visible() {
                self.changes.back.grab_focus();
            } else {
                self.close.grab_focus();
            }
        }
    }
}

/// The widget with this name below `widget`; with `usable`, only one that can take focus now.
fn find_named(widget: &gtk::Widget, name: &str, usable: bool) -> Option<gtk::Widget> {
    if widget.widget_name() == name && (!usable || widget.is_focusable() && widget.is_sensitive()) {
        return Some(widget.clone());
    }
    let mut child = widget.first_child();
    while let Some(c) = child {
        if let Some(found) = find_named(&c, name, usable) {
            return Some(found);
        }
        child = c.next_sibling();
    }
    None
}

/// The changes' controls as widgets, for the tests.
#[doc(hidden)]
pub struct ChangeControls<'a> {
    pub bar: &'a gtk::Box,
    pub bar_text: &'a gtk::Label,
    pub clear: &'a gtk::Button,
    pub merge: &'a gtk::Button,
    pub back: &'a gtk::Button,
    pub name: &'a adw::EntryRow,
    pub memory: &'a adw::EntryRow,
    pub unit: &'a gtk::DropDown,
    pub cpu: &'a adw::EntryRow,
    pub save: &'a gtk::Button,
    pub reset: &'a gtk::Button,
    pub hint: &'a gtk::Label,
}

impl LearningPage {
    /// The controls of the changes, for the tests.
    #[doc(hidden)]
    pub fn change_controls(&self) -> ChangeControls<'_> {
        let c = &self.changes;
        ChangeControls {
            bar: &c.bar,
            bar_text: &c.bar_text,
            clear: &c.clear,
            merge: &c.merge,
            back: &c.back,
            name: &c.name,
            memory: &c.memory,
            unit: &c.unit,
            cpu: &c.cpu,
            save: &c.save,
            reset: &c.reset,
            hint: &c.hint,
        }
    }

    /// The question that is open, if any.
    #[doc(hidden)]
    pub fn question(&self) -> Option<adw::AlertDialog> {
        self.changes.confirming.borrow().clone()
    }

    /// What the last change said, where it is on screen (a notice in a pane that is hidden is not).
    #[doc(hidden)]
    pub fn applied_shown(&self) -> Option<String> {
        let c = &self.changes;
        [&c.ok, &c.group_ok]
            .into_iter()
            .find(|notice| notice.root.is_mapped())
            .map(|notice| notice.text.label().to_string())
    }

    /// The sentences told to a screen reader for a change that was applied.
    #[doc(hidden)]
    pub fn successes_announced(&self) -> Vec<String> {
        self.successes.borrow().clone()
    }

    /// What a refused change says, where it shows (beside the list, or in the group when a narrow window covers the list).
    #[doc(hidden)]
    pub fn change_error_shown(&self) -> Option<String> {
        let c = &self.changes;
        [&c.change_error, &c.group_change_error]
            .into_iter()
            .find(|notice| notice.root.is_mapped())
            .map(|notice| notice.text.label().to_string())
    }

    /// Whether what the last change said is on screen in the group's pane rather than beside the list.
    #[doc(hidden)]
    pub fn outcome_in_pane(&self) -> bool {
        let c = &self.changes;
        c.group_ok.root.is_mapped() || c.group_change_error.root.is_mapped()
    }

    /// The change error that shows in the group, when it is where it shows.
    #[doc(hidden)]
    pub fn group_change_error_shown(&self) -> Option<String> {
        let c = &self.changes;
        c.group_change_error
            .root
            .is_visible()
            .then(|| c.group_change_error.text.label().to_string())
    }

    /// A row's add button.
    #[doc(hidden)]
    pub fn toggle_of(&self, group: &str) -> Option<gtk::ToggleButton> {
        self.toggles
            .borrow()
            .iter()
            .find(|(id, toggle)| id == group && toggle.parent().is_some())
            .map(|(_, toggle)| toggle.clone())
    }

    /// A control of the group by its name (`member-pick:FAMILY`, `member-split:FAMILY`, `pin:FEATURE:0`, `save`, `reset`).
    #[doc(hidden)]
    pub fn named_control(&self, name: &str) -> Option<gtk::Widget> {
        find_named(self.body.upcast_ref(), name, false)
    }

    /// Whether the fields hold corrections that were not saved.
    #[doc(hidden)]
    pub fn has_unsaved_corrections(&self) -> bool {
        self.has_unsaved()
    }

    /// How many add buttons the workloads of the group on screen have been given and kept.
    #[doc(hidden)]
    pub fn member_toggle_count(&self) -> usize {
        self.changes.member_toggles.borrow().len()
    }

    /// A press on a group's row or a workload with these keys held, without a pointer.
    #[doc(hidden)]
    pub fn press_group(self: &Rc<Self>, id: &str, state: gtk::gdk::ModifierType) -> bool {
        self.pick_click(self.menu_group(id), state)
    }

    #[doc(hidden)]
    pub fn press_member(self: &Rc<Self>, family: &str, state: gtk::gdk::ModifierType) -> bool {
        self.pick_click(self.menu_member(family), state)
    }

    /// Opens a group's menu without a pointer, as the Menu key does.
    #[doc(hidden)]
    pub fn open_group_menu(self: &Rc<Self>, row: &gtk::ListBoxRow) {
        self.group_menu(row, None);
    }

    /// The labels of the menu that is open, in order.
    #[doc(hidden)]
    pub fn menu_labels(&self) -> Vec<String> {
        let popup = self.changes.popup.borrow();
        let Some(menu) = popup.as_ref().and_then(|p| p.menu_model()) else {
            return Vec::new();
        };
        (0..menu.n_items())
            .filter_map(|i| menu.item_attribute_value(i, "label", None))
            .filter_map(|v| v.get::<String>())
            .collect()
    }

    /// Runs one item of the menu that is open, as choosing it does.
    #[doc(hidden)]
    pub fn choose_menu_item(&self, label: &str) {
        let popup = self.changes.popup.borrow().clone();
        let Some(menu) = popup.and_then(|p| p.menu_model()) else {
            return;
        };
        for i in 0..menu.n_items() {
            let named = menu
                .item_attribute_value(i, "label", None)
                .and_then(|v| v.get::<String>());
            if named.as_deref() == Some(label)
                && let (Some(action), Some(target)) = (
                    menu.item_attribute_value(i, "action", None)
                        .and_then(|v| v.get::<String>()),
                    menu.item_attribute_value(i, "target", None),
                )
            {
                let _ = self.widget.activate_action(&action, Some(&target));
            }
        }
    }
}
