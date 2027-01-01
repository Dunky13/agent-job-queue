//! The crash prompt in the window: never over the setup window or another dialog, offered once, the Mac's words, the report
//! copied and the form opened, and said so when the copy failed. And Report a Problem, which opens the form.

use super::{fixture, frames, pump, settle_first_layout, step};
use adw::prelude::*;
use agent_queue::client::parse_status;
use agent_queue::report::{Crash, ISSUES_URL, Store, copy};
use agent_queue::ui::{Shell, Source};
use gtk::glib;
use std::cell::{Cell, RefCell};
use std::rc::Rc;

/// Presses the dialog's button with these words, as a person does: the dialog closes and answers.
fn press(dialog: &adw::AlertDialog, words: &str) {
    fn find(widget: &gtk::Widget, words: &str) -> Option<gtk::Button> {
        if let Some(button) = widget.downcast_ref::<gtk::Button>()
            && button.label().as_deref() == Some(words)
        {
            return Some(button.clone());
        }
        let mut child = widget.first_child();
        while let Some(c) = child {
            if let Some(found) = find(&c, words) {
                return Some(found);
            }
            child = c.next_sibling();
        }
        None
    }
    // A person presses what has been drawn: libadwaita 1.5 opens a dialog, and can close it, from its second frame.
    let window = dialog
        .root()
        .and_downcast::<adw::ApplicationWindow>()
        .expect("the dialog is in a window");
    frames(&window, 3);
    find(dialog.upcast_ref(), words)
        .unwrap_or_else(|| panic!("no button {words}"))
        .emit_clicked();
    pump();
}

pub fn the_crash_prompt(app: &adw::Application) {
    let shell = Shell::new(app, Source::Fixture(fixture(), None, None));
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
    // A background start shows no window: nothing is asked and the crash stays.
    crashed();
    shell.offer_crash();
    assert!(waiting() && shell.window.visible_dialog().is_none());
    store.settle();

    shell.window.present();
    settle_first_layout(&shell);
    let opened: Rc<RefCell<Vec<String>>> = Rc::default();
    let browser: Rc<Cell<bool>> = Rc::new(Cell::new(true));
    let (seen, there) = (opened.clone(), browser.clone());
    shell.set_form_opener(Box::new(move |url| {
        if !there.get() {
            return Err("No application is registered for https.".into());
        }
        seen.borrow_mut().push(url.to_string());
        Ok(())
    }));
    let copied: Rc<RefCell<Vec<String>>> = Rc::default();
    let works = Rc::new(Cell::new(true));
    let (kept, working) = (copied.clone(), works.clone());
    shell.set_crash_copy(Box::new(move |text| {
        kept.borrow_mut().push(text.to_string());
        working.get()
    }));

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
    let until_none = || {
        while shell.window.visible_dialog().is_some() {
            glib::MainContext::default().iteration(true);
        }
    };
    let closed = || {
        while let Some(dialog) = shell.window.visible_dialog() {
            dialog.force_close();
            pump();
        }
    };
    let reopen = || {
        shell.window.set_visible(false);
        shell.window.present();
    };

    // The menu's item opens the form, with no crash in it.
    shell.report_problem();
    assert!(
        opened
            .borrow_mut()
            .pop()
            .is_some_and(|url| url.starts_with(ISSUES_URL) && !url.contains("signature"))
    );

    step("report: other dialog");
    // Not over another dialog: the crash is left for later.
    crashed();
    let other = adw::AlertDialog::new(Some("Other"), None);
    other.add_response("close", "Close");
    other.present(Some(&shell.window));
    pump();
    shell.offer_crash();
    assert!(waiting());
    closed();

    step("report: setup window");
    // Nor over the setup window; closing that offers it.
    let setup = shell.setup_window().window.clone();
    setup.present();
    pump();
    shell.offer_crash();
    assert!(waiting() && prompt().is_none());
    setup.set_visible(false);
    until_prompt(copy::TITLE);

    step("report: setup opens later");
    // A setup window that opens later takes the prompt away, and closing it gives it back.
    setup.present();
    until_none();
    assert!(waiting());
    setup.set_visible(false);
    let dialog = until_prompt(copy::TITLE);
    assert_eq!(dialog.body(), copy::EXPLANATION);

    step("report: no browser");
    // With no browser the reason is said first, and the crash stays on offer.
    browser.set(false);
    press(&dialog, copy::REPORT);
    let failed = until_prompt(copy::NOT_OPENED);
    assert!(
        failed.body().starts_with("No application is registered"),
        "{}",
        failed.body()
    );
    assert!(waiting());
    press(&failed, copy::CLOSE);
    until_none();

    step("report: over a question");
    // A failed opening waits for an open question, which it would otherwise drop.
    shell.render(parse_status(&fixture()).expect("a status"));
    pump();
    shell.menu_action("cancel", 2);
    frames(&shell.window, 3);
    let question = shell.window.visible_dialog().expect("the question");
    shell.report_problem();
    pump();
    assert_eq!(shell.window.visible_dialog().as_ref(), Some(&question));
    question.close();
    press(&until_prompt(copy::NOT_OPENED), copy::CLOSE);
    until_none();

    step("report: offered again");
    // Offered again at the next opening; once the form opens it is gone.
    browser.set(true);
    reopen();
    press(&until_prompt(copy::TITLE), copy::REPORT);
    until_none();
    assert!(!waiting());
    let report = copied.borrow().last().cloned().expect("copied");
    assert!(report.contains("<agent_queue::ui::Shell>::render"));
    let url = opened.borrow_mut().pop().expect("the form opens");
    assert!(url.starts_with(ISSUES_URL) && url.contains("&signature=%60panic"));

    step("report: declined");
    // Declined is gone too.
    let later = Shell::new(app, Source::Fixture(fixture(), None, None));
    later.use_crash_store(store.clone());
    crashed();
    later.window.present();
    let declined = loop {
        match later
            .window
            .visible_dialog()
            .and_downcast::<adw::AlertDialog>()
        {
            Some(dialog) => break dialog,
            None => {
                glib::MainContext::default().iteration(true);
            }
        }
    };
    press(&declined, copy::NOT_NOW);
    assert!(!waiting());
    later.window.destroy();

    step("report: copy fails");
    // A copy that fails is said before the form opens, with the keyboard on the safe button.
    let last = Shell::new(app, Source::Fixture(fixture(), None, None));
    last.use_crash_store(store.clone());
    last.set_crash_copy(Box::new(|_| false));
    let sent = opened.clone();
    last.set_form_opener(Box::new(move |url| {
        sent.borrow_mut().push(url.to_string());
        Ok(())
    }));
    crashed();
    last.window.present();
    let until_last = |heading: &str| loop {
        match last
            .window
            .visible_dialog()
            .and_downcast::<adw::AlertDialog>()
        {
            Some(dialog) if dialog.heading().as_deref() == Some(heading) => break dialog,
            _ => {
                glib::MainContext::default().iteration(true);
            }
        }
    };
    press(&until_last(copy::TITLE), copy::REPORT);
    let warning = until_last(copy::NOT_COPIED);
    assert!(
        opened.borrow().is_empty(),
        "nothing opens before it is said"
    );
    assert_eq!(
        gtk::prelude::GtkWindowExt::focus(&last.window)
            .and_downcast::<gtk::Button>()
            .and_then(|button| button.label())
            .as_deref(),
        Some(copy::NOT_NOW)
    );
    press(&warning, copy::OPEN_FORM);
    assert_eq!(opened.borrow().len(), 1);
    assert!(!waiting());
    last.window.destroy();
    closed();

    step("report: setup before a frame");
    // A setup window that opens before the prompt has had a frame, which libadwaita 1.5 cannot close at once.
    let early = Shell::new(app, Source::Fixture(fixture(), None, None));
    early.window.present();
    settle_first_layout(&early);
    early.use_crash_store(store.clone());
    crashed();
    early.offer_crash();
    assert!(early.window.visible_dialog().is_some());
    early.setup_window().window.present();
    while early.window.visible_dialog().is_some() {
        glib::MainContext::default().iteration(true);
    }
    assert!(waiting());
    store.settle();
    early.setup_window().window.set_visible(false);
    early.window.destroy();

    step("report: job chosen under the prompt");
    // A job chosen in the tray while the prompt is open gets the keyboard once the prompt has gone.
    let chosen = Shell::new(app, Source::Fixture(fixture(), None, None));
    chosen.window.present();
    settle_first_layout(&chosen);
    chosen.use_crash_store(store.clone());
    crashed();
    chosen.offer_crash();
    let dialog = chosen
        .window
        .visible_dialog()
        .and_downcast::<adw::AlertDialog>()
        .expect("the prompt");
    chosen.open_detail(1);
    press(&dialog, copy::NOT_NOW);
    let on_done = || {
        let focus = gtk::prelude::GtkWindowExt::focus(&chosen.window);
        chosen.window.visible_dialog().is_none()
            && focus.is_some()
            && focus == chosen.window.default_widget()
    };
    while !on_done() {
        glib::MainContext::default().iteration(true);
    }
    chosen.window.destroy();

    std::fs::remove_dir_all(directory).unwrap();
    shell.window.destroy();
}
