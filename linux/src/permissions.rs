//! Settings > Permissions. The Mac's page says macOS may ask about a folder or an app when a queued command reaches it, and links
//! Privacy & Security. A Linux desktop asks nothing of the kind, so this page says what this app does use to reach the person and
//! shows the truth about each: the notification service, the tray host, and, from the two, what closing the window means
//! (background mode, ADR 0016). Where the desktop has a settings page for one of them, a button opens it.
//!
//! These are facts of this session, not product decisions, so nothing here is Go's: the bus names the app looks for, the tray host
//! the tray already follows (`tray.rs`) and the desktop named by `XDG_CURRENT_DESKTOP` come from the session itself.

use crate::model::Tone;
use crate::pages::Page;
use crate::style;
use adw::prelude::*;
use gtk::{gio, glib};
use std::cell::RefCell;
use std::rc::Rc;

/// This platform's words. The Mac's page has one card ("Agent Queue asks for no permissions itself") and a link to its system
/// settings; none of the rest has a counterpart there, so the owner reviews all of it (the handoff lists them).
pub mod copy {
    /// The Mac's card title (`PermissionsSettings.swift`); its sentence is the Mac's own and names macOS.
    pub const TITLE: &str = "Agent Queue asks for no permissions itself";
    pub const NOTIFICATIONS: &str = "Notifications";
    pub const TRAY: &str = "Tray icon";
    pub const BACKGROUND: &str = "Background mode";
    pub const CHECKING: &str = "Checking…";
    pub const AVAILABLE: &str = "Available";
    pub const UNAVAILABLE: &str = "Unavailable";
    pub const SHOWN: &str = "Shown";
    pub const NOT_AVAILABLE: &str = "Not available";
    pub const IN_TRAY: &str = "In the tray";
    pub const NOTIFICATIONS_ONLY: &str = "Notifications only";
    pub const NOTIFICATIONS_CHECKING: &str =
        "Looking for the notification service of this session.";
    pub const NOTIFICATIONS_UP: &str = "Agent Queue sends a notification when a newer build exists and, in background mode, when a job fails or the queue needs attention. Your desktop's own notification settings decide whether they show.";
    pub const NOTIFICATIONS_DOWN: &str = "No notification service is running in this session, so Agent Queue's notifications are not shown. Without a tray icon, a failed job or a queue that needs attention is then visible only in this window.";
    pub const TRAY_CHECKING: &str = "Looking for a tray host in this session.";
    pub const TRAY_UP: &str = "A tray host shows Agent Queue's icon and its menu. Closing the window leaves the queue's helpers running.";
    pub const TRAY_DOWN_GNOME: &str = "This desktop shows no tray icons. GNOME shows them only with the AppIndicator and KStatusNotifierItem Support extension (gnome-shell-extension-appindicator on Fedora and Debian). Agent Queue does not install it.";
    pub const TRAY_DOWN: &str = "No tray host is running in this session, so Agent Queue has no icon. Start one that supports StatusNotifierItem.";
    pub const BACKGROUND_CHECKING: &str =
        "Whether Agent Queue has an icon decides what closing its window means.";
    pub const BACKGROUND_TRAY: &str = "Closing the window keeps Agent Queue running in the tray. Open it again from the tray icon or from your apps.";
    pub const BACKGROUND_NONE: &str = "With no tray icon, closing the window keeps Agent Queue running with no icon. It then sends a notification when a job fails or the queue needs attention. Open it again from your apps, and quit it with Ctrl+Q in its window.";
    pub const OPEN_NOTIFICATIONS: &str = "Open Notification Settings";
    pub const OPEN_EXTENSION: &str = "Open the extension page";
    /// The extension ADR 0016 names for stock GNOME.
    pub const EXTENSION_URL: &str =
        "https://extensions.gnome.org/extension/615/appindicator-support/";
    pub const OPEN_FAILED: &str = "Could not open the settings. {}";
    pub const NO_SETTINGS: &str = "This desktop has no notification settings to open.";
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Desktop {
    Gnome,
    Kde,
    Other,
}

impl Desktop {
    /// `XDG_CURRENT_DESKTOP` is a colon-separated list ("ubuntu:GNOME"); a desktop is named by any of its entries.
    pub fn of(current: &str) -> Self {
        let names: Vec<String> = current.split(':').map(str::to_ascii_lowercase).collect();
        if names.iter().any(|n| n == "gnome") {
            Desktop::Gnome
        } else if names.iter().any(|n| n == "kde") {
            Desktop::Kde
        } else {
            Desktop::Other
        }
    }

    /// The programs that open this desktop's notification settings, newest first, and their arguments: Plasma 5 (Kubuntu 24.04)
    /// names its settings program `systemsettings5`, Plasma 6 `systemsettings`.
    pub fn notification_settings(self) -> &'static [(&'static str, &'static [&'static str])] {
        const GNOME: &[&str] = &["notifications"];
        const KDE: &[&str] = &["kcm_notifications"];
        match self {
            Desktop::Gnome => &[("gnome-control-center", GNOME)],
            Desktop::Kde => &[("systemsettings", KDE), ("systemsettings5", KDE)],
            Desktop::Other => &[],
        }
    }

    /// The first of those programs that is installed, as `found` says.
    pub fn settings_program(
        self,
        found: impl Fn(&str) -> bool,
    ) -> Option<(&'static str, &'static [&'static str])> {
        self.notification_settings()
            .iter()
            .copied()
            .find(|(program, _)| found(program))
    }
}

/// What this session offers. `None` is not known yet.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Environment {
    pub desktop: Desktop,
    /// A notification service answers on the session bus.
    pub notifications: Option<bool>,
    /// A tray host holds the icon.
    pub tray: Option<bool>,
    /// The desktop's notification settings can be opened: its program is installed.
    pub settings: bool,
}

impl Environment {
    pub fn unknown(desktop: Desktop, settings: bool) -> Self {
        Self {
            desktop,
            notifications: None,
            tray: None,
            settings,
        }
    }

    /// A recorded session for a capture or a test. The names are the whole vocabulary; anything else is not a recording.
    pub fn recorded(name: &str) -> Option<Self> {
        let (desktop, notifications, tray, settings) = match name {
            "gnome-no-tray" => (Desktop::Gnome, true, false, true),
            "gnome-tray" => (Desktop::Gnome, true, true, true),
            "gnome-no-notifications" => (Desktop::Gnome, false, false, true),
            "kde" => (Desktop::Kde, true, true, true),
            "other-no-tray" => (Desktop::Other, true, false, false),
            _ => return None,
        };
        Some(Self {
            desktop,
            notifications: Some(notifications),
            tray: Some(tray),
            settings,
        })
    }
}

/// What a row's button does.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Action {
    OpenNotificationSettings,
    OpenExtensionPage,
}

/// One row as the page draws it: the title, the word beside it, its tone, the explanation and the button, if any.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Row {
    pub title: &'static str,
    pub word: &'static str,
    pub tone: Tone,
    pub text: &'static str,
    pub action: Option<(Action, &'static str)>,
}

/// The three rows for a session, in order: the notification service, the tray host, and what closing the window then means.
pub fn rows(env: &Environment) -> [Row; 3] {
    let notifications = match env.notifications {
        None => (copy::CHECKING, Tone::Neutral, copy::NOTIFICATIONS_CHECKING),
        Some(true) => (copy::AVAILABLE, Tone::Positive, copy::NOTIFICATIONS_UP),
        Some(false) => (copy::UNAVAILABLE, Tone::Caution, copy::NOTIFICATIONS_DOWN),
    };
    let tray = match env.tray {
        None => (copy::CHECKING, Tone::Neutral, copy::TRAY_CHECKING),
        Some(true) => (copy::SHOWN, Tone::Positive, copy::TRAY_UP),
        Some(false) if env.desktop == Desktop::Gnome => {
            (copy::NOT_AVAILABLE, Tone::Caution, copy::TRAY_DOWN_GNOME)
        }
        Some(false) => (copy::NOT_AVAILABLE, Tone::Caution, copy::TRAY_DOWN),
    };
    let background = match env.tray {
        None => (copy::CHECKING, Tone::Neutral, copy::BACKGROUND_CHECKING),
        Some(true) => (copy::IN_TRAY, Tone::Positive, copy::BACKGROUND_TRAY),
        Some(false) => (
            copy::NOTIFICATIONS_ONLY,
            Tone::Neutral,
            copy::BACKGROUND_NONE,
        ),
    };
    let settings = (env.settings && env.desktop != Desktop::Other)
        .then_some((Action::OpenNotificationSettings, copy::OPEN_NOTIFICATIONS));
    let extension = (env.tray == Some(false) && env.desktop == Desktop::Gnome)
        .then_some((Action::OpenExtensionPage, copy::OPEN_EXTENSION));
    [
        Row {
            title: copy::NOTIFICATIONS,
            word: notifications.0,
            tone: notifications.1,
            text: notifications.2,
            action: settings,
        },
        Row {
            title: copy::TRAY,
            word: tray.0,
            tone: tray.1,
            text: tray.2,
            action: extension,
        },
        Row {
            title: copy::BACKGROUND,
            word: background.0,
            tone: background.1,
            text: background.2,
            action: None,
        },
    ]
}

/// Whether a service holds `name` on the session bus now, or can be started for it (a daemon that D-Bus activates, such as
/// dunst or mako, is not running until the first notification).
async fn bus_serves(connection: &gio::DBusConnection, name: &str) -> bool {
    let call = |method: &'static str, parameters: Option<glib::Variant>, reply: &'static str| {
        connection.call_future(
            Some("org.freedesktop.DBus"),
            "/org/freedesktop/DBus",
            "org.freedesktop.DBus",
            method,
            parameters.as_ref(),
            glib::VariantTy::new(reply).ok(),
            gio::DBusCallFlags::NONE,
            2000,
        )
    };
    if let Ok(reply) = call("NameHasOwner", Some((name,).to_variant()), "(b)").await
        && reply.child_value(0).get::<bool>() == Some(true)
    {
        return true;
    }
    match call("ListActivatableNames", None, "(as)").await {
        Ok(reply) => reply
            .child_value(0)
            .get::<Vec<String>>()
            .is_some_and(|names| names.iter().any(|n| n == name)),
        Err(_) => false,
    }
}

/// Whether a notification service can show what this app sends: the freedesktop one (KDE, and every desktop that follows the
/// specification), or GNOME Shell's own. A sandbox's portal is not asked: no package this app ships is sandboxed.
pub async fn notifications_available() -> bool {
    let Ok(connection) = gio::bus_get_future(gio::BusType::Session).await else {
        return false;
    };
    notifications_on(&connection).await
}

/// The same question of any bus connection (the tests ask private buses, whose services they know).
pub async fn notifications_on(connection: &gio::DBusConnection) -> bool {
    bus_serves(connection, "org.freedesktop.Notifications").await
        || bus_serves(connection, "org.gtk.Notifications").await
}

/// This session's desktop and whether its notification settings can be opened.
pub fn this_session() -> Environment {
    let desktop = Desktop::of(&std::env::var("XDG_CURRENT_DESKTOP").unwrap_or_default());
    let settings = desktop.settings_program(installed).is_some();
    Environment::unknown(desktop, settings)
}

fn installed(program: &str) -> bool {
    glib::find_program_in_path(program).is_some()
}

/// Opens this desktop's notification settings; the words of a failure come back. The program is started with the display's launch
/// context, which carries the activation token Wayland needs to give its window the focus.
pub fn open_notification_settings(desktop: Desktop) -> Result<(), String> {
    let (program, arguments) = desktop
        .settings_program(installed)
        .ok_or_else(|| copy::NO_SETTINGS.to_string())?;
    let command = std::iter::once(program)
        .chain(arguments.iter().copied())
        .collect::<Vec<_>>()
        .join(" ");
    let context = gtk::gdk::Display::default().map(|display| display.app_launch_context());
    gio::AppInfo::create_from_commandline(command, None, gio::AppInfoCreateFlags::NONE)
        .and_then(|app| app.launch(&[], context.as_ref()))
        .map_err(|e| e.message().to_string())
}

/// What the page asks of the window.
pub struct Hooks {
    pub act: Rc<dyn Fn(Action)>,
}

struct RowWidgets {
    row: adw::ActionRow,
    word: gtk::Label,
    /// The row under it that opens something, when there is something to open: its own row, so a narrow window has room for it.
    link: adw::ActionRow,
    action: RefCell<Option<Action>>,
    /// The name and description last given to the row's accessible, for the tests (GTK has no getter).
    spoken: RefCell<(String, String)>,
}

pub struct Permissions {
    pub page: adw::PreferencesPage,
    rows: Vec<Rc<RowWidgets>>,
}

impl Permissions {
    pub fn new(hooks: Hooks) -> Rc<Self> {
        let page = adw::PreferencesPage::new();
        page.set_description(Page::Permissions.subtitle());
        // The Mac's card: the app asks for nothing, and why. On this platform the reason is the same sentence the page used to
        // have alone.
        let none = adw::PreferencesGroup::builder().title(copy::TITLE).build();
        let why = adw::ActionRow::builder()
            .title(crate::agents::escape(Page::Permissions.placeholder()))
            .build();
        why.set_title_lines(0);
        none.add(&why);
        page.add(&none);

        let act = hooks.act;
        let group = adw::PreferencesGroup::new();
        let mut rows = Vec::new();
        for _ in 0..3 {
            let row = adw::ActionRow::builder().build();
            row.set_title_lines(0);
            row.set_subtitle_lines(0);
            let word = gtk::Label::builder()
                .css_classes(["caption-heading"])
                .valign(gtk::Align::Center)
                .build();
            row.add_suffix(&word);
            let link = adw::ActionRow::builder()
                .activatable(true)
                .visible(false)
                .build();
            link.set_title_lines(0);
            link.add_suffix(
                &gtk::Image::builder()
                    .icon_name("go-next-symbolic")
                    .accessible_role(gtk::AccessibleRole::Presentation)
                    .build(),
            );
            let widgets = Rc::new(RowWidgets {
                row,
                word,
                link,
                action: RefCell::new(None),
                spoken: RefCell::default(),
            });
            let (weak, act) = (Rc::downgrade(&widgets), act.clone());
            widgets.link.connect_activated(move |_| {
                if let Some(action) = weak.upgrade().and_then(|w| *w.action.borrow()) {
                    act(action);
                }
            });
            group.add(&widgets.row);
            group.add(&widgets.link);
            rows.push(widgets);
        }
        page.add(&group);
        let this = Rc::new(Self { page, rows });
        this.update(&Environment::unknown(Desktop::Other, false));
        this
    }

    pub fn update(&self, env: &Environment) {
        for (widgets, row) in self.rows.iter().zip(rows(env)) {
            widgets.row.set_title(&crate::agents::escape(row.title));
            widgets.row.set_subtitle(&crate::agents::escape(row.text));
            widgets.word.set_label(row.word);
            for tone in [Tone::Positive, Tone::Neutral, Tone::Caution] {
                widgets.word.remove_css_class(&style::tone_class(tone));
            }
            widgets.word.add_css_class(&style::tone_class(row.tone));
            *widgets.action.borrow_mut() = row.action.map(|(action, _)| action);
            widgets.link.set_visible(row.action.is_some());
            if let Some((_, label)) = row.action {
                widgets.link.set_title(&crate::agents::escape(label));
            }
            // The row is named by what it is about, and described by its state and its explanation.
            let description = format!("{}. {}", row.word, row.text);
            widgets
                .row
                .update_property(&[gtk::accessible::Property::Label(row.title)]);
            widgets
                .row
                .update_property(&[gtk::accessible::Property::Description(&description)]);
            *widgets.spoken.borrow_mut() = (row.title.to_string(), description);
        }
    }

    /// The labels the page shows, in order, hidden ones left out, for the tests.
    #[doc(hidden)]
    pub fn shown_text(&self) -> Vec<String> {
        fn visit(widget: &gtk::Widget, out: &mut Vec<String>) {
            if !widget.is_visible() {
                return;
            }
            if let Some(label) = widget.downcast_ref::<gtk::Label>() {
                // What is drawn, not the markup it was set from.
                if !label.text().is_empty() {
                    out.push(label.text().to_string());
                }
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

    /// Each row's link row (hidden when it has none), for the tests.
    #[doc(hidden)]
    pub fn links(&self) -> Vec<adw::ActionRow> {
        self.rows.iter().map(|r| r.link.clone()).collect()
    }

    /// Each row's word label, for the tests.
    #[doc(hidden)]
    pub fn words(&self) -> Vec<gtk::Label> {
        self.rows.iter().map(|r| r.word.clone()).collect()
    }

    /// Each row's accessible name and description, for the tests.
    #[doc(hidden)]
    pub fn spoken(&self) -> Vec<(String, String)> {
        self.rows
            .iter()
            .map(|r| r.spoken.borrow().clone())
            .collect()
    }

    #[doc(hidden)]
    pub fn action_rows(&self) -> Vec<adw::ActionRow> {
        self.rows.iter().map(|r| r.row.clone()).collect()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_desktop_is_named_by_any_entry_of_the_list() {
        assert_eq!(Desktop::of("ubuntu:GNOME"), Desktop::Gnome);
        assert_eq!(Desktop::of("GNOME"), Desktop::Gnome);
        assert_eq!(Desktop::of("KDE"), Desktop::Kde);
        assert_eq!(Desktop::of("X-Cinnamon"), Desktop::Other);
        assert_eq!(Desktop::of(""), Desktop::Other);
        // A name that only contains a desktop's is not that desktop.
        assert_eq!(Desktop::of("gnome-flashback-xfce"), Desktop::Other);
    }

    #[test]
    fn settings_open_only_where_the_desktop_has_a_page_for_them() {
        let gnome = Desktop::Gnome.notification_settings();
        assert_eq!(gnome, &[("gnome-control-center", &["notifications"][..])]);
        // Plasma 6 names its program `systemsettings`, Plasma 5 `systemsettings5`: the first one installed opens it.
        let kde = Desktop::Kde.notification_settings();
        assert_eq!(
            kde.iter().map(|(program, _)| *program).collect::<Vec<_>>(),
            ["systemsettings", "systemsettings5"]
        );
        let found =
            |installed: &'static [&'static str]| move |program: &str| installed.contains(&program);
        assert_eq!(
            Desktop::Kde
                .settings_program(found(&["systemsettings5"]))
                .map(|p| p.0),
            Some("systemsettings5")
        );
        assert_eq!(
            Desktop::Kde
                .settings_program(found(&["systemsettings", "systemsettings5"]))
                .map(|p| p.0),
            Some("systemsettings")
        );
        assert_eq!(Desktop::Kde.settings_program(found(&[])), None);
        assert!(Desktop::Other.notification_settings().is_empty());
        assert_eq!(Desktop::Other.settings_program(|_| true), None);
    }

    #[test]
    fn the_rows_say_what_is_true_of_the_session() {
        let gnome = Environment::recorded("gnome-no-tray").unwrap();
        let [notifications, tray, background] = rows(&gnome);
        assert_eq!(
            (notifications.word, notifications.tone),
            (copy::AVAILABLE, Tone::Positive)
        );
        assert_eq!((tray.word, tray.tone), (copy::NOT_AVAILABLE, Tone::Caution));
        assert_eq!(tray.text, copy::TRAY_DOWN_GNOME);
        assert_eq!(background.word, copy::NOTIFICATIONS_ONLY);
        // Stock GNOME is offered both of its settings and the extension; the background row never has a button.
        assert_eq!(
            notifications.action.map(|a| a.0),
            Some(Action::OpenNotificationSettings)
        );
        assert_eq!(tray.action.map(|a| a.0), Some(Action::OpenExtensionPage));
        assert!(background.action.is_none());
        // With the extension the icon is shown, the mode follows it, and there is nothing to get.
        let [_, tray, background] = rows(&Environment::recorded("gnome-tray").unwrap());
        assert_eq!((tray.word, background.word), (copy::SHOWN, copy::IN_TRAY));
        assert!(tray.action.is_none());
        // No notification service: said plainly, with the caution tone.
        let [notifications, ..] = rows(&Environment::recorded("gnome-no-notifications").unwrap());
        assert_eq!(
            (notifications.word, notifications.tone),
            (copy::UNAVAILABLE, Tone::Caution)
        );
        // KDE hosts the tray and has its own page; a desktop with no page for it offers no button, and no extension.
        let [notifications, tray, _] = rows(&Environment::recorded("kde").unwrap());
        assert!(notifications.action.is_some() && tray.action.is_none());
        let [notifications, tray, _] = rows(&Environment::recorded("other-no-tray").unwrap());
        assert!(notifications.action.is_none() && tray.action.is_none());
        assert_eq!(tray.text, copy::TRAY_DOWN);
    }

    #[test]
    fn a_session_not_yet_asked_claims_nothing() {
        let rows = rows(&Environment::unknown(Desktop::Gnome, true));
        for row in &rows {
            assert_eq!((row.word, row.tone), (copy::CHECKING, Tone::Neutral));
        }
        assert!(
            rows[1].action.is_none(),
            "no extension is offered before the tray host is known"
        );
    }

    #[test]
    fn a_missing_settings_program_offers_no_button() {
        let mut env = Environment::recorded("gnome-no-tray").unwrap();
        env.settings = false;
        assert!(rows(&env)[0].action.is_none());
    }

    #[test]
    fn only_named_sessions_are_recordings() {
        for name in [
            "gnome-no-tray",
            "gnome-tray",
            "gnome-no-notifications",
            "kde",
            "other-no-tray",
        ] {
            assert!(Environment::recorded(name).is_some(), "{name}");
        }
        assert!(Environment::recorded("").is_none() && Environment::recorded("GNOME").is_none());
    }

    #[test]
    fn the_words_name_no_mac() {
        for text in [
            copy::TITLE,
            copy::NOTIFICATIONS_UP,
            copy::NOTIFICATIONS_DOWN,
            copy::TRAY_UP,
            copy::TRAY_DOWN_GNOME,
            copy::TRAY_DOWN,
            copy::BACKGROUND_TRAY,
            copy::BACKGROUND_NONE,
        ] {
            assert!(!text.contains("Mac"), "{text}");
        }
    }
}
