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

/// The notification service is looked for on the session bus, by the window the app runs. A name nobody owns reads as unavailable and
/// one a service owns as available. The test makes the first true by looking before it owns anything, and the second by owning the
/// name itself; a runner whose bus already has a service (one installed, started or activatable) shows the second at once, and the
/// first half is then not this run's to check.
fn notification_service(app: &adw::Application) {
    // A live window asks the bus; no controller runs for this page.
    let shell = Shell::new(
        app,
        Source::Live(agent_queue::client::Client::new("/nonexistent/agent-heavy")),
    );
    shell.window.present();
    super::settle_first_layout(&shell);
    shell.show(Page::Permissions);
    let page = shell.permissions_page().clone();
    let first = || page.words()[0].label().to_string();
    let wait_for = |want: &str| {
        for _ in 0..4000 {
            if first() == want {
                return;
            }
            glib::MainContext::default().iteration(true);
        }
        panic!("the notification row never said {want:?}: {:?}", first());
    };
    assert_eq!(
        first(),
        shown::CHECKING,
        "nothing is claimed before the bus answers"
    );
    while first() == shown::CHECKING {
        glib::MainContext::default().iteration(true);
    }
    if first() == shown::UNAVAILABLE {
        assert!(page.words()[0].has_css_class("aq-tone-caution"));
        let acquired = Rc::new(Cell::new(false));
        let flag = acquired.clone();
        let owner = gio::bus_own_name(
            gio::BusType::Session,
            "org.freedesktop.Notifications",
            gio::BusNameOwnerFlags::NONE,
            |_, _| {},
            move |_, _| flag.set(true),
            // Nobody owned it a moment ago: losing it now is a failure of this test, not a reason to wait.
            |_, name| panic!("the test could not own {name}"),
        );
        while !acquired.get() {
            glib::MainContext::default().iteration(true);
        }
        shell.read_permissions();
        wait_for(shown::AVAILABLE);
        gio::bus_unown_name(owner);
    }
    assert!(page.words()[0].has_css_class("aq-tone-positive"));
    shell.window.destroy();
}
