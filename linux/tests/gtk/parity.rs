//! What the Mac's window does and this one did not: the count beside Queue, the page in the window's title, Refresh showing
//! that it works, the help on an overrun, the Finished list a failure count opens, and the size kept across starts.

use super::{fixture, pump, settle_first_layout};
use adw::prelude::*;
use agent_queue::client::QueueAction;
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
    let status: Value = serde_json::from_slice(&fixture()).unwrap();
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
    assert_eq!(
        shell.queue_row_name(),
        format!("Queue, {}", status["queue"]["activeText"].as_str().unwrap())
    );
    assert!(gtk::test_accessible_has_property(
        &badge(),
        gtk::AccessibleProperty::Label
    ));
    let mut empty = status.clone();
    empty["queue"]["running"] = 0.into();
    empty["queue"]["waiting"] = 0.into();
    render(&empty);
    assert!(!count("0"));
    render(&status);

    // The window's title names the page.
    assert_eq!(shell.window.title().as_deref(), Some("Queue"));
    shell.show(Page::System);
    assert_eq!(shell.window.title().as_deref(), Some("System"));
    shell.show(Page::Queue);

    // The recording's running job is past its estimate, and says so to a pointer over its time.
    let over = find::<gtk::Label>(shell.window.upcast_ref(), &|label| {
        label.label().contains(", over ~")
    })
    .expect("an overrun");
    assert!(
        over.tooltip_text()
            .is_some_and(|help| help.starts_with("Running longer than its ~"))
    );

    // Its time moves on in the same label, so that the help stays up.
    shell.tick_at((glib::real_time() / 1_000_000) as f64 + 7200.0);
    let later = find::<gtk::Label>(shell.window.upcast_ref(), &|label| {
        label.label().contains(", over ~")
    })
    .expect("still an overrun");
    assert_eq!(later, over);

    // Refresh shows it is working and is off until the page has read, and keeps the keyboard.
    let refresh = find::<gtk::Button>(shell.window.upcast_ref(), &|button| {
        button.action_name().as_deref() == Some("win.refresh")
    })
    .expect("Refresh");
    let spinning = || {
        refresh
            .child()
            .is_some_and(|child| child.is::<gtk::Spinner>())
    };
    assert!(refresh.grab_focus());
    gtk::prelude::WidgetExt::activate_action(&shell.window, "win.refresh", None).unwrap();
    assert!(spinning() && !refresh.is_sensitive());
    while spinning() {
        glib::MainContext::default().iteration(true);
    }
    assert!(refresh.is_sensitive() && refresh.has_focus());

    // "N failed recently" lands on the Finished list, with the keyboard.
    render(&status);
    assert_eq!(
        instance::serve(&shell, Request::Finished, true, None),
        "finished"
    );
    let focus = gtk::prelude::GtkWindowExt::focus(&shell.window).expect("something has focus");
    assert_eq!(focus.widget_name(), "3");

    // The same with a job's detail over the page, a question up and a narrow window left on the sidebar.
    shell.open_detail(1);
    shell.menu_action("cancel", 2);
    shell.show_sidebar_only();
    // The question has had no frame yet, which libadwaita 1.5 cannot close at once.
    assert!(shell.window.visible_dialog().is_some());
    instance::serve(&shell, Request::Finished, true, None);
    // The question goes, and then the list has the keyboard: a closing dialog would take it back.
    let on_finished = || {
        shell.window.visible_dialog().is_none()
            && gtk::prelude::GtkWindowExt::focus(&shell.window)
                .is_some_and(|focus| focus.widget_name() == "3")
    };
    while !on_finished() {
        glib::MainContext::default().iteration(true);
    }
    assert!(shell.content_shown() && shell.detail_open().is_none());

    // A change from the tray that is refused brings a closed window up to say so.
    let mut paused = status.clone();
    paused["queue"]["actions"]["resume"] = serde_json::json!({"enabled": true, "visible": true});
    render(&paused);
    shell.window.set_visible(false);
    shell.queue_action_from_tray(QueueAction::Resume);
    while !shell.window.is_visible() {
        glib::MainContext::default().iteration(true);
    }
    assert!(!shell.toasts_shown().is_empty());

    // Also a window that is only behind another one. Without a window manager, raising is all `present` does to it, so
    // the stacking order says it: X lists windows from the bottom up.
    let search = |name: &str| {
        let found = std::process::Command::new("xdotool")
            .args(["search", "--onlyvisible", "--name", name])
            .output()
            .expect("xdotool");
        String::from_utf8(found.stdout).expect("window ids")
    };
    let on_top = |title: &str| {
        let id = search(&format!("^{title}$"));
        !id.is_empty() && search("^refusal-").ends_with(&id)
    };
    shell.window.set_title(Some("refusal-app"));
    let other = gtk::Window::builder().title("refusal-other").build();
    other.present();
    while !on_top("refusal-other") {
        pump();
    }
    shell.queue_action_from_tray(QueueAction::Resume);
    while !on_top("refusal-app") {
        pump();
    }
    other.destroy();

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
