//! The app's commands and their keyboard shortcuts, once (spec section 2, "Keyboard shortcuts and app commands").
//!
//! The Mac's main menu (`makeMainMenu` in `native/Shell/AppDelegate.swift`, `QueueAppAction.swift`) gives the commands
//! their names; they keep them here (`ui-copy.json`, `commands`). Command maps to Ctrl, and the GNOME conventions fill what the
//! Mac does by menu: Settings Ctrl+Comma, Close Window Ctrl+W, Quit Ctrl+Q, Refresh Ctrl+R, and Ctrl+? for the shortcuts window.
//! What the Mac leaves to the window manager (Hide, Minimize, Zoom) and to text fields (Undo, Cut, Copy, Paste, Select All) is
//! theirs here too, and is not a command of this app.
//!
//! One table (`COMMANDS`) registers every accelerator, builds the primary menu and fills the shortcuts window, so the three
//! cannot say different things. The actions it names are `app.` actions added by `install`, `win.refresh` (the Shell's own)
//! and GTK's `window.close`.

use crate::instance::{Request, serve};
use crate::pages::Page;
use crate::ui::Shell;
use adw::prelude::*;
use gtk::{gio, glib};
use std::cell::RefCell;
use std::rc::Rc;

/// The Mac's command names (`commands` in `ui-copy.json`).
pub mod copy {
    pub const OPEN_WINDOW: &str = "Open Agent Queue";
    pub const SETTINGS: &str = "Settings…";
    pub const ABOUT: &str = "About Agent Queue";
    pub const QUIT: &str = "Quit Agent Queue";
    pub const CLOSE: &str = "Close Window";
    pub const REFRESH: &str = "Refresh";
    pub const DONE: &str = "Done";
}

/// The shortcuts window's own words: the Mac has no such window, so these are GNOME's. The menu item is "Keyboard Shortcuts"
/// (the HIG's name); `GtkShortcutsWindow` draws its own header, "Shortcuts", whatever its title property says, so the window's
/// title is that word and the test reads what the header shows.
pub mod window_copy {
    pub const TITLE: &str = "Keyboard Shortcuts";
    pub const WINDOW_TITLE: &str = "Shortcuts";
    pub const GENERAL: &str = "General";
    pub const JOB_DETAIL: &str = "Job detail";
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Group {
    General,
    JobDetail,
}

impl Group {
    pub fn title(self) -> &'static str {
        match self {
            Group::General => window_copy::GENERAL,
            Group::JobDetail => window_copy::JOB_DETAIL,
        }
    }
}

/// One command: what it does, its name, and the keys that run it.
pub struct Command {
    /// The detailed action name; `None` for a key that the focused widget handles itself (Escape closes the job detail).
    pub action: Option<&'static str>,
    pub title: &'static str,
    /// GTK accelerator strings. The first is the one a menu shows.
    pub accels: &'static [&'static str],
    pub group: Group,
}

pub const SHORTCUTS_ACTION: &str = "app.shortcuts";

pub const COMMANDS: [Command; 9] = [
    Command {
        action: Some("app.open-window"),
        title: copy::OPEN_WINDOW,
        accels: &[],
        group: Group::General,
    },
    Command {
        action: Some("app.settings"),
        title: copy::SETTINGS,
        accels: &["<Control>comma"],
        group: Group::General,
    },
    Command {
        action: Some("win.refresh"),
        title: copy::REFRESH,
        accels: &["<Control>r"],
        group: Group::General,
    },
    Command {
        action: Some(SHORTCUTS_ACTION),
        title: window_copy::TITLE,
        accels: &["<Control>question", "<Control>F1"],
        group: Group::General,
    },
    Command {
        action: Some("app.about"),
        title: copy::ABOUT,
        accels: &[],
        group: Group::General,
    },
    Command {
        action: Some("app.report-problem"),
        title: crate::report::copy::MENU,
        accels: &[],
        group: Group::General,
    },
    Command {
        action: Some("window.close"),
        title: copy::CLOSE,
        accels: &["<Control>w"],
        group: Group::General,
    },
    Command {
        action: Some("app.quit"),
        title: copy::QUIT,
        accels: &["<Control>q"],
        group: Group::General,
    },
    Command {
        action: None,
        title: copy::DONE,
        accels: &["Escape"],
        group: Group::JobDetail,
    },
];

/// The window's menu button: the GNOME order (preferences, shortcuts, about, then quit), in the Mac's names.
pub fn primary_menu() -> gio::Menu {
    let menu = gio::Menu::new();
    let top = gio::Menu::new();
    for action in [
        "app.settings",
        SHORTCUTS_ACTION,
        "app.report-problem",
        "app.about",
    ] {
        top.append(Some(title_of(action)), Some(action));
    }
    menu.append_section(None, &top);
    let bottom = gio::Menu::new();
    bottom.append(Some(title_of("app.quit")), Some("app.quit"));
    menu.append_section(None, &bottom);
    menu
}

fn title_of(action: &str) -> &'static str {
    COMMANDS
        .iter()
        .find(|command| command.action == Some(action))
        .map_or("", |command| command.title)
}

/// Adds the `app.` actions, registers every accelerator, and wires the commands to the window (`shell`) and to Quit (`quit`,
/// which stops the helpers first: `main.rs`). `said` is told what each request an action served did, in the request log's words.
pub fn install(
    app: &adw::Application,
    shell: impl Fn() -> Option<Rc<Shell>> + 'static,
    quit: impl Fn() + 'static,
    said: impl Fn(&str) + 'static,
) {
    let shell = Rc::new(shell);
    let said: Rc<dyn Fn(&str)> = Rc::new(said);
    let request = |name: &str, request: Request| {
        let action = gio::SimpleAction::new(name, None);
        let (shell, said) = (shell.clone(), said.clone());
        action.connect_activate(move |_, _| {
            if let Some(shell) = shell() {
                said(&serve(&shell, request, true, None));
            }
        });
        app.add_action(&action);
    };
    request("open-window", Request::Present);
    request("settings", Request::Settings);
    request("about", Request::Page(Page::Updates));
    // What a notification's default action runs (`notify::OPEN_JOB`, `notify::OPEN_PAGE`): they carry what to show.
    let (jobs, pages) = (shell.clone(), shell.clone());
    let (said_job, said_page) = (said.clone(), said.clone());
    let open_job = gio::SimpleAction::new("open-job", Some(glib::VariantTy::INT64));
    open_job.connect_activate(move |_, target| {
        if let (Some(shell), Some(id)) = (jobs(), target.and_then(|t| t.get::<i64>())) {
            said_job(&serve(&shell, Request::Job(id), true, None));
        }
    });
    app.add_action(&open_job);
    let open_page = gio::SimpleAction::new("open-page", Some(glib::VariantTy::STRING));
    open_page.connect_activate(move |_, target| {
        let page = target
            .and_then(|t| t.get::<String>())
            .and_then(|title| Page::all().find(|page| page.title() == title));
        if let (Some(shell), Some(page)) = (pages(), page) {
            said_page(&serve(&shell, Request::Page(page), true, None));
        }
    });
    app.add_action(&open_page);

    let open: RefCell<glib::WeakRef<gtk::ShortcutsWindow>> = RefCell::new(glib::WeakRef::new());
    let (weak_app, shell_of) = (app.downgrade(), shell.clone());
    let shortcuts = gio::SimpleAction::new("shortcuts", None);
    shortcuts.connect_activate(move |_, _| {
        // One window: asking again raises it.
        if let Some(window) = open.borrow().upgrade().filter(|w| w.is_visible()) {
            window.present();
            return;
        }
        let Some(app) = weak_app.upgrade() else {
            return;
        };
        let window = shortcuts_window(&app);
        if let Some(shell) = shell_of() {
            window.set_transient_for(Some(&shell.window));
        }
        window.present();
        open.borrow().set(Some(&window));
    });
    app.add_action(&shortcuts);

    let reporting = shell.clone();
    let report = gio::SimpleAction::new("report-problem", None);
    report.connect_activate(move |_, _| {
        if let Some(shell) = reporting() {
            shell.report_problem();
        }
    });
    app.add_action(&report);

    let quit_action = gio::SimpleAction::new("quit", None);
    quit_action.connect_activate(move |_, _| quit());
    app.add_action(&quit_action);

    for command in &COMMANDS {
        if let (Some(action), false) = (command.action, command.accels.is_empty()) {
            app.set_accels_for_action(action, command.accels);
        }
    }
}

/// The keys as a person reads them: "Ctrl+Q", or "Ctrl+? or Ctrl+F1".
pub fn spoken(accels: &[&str]) -> String {
    accels
        .iter()
        .copied()
        .filter_map(gtk::accelerator_parse)
        .map(|(key, modifiers)| gtk::accelerator_get_label(key, modifiers).to_string())
        .collect::<Vec<_>>()
        .join(" or ")
}

/// GNOME's keyboard shortcuts window (`GtkShortcutsWindow`: libadwaita 1.5 has no `AdwShortcutsDialog`, which is 1.8 and
/// later). It lists every command that has keys, grouped, each named for a screen reader with its keys.
pub fn shortcuts_window(app: &adw::Application) -> gtk::ShortcutsWindow {
    let window = gtk::ShortcutsWindow::builder()
        .application(app)
        .title(window_copy::WINDOW_TITLE)
        .modal(true)
        .build();
    let section = gtk::ShortcutsSection::builder()
        .section_name("shortcuts")
        .title(window_copy::WINDOW_TITLE)
        .build();
    for group in [Group::General, Group::JobDetail] {
        let shown = gtk::ShortcutsGroup::builder().title(group.title()).build();
        for command in COMMANDS
            .iter()
            .filter(|command| command.group == group && !command.accels.is_empty())
        {
            let shortcut = gtk::ShortcutsShortcut::builder()
                .title(command.title)
                .accelerator(command.accels.join(" "))
                .build();
            shortcut.update_property(&[gtk::accessible::Property::Label(&format!(
                "{}, {}",
                command.title,
                spoken(command.accels)
            ))]);
            shown.add_shortcut(&shortcut);
        }
        section.add_group(&shown);
    }
    window.add_section(&section);
    window
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn no_two_commands_share_a_key() {
        let mut seen = std::collections::HashSet::new();
        for command in &COMMANDS {
            for accel in command.accels {
                assert!(seen.insert(*accel), "{accel} is bound twice");
            }
        }
    }

    #[test]
    fn the_names_are_the_macs_and_say_no_platform() {
        for command in &COMMANDS {
            assert!(
                !command.title.contains("Mac") && !command.title.contains('\u{2014}'),
                "{}",
                command.title
            );
        }
    }
}
