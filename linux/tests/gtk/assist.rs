//! Ask agent (WP10): the System page's button and the dialog it opens. The expectations are the Mac's words and flow
//! (`native/Assist/Assist.swift`, spec section 8) over Go's own answers (`assist-prepared.json` and `assist-result.json`, written
//! by Go's `TestAssistContractGolden`): the exact command and text are shown before anything runs, nothing runs before Send, each
//! suggestion applies by its own click through the operation the app already has, and the window never waits for Go or the harness.

use super::{pump, settle_first_layout};
use adw::prelude::*;
use agent_queue::assist::{Phase, copy};
use agent_queue::pages::Page;
use agent_queue::ui::{Shell, Source};
use gtk::glib;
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

fn queue() -> Vec<u8> {
    read("queue.json")
}

/// The text a widget shows, in order, from the widgets that are visible.
fn shown(widget: &gtk::Widget, out: &mut Vec<String>) {
    if !widget.is_visible() {
        return;
    }
    if let Some(label) = widget.downcast_ref::<gtk::Label>()
        && !label.label().is_empty()
    {
        out.push(label.label().to_string());
    }
    let mut child = widget.first_child();
    while let Some(c) = child {
        shown(&c, out);
        child = c.next_sibling();
    }
}

fn texts(assist: &agent_queue::assist_dialog::Assist) -> Vec<String> {
    let mut out = Vec::new();
    shown(
        &assist.dialog.child().expect("a dialog with content"),
        &mut out,
    );
    out
}

fn has(texts: &[String], want: &str) -> bool {
    texts.iter().any(|t| t == want)
}

/// libadwaita 1.5 opens a dialog's sheet on the second frame after it is mapped (`map_tick_cb`), and a close asked for before that
/// finds nothing open and does nothing: let those frames pass before any check closes the dialog.
fn opened(shell: &Rc<Shell>) {
    super::frames(&shell.window, 3);
}

fn wait(shell: &Rc<Shell>) {
    while shell.assist_in_flight() {
        glib::MainContext::default().iteration(true);
    }
    pump();
}

fn named<W: IsA<gtk::Widget>>(widget: &W) -> bool {
    gtk::test_accessible_has_property(
        &widget
            .clone()
            .upcast::<gtk::Widget>()
            .upcast::<gtk::Accessible>(),
        gtk::AccessibleProperty::Label,
    )
}

/// A scratch directory for the stand-ins, removed when the test ends.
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

    fn script(&self, name: &str, body: &str) -> String {
        let path = self.0.join(name);
        std::fs::write(&path, format!("#!/bin/sh\n{body}")).unwrap();
        std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o755)).unwrap();
        path.to_string_lossy().into_owned()
    }

    fn lines(&self, name: &str) -> Vec<String> {
        std::fs::read_to_string(self.0.join(name))
            .unwrap_or_default()
            .lines()
            .map(String::from)
            .collect()
    }
}

impl Drop for Scratch {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.0);
    }
}

/// `agent-heavy` as far as Ask agent uses it: the report (Go's own, with the command pointed at a harness stand-in and not a
/// preset), the decoding of the answer, learning changes that check the revision as Go does (each adds one), and the plain
/// operations. Each operation is logged.
fn stand_in(scratch: &Scratch, harness: &str) -> agent_queue::client::Client {
    let mut prepared: serde_json::Value =
        serde_json::from_slice(&read("assist-prepared.json")).unwrap();
    prepared["command"] = serde_json::json!([harness, "--read-only"]);
    prepared["preset"] = serde_json::json!(false);
    std::fs::write(scratch.0.join("prepared"), prepared.to_string()).unwrap();
    std::fs::write(scratch.0.join("revision"), "1").unwrap();
    let d = scratch.0.display();
    let heavy = scratch.script(
        "agent-heavy",
        &format!(
            r#"d='{d}'
case "$1" in assist|profiles|limit) echo "$*" >> "$d/log" ;; esac
case "$1 $2" in
"assist prepare") cat "$d/prepared" ;;
"assist parse") cat "$3" ;;
"profiles merge"|"profiles split"|"profiles edit"|"profiles significance")
  input=$(cat)
  echo "$input" > "$d/stdin-$2"
  want=$(cat "$d/revision")
  case "$input" in
  *"\"revision\":$want,"*) next=$((want + 1)); echo "$next" > "$d/revision"; echo "{{\"revision\":$next}}" ;;
  *) echo '{{"error":"The learning data changed since it was loaded. Reload and try again."}}'; exit 1 ;;
  esac ;;
"limit "*) echo '{{"message":"Parallel job limit changed."}}' ;;
"settings set") echo "$*" >> "$d/log"; echo '{{"message":"Headroom saved."}}' ;;
*) exit 9 ;;
esac
"#
        ),
    );
    agent_queue::client::Client::new(heavy)
}

fn window(app: &adw::Application, source: Source) -> Rc<Shell> {
    let shell = Shell::new(app, source);
    shell.window.present();
    settle_first_layout(&shell);
    shell.show(Page::System);
    pump();
    shell
}

/// The dialog says it closed once libadwaita has finished closing it, which can be a frame after `force_close` returns: wait for
/// frames, within a bound, and say what state it was in when it never does.
fn closes(shell: &Rc<Shell>, assist: &agent_queue::assist_dialog::Assist) {
    for _ in 0..240 {
        if assist.is_closed() {
            return;
        }
        super::frames(&shell.window, 1);
    }
    panic!(
        "the dialog did not report closed in 240 frames: mapped {}, phase {:?}, in flight {}",
        assist.dialog.is_mapped(),
        assist.phase(),
        assist.in_flight_steps()
    );
}

pub fn assist(app: &adw::Application) {
    super::watch_allocation_warnings();
    let criticals = super::gtk_warning_count();
    recorded(app);
    live(app);
    stopping(app);
    assert_eq!(
        super::gtk_warning_count(),
        criticals,
        "GTK logged a critical: {:?}",
        super::WARNED.lock().unwrap()
    );
}

/// What the dialog shows from the recorded answers of Go: the words, the order, the one-click-each and the nothing-stored.
fn recorded(app: &adw::Application) {
    let prepared: serde_json::Value =
        serde_json::from_slice(&read("assist-prepared.json")).unwrap();

    // Only the System page has the button, and only where something can answer it.
    let bare = window(app, Source::Fixture(queue(), None, None));
    assert!(
        !bare.ask_agent_button().is_visible(),
        "a recording with no answers has no Ask agent"
    );
    assert!(bare.open_assist().is_none());
    bare.window.destroy();

    let shell = Shell::new(app, Source::Fixture(queue(), None, None));
    shell.set_assist_recording(read("assist-prepared.json"), read("assist-result.json"));
    shell.window.present();
    settle_first_layout(&shell);
    shell.show(Page::Queue);
    assert!(!shell.ask_agent_button().is_visible());
    shell.show(Page::System);
    assert!(shell.ask_agent_button().is_visible());
    assert_eq!(
        shell.ask_agent_button().label().as_deref(),
        Some(copy::TITLE)
    );
    assert_eq!(
        shell.ask_agent_button().tooltip_text().as_deref(),
        Some(copy::HELP)
    );

    let assist = shell.open_assist().expect("the dialog opens");
    opened(&shell);
    assert_eq!(assist.dialog.title(), copy::TITLE);
    wait(&shell);
    let before = texts(&assist);
    // The consent, before anything is sent: the exact command, the harness, the names toggle, the exact text and its size.
    let command: Vec<String> = serde_json::from_value(prepared["command"].clone()).unwrap();
    assert!(
        has(&before, &agent_queue::harness::display(&command)),
        "{before:?}"
    );
    for want in [
        copy::INTRO,
        copy::COMMAND,
        copy::HARNESS,
        copy::INCLUDE_NAMES,
        copy::NAMES_HIDDEN,
    ] {
        assert!(has(&before, want), "{want}: {before:?}");
    }
    let size = agent_queue::assist::size(prepared["prompt"].as_str().unwrap().len());
    assert!(has(&before, &copy::exact(&size)), "{before:?}");
    assert_eq!(assist.shown_prompt(), prepared["prompt"].as_str().unwrap());
    assert!(!has(&before, copy::CUSTOM), "a preset is not warned about");
    assert!(!has(&before, copy::SUGGESTIONS), "no answer yet");
    assert!(assist.send.is_sensitive() && !assist.stop.is_visible());
    assert!(assist.picker.is_visible(), "two harnesses are offered");
    assert_eq!(assist.picker.selected(), 1, "Claude Code, as Go chose");
    assert!(!assist.names.is_active());
    assert!(assist.send.has_css_class("suggested-action"));

    // Send: the suggestions, their effect in the report's real names, the harness's own words as plain text.
    assist.send.emit_clicked();
    assert_eq!(assist.phase(), Phase::Running);
    wait(&shell);
    assert_eq!(assist.phase(), Phase::Idle);
    let after = texts(&assist);
    for want in [
        copy::SUGGESTIONS,
        "Two groups look alike.",
        "Merge ‘label-LABELSECRET’ (other-private-repo) into ‘go test ./... AWS_SECRET_ACCESS_KEY=ENVSECRET’ (acme-secret-project)",
        "Limit 3 → 2",
        "Headroom memory 20% → 25%, CPU 10% → 15%",
        "Pin script:deploy-alice-prod as significant for ‘label-LABELSECRET’ (other-private-repo)",
        "<b>Browser</b>",
        "Close tabs.",
    ] {
        assert!(has(&after, want), "{want}: {after:?}");
    }
    assert!(has(&after, &copy::source("Claude Code")));
    // Once answers show, Return must not ask again.
    assert!(!assist.send.has_css_class("suggested-action"));
    // One Apply for each suggestion that is not a note, each with its own name.
    let applies = assist.apply_buttons();
    assert_eq!(applies.len(), 6);
    let mut tips: Vec<String> = applies
        .iter()
        .map(|b| b.tooltip_text().unwrap().to_string())
        .collect();
    assert!(applies.iter().all(named));
    tips.sort();
    tips.dedup();
    assert_eq!(tips.len(), 6, "each Apply says what it does");
    // A recording changes nothing: Apply says so and stays available.
    applies[3].emit_clicked();
    wait(&shell);
    assert!(has(&texts(&assist), copy::RECORDED), "{:?}", texts(&assist));
    assert!(applies[3].is_sensitive());
    // Merge asks first, and the question is the Learning page's.
    applies[0].emit_clicked();
    let question = assist.confirmation_dialog().expect("merge asks first");
    assert_eq!(question.heading().as_deref(), Some("Share learning?"));
    question.emit_by_name_with_details::<()>(
        "response",
        glib::Quark::from_str("cancel"),
        &[&"cancel"],
    );
    pump();
    // Names: asking again builds a fresh report, and the answer is gone with it (nothing is stored).
    assist.names.set_active(true);
    wait(&shell);
    assert!(assist.names.is_active());
    assert!(has(&texts(&assist), copy::NAMES_SENT));
    assert!(!has(&texts(&assist), copy::SUGGESTIONS));
    assert!(assist.apply_buttons().is_empty());

    // Closing the dialog ends it; the next opening starts clean.
    assist.dialog.force_close();
    closes(&shell, &assist);
    let again = shell.open_assist().expect("opens again");
    opened(&shell);
    wait(&shell);
    assert!(!has(&texts(&again), copy::SUGGESTIONS));
    again.dialog.force_close();
    pump();
    shell.window.destroy();
}

/// Go and the harness for real (stand-ins for both): nothing runs before Send, the harness gets exactly the shown text, and each
/// Apply is one operation, learning changes carrying the revision Go gave.
fn live(app: &adw::Application) {
    let scratch = Scratch::new("assist");
    let d = scratch.0.display();
    let harness = scratch.script(
        "harness",
        &format!(
            r#"touch '{d}/ran'
cat > '{d}/stdin'
pwd > '{d}/cwd'
cat '{d}/answer'
"#
        ),
    );
    std::fs::write(scratch.0.join("answer"), read("assist-result.json")).unwrap();
    let shell = window(app, Source::Live(stand_in(&scratch, &harness)));
    assert!(shell.ask_agent_button().is_visible());
    let assist = shell.open_assist().expect("the dialog opens");
    opened(&shell);
    wait(&shell);
    assert_eq!(scratch.lines("log"), ["assist prepare --json"]);
    assert!(
        !scratch.0.join("ran").exists(),
        "the harness runs only after Send"
    );
    let before = texts(&assist);
    assert!(
        has(&before, copy::CUSTOM),
        "a command that is not a preset is warned about: {before:?}"
    );
    assert!(
        has(&before, &format!("{harness} --read-only")),
        "{before:?}"
    );

    // The names toggle builds the report again, for the same harness.
    assist.names.set_active(true);
    wait(&shell);
    assert_eq!(
        scratch.lines("log"),
        [
            "assist prepare --json",
            "assist prepare --runner claude --names --json"
        ]
    );
    assert!(!scratch.0.join("ran").exists());

    // Send runs the harness with exactly the shown text, and the answer comes back through Go.
    let shown_text = assist.shown_prompt();
    assist.send.emit_clicked();
    while assist.phase() == Phase::Running {
        // The window keeps answering events while the harness works.
        glib::MainContext::default().iteration(true);
    }
    wait(&shell);
    assert_eq!(
        std::fs::read_to_string(scratch.0.join("stdin")).unwrap(),
        shown_text
    );
    let cwd = std::fs::read_to_string(scratch.0.join("cwd")).unwrap();
    assert!(cwd.contains("agent-assist."), "{cwd}");
    assert!(
        !Path::new(cwd.trim()).exists(),
        "the harness directory is removed"
    );
    assert!(has(&texts(&assist), "Two groups look alike."));
    let applies = assist.apply_buttons();
    assert_eq!(applies.len(), 6);

    // Limit: one operation, once.
    applies[3].emit_clicked();
    wait(&shell);
    assert_eq!(
        scratch.lines("log").last().map(String::as_str),
        Some("limit 2 --json")
    );
    assert!(has(&texts(&assist), copy::APPLIED));
    assert!(!applies[3].is_sensitive(), "applied once");

    // Merge declines and accepts; the change carries the report's revision, and the next learning change the one after it.
    applies[0].emit_clicked();
    let question = assist.confirmation_dialog().expect("merge asks first");
    question.emit_by_name_with_details::<()>(
        "response",
        glib::Quark::from_str("cancel"),
        &[&"cancel"],
    );
    pump();
    assert!(assist.confirmation_dialog().is_none());
    assert!(
        !scratch
            .lines("log")
            .iter()
            .any(|l| l.starts_with("profiles"))
    );
    applies[0].emit_clicked();
    let question = assist.confirmation_dialog().expect("merge asks first");
    question.emit_by_name_with_details::<()>(
        "response",
        glib::Quark::from_str("accept"),
        &[&"accept"],
    );
    wait(&shell);
    let prepared: serde_json::Value =
        serde_json::from_slice(&read("assist-prepared.json")).unwrap();
    let (g1, g2) = (
        prepared["groups"]["g1"]["id"].as_str().unwrap(),
        prepared["groups"]["g2"]["id"].as_str().unwrap(),
    );
    assert_eq!(
        scratch.lines("log").last().cloned(),
        Some(format!("profiles merge {g1} --json"))
    );
    let sent: serde_json::Value =
        serde_json::from_str(&scratch.lines("stdin-merge").join("")).unwrap();
    assert_eq!(sent, serde_json::json!({"revision": 1, "targetId": g2}));
    assert!(!applies[0].is_sensitive());
    applies[1].emit_clicked();
    let question = assist.confirmation_dialog().expect("split asks first");
    question.emit_by_name_with_details::<()>(
        "response",
        glib::Quark::from_str("accept"),
        &[&"accept"],
    );
    wait(&shell);
    let sent: serde_json::Value =
        serde_json::from_str(&scratch.lines("stdin-split").join("")).unwrap();
    assert_eq!(sent["revision"], 2, "{sent}");
    assert!(!applies[1].is_sensitive());

    // A rename is one learning change with no question, and a refusal from Go is said in its words and can be tried again.
    std::fs::write(scratch.0.join("revision"), "9").unwrap();
    applies[2].emit_clicked();
    wait(&shell);
    assert!(
        has(
            &texts(&assist),
            "The learning data changed since it was loaded. Reload and try again."
        ),
        "{:?}",
        texts(&assist)
    );
    assert!(applies[2].is_sensitive());
    // The headroom is two operations, in the Mac's order.
    applies[4].emit_clicked();
    wait(&shell);
    let log = scratch.lines("log");
    assert_eq!(
        log[log.len() - 2..],
        [
            "settings set headroom.memory 25 --json",
            "settings set headroom.cpu 15 --json"
        ]
    );
    assist.dialog.force_close();
    pump();
    shell.window.destroy();
}

/// Stop and Close end a harness that is working, and nothing shows a failure for it.
fn stopping(app: &adw::Application) {
    let scratch = Scratch::new("assist-stop");
    let d = scratch.0.display();
    let harness = scratch.script("harness", &format!("touch '{d}/running'\nexec sleep 60\n"));
    let shell = window(app, Source::Live(stand_in(&scratch, &harness)));
    let assist = shell.open_assist().expect("the dialog opens");
    opened(&shell);
    wait(&shell);
    assist.send.emit_clicked();
    assert_eq!(assist.phase(), Phase::Running);
    assert!(assist.stop.is_visible() && !assist.send.is_sensitive());
    assert!(has(&texts(&assist), &copy::waiting("Claude Code")));
    // The window answers events while the harness works: wait for it to start on the main loop itself.
    while !scratch.0.join("running").exists() {
        glib::MainContext::default().iteration(false);
        std::thread::yield_now();
    }
    assist.stop.emit_clicked();
    wait(&shell);
    assert_eq!(assist.phase(), Phase::Idle);
    let after = texts(&assist);
    assert!(
        !has(&after, copy::SUGGESTIONS) && !has(&after, copy::STOPPED),
        "{after:?}"
    );
    assert!(assist.send.is_sensitive() && !assist.stop.is_visible());

    // Closing the dialog while it works stops it too.
    std::fs::remove_file(scratch.0.join("running")).unwrap();
    assist.send.emit_clicked();
    while !scratch.0.join("running").exists() {
        glib::MainContext::default().iteration(false);
        std::thread::yield_now();
    }
    assist.dialog.force_close();
    closes(&shell, &assist);
    wait(&shell);
    shell.window.destroy();
}
