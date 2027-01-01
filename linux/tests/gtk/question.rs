//! An open Cancel question and a job that starts meanwhile: the question takes Go's words for the job as it is now, on the
//! safe button, and the answer of the dialog that asked about the waiting job sends nothing.

use super::{fixture, pump, settle_first_layout, step};
use adw::prelude::*;
use agent_queue::client::parse_status;
use agent_queue::pages::Page;
use agent_queue::ui::{Shell, Source};
use gtk::glib;
use serde_json::Value;

pub fn the_question_follows_the_job(app: &adw::Application) {
    let shell = Shell::new(app, Source::Fixture(fixture(), None, None));
    shell.window.present();
    settle_first_layout(&shell);
    shell.show(Page::Queue);
    let waiting: Value = serde_json::from_slice(&fixture()).unwrap();
    let mut running = waiting.clone();
    let job = running["jobs"]
        .as_array_mut()
        .unwrap()
        .iter_mut()
        .find(|job| job["list"] == "waiting")
        .expect("a waiting job");
    let id = job["id"].as_i64().unwrap();
    job["list"] = "running".into();
    job["state"] = "running".into();
    job["statusWord"] = "Running".into();
    job["actions"]["cancel"]["confirm"]["body"] = "This stops the running command.".into();
    let mut finished = running.clone();
    finished["jobs"]
        .as_array_mut()
        .unwrap()
        .iter_mut()
        .find(|job| job["id"] == id)
        .unwrap()["actions"]["cancel"]["enabled"] = false.into();
    let render = |value: &Value| {
        shell.render(parse_status(value.to_string().as_bytes()).expect("a status"));
        pump();
    };
    let open = || {
        shell
            .window
            .visible_dialog()
            .and_downcast::<adw::AlertDialog>()
    };

    render(&waiting);
    shell.menu_action("cancel", id);
    pump();
    let old = open().expect("Cancel asks first");
    let words = old.body();
    let on_the_safe_button = |dialog: &adw::AlertDialog| {
        gtk::prelude::GtkWindowExt::focus(&shell.window)
            .and_downcast::<gtk::Button>()
            .and_then(|button| button.label())
            == Some(dialog.response_label("decline"))
    };
    assert!(on_the_safe_button(&old));

    // The same reading leaves the question as it is.
    render(&waiting);
    assert_eq!(open().as_ref(), Some(&old));

    step("question: the job starts");
    // The job starts: a new dialog in Go's words, the keyboard on the safe button, and it is told.
    render(&running);
    let new = loop {
        match open() {
            Some(dialog) if dialog != old => break dialog,
            _ => {
                glib::MainContext::default().iteration(true);
            }
        }
    };
    // The question names the job as the Mac's panel does, then says Go's sentence.
    let named = waiting["jobs"]
        .as_array()
        .unwrap()
        .iter()
        .find(|job| job["id"] == id)
        .unwrap();
    let context = [&named["project"], &named["branch"]]
        .map(|part| part.as_str().unwrap_or_default().to_string())
        .join(" / ");
    let lead = format!(
        "{}\n{context}\nJob #{id} · {}\n\n",
        named["title"].as_str().unwrap(),
        named["statusWord"].as_str().unwrap()
    );
    assert!(
        words.starts_with(&lead),
        "{words:?} does not start with {lead:?}"
    );
    assert_ne!(new.body(), words);
    let running_lead = lead.replace(
        &format!("· {}", named["statusWord"].as_str().unwrap()),
        "· Running",
    );
    assert_eq!(
        new.body(),
        format!("{running_lead}This stops the running command.")
    );
    assert_eq!(new.default_response().as_deref(), Some("decline"));
    assert!(on_the_safe_button(&new));
    assert!(
        shell
            .copy_announced()
            .last()
            .is_some_and(|text| text.ends_with("This stops the running command."))
    );

    step("question: the answers");
    // A press meant for the old words goes nowhere; the new question's answer is sent.
    let sent = shell.actions_sent();
    old.emit_by_name::<()>("response", &[&"accept"]);
    assert_eq!(shell.actions_sent(), sent);
    new.emit_by_name::<()>("response", &[&"accept"]);
    assert_eq!(shell.actions_sent(), sent + 1);
    // Emitting the answer does not close the dialog, as a press would.
    new.force_close();
    while shell.actions_locked() || shell.is_refreshing() {
        glib::MainContext::default().iteration(true);
    }

    step("question: no longer allowed");
    // A job Go no longer lets the person cancel takes its question with it.
    render(&waiting);
    shell.menu_action("cancel", id);
    pump();
    assert!(open().is_some());
    render(&finished);
    while open().is_some() {
        glib::MainContext::default().iteration(true);
    }

    step("question: the Start question");
    // The Start question follows its job in the same way.
    render(&waiting);
    shell.menu_action("start", id);
    pump();
    let old = open().expect("Start now asks first");
    assert!(old.body().starts_with(&lead));
    render(&running);
    // The job started meanwhile: the question says so anew.
    let anew = loop {
        match open() {
            Some(dialog) if dialog != old => break dialog,
            _ => {
                glib::MainContext::default().iteration(true);
            }
        }
    };
    assert!(anew.body().starts_with(&running_lead), "{}", anew.body());
    let mut refused = running.clone();
    refused["jobs"]
        .as_array_mut()
        .unwrap()
        .iter_mut()
        .find(|job| job["id"] == id)
        .unwrap()["actions"]["start"]["enabled"] = false.into();
    render(&refused);
    while open().is_some() {
        glib::MainContext::default().iteration(true);
    }
    let sent = shell.actions_sent();
    old.emit_by_name::<()>("response", &[&"accept"]);
    assert_eq!(shell.actions_sent(), sent);
    shell.window.destroy();
}
