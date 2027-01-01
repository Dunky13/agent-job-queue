//! An open Cancel question and a job that starts meanwhile: the question takes Go's words for the job as it is now, on the
//! safe button, and the answer of the dialog that asked about the waiting job sends nothing.

use super::{fixture, pump, settle_first_layout, step};
use adw::prelude::*;
use agent_queue::client::parse_status;
use agent_queue::pages::Page;
use agent_queue::ui::{Shell, Source};
use gtk::glib;
use serde_json::Value;

const REASON: &str = "This job has already finished.";

fn until(done: impl Fn() -> bool) {
    while !done() {
        glib::MainContext::default().iteration(true);
    }
}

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
    let cancel = &mut finished["jobs"]
        .as_array_mut()
        .unwrap()
        .iter_mut()
        .find(|job| job["id"] == id)
        .unwrap()["actions"]["cancel"];
    cancel["enabled"] = false.into();
    cancel["reason"] = REASON.into();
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
    until(|| shell.question_shown());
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

    // A press meant for the old words goes nowhere; the new question's answer is sent, once it has been shown.
    step("question: the answers");
    let sent = shell.actions_sent();
    old.emit_by_name::<()>("response", &[&"accept"]);
    assert_eq!(shell.actions_sent(), sent);
    until(|| new.is_response_enabled("accept") && shell.question_shown());
    new.emit_by_name::<()>("response", &[&"accept"]);
    assert_eq!(shell.actions_sent(), sent + 1);
    // Emitting the answer does not close the dialog, as a press would.
    new.force_close();
    until(|| !shell.actions_locked() && !shell.is_refreshing());

    // A pointer held while the words change: the new answer stays off until it is released.
    step("question: a held pointer");
    render(&waiting);
    shell.menu_action("cancel", id);
    until(|| shell.question_shown());
    assert!(
        open().unwrap().is_response_enabled("accept"),
        "a question the person opened"
    );
    shell.pointer_pressed(true);
    render(&running);
    let new = open().expect("the replacement");
    assert!(!new.is_response_enabled("accept"));
    until(|| shell.question_shown());
    assert!(
        !new.is_response_enabled("accept"),
        "the pointer is still held"
    );
    shell.pointer_pressed(false);
    assert!(new.is_response_enabled("accept"));

    // Words that change before the dialog has opened (libadwaita 1.5 cannot close it yet): the same dialog takes them,
    // and no second one is left under it.
    step("question: changed before it opened");
    new.force_close();
    render(&waiting);
    shell.menu_action("cancel", id);
    let early = open().expect("Cancel asks first");
    render(&running);
    assert_eq!(open().as_ref(), Some(&early));
    assert_eq!(
        early.body(),
        format!("{running_lead}This stops the running command.")
    );
    assert!(!early.is_response_enabled("accept"));
    until(|| shell.question_shown() && early.is_response_enabled("accept"));
    assert!(on_the_safe_button(&early));
    assert_eq!(shell.window.dialogs().n_items(), 1);
    let new = early;

    // A read that failed: the button is off, the question says why, and nothing is sent.
    step("question: a failed read");
    let words = new.body();
    shell.render_error("the queue did not answer");
    assert!(!new.is_response_enabled("accept"));
    assert!(
        new.body().contains("the queue did not answer"),
        "{}",
        new.body()
    );
    assert!(on_the_safe_button(&new));
    let sent = shell.actions_sent();
    new.emit_by_name::<()>("response", &[&"accept"]);
    assert_eq!(shell.actions_sent(), sent);
    new.force_close();
    render(&running);
    shell.menu_action("cancel", id);
    until(|| shell.question_shown());
    let dialog = open().unwrap();
    shell.render_error("the queue did not answer");
    render(&running);
    assert!(
        dialog.is_response_enabled("accept") && dialog.body() == words,
        "read again"
    );

    // Go no longer allows it: the question stays with Go's reason, its answer off.
    step("question: no longer allowed");
    render(&finished);
    assert_eq!(open().as_ref(), Some(&dialog));
    assert!(!dialog.is_response_enabled("accept"));
    assert!(dialog.body().ends_with(REASON), "{}", dialog.body());
    assert!(
        shell
            .copy_announced()
            .last()
            .is_some_and(|text| text == REASON)
    );
    // A job that left the queue, in the Mac's words.
    let mut gone = waiting.clone();
    gone["jobs"]
        .as_array_mut()
        .unwrap()
        .retain(|job| job["id"] != id);
    render(&gone);
    assert!(dialog.body().contains("no longer in the current queue"));
    assert!(!dialog.is_response_enabled("accept"));
    dialog.force_close();

    // Dismissed and still closing (animations on): a reading with other words opens nothing.
    step("question: dismissed");
    render(&waiting);
    let settings = gtk::Settings::default().unwrap();
    settings.set_gtk_enable_animations(true);
    shell.menu_action("cancel", id);
    until(|| shell.question_shown());
    let dismissed = open().unwrap();
    dismissed.close();
    render(&running);
    assert!(open().is_none_or(|dialog| dialog == dismissed));
    settings.set_gtk_enable_animations(false);

    // The Start question follows its job in the same way.
    step("question: the Start question");
    until(|| open().is_none());
    render(&waiting);
    shell.menu_action("start", id);
    until(|| shell.question_shown());
    let old = open().expect("Start now asks first");
    assert!(old.body().starts_with(&lead));
    render(&running);
    until(|| open().is_some_and(|dialog| dialog != old));
    let anew = open().expect("the replacement");
    assert!(anew.body().starts_with(&running_lead), "{}", anew.body());
    let mut refused = running.clone();
    refused["jobs"]
        .as_array_mut()
        .unwrap()
        .iter_mut()
        .find(|job| job["id"] == id)
        .unwrap()["actions"]["start"]["enabled"] = false.into();
    render(&refused);
    assert!(!anew.is_response_enabled("accept"));
    let sent = shell.actions_sent();
    old.emit_by_name::<()>("response", &[&"accept"]);
    anew.emit_by_name::<()>("response", &[&"accept"]);
    assert_eq!(shell.actions_sent(), sent);
    anew.force_close();
    shell.window.destroy();
}
