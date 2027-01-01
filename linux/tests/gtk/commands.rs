//! The keyboard shortcuts and app commands row (WP10): every command the Mac's main menu has and the Linux desktop has a use
//! for, registered once as a `GAction` with its accelerator, named as the Mac names it (`commands` in `ui-copy.json`), listed
//! in the shortcuts window with a name a screen reader can say, and reachable from the primary menu. The accelerators are
//! checked against GTK's own table (`actions_for_accel`): which key reaches which action. A real key press needs a keyboard
//! and a window manager, which the display of CI does not have, and is not simulated here.

use super::pump;
use adw::prelude::*;
use agent_queue::commands::{self, COMMANDS, SHORTCUTS_ACTION};
use agent_queue::instance::{Request, serve};
use agent_queue::pages::Page;
use agent_queue::ui::Shell;
use gtk::glib;
use std::cell::Cell;
use std::rc::Rc;

/// Runs the main context until `done` holds: the events that make it hold (a map, a presented window) are what ends the wait.
fn until(what: &str, done: impl Fn() -> bool) {
    let context = glib::MainContext::default();
    let mut turns = 0;
    while !done() {
        context.iteration(true);
        turns += 1;
        assert!(turns < 100_000, "never happened: {what}");
    }
}

fn shortcuts_windows(app: &adw::Application) -> Vec<gtk::ShortcutsWindow> {
    app.windows()
        .into_iter()
        .filter_map(|window| window.downcast::<gtk::ShortcutsWindow>().ok())
        .collect()
}

fn find<T: IsA<gtk::Widget>>(widget: &gtk::Widget, out: &mut Vec<T>) {
    if let Some(found) = widget.downcast_ref::<T>() {
        out.push(found.clone());
    }
    let mut child = widget.first_child();
    while let Some(c) = child {
        find(&c, out);
        child = c.next_sibling();
    }
}

/// (label, action) of every item in a menu, sections flattened.
fn items(menu: &gtk::gio::MenuModel, out: &mut Vec<(String, String)>) {
    for i in 0..menu.n_items() {
        if let Some(section) = menu.item_link(i, "section") {
            items(&section, out);
            continue;
        }
        let text = |attribute: &str| {
            menu.item_attribute_value(i, attribute, Some(glib::VariantTy::STRING))
                .and_then(|v| v.get::<String>())
                .unwrap_or_default()
        };
        out.push((text("label"), text("action")));
    }
}

fn parsed(accel: &str) -> (gtk::gdk::Key, gtk::gdk::ModifierType) {
    gtk::accelerator_parse(accel).unwrap_or_else(|| panic!("{accel} is not an accelerator"))
}

pub fn commands_and_shortcuts(shell: &Rc<Shell>, app: &adw::Application) {
    // Nothing GTK, libadwaita or GLib objects to in this step (every one is counted by the harness).
    let warnings_before = super::gtk_warning_count();
    let quits = Rc::new(Cell::new(0));
    let (for_shell, for_quit) = (shell.clone(), quits.clone());
    commands::install(
        app,
        move || Some(for_shell.clone()),
        move || for_quit.set(for_quit.get() + 1),
        |_| {},
    );

    // Which key runs which command: the Mac's Command becomes Ctrl, Settings keeps its comma, Quit and Close Window keep Q and W,
    // Refresh keeps R; Ctrl+? (and Ctrl+F1) open the shortcuts window.
    let expected: [(&str, &[&str]); 6] = [
        ("app.settings", &["<Control>comma"]),
        ("app.quit", &["<Control>q"]),
        ("window.close", &["<Control>w"]),
        ("win.refresh", &["<Control>r"]),
        (SHORTCUTS_ACTION, &["<Control>question", "<Control>F1"]),
        ("app.about", &[]),
    ];
    for (action, accels) in expected {
        let have: Vec<_> = app
            .accels_for_action(action)
            .iter()
            .map(|a| parsed(a))
            .collect();
        let want: Vec<_> = accels.iter().map(|a| parsed(a)).collect();
        assert_eq!(have, want, "the keys of {action}");
        for accel in accels {
            assert_eq!(
                app.actions_for_accel(accel)
                    .iter()
                    .map(|a| a.to_string())
                    .collect::<Vec<_>>(),
                [action],
                "{accel} reaches {action} and nothing else"
            );
        }
    }
    // Escape closes the job detail where the focus is; no application accelerator takes it from there.
    assert!(app.actions_for_accel("Escape").is_empty());

    // Every command names an action that exists, and the table registered each of its keys, no more.
    for command in &COMMANDS {
        let Some(action) = command.action else {
            continue;
        };
        let found = match action.split_once('.') {
            Some(("app", name)) => app.lookup_action(name).is_some(),
            Some(("win", name)) => shell.window.lookup_action(name).is_some(),
            // GTK's own action; closing the window with it is checked below.
            Some(("window", _)) => true,
            _ => false,
        };
        assert!(found, "{action} is not an action");
        assert_eq!(
            app.accels_for_action(action).len(),
            command.accels.len(),
            "{action}"
        );
    }

    // The primary menu: the GNOME order, in the Mac's names, each item an action that exists.
    let mut menu = Vec::new();
    items(commands::primary_menu().upcast_ref(), &mut menu);
    assert_eq!(
        menu,
        [
            (
                commands::copy::SETTINGS.to_string(),
                "app.settings".to_string()
            ),
            (
                commands::window_copy::TITLE.to_string(),
                SHORTCUTS_ACTION.to_string()
            ),
            (
                agent_queue::report::copy::MENU.to_string(),
                "app.report-problem".to_string()
            ),
            (commands::copy::ABOUT.to_string(), "app.about".to_string()),
            (commands::copy::QUIT.to_string(), "app.quit".to_string()),
        ]
    );
    for (_, action) in &menu {
        assert!(
            app.lookup_action(action.strip_prefix("app.").unwrap())
                .is_some(),
            "{action}"
        );
    }

    // Settings… keeps the Settings page the window is on and otherwise opens General, as the Mac's `show(.settings)` does; the
    // tray's Settings is the same request. About opens About and updates.
    shell.window.present();
    shell.show(Page::Queue);
    app.activate_action("settings", None);
    pump();
    assert_eq!(shell.current_page(), Page::General.title());
    for page in Page::SETTINGS {
        shell.show(page);
        app.activate_action("settings", None);
        pump();
        assert_eq!(
            shell.current_page(),
            page.title(),
            "Settings stays on {page:?}"
        );
    }
    shell.show(Page::Learning);
    assert_eq!(
        serve(shell, Request::Settings, true, None),
        "settings General"
    );
    shell.show(Page::Scheduling);
    assert_eq!(
        serve(shell, Request::Settings, true, None),
        "settings Scheduling",
        "the tray's Settings stays on the page too"
    );
    assert_eq!(shell.current_page(), Page::Scheduling.title());
    app.activate_action("about", None);
    pump();
    assert_eq!(shell.current_page(), Page::Updates.title());

    // Close Window hides the window and stops nothing; Open Agent Queue brings it back.
    // The window is an action group too, so the widget method is named in full.
    gtk::prelude::WidgetExt::activate_action(&shell.window, "window.close", None)
        .expect("window.close exists");
    assert!(!shell.window.is_visible(), "Ctrl+W hides the window");
    assert_eq!(quits.get(), 0, "closing the window never quits");
    app.activate_action("open-window", None);
    pump();
    assert!(shell.window.is_visible(), "Open Agent Queue shows it again");
    assert_eq!(quits.get(), 0);

    // Refresh is the window's own action.
    gtk::prelude::WidgetExt::activate_action(&shell.window, "win.refresh", None)
        .expect("win.refresh exists");

    // The shortcuts window: one at a time, every command with keys listed with its title and keys, each named for a screen reader.
    assert!(shortcuts_windows(app).is_empty());
    app.activate_action("shortcuts", None);
    let windows = shortcuts_windows(app);
    assert_eq!(windows.len(), 1);
    let window = &windows[0];
    until("the shortcuts window is mapped", || window.is_mapped());
    app.activate_action("shortcuts", None);
    assert_eq!(
        shortcuts_windows(app).len(),
        1,
        "asking again raises the same window"
    );
    // The header `GtkShortcutsWindow` draws says "Shortcuts" whatever the title property is: the property agrees with it, and the
    // test reads the header, not only the property.
    assert_eq!(
        window.title().as_deref(),
        Some(commands::window_copy::WINDOW_TITLE)
    );
    // What the header shows is the label on screen in its header bar (the menu's section list also has a label of the same text
    // inside a popover that is not mapped, and the window's search page has others).
    let mut bars: Vec<gtk::HeaderBar> = Vec::new();
    find(window.upcast_ref(), &mut bars);
    let mut header = Vec::new();
    for bar in &bars {
        let mut found: Vec<gtk::Label> = Vec::new();
        find(bar.upcast_ref(), &mut found);
        header.extend(
            found
                .iter()
                .filter(|label| label.is_mapped())
                .map(|label| label.label().to_string()),
        );
    }
    assert!(
        header
            .iter()
            .any(|w| w == commands::window_copy::WINDOW_TITLE),
        "the window's header shows {header:?}"
    );
    let mut shown: Vec<gtk::ShortcutsShortcut> = Vec::new();
    find(window.upcast_ref(), &mut shown);
    let listed: Vec<_> = COMMANDS.iter().filter(|c| !c.accels.is_empty()).collect();
    // GTK keeps a second copy of each row for the window's search, so a title can be found twice: every title found is a
    // command with keys, and every command with keys is found.
    let mut titles: Vec<String> = shown
        .iter()
        .filter_map(|row| row.title().map(|t| t.to_string()))
        .collect();
    titles.sort();
    titles.dedup();
    let mut wanted: Vec<String> = listed.iter().map(|c| c.title.to_string()).collect();
    wanted.sort();
    assert_eq!(titles, wanted, "every command with keys, and no other");
    for command in listed {
        let rows: Vec<_> = shown
            .iter()
            .filter(|row| row.title().as_deref() == Some(command.title))
            .collect();
        for row in &rows {
            assert_eq!(
                row.accelerator().as_deref(),
                Some(command.accels.join(" ").as_str())
            );
        }
        assert!(
            rows.iter().any(|row| gtk::test_accessible_has_property(
                row.upcast_ref::<gtk::Accessible>(),
                gtk::AccessibleProperty::Label
            )),
            "{} has no accessible name",
            command.title
        );
    }
    let mut groups: Vec<gtk::ShortcutsGroup> = Vec::new();
    find(window.upcast_ref(), &mut groups);
    let group_titles: Vec<String> = groups
        .iter()
        .map(|g| g.title().map(|t| t.to_string()).unwrap_or_default())
        .collect();
    let mut first_seen: Vec<String> = Vec::new();
    for title in group_titles {
        if !first_seen.contains(&title) {
            first_seen.push(title);
        }
    }
    let group_titles = first_seen;
    assert_eq!(
        group_titles,
        [
            commands::window_copy::GENERAL,
            commands::window_copy::JOB_DETAIL
        ]
    );
    assert_eq!(commands::spoken(&["<Control>q"]), "Ctrl+Q");
    assert_eq!(
        commands::spoken(&["<Control>question", "<Control>F1"]),
        format!(
            "{} or {}",
            gtk::accelerator_get_label(
                parsed("<Control>question").0,
                parsed("<Control>question").1
            ),
            "Ctrl+F1"
        )
    );
    // Closing it and asking again gives a new one, and the main window is where it was.
    window.close();
    until("the shortcuts window is gone", || {
        shortcuts_windows(app).is_empty()
    });
    app.activate_action("shortcuts", None);
    assert_eq!(shortcuts_windows(app).len(), 1);
    shortcuts_windows(app)[0].close();
    until("the second shortcuts window is gone", || {
        shortcuts_windows(app).is_empty()
    });

    // Quit goes through the app's own Quit (the helpers stop first), once.
    app.activate_action("quit", None);
    assert_eq!(quits.get(), 1);

    assert_eq!(
        super::gtk_warning_count(),
        warnings_before,
        "GTK, libadwaita or GLib warned during step 17: {:?}",
        super::WARNED.lock().unwrap()
    );
}
