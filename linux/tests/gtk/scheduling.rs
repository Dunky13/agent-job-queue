//! The Scheduling row group (WP10): Settings > Scheduling, the Queue page's Parallel and Scheduling pickers with the advice hint
//! beside them, and Settings > General's start at login. The expectations are the Mac's words and structure
//! (`native/Settings/QueueSettings.swift`, `native/Queue/QueueSection.swift`) in the shared copy (`schedulingPage` and
//! `loginPage` in `ui-copy.json`), Go's own choices, range and sentences, and this platform's words.

use super::{copy, fixture, pump, text_of};
use adw::prelude::*;
use agent_queue::autostart::{self, LoginItem, State, Status};
use agent_queue::client::{Headroom, QueueAction, parse_status};
use agent_queue::general;
use agent_queue::pages::Page;
use agent_queue::ui::{Shell, Source};
use agent_queue::words;
use gtk::glib;
use serde_json::{Value, json};
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::rc::Rc;

fn fresh() -> Value {
    serde_json::from_slice(&fixture()).unwrap()
}

fn read(name: &str) -> Vec<u8> {
    std::fs::read(
        Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../native/tests/fixtures")
            .join(name),
    )
    .unwrap_or_else(|e| panic!("{name}: {e}"))
}

fn settle(shell: &Rc<Shell>) {
    while shell.is_refreshing()
        || shell.advice_in_flight()
        || shell.settings_in_flight()
        || shell.login_in_flight()
        || shell.actions_locked()
    {
        glib::MainContext::default().iteration(true);
    }
    pump();
}

fn subtitle(row: &adw::SwitchRow) -> String {
    row.subtitle().map(|s| s.to_string()).unwrap_or_default()
}

fn platform(text: &str) -> String {
    words::platform(text)
}

fn shows(texts: &[String], wanted: &[String], what: &str) {
    for want in wanted {
        assert!(
            texts.iter().any(|t| t == want),
            "{what} lacks {want:?}: {texts:?}"
        );
    }
}

/// A window on a recorded status, with the headroom and the advice recorded, on the Scheduling page once read.
fn window(
    app: &adw::Application,
    status: &Value,
    advice: Option<&Value>,
    settings: Option<Vec<u8>>,
) -> Rc<Shell> {
    let shell = Shell::new(
        app,
        Source::Fixture(
            status.to_string().into_bytes(),
            advice.map(|a| a.to_string().into_bytes()),
            settings,
        ),
    );
    shell.window.present();
    super::settle_first_layout(&shell);
    shell.render_at(
        parse_status(status.to_string().as_bytes()).unwrap(),
        1_792_404_000.0,
    );
    shell.show(Page::Scheduling);
    settle(&shell);
    shell
}

/// Moves a combo row to the choice with this label, as a person does, and lets what that starts end.
fn choose(shell: &Rc<Shell>, row: &adw::ComboRow, label: &str) {
    let model = row.model().and_downcast::<gtk::StringList>().unwrap();
    let at = (0..model.n_items())
        .find(|i| model.string(*i).is_some_and(|s| s == label))
        .unwrap_or_else(|| panic!("no choice {label}"));
    row.set_selected(at);
    settle(shell);
}

/// Whether `widget` holds the window's focus, or one of its parts does.
fn has_focus(shell: &Shell, widget: &impl IsA<gtk::Widget>) -> bool {
    gtk::prelude::GtkWindowExt::focus(&shell.window)
        .is_some_and(|f| &f == widget.upcast_ref::<gtk::Widget>() || f.is_ancestor(widget))
}

/// Step 15: Settings > Scheduling, and the Queue page's pickers.
pub fn scheduling_page(app: &adw::Application) {
    let shared = copy();
    let page = &shared["schedulingPage"];
    let list =
        |key: &str| -> Vec<String> { page[key].as_array().unwrap().iter().map(text_of).collect() };
    let (parallel, mode, headroom) = (list("parallel"), list("mode"), list("headroom"));
    let settings = read("learning-settings.json");

    // The page in the Mac's order and words, with Go's headroom, range and choices.
    let shell = window(app, &fresh(), None, Some(settings.clone()));
    let texts = shell.scheduling_page().shown_text();
    let mut wanted: Vec<String> = vec![
        Page::Scheduling.subtitle().into(),
        parallel[0].clone(),
        parallel[1].clone(),
        parallel[2].clone(),
        platform(&parallel[3]),
        mode[0].clone(),
        mode[1].clone(),
        mode[2].clone(),
        mode[3].clone(),
        headroom[0].clone(),
        headroom[1].clone(),
        headroom[2].clone(),
        headroom[3].clone(),
        // The caption with Go's range sentence, trimmed as the Mac trims it.
        format!(
            "{} From 5 to 50 percent.",
            text_of(&page["headroomCaption"])
                .trim_end_matches("{}")
                .trim_end()
        ),
    ];
    wanted.dedup();
    shows(&texts, &wanted, "the Scheduling page");
    // The order is the Mac's: Parallel jobs, Mode, Headroom.
    let at = |text: &str| texts.iter().position(|t| t == text).unwrap_or(usize::MAX);
    assert!(
        at(&parallel[0]) < at(&mode[0]) && at(&mode[0]) < at(&headroom[0]),
        "{texts:?}"
    );
    assert!(
        !texts.iter().any(|t| t.contains("Mac")),
        "no Mac word on the page: {texts:?}"
    );
    assert!(
        !texts.contains(&text_of(&page["reading"]))
            && !texts.contains(&text_of(&page["unreadable"])),
        "the headroom was read: {texts:?}"
    );
    let (limit, scheduling, memory, cpu) = shell.scheduling_page().rows();
    assert_eq!(
        (memory.text().as_str(), cpu.text().as_str()),
        ("10%", "10%")
    );
    assert_eq!(
        (memory.adjustment().lower(), memory.adjustment().upper()),
        (5.0, 50.0),
        "the range is Go's"
    );
    let [(limits, limit_now, limit_on), (modes, mode_now, mode_on)] =
        shell.scheduling_page().choice_state();
    assert_eq!(limits, ["1", "2", "3", "4", "5", "6", "7", "8"]);
    assert_eq!(limit_now.as_deref(), Some("1"), "the queue's own limit");
    assert_eq!(modes, ["Fixed", "Adaptive"], "Go's modes, in its order");
    assert_eq!(mode_now.as_deref(), Some("Adaptive"));
    assert!(limit_on && mode_on);
    // The over-headroom notice is Go's template with its numbers spelled as the job rows spell them.
    let reading = parse_status(&fixture()).unwrap();
    let scheduler = reading.scheduler.as_ref().unwrap();
    let notice = words::over_headroom_notice(
        scheduler.over_headroom_text.as_deref().unwrap(),
        scheduler.over_headroom_values.as_ref(),
    );
    assert!(texts.contains(&notice), "{texts:?}");

    // Accessible names: the limit and the headroom rows, with the Mac's words; each row is reached by keyboard.
    for (row, what) in [
        (limit.upcast_ref::<gtk::Widget>(), "limit"),
        (scheduling.upcast_ref(), "scheduling"),
        (memory.upcast_ref(), "memory"),
        (cpu.upcast_ref(), "cpu"),
    ] {
        assert!(row.grab_focus(), "{what} takes focus");
        assert!(has_focus(&shell, row), "{what} holds focus");
        assert!(row.is_focusable() || row.first_child().is_some(), "{what}");
    }
    for (row, property) in [
        (
            limit.upcast_ref::<gtk::Widget>(),
            gtk::AccessibleProperty::Label,
        ),
        (memory.upcast_ref(), gtk::AccessibleProperty::Label),
        (memory.upcast_ref(), gtk::AccessibleProperty::ValueText),
        (cpu.upcast_ref(), gtk::AccessibleProperty::Label),
    ] {
        assert!(
            gtk::test_accessible_has_property(row.upcast_ref::<gtk::Accessible>(), property),
            "{row:?} {property:?}"
        );
    }

    // A limit Go allows is sent as the Mac sends it, and the page shows what the queue reports afterwards: a recorded
    // status cannot change the queue, so the choice goes back.
    choose(&shell, limit, "4");
    assert_eq!(shell.queue_actions_sent(), [QueueAction::Limit(4)]);
    assert_eq!(
        shell.scheduling_page().choice_state()[0].1.as_deref(),
        Some("1"),
        "the limit the queue reports"
    );
    choose(&shell, scheduling, "Fixed");
    assert_eq!(
        shell.queue_actions_sent(),
        [
            QueueAction::Limit(4),
            QueueAction::Scheduling("fixed".into())
        ]
    );
    // A choice Go marks as not allowed is never sent, and the row goes back to the queue's value.
    let mut refused = fresh();
    refused["queue"]["actions"]["limit"]["choices"][4]["enabled"] = json!(false);
    let blocked = window(app, &refused, None, Some(settings.clone()));
    choose(&blocked, blocked.scheduling_page().rows().0, "5");
    assert!(blocked.queue_actions_sent().is_empty());
    assert_eq!(
        blocked.scheduling_page().choice_state()[0].1.as_deref(),
        Some("1")
    );
    blocked.window.destroy();

    // Go's permission rules the rows: with the whole limit action off the row is off, and a queue without a scheduler hides
    // the mode, as on the Mac.
    let mut off = fresh();
    off["queue"]["actions"]["limit"]["enabled"] = json!(false);
    off["queue"]["actions"]["scheduling"]["visible"] = json!(false);
    off["queue"]["actions"]["scheduling"]["enabled"] = json!(false);
    let off_shell = window(app, &off, None, Some(settings.clone()));
    assert!(!off_shell.scheduling_page().choice_state()[0].2);
    assert!(!off_shell.scheduling_page().mode_group().is_visible());
    assert!(!off_shell.pickers().widgets().2.is_visible());
    off_shell.window.destroy();

    // The headroom: a value inside Go's range is saved through `settings set` (a recorded status cannot, and says so in
    // the Mac's words), and the row goes back to Go's value.
    memory.set_value(25.0);
    settle(&shell);
    assert_eq!(shell.headroom_sent(), [(Headroom::Memory, 25)]);
    let texts = shell.scheduling_page().shown_text();
    assert!(
        texts.contains(
            &"Could not save the headroom. A recorded status cannot change the queue.".to_string()
        ),
        "{texts:?}"
    );
    assert_eq!(memory.text().as_str(), "10%", "Go's value again");
    // A value typed outside the range, or that is no number, never leaves the page: Go's own sentence says why.
    let sent = shell.headroom_sent().len();
    for typed in ["99", "4%", "abc", ""] {
        // Opening the page again clears the last refusal, so each text is refused on its own.
        shell.show(Page::Scheduling);
        settle(&shell);
        assert!(
            !shell
                .scheduling_page()
                .shown_text()
                .iter()
                .any(|t| t.contains("whole percent")),
            "{typed:?}"
        );
        memory.set_text(typed);
        memory.update();
        pump();
        let texts = shell.scheduling_page().shown_text();
        assert!(
            texts.contains(&"Memory headroom is a whole percent from 5 to 50.".to_string()),
            "{typed:?}: {texts:?}"
        );
        assert_eq!(memory.text().as_str(), "10%", "{typed:?}");
    }
    // A refusal is announced, and the row it is about is marked invalid with the sentence as its error message, until the
    // refusal goes. GTK logs a GLib-GObject critical for a value of the wrong type: none may appear from here to the end.
    super::watch_allocation_warnings();
    let criticals = super::gtk_warning_count();
    shell.show(Page::Scheduling);
    settle(&shell);
    let accessible = |row: &adw::SpinRow| row.clone().upcast::<gtk::Accessible>();
    assert!(!gtk::test_accessible_has_state(
        &accessible(memory),
        gtk::AccessibleState::Invalid
    ));
    memory.set_text("99");
    memory.update();
    pump();
    assert!(gtk::test_accessible_has_state(
        &accessible(memory),
        gtk::AccessibleState::Invalid
    ));
    // The error-message relation is set where GTK takes it (not on 4.14, where setting it only logs a critical).
    assert_eq!(
        gtk::test_accessible_has_relation(
            &accessible(memory),
            gtk::AccessibleRelation::ErrorMessage
        ),
        agent_queue::system::keeps_error_message()
    );
    assert!(
        !gtk::test_accessible_has_state(&accessible(cpu), gtk::AccessibleState::Invalid),
        "only the row it is about"
    );
    assert_eq!(
        shell
            .scheduling_page()
            .announced()
            .last()
            .map(String::as_str),
        Some("Memory headroom is a whole percent from 5 to 50.")
    );
    // A second refusal that reads like the first is announced too: it is the event that is told, not the sentence.
    let heard = shell.scheduling_page().announced().len();
    memory.set_text("1");
    memory.update();
    pump();
    assert_eq!(
        shell.scheduling_page().announced().len(),
        heard + 1,
        "{:?}",
        shell.scheduling_page().announced()
    );
    assert_eq!(
        shell
            .scheduling_page()
            .announced()
            .last()
            .map(String::as_str),
        Some("Memory headroom is a whole percent from 5 to 50.")
    );
    shell.show(Page::Scheduling);
    settle(&shell);
    assert!(!gtk::test_accessible_has_state(
        &accessible(memory),
        gtk::AccessibleState::Invalid
    ));
    cpu.set_text("1000");
    cpu.update();
    pump();
    assert!(
        shell
            .scheduling_page()
            .shown_text()
            .contains(&"CPU headroom is a whole percent from 5 to 50.".to_string())
    );
    assert_eq!(
        shell.headroom_sent().len(),
        sent,
        "nothing outside the range is sent"
    );
    // Typed with its unit and inside the range it is sent, and the error goes away.
    cpu.set_text(" 30 % ");
    cpu.update();
    settle(&shell);
    assert_eq!(shell.headroom_sent().last(), Some(&(Headroom::Cpu, 30)));
    assert!(
        !shell
            .scheduling_page()
            .shown_text()
            .iter()
            .any(|t| t.contains("whole percent")),
        "a new choice clears the old refusal"
    );
    shell.window.destroy();

    // Reading the headroom: before it arrives the page says so, a failed read says why, and a recording without one says
    // it could not be read.
    let reading = Shell::new(
        app,
        Source::Fixture(fixture(), None, Some(settings.clone())),
    );
    reading.window.present();
    reading.render_at(parse_status(&fixture()).unwrap(), 1_792_404_000.0);
    reading.read_settings();
    let during = reading.scheduling_page().shown_text();
    assert!(during.contains(&text_of(&page["reading"])), "{during:?}");
    settle(&reading);
    reading.window.destroy();
    let missing = window(app, &fresh(), None, None);
    let texts = missing.scheduling_page().shown_text();
    assert!(texts.contains(&text_of(&page["unreadable"])), "{texts:?}");
    assert!(!missing.scheduling_page().rows().2.is_visible());
    missing.window.destroy();
    let failed = window(app, &fresh(), None, Some(b"{\"headroom.cpu\":10}".to_vec()));
    let texts = failed.scheduling_page().shown_text();
    assert!(
        texts
            .iter()
            .any(|t| t.starts_with("Could not read the headroom. The queue answered with a response this app does not understand")),
        "{texts:?}"
    );
    assert!(texts.contains(&text_of(&page["unreadable"])), "{texts:?}");
    // A failure with no row it is about is announced from the page, which is on screen (GTK drops one from a hidden group).
    assert!(
        failed
            .scheduling_page()
            .announced()
            .iter()
            .any(|t| t.starts_with("Could not read the headroom. ")),
        "{:?}",
        failed.scheduling_page().announced()
    );
    failed.window.destroy();
    // Refresh on the page reads again.
    let reads = shell_reads_after_refresh(app, &settings);
    assert_eq!(reads.1, reads.0 + 1, "Refresh reads the headroom again");

    queue_pickers(app, &shared, &settings);
    live_changes(app);
    assert_eq!(
        super::gtk_warning_count(),
        criticals,
        "GTK logged a critical: {:?}",
        super::WARNED.lock().unwrap()
    );
}

/// The controller stand-in: it answers `status` and `advice` with the recorded readings, keeps the two headrooms it is told
/// and logs each change it is asked for.
fn stand_in(dir: &Path) -> agent_queue::client::Client {
    let script = format!(
        r#"#!/bin/sh
d='{dir}'
case "$1" in
status) cat '{status}' ;;
advice) cat '{advice}' ;;
settings)
  if [ "$2" = get ]; then
    m=$(cat "$d/memory" 2>/dev/null || echo 10); c=$(cat "$d/cpu" 2>/dev/null || echo 10)
    printf '{{"headroom.cpu":%s,"headroom.memory":%s,"headroomRange":{{"cpuError":"CPU headroom is a whole percent from 5 to 50.","max":50,"memoryError":"Memory headroom is a whole percent from 5 to 50.","min":5,"text":"From 5 to 50 percent."}}}}\n' "$c" "$m"
  else
    echo "$*" >> "$d/log"
    echo "$4" > "$d/${{3#headroom.}}"
    printf '{{"message":"saved %s"}}\n' "$3"
  fi ;;
limit|scheduling) echo "$*" >> "$d/log"; printf '{{"message":"changed %s %s"}}\n' "$1" "$2" ;;
*) exit 9 ;;
esac
"#,
        dir = dir.display(),
        status = Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../native/tests/fixtures/queue.json")
            .display(),
        advice = Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../native/tests/fixtures/learning-advice.json")
            .display(),
    );
    let path = dir.join("agent-heavy");
    std::fs::write(&path, script).unwrap();
    std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o755)).unwrap();
    agent_queue::client::Client::new(path)
}

/// Changes through a controller that accepts them: the commands are the Mac's, a headroom is shown as Go read it back, saves
/// go one at a time and the newest choice of a headroom replaces one that was not sent yet.
fn live_changes(app: &adw::Application) {
    let scratch = Scratch::new("live");
    let client = stand_in(&scratch.0);
    let shell = Shell::new(app, Source::Live(client));
    shell.set_login_item(LoginItem::recorded(State {
        status: Status::NotRegistered,
        can_enable: true,
    }));
    shell.window.present();
    shell.refresh();
    shell.show(Page::Scheduling);
    settle(&shell);
    let (limit, mode, memory, cpu) = shell.scheduling_page().rows();
    let log = || {
        std::fs::read_to_string(scratch.0.join("log"))
            .unwrap_or_default()
            .lines()
            .map(String::from)
            .collect::<Vec<_>>()
    };
    assert_eq!(memory.text().as_str(), "10%");
    memory.set_value(25.0);
    settle(&shell);
    assert_eq!(memory.text().as_str(), "25%", "the value Go reads back");
    assert!(
        shell
            .scheduling_page()
            .shown_text()
            .contains(&"saved headroom.memory".to_string()),
        "Go's sentence after the save is shown"
    );
    // Held down, the stepper asks for 11, 12 and 13 before the first is answered: the first is sent, then the newest.
    memory.set_value(11.0);
    memory.set_value(12.0);
    memory.set_value(13.0);
    cpu.set_value(40.0);
    settle(&shell);
    assert_eq!(
        log(),
        [
            "settings set headroom.memory 25 --json",
            "settings set headroom.memory 11 --json",
            "settings set headroom.memory 13 --json",
            "settings set headroom.cpu 40 --json",
        ]
    );
    assert_eq!(
        (memory.text().as_str(), cpu.text().as_str()),
        ("13%", "40%")
    );
    choose(&shell, limit, "4");
    choose(&shell, mode, "Fixed");
    assert_eq!(&log()[4..], ["limit 4 --json", "scheduling fixed --json"]);
    assert_eq!(
        shell.queue_actions_sent(),
        [
            QueueAction::Limit(4),
            QueueAction::Scheduling("fixed".into())
        ]
    );
    shell.window.destroy();
}

fn shell_reads_after_refresh(app: &adw::Application, settings: &[u8]) -> (u32, u32) {
    let shell = window(app, &fresh(), None, Some(settings.to_vec()));
    let before = shell.settings_reads();
    gtk::prelude::WidgetExt::activate_action(&shell.window, "win.refresh", None).unwrap();
    settle(&shell);
    let after = shell.settings_reads();
    shell.window.destroy();
    (before, after)
}

/// The Queue page's Parallel and Scheduling pickers and the hint beside them.
fn queue_pickers(app: &adw::Application, shared: &Value, settings: &[u8]) {
    let page = &shared["schedulingPage"];
    let pickers_copy: Vec<String> = page["pickers"]
        .as_array()
        .unwrap()
        .iter()
        .map(text_of)
        .collect();
    let advice: Value = serde_json::from_slice(&read("learning-advice.json")).unwrap();
    let shell = window(app, &fresh(), Some(&advice), Some(settings.to_vec()));
    shell.show(Page::Queue);
    settle(&shell);
    let pickers = shell.pickers();
    let (limit, mode, mode_box) = pickers.widgets();
    let [(limits, limit_now, limit_on), (modes, mode_now, _)] = pickers.state();
    assert_eq!(limits, ["1", "2", "3", "4", "5", "6", "7", "8"]);
    assert_eq!(limit_now.as_deref(), Some("1"));
    assert_eq!(modes, ["Fixed", "Adaptive"]);
    assert_eq!(mode_now.as_deref(), Some("Adaptive"));
    assert!(limit_on && mode_box.is_visible());
    // Their labels and help are the Mac's words; the limit's help names the range Go offers.
    let label_of = |picker: Option<gtk::Widget>| {
        picker
            .and_then(|w| w.first_child())
            .and_downcast::<gtk::Label>()
            .map(|label| label.label().to_string())
    };
    assert_eq!(
        [
            label_of(pickers.root.first_child()),
            label_of(pickers.root.last_child())
        ],
        [Some(pickers_copy[0].clone()), Some(pickers_copy[1].clone())]
    );
    assert_eq!(
        limit.tooltip_text().as_deref(),
        Some(words::fill(&pickers_copy[3], &[", 1 to 8".into()]).as_str())
    );
    assert_eq!(
        mode.tooltip_text().as_deref(),
        Some(pickers_copy[4].as_str())
    );
    for (widget, name) in [(limit, &pickers_copy[2]), (mode, &pickers_copy[1])] {
        assert!(gtk::test_accessible_has_property(
            widget.upcast_ref::<gtk::Accessible>(),
            gtk::AccessibleProperty::Label
        ));
        assert!(widget.grab_focus(), "{name} takes focus");
    }
    // The hint is shown only while the advice is about the limit the queue has now (here it is 1, and the advice is for 2).
    assert!(!pickers.hint.is_visible());
    let mut at_two = fresh();
    at_two["queue"]["limit"] = json!(2);
    let choices = at_two["queue"]["actions"]["limit"]["choices"]
        .as_array_mut()
        .unwrap();
    choices[0]["enabled"] = json!(true);
    choices[1]["enabled"] = json!(false);
    let hinted = window(app, &at_two, Some(&advice), Some(settings.to_vec()));
    hinted.show(Page::Queue);
    settle(&hinted);
    let hint = &hinted.pickers().hint;
    assert!(hint.is_visible());
    assert_eq!(hint.label().as_str(), "Advice: lower to 1");
    assert_eq!(hint.tooltip_text().as_deref(), advice["reason"].as_str());
    assert!(gtk::test_accessible_has_property(
        hint.upcast_ref::<gtk::Accessible>(),
        gtk::AccessibleProperty::Label
    ));
    // Choosing a limit sends it, and the picker goes back to the queue's own after a recorded status refuses.
    let (hinted_limit, ..) = hinted.pickers().widgets();
    hinted_limit.set_selected(2);
    settle(&hinted);
    assert_eq!(hinted.queue_actions_sent(), [QueueAction::Limit(3)]);
    assert_eq!(hinted.pickers().state()[0].1.as_deref(), Some("2"));
    hinted.window.destroy();
    // The Queue page's pickers and the page's rows are two views of one value.
    limit.set_selected(3);
    settle(&shell);
    assert_eq!(shell.queue_actions_sent(), [QueueAction::Limit(4)]);
    mode.set_selected(0);
    settle(&shell);
    assert_eq!(
        shell.queue_actions_sent().last(),
        Some(&QueueAction::Scheduling("fixed".into()))
    );
    // A failed read turns them off, with the rest of the queue's controls.
    shell.render_error("The queue did not respond.");
    assert!(!shell.pickers().state()[0].2 && !shell.pickers().state()[1].2);
    assert!(!shell.scheduling_page().choice_state()[0].2);
    shell.window.destroy();
    // Without a scheduler the Scheduling picker is hidden, as on the Mac.
    let mut none = fresh();
    none.as_object_mut().unwrap().remove("scheduler");
    none["queue"]["actions"]["scheduling"]["visible"] = json!(false);
    none["queue"]["actions"]["scheduling"]["enabled"] = json!(false);
    let bare = window(app, &none, None, None);
    bare.show(Page::Queue);
    assert!(!bare.pickers().widgets().2.is_visible());
    bare.window.destroy();
}

/// A scratch directory for the login item's files.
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

    /// A login item over this directory for an app installed in it.
    fn item(&self) -> (LoginItem, PathBuf) {
        let bin = self.0.join("usr/bin");
        std::fs::create_dir_all(&bin).unwrap();
        let exe = bin.join("agent-queue");
        std::fs::write(&exe, "").unwrap();
        std::fs::set_permissions(&exe, std::fs::Permissions::from_mode(0o755)).unwrap();
        (
            LoginItem::files(
                self.0.join("config/autostart"),
                Some(exe.clone()),
                bin,
                vec!["GNOME".into()],
                vec![],
            ),
            exe,
        )
    }
}

impl Drop for Scratch {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.0);
    }
}

fn general_window(app: &adw::Application, item: LoginItem) -> Rc<Shell> {
    let shell = Shell::new(app, Source::Fixture(fixture(), None, None));
    shell.window.present();
    super::settle_first_layout(&shell);
    shell.set_login_item(item);
    shell.show(Page::General);
    settle(&shell);
    shell
}

/// Step 16: Settings > General, the login item.
pub fn general_page(app: &adw::Application) {
    let shared = copy();
    let login = &shared["loginPage"];
    let word = |key: &str| text_of(&login[key]);

    // The page: the Login group with one switch, the state in words under it, and the Mac's caption.
    let scratch = Scratch::new("general");
    let (item, exe) = scratch.item();
    let shell = general_window(app, item.clone());
    let page = shell.general_page();
    let texts = page.shown_text();
    shows(
        &texts,
        &[
            Page::General.subtitle().into(),
            word("title"),
            word("switch"),
            word("notRegistered"),
            word("caption"),
        ],
        "the General page",
    );
    assert!(!page.switch().is_active() && page.switch().is_sensitive());
    assert_eq!(subtitle(page.switch()).as_str(), word("notRegistered"));
    // The switch is reachable by keyboard and named by its words.
    assert!(page.switch().grab_focus() && has_focus(&shell, page.switch()));
    assert!(
        gtk::test_accessible_has_property(
            page.switch().upcast_ref::<gtk::Accessible>(),
            gtk::AccessibleProperty::Label
        ) || !page.switch().title().is_empty()
    );

    // Turning it on writes the entry for the installed executable, with the login argument, and shows what is on disk.
    page.switch().set_active(true);
    settle(&shell);
    assert_eq!(shell.login_sent(), [true]);
    assert!(page.switch().is_active());
    assert_eq!(subtitle(page.switch()).as_str(), word("enabled"));
    let entry = item.entry().unwrap();
    let written = std::fs::read_to_string(&entry).unwrap();
    assert!(
        written.contains(&format!("Exec={} --background", exe.display())),
        "{written}"
    );
    assert_eq!(item.read().status, Status::Enabled);
    // The switch keeps focus while it is written, and a second change during one is refused.
    assert!(has_focus(&shell, page.switch()));
    shell.set_login(false);
    shell.set_login(true);
    settle(&shell);
    assert_eq!(
        shell.login_sent(),
        [true, false],
        "the second change, made while the first was written, was refused"
    );
    assert_eq!(item.read().status, Status::NotRegistered);
    assert!(!page.switch().is_active());
    page.switch().set_active(true);
    settle(&shell);

    // Another tool changes the entry: the page shows what is on disk the next time it is read, never a remembered switch.
    std::fs::write(
        &entry,
        format!(
            "[Desktop Entry]\nType=Application\nExec={}\nHidden=true\n",
            exe.display()
        ),
    )
    .unwrap();
    let reads = shell.login_reads();
    shell.show(Page::General);
    settle(&shell);
    assert_eq!(
        shell.login_reads(),
        reads + 1,
        "opening the page reads the entry"
    );
    assert!(!page.switch().is_active());
    assert_eq!(subtitle(page.switch()).as_str(), general::copy::TURNED_OFF);
    std::fs::remove_file(&entry).unwrap();
    gtk::prelude::WidgetExt::activate_action(&shell.window, "win.refresh", None).unwrap();
    settle(&shell);
    assert_eq!(shell.login_reads(), reads + 2, "Refresh reads the entry");
    assert_eq!(subtitle(page.switch()).as_str(), word("notRegistered"));
    std::fs::write(
        &entry,
        "[Desktop Entry]\nType=Application\nExec=/nonexistent/agent-queue\n",
    )
    .unwrap();
    shell.show(Page::General);
    settle(&shell);
    assert!(
        page.switch().is_active(),
        "an entry that tries to start is on"
    );
    assert_eq!(
        subtitle(page.switch()).as_str(),
        words::fill(general::copy::BROKEN, &["/nonexistent/agent-queue".into()])
    );
    std::fs::write(&entry, "not a desktop file").unwrap();
    shell.show(Page::General);
    settle(&shell);
    assert!(subtitle(page.switch()).starts_with("Could not read the login item."));
    // Switching it on writes a good entry over what was there.
    page.switch().set_active(true);
    settle(&shell);
    assert_eq!(item.read().status, Status::Enabled);
    shell.window.destroy();

    // A write that fails says so in the Mac's words with the reason, and the switch shows what the file says.
    let broken = Scratch::new("failing");
    let (blocked, _) = broken.item();
    std::fs::create_dir_all(broken.0.join("config")).unwrap();
    // The autostart directory is a file, so no entry can be written in it (as root too).
    std::fs::write(broken.0.join("config/autostart"), "").unwrap();
    let failing = general_window(app, blocked);
    failing.general_page().switch().set_active(true);
    settle(&failing);
    let texts = failing.general_page().shown_text();
    assert!(
        texts
            .iter()
            .any(|t| t.starts_with("Could not change the login item. ")),
        "{texts:?}"
    );
    assert!(!failing.general_page().switch().is_active());
    // The failure is announced and the switch is marked invalid with it as its error message.
    let switch = failing
        .general_page()
        .switch()
        .clone()
        .upcast::<gtk::Accessible>();
    assert!(gtk::test_accessible_has_state(
        &switch,
        gtk::AccessibleState::Invalid
    ));
    assert!(
        failing
            .general_page()
            .announced()
            .iter()
            .any(|t| t.starts_with("Could not change the login item. "))
    );
    failing.window.destroy();

    // A copy that is not the installed one cannot be a login item: the switch is off and the Mac's words say why.
    let elsewhere = Scratch::new("not-installed");
    let uninstalled = LoginItem::files(
        elsewhere.0.join("config/autostart"),
        Some(elsewhere.0.join("target/debug/agent-queue")),
        PathBuf::from("/usr/bin"),
        vec![],
        vec![],
    );
    let dev = general_window(app, uninstalled);
    assert!(!dev.general_page().switch().is_sensitive());
    assert_eq!(
        subtitle(dev.general_page().switch()).as_str(),
        word("notFound")
    );
    dev.window.destroy();

    // A recording's login item only remembers, and never touches the user's files.
    let recorded = general_window(
        app,
        LoginItem::recorded(State {
            status: Status::NotRegistered,
            can_enable: true,
        }),
    );
    recorded.general_page().switch().set_active(true);
    settle(&recorded);
    assert_eq!(
        subtitle(recorded.general_page().switch()).as_str(),
        word("enabled")
    );
    assert!(
        autostart::LoginItem::recorded(State {
            status: Status::Enabled,
            can_enable: true
        })
        .entry()
        .is_none()
    );
    recorded.window.destroy();
    // The page before the entry is read.
    let early = Shell::new(app, Source::Fixture(fixture(), None, None));
    assert!(!early.general_page().switch().is_sensitive());
    assert_eq!(
        subtitle(early.general_page().switch()).as_str(),
        word("reading")
    );
    early.window.destroy();
}
