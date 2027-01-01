//! What the Mac's window does and this one did not: the count beside Queue, the page in the window's title, Refresh showing
//! that it works, the help on an overrun, the Finished list a failure count opens, and the size kept across starts.

use super::{fixture, pump, settle_first_layout};
use adw::prelude::*;
use agent_queue::client::parse_status;
use agent_queue::instance::{self, Request};
use agent_queue::pages::Page;
use agent_queue::ui::{Shell, Source};
use agent_queue::window_state::{Store, WindowState};
use gtk::glib;
use serde_json::Value;

fn find<T: IsA<gtk::Widget>>(widget: &gtk::Widget, wanted: &impl Fn(&T) -> bool) -> Option<T> {
    if let Some(found) = widget.downcast_ref::<T>()
        && wanted(found)
    {
        return Some(found.clone());
    }
    let mut child = widget.first_child();
    while let Some(c) = child {
        if let Some(found) = find(&c, wanted) {
            return Some(found);
        }
        child = c.next_sibling();
    }
    None
}

pub fn the_window_says_what_the_macs_does(app: &adw::Application) {
    let shell = Shell::new(app, Source::Fixture(fixture(), None, None));
    shell.window.present();
    settle_first_layout(&shell);
    let mut status: Value = serde_json::from_slice(&fixture()).unwrap();
    let render = |value: &Value| {
        shell.render(parse_status(value.to_string().as_bytes()).expect("a status"));
        pump();
    };

    // The badge is running plus waiting, said by the row's own name, and gone with an empty queue.
    let badge = || {
        let row = shell.window.upcast_ref::<gtk::Widget>();
        find::<gtk::ListBoxRow>(row, &|row| row.widget_name() == "Queue").expect("the Queue row")
    };
    let count = |text: &str| {
        find::<gtk::Label>(badge().upcast_ref(), &|label| label.label() == text)
            .is_some_and(|label| label.is_visible())
    };
    render(&status);
    assert!(count("3"));
    assert!(gtk::test_accessible_has_property(
        &badge(),
        gtk::AccessibleProperty::Label
    ));
    let mut empty = status.clone();
    empty["queue"]["running"] = 0.into();
    empty["queue"]["waiting"] = 0.into();
    render(&empty);
    assert!(!count("0"));

    // The window's title names the page.
    assert_eq!(shell.window.title().as_deref(), Some("Queue"));
    shell.show(Page::System);
    assert_eq!(shell.window.title().as_deref(), Some("System"));
    shell.show(Page::Queue);

    // A job past its estimate says so to a pointer over its time.
    let job = &mut status["jobs"][0];
    job["elapsedTone"] = "caution".into();
    job["prediction"]["durationSeconds"] = 1.into();
    render(&status);
    let over = find::<gtk::Label>(shell.window.upcast_ref(), &|label| {
        label.label().contains(", over ~")
    })
    .expect("an overrun");
    assert!(
        over.tooltip_text()
            .is_some_and(|help| help.starts_with("Running longer than its ~"))
    );

    // Refresh shows it is working and is off until the page has read.
    let refresh = find::<gtk::Button>(shell.window.upcast_ref(), &|button| {
        button.action_name().as_deref() == Some("win.refresh")
    })
    .expect("Refresh");
    let spinning = || {
        refresh
            .child()
            .is_some_and(|child| child.is::<gtk::Spinner>())
    };
    gtk::prelude::WidgetExt::activate_action(&shell.window, "win.refresh", None).unwrap();
    assert!(spinning() && !refresh.is_sensitive());
    while spinning() {
        glib::MainContext::default().iteration(true);
    }
    assert!(refresh.is_sensitive());

    // "N failed recently" lands on the Finished list, with the keyboard.
    render(&status);
    assert_eq!(
        instance::serve(&shell, Request::Finished, true, None),
        "finished"
    );
    let focus = gtk::prelude::GtkWindowExt::focus(&shell.window).expect("something has focus");
    assert_eq!(focus.widget_name(), "3");

    // The size is read as the window opens and written as it closes.
    let directory = std::env::temp_dir().join(format!("agent-queue-window-{}", std::process::id()));
    let store = Store::at(directory.join("window.json"));
    store
        .save(WindowState {
            width: 900,
            height: 600,
            maximized: false,
        })
        .expect("a state");
    shell.use_window_store(store.clone());
    assert_eq!(shell.window.default_size(), (900, 600));
    shell.window.set_default_size(1000, 650);
    shell.window.close();
    assert_eq!(
        store.load().map(|state| (state.width, state.height)),
        Some((1000, 650))
    );
    std::fs::remove_dir_all(directory).unwrap();
    shell.window.destroy();
}
