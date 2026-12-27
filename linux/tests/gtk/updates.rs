//! The About and updates row (WP10): Settings > About and updates. The expectations are the Mac's words and structure
//! (`native/Updates/AgentUpdates.swift`) in the shared copy (`aboutPage` in `ui-copy.json`), Go's own answers
//! (`update-check-*-linux.json`, written by Go's `TestUpdateCheckContractGolden`) and this platform's words.

use super::{copy, pump, recorder, text_of};
use adw::prelude::*;
use agent_queue::desktop::Request;
use agent_queue::pages::Page;
use agent_queue::ui::{Shell, Source};
use agent_queue::updates::{self, Outcome, Store};
use gtk::glib;
use std::cell::RefCell;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::rc::Rc;

fn read(name: &str) -> Vec<u8> {
    std::fs::read(
        Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../native/tests/fixtures")
            .join(name),
    )
    .unwrap_or_else(|e| panic!("{name}: {e}"))
}

fn settle(shell: &Rc<Shell>) {
    while shell.is_refreshing() || shell.updates_counts().2 {
        glib::MainContext::default().iteration(true);
    }
    pump();
}

/// A window on the recorded status with Go's answer recorded for the page, on Settings > About and updates once read.
fn window(app: &adw::Application, answer: &str) -> Rc<Shell> {
    let shell = Shell::new(app, Source::Fixture(super::fixture(), None, None));
    shell.set_updates_recording(read(answer));
    shell.window.present();
    super::settle_first_layout(&shell);
    shell.show(Page::Updates);
    settle(&shell);
    shell
}

fn has(texts: &[String], want: &str) -> bool {
    texts.iter().any(|t| t == want)
}

/// A scratch directory for the controller stand-in and the preference file, removed when the test ends.
struct Scratch(PathBuf);

impl Scratch {
    fn new(name: &str) -> Self {
        let path = std::env::temp_dir().join(format!(
            "agent-queue-gtk-{name}-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .subsec_nanos()
        ));
        std::fs::create_dir_all(&path).unwrap();
        Self(path)
    }
}

impl Drop for Scratch {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.0);
    }
}

/// The controller stand-in: `update-check --installed --json` answers with Go's installed answer, `update-check --json` with the
/// current check answer or, while `fail` exists, with Go's words for an unreachable feed. Each command it is asked is logged.
fn stand_in(dir: &Path) -> agent_queue::client::Client {
    std::fs::write(
        dir.join("installed"),
        read("update-check-installed-linux.json"),
    )
    .unwrap();
    std::fs::write(dir.join("check"), read("update-check-available-linux.json")).unwrap();
    let script = format!(
        r#"#!/bin/sh
d='{dir}'
echo "$*" >> "$d/log"
case "$*" in
"update-check --installed --json") cat "$d/installed" ;;
"update-check --json") if [ -f "$d/fail" ]; then echo "agent-heavy: The update feed could not be reached" >&2; exit 125; fi; cat "$d/check" ;;
*) exit 9 ;;
esac
"#,
        dir = dir.display()
    );
    let path = dir.join("agent-heavy");
    std::fs::write(&path, script).unwrap();
    std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o755)).unwrap();
    agent_queue::client::Client::new(path)
}

/// Step 19: Settings > About and updates.
pub fn updates_page(app: &adw::Application) {
    let shared = copy();
    let page = &shared["aboutPage"];
    let word = |key: &str| text_of(&page[key]);
    super::watch_allocation_warnings();
    let criticals = super::gtk_warning_count();

    let available_line = |build: &str| {
        updates::copy::AVAILABLE_LINE.replace("{}", &format!("0.1.0 · build {build}"))
    };
    // The Mac's words are the shared ones.
    assert_eq!(updates::copy::ABOUT, word("title"));
    assert_eq!(updates::copy::VERSION, word("version"));
    assert_eq!(updates::copy::UNKNOWN_VERSION, word("unknownVersion"));
    assert_eq!(updates::copy::UNTRACKED_BUILD, word("untrackedBuild"));
    assert_eq!(updates::copy::BUILD, word("build"));
    assert_eq!(updates::copy::UNTRACKED_SUFFIX, word("untrackedSuffix"));
    assert_eq!(updates::copy::NO_PUBLISHED_BUILD, word("noBuildNumber"));
    assert_eq!(updates::copy::UPDATES, word("updates"));
    assert_eq!(updates::copy::UNTRACKED_REASON, word("untrackedReason"));
    assert_eq!(updates::copy::RELEASES, word("releases"));
    assert_eq!(updates::copy::CHECK, word("check"));
    assert_eq!(updates::copy::AVAILABLE_TITLE, word("available"));

    // A newer build: the version, then the notice naming it and the package manager, its release page and the check button.
    let shell = window(app, "update-check-available-linux.json");
    let (view, texts) = (
        shell.updates_page().clone(),
        shell.updates_page().shown_text(),
    );
    let mut at = 0;
    for want in [
        Page::Updates.subtitle().to_string(),
        word("title"),
        word("version"),
        "0.1.0 · build 6".to_string(),
        word("updates"),
        available_line("7"),
        word("releases"),
        word("check"),
        updates::copy::AUTOMATIC.to_string(),
        updates::copy::AUTOMATIC_NOTE.to_string(),
    ] {
        let found = texts[at..]
            .iter()
            .position(|t| *t == want)
            .unwrap_or_else(|| panic!("the page lacks {want:?} in order: {texts:?}"));
        at += found;
    }
    assert!(!has(&texts, updates::copy::UP_TO_DATE) && !has(&texts, &word("untrackedReason")));
    // Linux never installs: nothing on the page offers to.
    assert!(
        !texts
            .iter()
            .any(|t| t.contains("Install") || t.contains("Download")),
        "{texts:?}"
    );
    assert_eq!(view.announced(), [available_line("7")], "announced once");
    pump();
    assert_eq!(view.announced().len(), 1, "a redraw says nothing more");
    // The link opens the release page Go named, through the desktop and nowhere else.
    let seen = recorder(&shell);
    view.releases_button().emit_clicked();
    assert_eq!(
        *seen.borrow(),
        [Request::OpenUri(
            "https://github.com/Dunky13/agent-job-queue/releases/tag/build-7-7777777".into()
        )]
    );
    // Automatic checks are off until allowed.
    assert!(!view.automatic_row().is_active());
    assert!(view.check_button().is_sensitive());
    shell.window.destroy();

    // Current: the Mac's version row and the sentence that nothing newer exists; no link.
    let shell = window(app, "update-check-current-linux.json");
    let (view, texts) = (
        shell.updates_page().clone(),
        shell.updates_page().shown_text(),
    );
    assert!(
        has(&texts, updates::copy::UP_TO_DATE) && has(&texts, "0.1.0 · build 7"),
        "{texts:?}"
    );
    assert!(!view.releases_button().is_visible());
    assert_eq!(view.announced(), [updates::copy::UP_TO_DATE]);
    shell.window.destroy();

    // Only this build's own version: no notice at all, nothing said of updates.
    let shell = window(app, "update-check-installed-linux.json");
    let (view, texts) = (
        shell.updates_page().clone(),
        shell.updates_page().shown_text(),
    );
    assert!(has(&texts, "0.1.0 · build 6"));
    assert!(!has(&texts, updates::copy::UP_TO_DATE) && view.announced().is_empty());
    assert!(!texts.iter().any(|t| t.contains("is available")));
    shell.window.destroy();

    // An untracked build: the Mac's reason and note, a link to its releases page, no check and no switch to use.
    let shell = window(app, "update-check-untracked-linux.json");
    let (view, texts) = (
        shell.updates_page().clone(),
        shell.updates_page().shown_text(),
    );
    for want in [
        "Unknown version · untracked build".to_string(),
        word("noBuildNumber"),
        word("untrackedReason"),
        word("releases"),
    ] {
        assert!(has(&texts, &want), "{want:?} in {texts:?}");
    }
    assert!(!view.check_button().is_sensitive() && !view.automatic_row().is_sensitive());
    assert_eq!(view.target(), updates::RELEASES_PAGE);
    shell.window.destroy();

    // A pull-request or local build has a number but was never published: the Mac's "(untracked)", the same reason and no check.
    let shell = window(app, "update-check-untracked-build-linux.json");
    let (view, texts) = (
        shell.updates_page().clone(),
        shell.updates_page().shown_text(),
    );
    for want in [
        "0.1.0 · build 6 (untracked)".to_string(),
        word("noBuildNumber"),
        word("untrackedReason"),
    ] {
        assert!(has(&texts, &want), "{want:?} in {texts:?}");
    }
    assert!(!view.check_button().is_sensitive());
    shell.window.destroy();

    live(app);
    assert_eq!(
        super::gtk_warning_count(),
        criticals,
        "GTK logged a critical: {:?}",
        super::WARNED.lock().unwrap()
    );
}

/// Through a controller: the commands, the one notification per new build, what a failure says and what a preference that cannot
/// be saved does.
fn live(app: &adw::Application) {
    let scratch = Scratch::new("updates");
    let client = stand_in(&scratch.0);
    let store_path = scratch.0.join("state").join("updates.json");
    let shell = Shell::new(app, Source::Live(client));
    shell.set_update_store(Store::at(store_path.clone()));
    let outcomes: Rc<RefCell<Vec<Outcome>>> = Rc::default();
    let sink = outcomes.clone();
    *shell.on_update.borrow_mut() = Some(Box::new(move |outcome| sink.borrow_mut().push(outcome)));
    shell.window.present();
    super::settle_first_layout(&shell);
    shell.show(Page::Updates);
    settle(&shell);
    let log = || {
        std::fs::read_to_string(scratch.0.join("log"))
            .unwrap_or_default()
            .lines()
            .filter(|line| line.starts_with("update-check "))
            .map(String::from)
            .collect::<Vec<_>>()
    };
    let page = shell.updates_page().clone();
    // Opening the page reads this build only: no network.
    assert_eq!(log(), ["update-check --installed --json"]);
    assert!(page.shown_text().contains(&"0.1.0 · build 6".to_string()));

    // The button asks Go to check, once, while the progress line shows; the answer is told once and sends no notification.
    page.check_button().emit_clicked();
    assert!(shell.updates_counts().2 && !page.check_button().is_sensitive());
    assert!(
        page.shown_text()
            .contains(&updates::copy::CHECKING.to_string())
    );
    page.check_button().emit_clicked();
    settle(&shell);
    assert_eq!(
        log(),
        ["update-check --installed --json", "update-check --json"]
    );
    let line = updates::copy::AVAILABLE_LINE.replace("{}", "0.1.0 · build 7");
    assert!(page.shown_text().contains(&line));
    assert_eq!(page.announced(), std::slice::from_ref(&line));
    assert!(
        outcomes.borrow().is_empty(),
        "a person who pressed the button is looking at the answer"
    );
    assert!(shell.updates_preference().last_checked > 0);
    assert!(!shell.updates_preference().automatic);

    // A button press that finds the build current takes back a notification still showing (and sends nothing otherwise).
    std::fs::write(
        scratch.0.join("check"),
        read("update-check-current-linux.json"),
    )
    .unwrap();
    page.check_button().emit_clicked();
    settle(&shell);
    assert_eq!(*outcomes.borrow(), [Outcome::Withdraw]);
    std::fs::write(
        scratch.0.join("check"),
        read("update-check-available-linux.json"),
    )
    .unwrap();
    outcomes.borrow_mut().clear();

    // Allowing the daily check is kept in a private file, and nothing is checked before a check is due (one was just made).
    page.automatic_row().set_active(true);
    assert!(shell.updates_preference().automatic);
    let mode = |p: &Path| std::fs::metadata(p).unwrap().permissions().mode() & 0o777;
    assert_eq!(
        (mode(&store_path), mode(store_path.parent().unwrap())),
        (0o600, 0o700)
    );
    shell.start_update_schedule();
    settle(&shell);
    assert_eq!(log().len(), 3, "a check made today is not made again");
    // A day later (the file says so, as a restart reads it) the scheduled check runs and tells the new build once.
    let overdue = |notified: u32| {
        std::fs::write(
            &store_path,
            format!(r#"{{"automatic":true,"lastChecked":1,"notifiedBuild":{notified}}}"#),
        )
        .unwrap();
        shell.set_update_store(Store::at(store_path.clone()));
        shell.update_tick();
        settle(&shell);
    };
    overdue(0);
    assert_eq!(log().len(), 4);
    let told: Vec<_> = outcomes.borrow().clone();
    let [Outcome::Send(text)] = told.as_slice() else {
        panic!("one notification expected: {told:?}")
    };
    assert_eq!(text.title, "Agent Queue 0.1.0 · build 7 is available");
    assert_eq!(text.body, updates::copy::NOTIFICATION_BODY);
    assert_eq!(shell.updates_preference().notified_build, 7);
    // The next day finds the same build and says nothing; the notified build is kept across restarts.
    overdue(7);
    assert_eq!(log().len(), 5);
    assert_eq!(outcomes.borrow().len(), 2);
    assert_eq!(outcomes.borrow()[1], Outcome::Nothing);
    // Once the build is current the notification is taken back.
    std::fs::write(
        scratch.0.join("check"),
        read("update-check-current-linux.json"),
    )
    .unwrap();
    overdue(7);
    assert_eq!(outcomes.borrow()[2], Outcome::Withdraw);
    assert!(
        page.shown_text()
            .contains(&updates::copy::UP_TO_DATE.to_string())
    );

    // A feed that cannot be read is told in Go's words, once, and a failed attempt is not repeated until tomorrow.
    std::fs::write(scratch.0.join("fail"), "").unwrap();
    let told_before = page.announced().len();
    page.check_button().emit_clicked();
    settle(&shell);
    let failure = page
        .shown_text()
        .into_iter()
        .find(|t| t.starts_with("Could not check for updates."))
        .expect("the failure is shown");
    assert!(
        failure.contains("The update feed could not be reached"),
        "{failure}"
    );
    assert_eq!(page.announced().len(), told_before + 1);
    assert_eq!(page.announced().last(), Some(&failure));
    shell.update_tick();
    settle(&shell);
    assert_eq!(log().len(), 7, "one failed attempt, not one per tick");

    // Turning checks off takes back a notification still showing.
    page.automatic_row().set_active(true);
    outcomes.borrow_mut().clear();
    page.automatic_row().set_active(false);
    assert!(!shell.updates_preference().automatic);
    assert_eq!(*outcomes.borrow(), [Outcome::Withdraw]);

    // A choice that cannot be saved is told and not made: the switch goes back.
    std::fs::remove_file(scratch.0.join("fail")).unwrap();
    let blocker = scratch.0.join("blocker");
    std::fs::write(&blocker, "a file").unwrap();
    shell.set_update_store(Store::at(blocker.join("updates.json")));
    assert!(!shell.updates_preference().automatic);
    page.automatic_row().set_active(true);
    assert!(!shell.updates_preference().automatic && !page.automatic_row().is_active());
    assert!(
        page.shown_text()
            .iter()
            .any(|t| t.starts_with("Could not save this choice."))
    );
    shell.window.destroy();
}
