//! The Permissions row (WP10): Settings > Permissions. The Mac's page says what macOS may ask about and links its settings; a Linux
//! desktop asks nothing of the kind, so the page says what this app uses to reach the person (the notification service, the tray
//! host) and what closing the window means, with the truth about this session and a link to the desktop's own settings where it
//! has them. The words are this platform's (`permissions::copy`); the card title is the Mac's.

use super::{copy, fixture, pump, recorder, text_of};
use adw::prelude::*;
use agent_queue::desktop::Request;
use agent_queue::pages::Page;
use agent_queue::permissions::{self, Desktop, Environment, copy as shown};
use agent_queue::ui::{Shell, Source};
use gtk::{gio, glib};
use std::cell::{Cell, RefCell};
use std::rc::Rc;

/// A window on a recorded session, on Settings > Permissions.
fn window(app: &adw::Application, session: &str) -> Rc<Shell> {
    let shell = Shell::new(app, Source::Fixture(fixture(), None, None));
    shell.set_permissions_recording(Environment::recorded(session).expect("a recorded session"));
    shell.window.present();
    super::settle_first_layout(&shell);
    shell.show(Page::Permissions);
    pump();
    shell
}

fn has(texts: &[String], want: &str) -> bool {
    texts.iter().any(|t| t == want)
}

/// Step 22: Settings > Permissions.
pub fn permissions_page(app: &adw::Application) {
    let shared = copy();
    super::watch_allocation_warnings();
    let criticals = super::gtk_warning_count();
    assert_eq!(
        shown::TITLE,
        text_of(&shared["permissionsPage"]["title"]),
        "the card's title is the Mac's"
    );

    // Every recorded session: the page says exactly what `rows` says, in order, with each row named and described for a screen
    // reader, and a link row only where the desktop has something to open.
    for session in [
        "gnome-no-tray",
        "gnome-tray",
        "gnome-no-notifications",
        "kde",
        "other-no-tray",
    ] {
        let env = Environment::recorded(session).unwrap();
        let shell = window(app, session);
        assert_eq!(shell.current_page(), Page::Permissions.title());
        let page = shell.permissions_page().clone();
        let texts = page.shown_text();
        let mut wanted = vec![
            Page::Permissions.subtitle().to_string(),
            shown::TITLE.to_string(),
            Page::Permissions.placeholder().to_string(),
        ];
        let rows = permissions::rows(&env);
        for row in &rows {
            wanted.extend([
                row.title.to_string(),
                row.text.to_string(),
                row.word.to_string(),
            ]);
        }
        let mut at = 0;
        for want in &wanted {
            let found = texts[at..]
                .iter()
                .position(|t| t == want)
                .unwrap_or_else(|| panic!("{session}: lacks {want:?} in order: {texts:?}"));
            at += found;
        }
        for (index, row) in rows.iter().enumerate() {
            // The state is a word with a tone, never a color alone.
            let word = &page.words()[index];
            assert_eq!(word.label().as_str(), row.word, "{session}");
            assert!(
                word.has_css_class(&format!("aq-tone-{}", row.tone.name())),
                "{session}: {}",
                row.title
            );
            assert_eq!(
                page.spoken()[index],
                (row.title.to_string(), format!("{}. {}", row.word, row.text)),
                "{session}"
            );
            let rows_widgets = page.action_rows();
            assert!(
                gtk::test_accessible_has_property(
                    rows_widgets[index].upcast_ref::<gtk::Accessible>(),
                    gtk::AccessibleProperty::Label
                ) && gtk::test_accessible_has_property(
                    rows_widgets[index].upcast_ref::<gtk::Accessible>(),
                    gtk::AccessibleProperty::Description
                ),
                "{session}: every row is named and described"
            );
            let link = &page.links()[index];
            assert_eq!(link.is_visible(), row.action.is_some(), "{session}");
            if let Some((_, label)) = row.action {
                assert_eq!(link.title().as_str(), label);
                assert!(link.is_activatable() && link.is_focusable() && link.is_sensitive());
            }
        }
        // Where this scaffold's placeholder stood, the page now says something true of this session.
        assert!(
            !has(&texts, "This page arrives in a later release."),
            "{texts:?}"
        );
        shell.window.destroy();
    }

    // The link rows open what the desktop has: its notification settings (through the desktop's own program) and, on stock GNOME,
    // the page of the extension that gives it a tray (through the browser).
    let shell = window(app, "gnome-no-tray");
    let page = shell.permissions_page().clone();
    let opened: Rc<RefCell<Vec<Desktop>>> = Rc::default();
    let fail = Rc::new(Cell::new(false));
    {
        let (opened, fail) = (opened.clone(), fail.clone());
        shell.set_settings_opener(Box::new(move |desktop| {
            opened.borrow_mut().push(desktop);
            if fail.get() {
                Err("no such program".into())
            } else {
                Ok(())
            }
        }));
    }
    let seen = recorder(&shell);
    adw::prelude::ActionRowExt::activate(&page.links()[0]);
    adw::prelude::ActionRowExt::activate(&page.links()[1]);
    assert_eq!(*opened.borrow(), [Desktop::Gnome]);
    assert_eq!(
        &seen.borrow()[..],
        [Request::OpenUri(shown::EXTENSION_URL.to_string())]
    );
    assert!(shell.toasts_shown().is_empty());
    // A program that cannot be started is told in words.
    fail.set(true);
    adw::prelude::ActionRowExt::activate(&page.links()[0]);
    assert_eq!(
        shell.toasts_shown(),
        [shown::OPEN_FAILED.replace("{}", "no such program")]
    );
    shell.window.destroy();

    // The tray host is followed as it comes and goes, and nothing is claimed before it is known: a session not yet asked says
    // so, and the extension is not offered until the host is known to be missing.
    let shell = Shell::new(app, Source::Fixture(fixture(), None, None));
    shell.window.present();
    super::settle_first_layout(&shell);
    shell.show(Page::Permissions);
    pump();
    let page = shell.permissions_page().clone();
    let words = || -> Vec<String> { page.words().iter().map(|w| w.label().to_string()).collect() };
    assert_eq!(words(), [shown::CHECKING; 3]);
    shell.set_tray_host(true);
    assert_eq!(words(), [shown::CHECKING, shown::SHOWN, shown::IN_TRAY]);
    shell.set_tray_host(false);
    assert_eq!(
        words(),
        [
            shown::CHECKING,
            shown::NOT_AVAILABLE,
            shown::NOTIFICATIONS_ONLY
        ]
    );
    // The page was read each time it was shown, and the tray host stays as told.
    let reads = shell.permissions_reads();
    shell.show(Page::System);
    shell.show(Page::Permissions);
    // (Selecting the sidebar row shows the page again, so this is at least one read, not exactly one.)
    assert!(shell.permissions_reads() > reads);
    assert_eq!(
        words(),
        [
            shown::CHECKING,
            shown::NOT_AVAILABLE,
            shown::NOTIFICATIONS_ONLY
        ]
    );
    shell.window.destroy();

    notification_service(app);
    assert_eq!(
        super::gtk_warning_count(),
        criticals,
        "GTK logged a critical: {:?}",
        super::WARNED.lock().unwrap()
    );
}

/// A private session bus the test owns. By default it has no service directory, so nothing can be started on it and nothing runs on
/// it but what the test puts there; a test may give it one. It ends with the value, and the guard exists before anything can fail.
struct PrivateBus {
    child: Option<std::process::Child>,
    address: String,
    directory: std::path::PathBuf,
}

impl PrivateBus {
    fn start(services: &[(&str, &str)]) -> Self {
        use std::io::BufRead;
        let directory = std::env::temp_dir().join(format!(
            "agent-queue-gtk-bus-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .subsec_nanos()
        ));
        let service_dir = directory.join("services");
        std::fs::create_dir_all(&service_dir).unwrap();
        // The directory is the guard's from here on: a panic below removes it, and ends the daemon once there is one.
        let mut bus = Self {
            child: None,
            address: String::new(),
            directory,
        };
        for (name, exec) in services {
            std::fs::write(
                service_dir.join(format!("{name}.service")),
                format!("[D-BUS Service]\nName={name}\nExec={exec}\n"),
            )
            .unwrap();
        }
        let servicedir = if services.is_empty() {
            String::new()
        } else {
            format!("<servicedir>{}</servicedir>", service_dir.display())
        };
        let config = bus.directory.join("bus.conf");
        std::fs::write(
            &config,
            format!(
                "<busconfig><type>session</type><listen>unix:tmpdir={}</listen><auth>EXTERNAL</auth>{servicedir}\
                 <policy context=\"default\"><allow send_destination=\"*\" eavesdrop=\"true\"/>\
                 <allow eavesdrop=\"true\"/><allow own=\"*\"/></policy></busconfig>",
                bus.directory.display()
            ),
        )
        .unwrap();
        let child = std::process::Command::new("dbus-daemon")
            .arg(format!("--config-file={}", config.display()))
            .args(["--nofork", "--print-address=1"])
            .stdout(std::process::Stdio::piped())
            .spawn()
            .expect("dbus-daemon starts");
        let stdout = bus.child.insert(child).stdout.take().unwrap();
        let mut address = String::new();
        std::io::BufReader::new(stdout)
            .read_line(&mut address)
            .unwrap();
        assert!(address.starts_with("unix:"), "the bus said {address:?}");
        bus.address = address.trim().to_string();
        bus
    }

    fn connect(&self) -> gio::DBusConnection {
        let address = self.address.clone();
        let result = Rc::new(RefCell::new(None));
        let sink = result.clone();
        glib::spawn_future_local(async move {
            *sink.borrow_mut() = Some(
                gio::DBusConnection::for_address_future(
                    &address,
                    gio::DBusConnectionFlags::AUTHENTICATION_CLIENT
                        | gio::DBusConnectionFlags::MESSAGE_BUS_CONNECTION,
                    None,
                )
                .await,
            );
        });
        while result.borrow().is_none() {
            glib::MainContext::default().iteration(true);
        }
        let connected = result.borrow_mut().take().unwrap();
        connected.expect("the private bus accepts a connection")
    }
}

impl Drop for PrivateBus {
    fn drop(&mut self) {
        if let Some(child) = self.child.as_mut() {
            let _ = child.kill();
            let _ = child.wait();
        }
        let _ = std::fs::remove_dir_all(&self.directory);
    }
}

fn probe(connection: &gio::DBusConnection) -> bool {
    let answered = Rc::new(Cell::new(None));
    let (sink, connection) = (answered.clone(), connection.clone());
    glib::spawn_future_local(async move {
        sink.set(Some(permissions::notifications_on(&connection).await));
    });
    while answered.get().is_none() {
        glib::MainContext::default().iteration(true);
    }
    answered.get().unwrap()
}

/// What the Permissions window says of the notification service when it looks on this bus: nothing before it is told, then the word
/// and the tone of the answer.
fn window_says(app: &adw::Application, connection: &gio::DBusConnection) -> String {
    // A live window asks the bus; no controller runs for this page.
    let shell = Shell::new(
        app,
        Source::Live(agent_queue::client::Client::new("/nonexistent/agent-heavy")),
    );
    shell.set_notifications_bus(connection.clone());
    shell.window.present();
    super::settle_first_layout(&shell);
    shell.show(Page::Permissions);
    let page = shell.permissions_page().clone();
    let first = || page.words()[0].label().to_string();
    assert_eq!(
        first(),
        shown::CHECKING,
        "nothing is claimed before the bus answers"
    );
    while first() == shown::CHECKING {
        glib::MainContext::default().iteration(true);
    }
    let word = first();
    let tone = if word == shown::AVAILABLE {
        "aq-tone-positive"
    } else {
        "aq-tone-caution"
    };
    assert!(page.words()[0].has_css_class(tone), "{word}");
    shell.window.destroy();
    word
}

/// The notification service is looked for on the bus, and the window shows what the bus said. Every answer is checked on a private
/// bus whatever this runner's own session has: no service says unavailable; a service that owns the freedesktop name, GNOME Shell's
/// own name, and a service that can be started (named in a service directory, never started: its program would fail) each say
/// available.
fn notification_service(app: &adw::Application) {
    let empty = PrivateBus::start(&[]);
    let connection = empty.connect();
    assert!(
        !probe(&connection),
        "a bus with no notification service says there is none"
    );
    assert_eq!(window_says(app, &connection), shown::UNAVAILABLE);
    for name in ["org.freedesktop.Notifications", "org.gtk.Notifications"] {
        let acquired = Rc::new(Cell::new(false));
        let flag = acquired.clone();
        let owning = empty.connect();
        let owner = gio::bus_own_name_on_connection(
            &owning,
            name,
            gio::BusNameOwnerFlags::NONE,
            move |_, _| flag.set(true),
            // Nobody owned it a moment ago: losing it now is a failure of this test, not a reason to wait.
            |_, lost| panic!("the test could not own {lost}"),
        );
        while !acquired.get() {
            glib::MainContext::default().iteration(true);
        }
        assert!(probe(&connection), "a service owns {name}");
        assert_eq!(window_says(app, &connection), shown::AVAILABLE, "{name}");
        gio::bus_unown_name(owner);
        drop(owning);
    }
    drop(empty);

    // A service the bus can start counts: it is named in a service directory and nothing owns the name.
    let startable = PrivateBus::start(&[("org.freedesktop.Notifications", "/bin/false")]);
    let connection = startable.connect();
    assert!(
        probe(&connection),
        "a service that can be started is available"
    );
    assert_eq!(window_says(app, &connection), shown::AVAILABLE);
}
