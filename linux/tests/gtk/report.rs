//! The crash prompt in the window: never over the setup window or another dialog, offered once, the Mac's words, the report
//! copied and the form opened, and said so when the copy failed. And Report a Problem, which opens the form.

use super::{fixture, pump, settle_first_layout};
use adw::prelude::*;
use agent_queue::desktop::Request;
use agent_queue::report::{Crash, ISSUES_URL, Store, copy};
use agent_queue::ui::{Shell, Source};
use gtk::glib;
use std::cell::{Cell, RefCell};
use std::rc::Rc;

pub fn the_crash_prompt(app: &adw::Application) {
    let shell = Shell::new(app, Source::Fixture(fixture(), None, None));
    shell.window.present();
    settle_first_layout(&shell);
    let opened: Rc<RefCell<Vec<String>>> = Rc::default();
    let seen = opened.clone();
    shell.set_desktop(Box::new(move |request| {
        if let Request::OpenUri(uri) = request {
            seen.borrow_mut().push(uri);
        }
    }));
    let copied: Rc<RefCell<Vec<String>>> = Rc::default();
    let works = Rc::new(Cell::new(true));
    let (kept, working) = (copied.clone(), works.clone());
    shell.set_crash_copy(Box::new(move |text| {
        kept.borrow_mut().push(text.to_string());
        working.get()
    }));

    let directory = std::env::temp_dir().join(format!("agent-queue-prompt-{}", std::process::id()));
    let store = Store::at(directory.clone());
    let waiting = || directory.join("crash.json").exists();
    let crashed = || {
        store
            .save(&Crash {
                at: (glib::real_time() / 1_000_000) as u64,
                version: "0.1.0".into(),
                build: 7,
                location: Some("src/ui.rs:1:1".into()),
                functions: vec!["<agent_queue::ui::Shell>::render".into()],
            })
            .expect("a crash");
    };
    shell.use_crash_store(store.clone());
    let prompt = || {
        shell
            .window
            .visible_dialog()
            .and_downcast::<adw::AlertDialog>()
    };
    let until_prompt = |heading: &str| loop {
        match prompt() {
            Some(dialog) if dialog.heading().as_deref() == Some(heading) => break dialog,
            _ => {
                glib::MainContext::default().iteration(true);
            }
        }
    };
    let closed = || {
        while let Some(dialog) = shell.window.visible_dialog() {
            dialog.force_close();
            pump();
        }
    };

    // The menu's item opens the form, with no crash in it.
    shell.report_problem();
    assert!(
        opened
            .borrow_mut()
            .pop()
            .is_some_and(|url| url.starts_with(ISSUES_URL) && !url.contains("signature"))
    );

    // Not over another dialog: the crash is left for later.
    crashed();
    let other = adw::AlertDialog::new(Some("Other"), None);
    other.add_response("close", "Close");
    other.present(Some(&shell.window));
    pump();
    shell.offer_crash();
    assert!(waiting());
    closed();

    // Nor over the setup window; closing that offers it.
    shell.setup_window().window.present();
    pump();
    shell.offer_crash();
    assert!(waiting() && prompt().is_none());
    shell.setup_window().window.set_visible(false);
    let dialog = until_prompt(copy::TITLE);
    assert!(!waiting(), "offered once");
    assert_eq!(dialog.body(), copy::EXPLANATION);
    dialog.emit_by_name_with_details::<()>(
        "response",
        glib::Quark::from_str("report"),
        &[&"report"],
    );
    assert!(copied.borrow()[0].contains("<agent_queue::ui::Shell>::render"));
    let url = opened.borrow_mut().pop().expect("the form opens");
    assert!(url.starts_with(ISSUES_URL) && url.contains("&signature=%60panic"));
    closed();

    // A copy that fails is said before the form opens.
    crashed();
    works.set(false);
    shell.window.set_visible(false);
    shell.window.present();
    until_prompt(copy::TITLE).emit_by_name_with_details::<()>(
        "response",
        glib::Quark::from_str("report"),
        &[&"report"],
    );
    let warning = until_prompt(copy::NOT_COPIED);
    assert!(
        opened.borrow().is_empty(),
        "nothing opens before it is said"
    );
    warning.emit_by_name_with_details::<()>("response", glib::Quark::from_str("open"), &[&"open"]);
    assert_eq!(opened.borrow().len(), 1);
    closed();

    std::fs::remove_dir_all(directory).unwrap();
    shell.window.destroy();
}
