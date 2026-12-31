//! The Learning page's changes: the merge selection and its confirmation, split, reset, the corrections of a group's name and
//! minimums, and the pins of its parameters (the Mac's `LearningSelectionBar`, `LearningConfirmSheet` and the corrections and
//! parameters of `LearningDetailView`). Each change goes through the operation Go already has, with the revision of the answer it
//! was made on: a change made elsewhere since is refused by Go and shown in Go's words, never overwritten, and the person's edits
//! stay in their fields. A merge, a split and a reset ask first; the keyboard reaches every one of them by a button or the
//! row's menu, where the Mac also offers dragging.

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
    /// What was applied, beside the list and in the group, where only one of them shows (see `place_notices`).
    pub ok: Notice,
    pub group_error: Notice,
    pub group_ok: Notice,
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
    pub reload: gtk::Button,
    pub confirming: RefCell<Option<adw::AlertDialog>>,
    pub unit_now: Cell<Unit>,
    /// What the controls were last given, so a note about unsaved edits can compare the fields with it.
    pub popups: RefCell<Vec<gtk::PopoverMenu>>,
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
        let ok = Notice::with_icon("object-select-symbolic", Tone::Positive, None)
            .announcing(gtk::AccessibleAnnouncementPriority::Medium);
        ok.root.set_margin_start(12);
        ok.root.set_margin_end(12);
        ok.root.set_margin_bottom(8);
        let group_error = Notice::new(Tone::Critical, None);
        let group_ok = Notice::with_icon("object-select-symbolic", Tone::Positive, None)
            .announcing(gtk::AccessibleAnnouncementPriority::Medium);
        let back = gtk::Button::builder()
            .css_classes(["link", "aq-link", "caption"])
            .halign(gtk::Align::Start)
            .visible(false)
            .build();
        let name = adw::EntryRow::builder().title(copy::NAME).build();
        let memory = adw::EntryRow::builder().title(copy::MINIMUM_RAM).build();
        let cpu = adw::EntryRow::builder().title(copy::MINIMUM_CPU).build();
        let unit = gtk::DropDown::from_strings(&["GiB", "MiB"]);
        unit.set_valign(gtk::Align::Center);
        named(&unit, copy::RAM_UNIT);
        unit.set_tooltip_text(Some(copy::RAM_UNIT));
        memory.add_suffix(&unit);
        let cores = label(&["caption", secondary().as_str()]);
        cores.set_label("cores");
        cores.set_valign(gtk::Align::Center);
        cpu.add_suffix(&cores);
        for (widget, words) in [
            (name.upcast_ref::<gtk::Accessible>(), copy::NAME),
            (memory.upcast_ref(), copy::MINIMUM_RAM),
            (cpu.upcast_ref(), copy::MINIMUM_CPU),
        ] {
            named(widget, words);
        }
        let corrections = adw::PreferencesGroup::builder()
            .title(copy::CORRECTIONS)
            .build();
        corrections.set_description(Some(copy::MINIMUMS_NOTE));
        for row in [&name, &memory, &cpu] {
            corrections.add(row);
        }
        let save = gtk::Button::builder().label(copy::SAVE).build();
        named(&save, copy::SAVE);
        let working = gtk::Spinner::new();
        working.set_visible(false);
        named(&working, "Applying the change…");
        let save_row = gtk::Box::builder().spacing(8).margin_top(6).build();
        save_row.append(&save);
        save_row.append(&working);
        corrections.add(&save_row);
        let reset_words = copy::RESET_BUTTON;
        let reset = gtk::Button::builder()
            .label(copy::RESET_BUTTON)
            .css_classes(["destructive-action"])
            .halign(gtk::Align::Start)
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
            .hexpand(true)
            .build();
        named(&reload, copy::RELOAD);
        named(&reset, reset_words);
        named(&clear, copy::CLEAR);
        named(&merge, copy::MERGE_BUTTON);
        let footer = gtk::Box::builder().spacing(8).build();
        footer.append(&reset);
        footer.append(&reload);
        Self {
            bar,
            bar_text,
            clear,
            merge,
            hint,
            ok,
            group_error,
            group_ok,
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
            reload,
            confirming: RefCell::default(),
            unit_now: Cell::new(Unit::Gib),
            popups: RefCell::default(),
        }
    }
}

/// An item of a row's menu: its words, the action it runs and the group or workload it is about.
struct Entry {
    label: &'static str,
    action: &'static str,
    target: String,
}

impl LearningPage {
    /// Whether a change can be made now: nothing is being read or changed and a group is on screen.
    pub(super) fn can_save(&self) -> bool {
        let state = self.state.borrow();
        !state.loading
            && !state.mutating
            && !state.members_loading
            && !state.detail_loading
            && state.detail.is_some()
    }

    fn can_merge(&self) -> bool {
        let state = self.state.borrow();
        !state.loading
            && !state.detail_loading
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
            if !page.state.borrow().mutating {
                page.state.borrow_mut().merge.clear();
                page.render_changes();
                page.render_detail();
            }
        }));
        c.merge.connect_clicked(on(|page| page.ask_merge(None)));
        c.save.connect_clicked(on(Self::save));
        c.reset.connect_clicked(on(Self::ask_reset));
        c.reload.connect_clicked(on(|page| {
            // Read first: `select` borrows the state itself.
            let (busy, id) = {
                let state = page.state.borrow();
                (state.mutating, state.selected.clone())
            };
            if let (false, Some(id)) = (busy, id) {
                page.select(&id, false);
            }
        }));
        c.back.connect_clicked(on(|page| {
            let (busy, from) = {
                let state = page.state.borrow();
                (state.mutating, state.ungrouped_from.clone())
            };
            if let (false, Some((id, _))) = (busy, from) {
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
        // A unit that changes rewrites the memory field in the new unit, as the Mac's picker does.
        c.unit.connect_selected_notify({
            let weak = Rc::downgrade(self);
            move |drop| {
                let Some(page) = weak.upgrade() else { return };
                if page.syncing.get() {
                    return;
                }
                let unit = Unit::ALL[drop.selected().min(1) as usize];
                let before = page.changes.unit_now.replace(unit);
                if before != unit {
                    let typed = page.changes.memory.text();
                    if let Ok(value) = typed.trim().replace(',', ".").parse::<f64>() {
                        let bytes = value * unit_bytes(before);
                        page.changes
                            .memory
                            .set_text(&change::number_text(bytes / unit_bytes(unit)));
                    }
                }
            }
        });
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

    pub(super) fn toggle(self: &Rc<Self>, item: &Item) {
        {
            let state = self.state.borrow();
            if state.loading || state.mutating {
                return;
            }
        }
        let Some(rules) = self.rules() else { return };
        let result = self.state.borrow_mut().merge.toggle(item, &rules);
        if let Err(sentence) = result {
            let mut state = self.state.borrow_mut();
            state.error = Some(sentence);
            state.events += 1;
            drop(state);
            self.render_status();
        }
        self.render_changes();
        self.render_detail();
    }

    /// Draws what depends on the selection and on what is on its way: the bar, the add buttons, the notices and the back link.
    pub(super) fn render_changes(&self) {
        let c = &self.changes;
        let (summary, empty, picked, mutating, back, ok, group_open) = {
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
                state.ok.clone(),
                state.selected.is_some(),
            )
        };
        let can = self.can_save();
        c.save.set_sensitive(can);
        c.reset.set_sensitive(can);
        c.reload.set_sensitive(!mutating);
        c.corrections.set_sensitive(!mutating);
        c.bar.set_visible(!empty);
        c.bar_text.set_label(&summary);
        c.merge.set_sensitive(self.can_merge());
        c.clear.set_sensitive(!mutating);
        c.working.set_visible(mutating);
        c.working.set_spinning(mutating);
        for (id, toggle) in self.toggles.borrow().iter() {
            let on = picked.contains(&format!("group:{id}"));
            toggle.set_active(on);
            Self::mark_toggle(toggle, on);
        }
        match back {
            Some((_, label)) => {
                c.back.set_label(&copy::BACK.replace("{}", &label));
                named(&c.back, &copy::BACK.replace("{}", &label));
                c.back.set_visible(true);
            }
            None => c.back.set_visible(false),
        }
        self.place_notices(ok.as_deref(), group_open);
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

    /// The error and the success sentence show where the person is looking: beside the list, or in the group when it covers the
    /// list (a narrow window). Only the shown one announces, so a sentence is heard once.
    fn place_notices(&self, ok: Option<&str>, group_open: bool) {
        let c = &self.changes;
        let in_group = group_open && self.collapsed();
        let (error, event) = {
            let state = self.state.borrow();
            (state.error.clone(), state.events)
        };
        if in_group {
            self.error.report(None, None, event);
            c.ok.report(None, None, event);
            c.group_error.report(error.as_deref(), None, event);
            c.group_ok.report(ok, None, event);
        } else {
            c.group_error.report(None, None, event);
            c.group_ok.report(None, None, event);
            self.error.report(error.as_deref(), None, event);
            c.ok.report(ok, None, event);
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

    /// A workload's add and split buttons, and its menu, which says the same as the buttons.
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
        toggle.set_sensitive(!self.busy());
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
            split.set_sensitive(!self.busy());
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
            button.set_sensitive(!self.busy());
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

    fn busy(&self) -> bool {
        !self.can_save()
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

    pub(super) fn row_menu(self: &Rc<Self>, row: &gtk::ListBoxRow) {
        let weak = row.downgrade();
        self.menu_triggers(row, move |page, at| {
            if let Some(row) = weak.upgrade() {
                page.group_menu(&row, at);
            }
        });
    }

    pub(super) fn member_row_menu(self: &Rc<Self>, row: &gtk::Box, family: &str) {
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
        let item = {
            let state = self.state.borrow();
            let Some(profile) = state
                .catalog
                .as_ref()
                .and_then(|c| c.profiles.iter().find(|p| p.id == id))
            else {
                return;
            };
            Item::group(
                &profile.id,
                &profile.label,
                state.catalog.as_ref().map_or(0, |c| c.revision),
            )
        };
        let state = self.state.borrow();
        let picked = state.merge.contains(&item);
        let others = state.merge.items().iter().any(|i| i.id() != item.id());
        drop(state);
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
        popover.connect_closed(|popover| {
            // Taken off its row once it is gone, but not inside its own signal.
            let popover = popover.clone();
            glib::idle_add_local_once(move || popover.unparent());
        });
        popover.popup();
        self.changes.popups.borrow_mut().push(popover);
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
            let item = page.state.borrow().catalog.as_ref().and_then(|c| {
                c.profiles
                    .iter()
                    .find(|p| p.id == id)
                    .map(|p| (p.label.clone(), c.revision))
            });
            if let Some((label, revision)) = item {
                page.toggle(&Item::group(id, &label, revision));
            }
        });
        add("merge-into", |page, id| {
            let item = page.state.borrow().catalog.as_ref().and_then(|c| {
                c.profiles
                    .iter()
                    .find(|p| p.id == id)
                    .map(|p| (p.label.clone(), c.revision))
            });
            if let Some((label, revision)) = item {
                let item = Item::group(id, &label, revision);
                if !page.state.borrow().merge.contains(&item) {
                    page.toggle(&item);
                }
                if page.state.borrow().merge.contains(&item) {
                    page.ask_merge(Some(id.to_string()));
                }
            }
        });
        add("toggle-member", |page, family| {
            let item = {
                let state = page.state.borrow();
                state.detail.as_ref().and_then(|d| {
                    d.members
                        .iter()
                        .find(|m| m.family == family)
                        .map(|m| Self::member_item(d, m))
                })
            };
            if let Some(item) = item {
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
        let title = copy::MERGE_TITLE.replace("{}", &learning::plural(count, "item", None));
        if targets.is_empty() {
            let dialog = self.ask(&title, copy::MERGE_NEEDS_TARGET, copy::MERGE_BUTTON, false);
            dialog.set_response_enabled("accept", false);
            self.present(&dialog);
            return;
        }
        let keep = preset
            .and_then(|id| targets.iter().position(|t| t.identity == id))
            .unwrap_or(0);
        let describe = |kept: &Item| {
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
        };
        let dialog = self.ask(&title, &describe(&targets[keep]), copy::MERGE_BUTTON, false);
        let names: Vec<&str> = targets.iter().map(|t| t.label.as_str()).collect();
        let chooser = gtk::DropDown::from_strings(&names);
        chooser.set_selected(u32::try_from(keep).unwrap_or(0));
        named(&chooser, copy::KEEP);
        chooser.set_tooltip_text(Some(copy::KEEP));
        let row = gtk::Box::builder().spacing(8).build();
        let keep_label = gtk::Label::new(Some(copy::KEEP));
        row.append(&keep_label);
        row.append(&chooser);
        dialog.set_extra_child(Some(&row));
        chooser.connect_selected_notify({
            let (dialog, targets, reviewed) = (dialog.clone(), targets.clone(), reviewed.clone());
            move |chooser| {
                if let Some(kept) = targets.get(chooser.selected() as usize) {
                    let mut lines =
                        vec![copy::MERGE_EFFECT.replace("{}", &kept.label), String::new()];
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
                    dialog.set_body(&lines.join("\n"));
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

    /// The merge, refused if the selection changed under the question or the corrections are unsaved.
    fn merge_reviewed(self: &Rc<Self>, reviewed: &Selection, target: &str) {
        if !self.can_merge() {
            return;
        }
        let Some(rules) = self.rules() else { return };
        let (current, unsaved) = {
            let state = self.state.borrow();
            let unsaved = state
                .detail
                .as_ref()
                .is_some_and(|detail| self.with_draft(|draft| change::is_unsaved(detail, draft)));
            (state.merge.clone(), unsaved)
        };
        if unsaved {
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
                page.confirmed(&source, revision, |_, detail| {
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
                page.confirmed(&source, revision, |_, detail| {
                    Some((change::reset(detail), None))
                });
            }
        });
        self.present(&dialog);
    }

    /// Sends a confirmed change only if the group is still the one, at the revision, the question was asked about.
    fn confirmed(
        self: &Rc<Self>,
        source: &str,
        revision: i64,
        make: impl FnOnce(&Rc<Self>, &Detail) -> Option<(Change, Option<(String, String)>)>,
    ) {
        let (still, rules) = {
            let state = self.state.borrow();
            (
                state.selected.as_deref() == Some(source)
                    && state
                        .detail
                        .as_ref()
                        .is_some_and(|d| d.revision == revision),
                state.detail.as_ref().map(|d| d.rules.clone()),
            )
        };
        if !still {
            if let Some(rules) = rules {
                self.refuse(rules.workload_changed);
            }
            return;
        }
        let detail = self.state.borrow().detail.clone();
        if let Some(detail) = detail
            && let Some((change, returns)) = make(self, &detail)
        {
            self.mutate(change, returns);
        }
    }

    /// Shows a sentence Go worded for a change that was refused before it was sent.
    fn refuse(self: &Rc<Self>, sentence: String) {
        {
            let mut state = self.state.borrow_mut();
            state.error = Some(sentence);
            state.ok = None;
            state.events += 1;
        }
        self.render_status();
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
            state.error = None;
            state.ok = None;
            state.member_generation += 1;
            state.members_loading = false;
            (state.selected.clone(), state.select_generation)
        };
        let focus = self.focus_name();
        self.render_status();
        self.render_changes();
        self.render_detail();
        let Some(backend) = self.backend.borrow().clone() else {
            self.state.borrow_mut().mutating = false;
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
        result: Result<Result<Detail, ClientError>, Box<dyn std::any::Any + Send>>,
    ) {
        let mut applied = false;
        {
            let mut state = self.state.borrow_mut();
            state.mutating = false;
            match result {
                Ok(Ok(answer)) if change.accepts(&answer) => {
                    state.merge.clear();
                    // The group the person was looking at when they asked is still the one they are looking at.
                    if state.selected == before.0 && state.select_generation == before.1 {
                        if change.moves_selection {
                            state.selected = Some(answer.profile.id.clone());
                        }
                        state.ok = answer.message.clone();
                        state.detail = Some(answer.clone());
                        match returns {
                            Some(group) => state.ungrouped_from = Some(group),
                            None if change.operation == "combine" => state.ungrouped_from = None,
                            None => {}
                        }
                        applied = true;
                    }
                }
                Ok(Ok(_)) => {
                    state.error = Some(copy::OTHER_WORKLOAD.into());
                    state.events += 1;
                }
                Ok(Err(error)) => {
                    state.error = Some(copy::CONFIRM_FAILED.replace("{}", &error.to_string()));
                    state.events += 1;
                }
                Err(_) => {
                    state.error = Some(copy::CONFIRM_FAILED.replace("{}", READER_STOPPED));
                    state.events += 1;
                }
            }
        }
        if applied && let Some(detail) = self.state.borrow().detail.clone() {
            self.restore_draft(&detail);
        }
        self.render_status();
        self.render_list();
        self.render_changes();
        self.render_detail();
        self.restore_focus(focus.as_deref());
        // The list refreshes after a change, whatever the answer: the change may have been applied even when it was not confirmed.
        self.refresh_after_change();
    }

    /// Reads the list again after a change, at the page and with the search and filters on screen.
    fn refresh_after_change(self: &Rc<Self>) {
        let (offset, query, filter) = {
            let state = self.state.borrow();
            (
                state.catalog.as_ref().map_or(0, |c| c.offset),
                state.submitted.clone(),
                state.filter.clone(),
            )
        };
        let Some(backend) = self.backend.borrow().clone() else {
            return;
        };
        self.state.borrow_mut().loading = true;
        let page = Rc::clone(self);
        glib::spawn_future_local(async move {
            let result =
                gio::spawn_blocking(move || backend.catalog(offset, &query, &filter)).await;
            {
                let mut state = page.state.borrow_mut();
                state.loading = false;
                match result {
                    Ok(Ok(catalog)) => state.catalog = Some(catalog),
                    Ok(Err(error)) => {
                        if state.error.is_none() {
                            state.error =
                                Some(copy::REFRESH_FAILED.replace("{}", &error.to_string()));
                            state.events += 1;
                        }
                    }
                    Err(_) => {}
                }
            }
            page.sync_controls();
            page.render_list();
            page.render_status();
            page.render_changes();
            let queued = page.state.borrow_mut().queued.take();
            if let Some(next) = queued {
                page.list_read(next.offset, next.query, next.filter, next.keep_selection);
            }
        });
    }

    // ---- Keeping focus -------------------------------------------------------------------------------------------

    /// The name of the control in the group that has focus, so a redraw can give focus back to the same one.
    pub(super) fn focus_name(&self) -> Option<String> {
        fn find(widget: &gtk::Widget) -> Option<String> {
            if widget.has_focus()
                && !widget.widget_name().is_empty()
                && widget.widget_name() != widget.type_().name()
            {
                return Some(widget.widget_name().to_string());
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
        find(self.body.upcast_ref())
    }

    pub(super) fn restore_focus(&self, name: Option<&str>) {
        fn find(widget: &gtk::Widget, name: &str) -> Option<gtk::Widget> {
            if widget.widget_name() == name && widget.is_focusable() {
                return Some(widget.clone());
            }
            let mut child = widget.first_child();
            while let Some(c) = child {
                if let Some(found) = find(&c, name) {
                    return Some(found);
                }
                child = c.next_sibling();
            }
            None
        }
        if let Some(name) = name
            && let Some(widget) = find(self.body.upcast_ref(), name)
        {
            widget.grab_focus();
        }
    }
}

fn unit_bytes(unit: Unit) -> f64 {
    match unit {
        Unit::Gib => 1_073_741_824.0,
        Unit::Mib => 1_048_576.0,
    }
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
    pub reload: &'a gtk::Button,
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
            reload: &c.reload,
            hint: &c.hint,
        }
    }

    /// The question that is open, if any.
    #[doc(hidden)]
    pub fn question(&self) -> Option<adw::AlertDialog> {
        self.changes.confirming.borrow().clone()
    }

    /// What the last change said, where it shows.
    #[doc(hidden)]
    pub fn applied_shown(&self) -> Option<String> {
        let c = &self.changes;
        [&c.ok, &c.group_ok]
            .into_iter()
            .find(|notice| notice.root.is_visible())
            .map(|notice| notice.text.label().to_string())
    }

    /// The error that shows in the group, when it is where the error shows.
    #[doc(hidden)]
    pub fn group_error_shown(&self) -> Option<String> {
        let c = &self.changes;
        c.group_error
            .root
            .is_visible()
            .then(|| c.group_error.text.label().to_string())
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

    /// A control of the group by its name (`member-pick:FAMILY`, `member-split:FAMILY`, `pin:FEATURE:Pin`).
    #[doc(hidden)]
    pub fn named_control(&self, name: &str) -> Option<gtk::Widget> {
        fn find(widget: &gtk::Widget, name: &str) -> Option<gtk::Widget> {
            if widget.widget_name() == name {
                return Some(widget.clone());
            }
            let mut child = widget.first_child();
            while let Some(c) = child {
                if let Some(found) = find(&c, name) {
                    return Some(found);
                }
                child = c.next_sibling();
            }
            None
        }
        find(self.body.upcast_ref(), name)
    }

    /// Opens a group's menu without a pointer, as the Menu key does.
    #[doc(hidden)]
    pub fn open_group_menu(self: &Rc<Self>, row: &gtk::ListBoxRow) {
        self.group_menu(row, None);
    }

    /// The labels of the menu that is open, in order.
    #[doc(hidden)]
    pub fn menu_labels(&self) -> Vec<String> {
        let popovers = self.changes.popups.borrow();
        let Some(menu) = popovers.last().and_then(|p| p.menu_model()) else {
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
        let popovers = self.changes.popups.borrow();
        let Some(menu) = popovers.last().and_then(|p| p.menu_model()) else {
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
