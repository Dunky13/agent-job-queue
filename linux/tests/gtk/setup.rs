//! The first-launch setup and setup window rows (WP10): the page that says what is wrong with the installation. The words and
//! their order are the Mac's (`native/Setup/AgentBootstrap.swift`, which the test reads); the requirements are Go's own answers
//! (`setup-next-linux-*.json`, written by Go's `TestSetupNextLinuxContractGolden`); what the Mac has no word for is this
//! platform's (`setup_page::copy`).

use super::{fixture, pump, recorder};
use adw::prelude::*;
use agent_queue::client::Client;
use agent_queue::desktop::Request;
use agent_queue::setup::{
    self, Found, Issue, Kind, Outcome, Packager, Recovery, Reinstall, Report,
};
use agent_queue::setup_page::{Screen, SetupWindow, copy};
use agent_queue::supervisor::{self, Settings, Update};
use agent_queue::ui::{Shell, Source};
use gtk::{gio, glib};
use std::cell::Cell;
use std::path::Path;
use std::rc::Rc;

fn golden(name: &str) -> Outcome {
    let bytes = std::fs::read(
        Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../native/tests/fixtures")
            .join(name),
    )
    .unwrap_or_else(|e| panic!("{name}: {e}"));
    setup::recorded(&bytes).unwrap_or_else(|e| panic!("{name}: {e}"))
}

/// A result the supervisor has found on two asks in a row.
fn standing(outcome: Outcome) -> Found {
    Found {
        outcome,
        standing: true,
    }
}

/// Lets the window draw `count` frames, within a bound that fails loudly: a window that never draws is a failure, not a wait.
fn frames(window: &adw::Window, count: u32) {
    let painted = Rc::new(Cell::new(0_u32));
    let seen = painted.clone();
    window.add_tick_callback(move |_, _| {
        seen.set(seen.get() + 1);
        if seen.get() >= count {
            glib::ControlFlow::Break
        } else {
            glib::ControlFlow::Continue
        }
    });
    let context = glib::MainContext::default();
    for _ in 0..2_000 {
        if painted.get() >= count {
            return;
        }
        context.iteration(true);
    }
    panic!("the setup window drew {} of {count} frames", painted.get());
}

/// A window with nothing supervising it, and the desktop's requests recorded.
fn window(app: &adw::Application) -> (Rc<Shell>, Rc<SetupWindow>) {
    let shell = Shell::new(app, Source::Fixture(fixture(), None, None));
    let page = shell.setup_window().clone();
    page.set_packager(Some(Packager::Apt));
    (shell, page)
}

fn has_focus(page: &SetupWindow, widget: &impl IsA<gtk::Widget>) -> bool {
    gtk::prelude::GtkWindowExt::focus(&page.window).is_some_and(|f| &f == widget.upcast_ref())
}

/// The asks the page made of the supervisor.
fn counting(page: &SetupWindow) -> Rc<Cell<u32>> {
    let asks = Rc::new(Cell::new(0));
    let counted = asks.clone();
    *page.on_check.borrow_mut() = Some(Box::new(move || counted.set(counted.get() + 1)));
    asks
}

fn in_order(texts: &[String], wanted: &[&str], what: &str) {
    let mut at = 0;
    for want in wanted {
        let found = texts[at..]
            .iter()
            .position(|t| t == want)
            .unwrap_or_else(|| panic!("{what}: lacks {want:?} in order: {texts:?}"));
        at += found;
    }
}

fn press(button: &gtk::Button) {
    button.emit_clicked();
    pump();
}

/// Step 24: the setup page.
pub fn setup_page(app: &adw::Application) {
    super::watch_allocation_warnings();
    let criticals = super::gtk_warning_count();
    let quits = Rc::new(Cell::new(0));
    let counted = quits.clone();
    let quit = gio::SimpleAction::new("quit", None);
    quit.connect_activate(move |_, _| counted.set(counted.get() + 1));
    app.add_action(&quit);

    // The words are the Mac's: each one is in its view or its model.
    let swift = std::fs::read_to_string(
        Path::new(env!("CARGO_MANIFEST_DIR")).join("../native/Setup/AgentBootstrap.swift"),
    )
    .expect("the Mac's setup source");
    for word in [
        copy::TITLE,
        copy::SUBTITLE,
        copy::CHECKING,
        copy::REVIEW,
        copy::WAITING,
        copy::QUIT,
        copy::CHECK_AGAIN,
    ] {
        assert!(
            swift.contains(&format!("\"{word}\"")),
            "{word:?} is not the Mac's"
        );
    }

    // A refusal (Go's own answer for an unusable record): the page in the Mac's order, one requirement with its reason, the file
    // and the recovery Go offers, then Quit and Check again; the keyboard starts on Check again.
    let (_shell, page) = window(app);
    let asked = counting(&page);
    assert!(!page.is_shown(), "nothing is shown by itself");
    let Outcome::Needs(record) = golden("setup-next-linux-record.json") else {
        panic!("a bad record is a requirement")
    };
    let issue = record.issues[0].clone();
    page.result(Found {
        outcome: Outcome::Needs(record.clone()),
        standing: false,
    });
    assert!(
        !page.is_shown(),
        "the first sight of a refusal shows only the line"
    );
    page.result(standing(Outcome::Needs(record.clone())));
    assert!(page.is_shown(), "the same refusal twice stands");
    frames(&page.window, 3);
    assert_eq!(page.window.title().as_deref(), Some(copy::TITLE));
    let texts = page.shown_text();
    in_order(
        &texts,
        &[
            copy::TITLE,
            copy::SUBTITLE,
            copy::REVIEW,
            &issue.title,
            &issue.detail,
            issue.path.as_deref().unwrap(),
            "Show in Files",
            copy::QUIT,
            copy::CHECK_AGAIN,
        ],
        "the refusal",
    );
    assert!(
        !texts.iter().any(|t| t == copy::DONE),
        "no Done over a requirement"
    );
    let (quit_button, check, done) = page.buttons();
    assert!(
        has_focus(&page, &check),
        "the keyboard starts on Check again"
    );
    assert!(check.has_css_class("suggested-action") && check.is_visible() && !done.is_visible());
    assert_eq!(asked.get(), 0, "the page asked nothing by itself");
    assert_eq!(
        page.announced().len(),
        1,
        "the result is announced: {:?}",
        page.announced()
    );
    assert!(page.announced()[0].starts_with(copy::REVIEW));
    assert!(page.announced()[0].ends_with("1 requirement needs your attention."));
    // Names and roles: the heading, the window, buttons with their words, and the requirement named and described.
    let rows = page.link_rows();
    assert_eq!(rows.len(), 1);
    assert_eq!(rows[0].title().as_str(), "Show in Files");
    assert!(rows[0].is_focusable() && rows[0].is_sensitive());
    for button in [&quit_button, &check] {
        assert!(button.label().is_some());
        assert!(gtk::test_accessible_has_role(
            button.upcast_ref::<gtk::Accessible>(),
            gtk::AccessibleRole::Button
        ));
    }
    assert!(
        page.requirement_rows().iter().all(|row| {
            gtk::test_accessible_has_property(
                row.upcast_ref::<gtk::Accessible>(),
                gtk::AccessibleProperty::Label,
            ) && gtk::test_accessible_has_property(
                row.upcast_ref::<gtk::Accessible>(),
                gtk::AccessibleProperty::Description,
            )
        }),
        "every requirement is named and described"
    );
    // The tone is never colour alone: the headline says it, and an icon with its own shape stands beside it.
    assert_eq!(
        page.status_icon_name().as_deref(),
        Some("dialog-warning-symbolic")
    );

    // Show in Files reveals the file Go named, through the desktop and nothing else.
    {
        let seen = recorder(&_shell);
        rows[0].emit_by_name::<()>("activated", &[]);
        pump();
        assert_eq!(
            seen.borrow().as_slice(),
            [Request::Reveal(issue.path.clone().unwrap().into())]
        );
    }

    // Check again asks once: the page says "Checking…" with a spinner, a second press meanwhile adds nothing, and the answer comes back
    // as the result. The same refusal is announced again, because the person asked.
    press(&check);
    press(&check);
    assert_eq!(asked.get(), 1, "one question, however many presses");
    assert_eq!(page.screen(), Screen::Checking);
    assert!(page.is_spinning());
    assert!(page.shown_text().iter().any(|t| t == copy::CHECKING));
    assert!(
        has_focus(&page, &check),
        "the keyboard stays on the button pressed"
    );
    page.result(standing(Outcome::Needs(record.clone())));
    assert!(!page.is_spinning());
    assert_eq!(page.announced().len(), 2, "asked, so told again");
    // The cause goes away under a page the person asked for: it says all is well and stays until Done.
    press(&check);
    page.result(standing(Outcome::Clear));
    assert_eq!(page.screen(), Screen::Ready);
    assert!(page.is_shown());
    let texts = page.shown_text();
    in_order(
        &texts,
        &[
            copy::TITLE,
            copy::SUBTITLE,
            copy::READY,
            copy::READY_DETAIL,
            copy::QUIT,
            copy::DONE,
        ],
        "all well",
    );
    assert!(!texts.iter().any(|t| t == copy::CHECK_AGAIN));
    assert!(has_focus(&page, &done), "the keyboard starts on Done");
    assert_eq!(
        page.status_icon_name().as_deref(),
        Some("object-select-symbolic")
    );
    assert!(
        page.announced()
            .last()
            .unwrap()
            .starts_with("Agent Queue is set up.")
    );
    press(&done);
    assert!(!page.is_shown(), "Done ends it");

    // Quit is the application's own Quit.
    press(&quit_button);
    assert_eq!(quits.get(), 1);

    // A page that came by itself leaves by itself, and one the person closed stays down for the same refusal.
    let (_shell, page) = window(app);
    for _ in 0..2 {
        page.result(standing(Outcome::Needs(record.clone())));
    }
    assert!(page.is_shown());
    page.result(standing(Outcome::Clear));
    assert!(!page.is_shown(), "cleared: it leaves by itself");
    for _ in 0..2 {
        page.result(standing(Outcome::Needs(record.clone())));
    }
    assert!(page.is_shown());
    page.window.close();
    pump();
    assert!(!page.is_shown());
    page.result(standing(Outcome::Needs(record.clone())));
    assert!(!page.is_shown(), "the same refusal does not bring it back");
    let Outcome::Needs(holder) = golden("setup-next-linux-holder.json") else {
        panic!("a holder is a requirement")
    };
    page.result(standing(Outcome::Needs(holder.clone())));
    page.result(standing(Outcome::Needs(holder.clone())));
    assert!(page.is_shown(), "a changed result does");

    // A login launch shows nothing by itself; opening the app shows the page.
    let (_shell, background) = window(app);
    background.set_windowed(false);
    for _ in 0..3 {
        background.result(standing(Outcome::Needs(holder.clone())));
    }
    assert!(!background.is_shown(), "no window thrown at the person");
    background.opened_app();
    assert!(
        background.is_shown(),
        "the app opened over a standing refusal"
    );
    // The holder has no recovery Linux can do, and says how to find it.
    assert!(background.link_rows().is_empty());
    assert!(
        background
            .shown_text()
            .iter()
            .any(|t| t.contains("pgrep -a agent-"))
    );

    // `--setup` over a sound install: "Checking…", then the all-good page, kept until Done.
    let (_shell, ready) = window(app);
    ready.set_recording(Outcome::Clear);
    ready.open_asked();
    assert!(ready.is_shown());
    assert_eq!(ready.screen(), Screen::Ready);
    assert!(has_focus(&ready, &ready.buttons().2));
    pump();
    assert!(ready.is_shown(), "kept until Done");

    // A check that could not answer, because the program is not there: the package's own recovery, for the manager in use.
    let (_shell, broken) = window(app);
    let sentence = "agent-heavy is not installed next to Agent Queue. Install Agent Queue again with your package manager.";
    let unavailable = Outcome::Needs(Report {
        kind: Kind::Unavailable,
        reason: sentence.into(),
        cause: String::new(),
        issues: Vec::new(),
        reinstall: Reinstall::Yes,
    });
    for manager in [
        (
            Some(Packager::Apt),
            "sudo apt install --reinstall agent-queue",
        ),
        (Some(Packager::Dnf), "sudo dnf reinstall agent-queue"),
        (Some(Packager::Pacman), "yay -S agent-queue-bin"),
    ] {
        broken.set_packager(manager.0);
        broken.set_recording(unavailable.clone());
        broken.open_asked();
        let texts = broken.shown_text();
        in_order(
            &texts,
            &[
                copy::TITLE,
                copy::UNAVAILABLE,
                sentence,
                setup::reinstall(manager.0).0,
                manager.1,
                copy::COPY_COMMAND,
                copy::QUIT,
                copy::CHECK_AGAIN,
            ],
            "the reinstall",
        );
        assert_eq!(
            broken.status_icon_name().as_deref(),
            Some("dialog-warning-symbolic")
        );
        let seen = recorder(&_shell);
        let rows = broken.link_rows();
        assert_eq!(rows.len(), 1);
        rows[0].emit_by_name::<()>("activated", &[]);
        pump();
        assert_eq!(
            seen.borrow().as_slice(),
            [Request::Copy(manager.1.to_string())]
        );
    }
    // No manager known: the sentence, and no command to copy.
    broken.set_packager(None);
    broken.open_asked();
    assert!(broken.link_rows().is_empty());
    in_order(
        &broken.shown_text(),
        &[
            sentence,
            "Install Agent Queue again with your package manager.",
        ],
        "no package manager",
    );

    // A wait and a repair Go never asks of Linux still render in Go's words: the reason, with no recovery this desktop invents.
    let (_shell, waiting) = window(app);
    let wait = Outcome::Needs(Report {
        kind: Kind::Waiting,
        reason: "Jobs are running".into(),
        cause: String::new(),
        issues: Vec::new(),
        reinstall: Reinstall::No,
    });
    waiting.set_recording(wait);
    waiting.open_asked();
    in_order(
        &waiting.shown_text(),
        &[
            copy::WAITING,
            "Jobs are running",
            copy::QUIT,
            copy::CHECK_AGAIN,
        ],
        "a wait",
    );

    // Narrow: at the smallest width the window allows, nothing is clipped or cut off at the sides, even for a long path and
    // reason, and every recovery and button is inside the window.
    let (_shell, narrow) = window(app);
    let long = "/srv/an/unusually/long/path/to/the/directory/that/holds/the/paths/record/of/this/account/paths.json";
    narrow.window.set_default_size(360, 640);
    narrow.result(standing(Outcome::Needs(Report {
        kind: Kind::Attention,
        reason: "Review it".into(),
        cause: String::new(),
        issues: vec![Issue {
            id: "paths-record".into(),
            title: "Review the paths record".into(),
            detail: "Agent Queue has no valid paths record; the record is writable by others and the page has to wrap this sentence at the smallest width a phone-sized window has.".into(),
            path: Some(long.into()),
            actions: vec![Recovery {
                id: "reveal".into(),
                title: "Show in Files".into(),
                destructive: false,
            }],
            jobs: None,
        }],
        reinstall: Reinstall::No,
    })));
    frames(&narrow.window, 5);
    assert!(
        narrow.window.width() <= 360 + 24,
        "{}",
        narrow.window.width()
    );
    for (what, widget) in narrow.edges() {
        let bounds = widget
            .compute_bounds(&narrow.window)
            .unwrap_or_else(|| panic!("{what} has no bounds"));
        assert!(
            bounds.x() >= -0.5 && bounds.x() + bounds.width() <= narrow.window.width() as f32 + 0.5,
            "{what} leaves the window: {bounds:?} in {}",
            narrow.window.width()
        );
    }
    through_the_supervisor(app);
    assert_eq!(
        super::gtk_warning_count(),
        criticals,
        "GTK or libadwaita warned while the setup page was built and shown"
    );
}

/// Runs the main loop until `done`, which fails loudly after a minute: a page that never comes is a failure, not a wait.
fn until(what: &str, done: impl Fn() -> bool) {
    let late = Rc::new(Cell::new(false));
    let flag = late.clone();
    let timer = glib::timeout_add_seconds_local_once(60, move || flag.set(true));
    let context = glib::MainContext::default();
    while !done() {
        assert!(!late.get(), "gave up waiting for {what}");
        context.iteration(true);
    }
    timer.remove();
}

/// End to end: the real supervisor asks a stand-in `agent-heavy` whose `setup next` refuses, at a short throttle, and what it
/// tells the page is all the page has. The page opens by itself once the refusal is found twice in a row, says it once, and
/// leaves by itself when the stand-in's answer becomes `none`, after which `supervise` starts.
fn through_the_supervisor(app: &adw::Application) {
    let dir = std::env::temp_dir().join(format!("agent-queue-gtk-setup-{}", std::process::id()));
    std::fs::create_dir_all(&dir).unwrap();
    let program = dir.join("agent-heavy");
    std::fs::write(
        &program,
        r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup)
    if [ -e "$dir/cleared" ]; then echo '{"schemaVersion":1,"action":"none"}'
    else echo '{"schemaVersion":1,"action":"ask","reason":"Review it","issues":[{"id":"queue-holder","title":"Review the running queue process","detail":"Quit that process.","actions":[]}]}'; fi ;;
  version) echo 0 ;;
  supervise)
    echo launched >> "$dir/launches"
    echo '{"type":"startup","state":"ready"}'
    while read -r command; do case "$command" in *'"stop"'*) break ;; esac; done ;;
esac
"#,
    )
    .unwrap();
    std::fs::set_permissions(
        &program,
        std::os::unix::fs::PermissionsExt::from_mode(0o755),
    )
    .unwrap();
    let (_shell, page) = window(app);
    let (sender, updates) = async_channel::unbounded();
    let (handle, thread) = supervisor::start(
        Settings {
            client: Client::new(&program),
            env: Vec::new(),
            throttle: std::time::Duration::from_millis(20),
            grace: supervisor::STOP_GRACE,
            own_build: 0,
        },
        sender,
    );
    let stopped = Rc::new(Cell::new(false));
    {
        let (page, stopped) = (page.clone(), stopped.clone());
        glib::spawn_future_local(async move {
            while let Ok(update) = updates.recv().await {
                match update {
                    Update::Setup(found) => page.result(found),
                    Update::Stopped => stopped.set(true),
                    _ => {}
                }
            }
        });
    }
    until("the page to open by itself", || page.is_shown());
    assert!(
        matches!(page.screen(), Screen::Needs(report) if report.issues[0].id == "queue-holder")
    );
    assert!(
        has_focus(&page, &page.buttons().1),
        "the keyboard is on Check again"
    );
    std::fs::write(dir.join("cleared"), "").unwrap();
    until("the page to leave by itself", || !page.is_shown());
    assert_eq!(
        page.announced().len(),
        1,
        "the refusal was announced once: {:?}",
        page.announced()
    );
    until("supervise to start once it cleared", || {
        dir.join("launches").exists()
    });
    assert!(handle.quit());
    until("the supervisor to stop", || stopped.get());
    thread.join().expect("the supervisor thread ends cleanly");
    let _ = std::fs::remove_dir_all(&dir);
}
