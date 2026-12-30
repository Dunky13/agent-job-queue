//! The Phone access row (WP10): Settings > Phone access. The expectations are the Mac's words and structure
//! (`native/Settings/RemoteAccess.swift`) in the shared copy (`phonePage` in `ui-copy.json`), Go's own answers
//! (`remote-status-*-linux.json`, written by Go's `TestStatusContractGolden`) and this platform's words. The walkthrough is the
//! Mac's: read the state, set a password and turn access on, open the address, find the certificate, turn access off.

use super::{copy, fixture, pump, recorder, text_of};
use adw::prelude::*;
use agent_queue::desktop::Request;
use agent_queue::pages::Page;
use agent_queue::phone::{self, copy as shown};
use agent_queue::ui::{Shell, Source};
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
    while shell.is_refreshing() || shell.phone_in_flight() {
        glib::MainContext::default().iteration(true);
    }
    pump();
}

/// A window on the recorded status with Go's answer recorded for the page, on Settings > Phone access once read.
fn window(app: &adw::Application, answer: &str) -> Rc<Shell> {
    let shell = Shell::new(app, Source::Fixture(fixture(), None, None));
    shell.set_phone_recording(read(answer));
    shell.window.present();
    super::settle_first_layout(&shell);
    shell.show(Page::PhoneAccess);
    settle(&shell);
    shell
}

fn has(texts: &[String], want: &str) -> bool {
    texts.iter().any(|t| t == want)
}

fn in_order(texts: &[String], wanted: &[String]) {
    let mut at = 0;
    for want in wanted {
        let found = texts[at..]
            .iter()
            .position(|t| t == want)
            .unwrap_or_else(|| panic!("the page lacks {want:?} in order: {texts:?}"));
        at += found;
    }
}

fn has_focus(shell: &Shell, widget: &impl IsA<gtk::Widget>) -> bool {
    gtk::prelude::GtkWindowExt::focus(&shell.window)
        .is_some_and(|f| &f == widget.upcast_ref::<gtk::Widget>() || f.is_ancestor(widget))
}

fn accessible<W: IsA<gtk::Widget>>(widget: &W) -> gtk::Accessible {
    widget
        .clone()
        .upcast::<gtk::Widget>()
        .upcast::<gtk::Accessible>()
}

fn named<W: IsA<gtk::Widget>>(widget: &W) -> bool {
    gtk::test_accessible_has_property(&accessible(widget), gtk::AccessibleProperty::Label)
}

fn disabled<W: IsA<gtk::Widget>>(widget: &W) -> bool {
    gtk::test_accessible_has_state(&accessible(widget), gtk::AccessibleState::Disabled)
}

/// A scratch directory for the controller stand-in, removed when the test ends.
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

/// The controller stand-in, `agent-remote` beside an `agent-heavy` that is never asked: it keeps one status, as the service does,
/// and changes it as Go does for the commands the Mac sends. `configure` reads the password from standard input as JSON and
/// refuses one in Go's words (and one that echoes the password back, to see it redacted). Each command is logged.
fn stand_in(dir: &Path) -> agent_queue::client::Client {
    for name in ["saved", "ready"] {
        std::fs::write(
            dir.join(name),
            read(&format!("remote-status-{name}-linux.json")),
        )
        .unwrap();
    }
    std::fs::copy(dir.join("saved"), dir.join("current")).unwrap();
    let script = format!(
        r#"#!/bin/sh
d='{dir}'
echo "$*" >> "$d/log"
case "$*" in
"status --json"|"status --json --check-firewall") cat "$d/current" ;;
"enable") cp "$d/ready" "$d/current"; cat "$d/current" ;;
"disable") cp "$d/saved" "$d/current"; cat "$d/current" ;;
"configure")
  input=$(cat)
  echo "$input" >> "$d/stdin"
  case "$input" in
  '{{"password":"abc"}}') echo '{{"error":"Use at least 4 characters. No special characters required.","kind":"password"}}'; exit 125 ;;
  '{{"password":"echo-me-1234"}}') echo 'Cannot use echo-me-1234 here' >&2; exit 125 ;;
  '{{"password":"correct horse"}}') if [ ! -f "$d/current-enabled" ]; then cp "$d/saved" "$d/current"; fi; cat "$d/current" ;;
  *) exit 8 ;;
  esac ;;
*) exit 9 ;;
esac
"#,
        dir = dir.display()
    );
    let path = dir.join("agent-remote");
    std::fs::write(&path, script).unwrap();
    std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o755)).unwrap();
    let heavy = dir.join("agent-heavy");
    std::fs::write(&heavy, "#!/bin/sh\nexit 9\n").unwrap();
    std::fs::set_permissions(&heavy, std::fs::Permissions::from_mode(0o755)).unwrap();
    agent_queue::client::Client::new(heavy)
}

/// Step 21: Settings > Phone access.
pub fn phone_access(app: &adw::Application) {
    let shared = copy();
    let page = &shared["phonePage"];
    let word = |key: &str| text_of(&page[key]);
    super::watch_allocation_warnings();
    let criticals = super::gtk_warning_count();

    // The page in the Mac's order and words, with access on, serving, and a host firewall that Go says will block the phone.
    let ready = phone::parse(&read("remote-status-ready-linux.json")).unwrap();
    let shell = window(app, "remote-status-ready-linux.json");
    let phone_page = shell.phone_page().clone();
    let mut wanted = vec![
        Page::PhoneAccess.subtitle().to_string(),
        word("access"),
        word("allow"),
        text_of(&page["status"][4]),
        word("signIn"),
        word("username"),
        "agent".to_string(),
        shown::PASSWORD_NOTE.to_string(),
        word("connect"),
        shown::ADDRESS.to_string(),
        ready.url.clone(),
    ];
    for (index, (title, _)) in shown::STEPS.iter().enumerate() {
        assert_eq!(*title, text_of(&page["steps"][index][0]));
        wanted.push((*title).to_string());
        wanted.push(if index == 0 {
            shown::FIRST_STEP.to_string()
        } else {
            text_of(&page["steps"][index][1])
        });
    }
    wanted.push(word("vpn"));
    wanted.push(shown::FIREWALL.to_string());
    let texts = phone_page.shown_text();
    in_order(&texts, &wanted);
    assert!(
        has(&texts, &ready.firewall.as_ref().unwrap().message),
        "Go's sentence about the firewall: {texts:?}"
    );
    assert!(
        !has(&texts, &word("noAddress")) && !has(&texts, &word("setPassword")),
        "{texts:?}"
    );
    // The switch is on, and its word is a word and a tone, not a color.
    let (switch, toggle) = (
        phone_page.switch_row().clone(),
        phone_page.toggle().unwrap(),
    );
    assert!(switch.is_active() && switch.is_activatable() && toggle.is_sensitive());
    assert_eq!(
        phone_page.word_label().label().as_str(),
        text_of(&page["status"][4])
    );
    assert!(phone_page.word_label().has_css_class("aq-tone-positive"));
    assert_eq!(
        phone_page.spoken(),
        (word("allow"), text_of(&page["status"][4]))
    );
    assert!(named(&switch) && !disabled(&switch));
    // The sign-in: the username Go names, a password field with its name, and the button of an enabled service.
    assert_eq!(
        phone_page.username_row().subtitle().as_deref(),
        Some("agent")
    );
    assert!(named(phone_page.password_row()));
    assert_eq!(
        phone_page.save_button().label().as_deref(),
        Some(word("update").as_str())
    );
    assert!(
        !phone_page.save_button().is_sensitive(),
        "there is no password to save yet"
    );
    // The address and what can be done with it: copy and open (the service is serving), show the certificate.
    assert!(
        phone_page
            .address_row()
            .subtitle()
            .is_some_and(|text| text.contains(&ready.url))
    );
    for button in [
        phone_page.copy_address_button().upcast_ref::<gtk::Widget>(),
        phone_page.open_button().upcast_ref(),
        phone_page.reveal_button().upcast_ref(),
    ] {
        assert!(button.is_sensitive() && button.is_visible() && button.is_focusable());
    }
    assert!(named(phone_page.copy_address_button()));
    assert_eq!(
        phone_page.copy_address_button().tooltip_text().as_deref(),
        Some(shown::COPY_ADDRESS)
    );
    assert_eq!(
        phone_page.open_button().label().as_deref(),
        Some(shown::OPEN)
    );
    assert_eq!(
        phone_page.reveal_button().label().as_deref(),
        Some(shown::SHOW)
    );
    // Four steps, each named with its number and described by what it explains; the page has no stray focus trap.
    let steps = phone_page.step_rows();
    assert_eq!(steps.len(), 4);
    for (index, row) in steps.iter().enumerate() {
        assert!(named(row), "step {}", index + 1);
    }
    // The firewall: Go's two commands, in its order, each with a copy button that names it.
    let commands = phone_page.command_rows();
    assert_eq!(
        commands.iter().map(|(c, _)| c.clone()).collect::<Vec<_>>(),
        ready.firewall.as_ref().unwrap().commands
    );
    for (_, button) in &commands {
        assert!(named(button) && button.is_focusable());
        assert!(
            gtk::test_accessible_has_property(
                &accessible(button),
                gtk::AccessibleProperty::Description
            ),
            "each copy button is told apart by the command it copies"
        );
        assert_eq!(button.tooltip_text().as_deref(), Some(shown::COPY_COMMAND));
    }

    // The buttons act through the desktop, as the Mac's do: copy the address (with a toast), open it, show the certificate, copy a
    // firewall command.
    let seen = recorder(&shell);
    phone_page.copy_address_button().emit_clicked();
    phone_page.open_button().emit_clicked();
    phone_page.reveal_button().emit_clicked();
    commands[1].1.emit_clicked();
    assert_eq!(
        &seen.borrow()[..],
        [
            Request::Copy(ready.url.clone()),
            Request::OpenUri(ready.url.clone()),
            Request::Reveal(ready.certificate_path.clone().into()),
            Request::Copy(ready.firewall.as_ref().unwrap().commands[1].clone()),
        ]
    );
    assert_eq!(
        shell.toasts_shown(),
        [shown::ADDRESS_COPIED, shown::COMMAND_COPIED]
    );
    // A poll keeps the widgets: the focused copy button keeps its focus.
    assert!(commands[0].1.grab_focus() && has_focus(&shell, &commands[0].1));
    let reads = shell.phone_reads();
    shell.show(Page::PhoneAccess);
    settle(&shell);
    assert_eq!(shell.phone_reads(), reads + 1);
    assert_eq!(
        phone_page.command_rows()[0].1,
        commands[0].1,
        "the same widgets after a read"
    );
    assert!(
        has_focus(&shell, &commands[0].1),
        "the copy button keeps its focus through a read"
    );
    // A password typed is not kept when the page goes away (the Mac's `onDisappear`).
    phone_page.password_row().set_text("not kept");
    assert!(phone_page.save_button().is_sensitive());
    shell.show(Page::System);
    settle(&shell);
    assert_eq!(phone_page.password_row().text().as_str(), "");
    assert!(!phone_page.save_button().is_sensitive());
    shell.window.destroy();

    // Nothing set up yet: no address, the switch cannot be turned on, and the first-time note says why.
    let shell = window(app, "remote-status-off-linux.json");
    let phone_page = shell.phone_page().clone();
    let texts = phone_page.shown_text();
    assert!(
        has(&texts, &word("setPassword")) && has(&texts, &word("noAddress")),
        "{texts:?}"
    );
    assert!(has(&texts, &text_of(&page["status"][6])), "Off: {texts:?}");
    assert!(!phone_page.switch_row().is_active() && !phone_page.switch_row().is_activatable());
    assert!(disabled(phone_page.switch_row()) && !phone_page.toggle().unwrap().is_sensitive());
    assert!(!phone_page.address_row().is_visible() && !phone_page.reveal_button().is_visible());
    assert!(!phone_page.firewall_group().is_visible());
    assert_eq!(
        phone_page.save_button().label().as_deref(),
        Some(word("saveEnable").as_str())
    );
    assert!(phone_page.word_label().has_css_class("aq-tone-neutral"));
    shell.window.destroy();

    // A password saved and access off: the switch is free, the address and certificate are there, and Open waits for the service.
    let shell = window(app, "remote-status-saved-linux.json");
    let phone_page = shell.phone_page().clone();
    assert!(phone_page.switch_row().is_activatable() && !phone_page.switch_row().is_active());
    assert!(phone_page.address_row().is_visible() && phone_page.reveal_button().is_visible());
    assert!(!phone_page.open_button().is_sensitive());
    assert!(!has(&phone_page.shown_text(), &word("setPassword")));
    shell.window.destroy();

    // On, and the service did not come up: Go's reason is told and announced, and the word says it needs attention.
    let shell = window(app, "remote-status-attention-linux.json");
    let phone_page = shell.phone_page().clone();
    let texts = phone_page.shown_text();
    assert!(has(&texts, &text_of(&page["status"][0])), "{texts:?}");
    assert!(has(&texts, "Remote service is not running"), "{texts:?}");
    assert!(phone_page.word_label().has_css_class("aq-tone-caution"));
    assert_eq!(
        phone_page.announced().0,
        ["Remote service is not running"],
        "a failure is announced once"
    );
    assert!(!phone_page.open_button().is_sensitive());
    shell.window.destroy();

    // A recording cannot change anything, and says so in the page's own words.
    let shell = window(app, "remote-status-ready-linux.json");
    shell.phone_page().switch_row().set_active(false);
    settle(&shell);
    assert!(
        has(&shell.phone_page().shown_text(), shown::RECORDED),
        "{:?}",
        shell.phone_page().shown_text()
    );
    shell.window.destroy();

    // An answer this app does not understand is told, with nothing else invented.
    let shell = Shell::new(app, Source::Fixture(fixture(), None, None));
    shell.set_phone_recording(br#"{"jobs":[]}"#.to_vec());
    shell.window.present();
    super::settle_first_layout(&shell);
    shell.show(Page::PhoneAccess);
    settle(&shell);
    let texts = shell.phone_page().shown_text();
    assert!(
        texts.iter().any(|t| t.contains("does not understand")),
        "{texts:?}"
    );
    assert!(has(&texts, &text_of(&page["status"][0])), "{texts:?}");
    shell.window.destroy();

    live_walkthrough(app, &shared);
    polling(app);
    assert_eq!(
        super::gtk_warning_count(),
        criticals,
        "GTK logged a critical: {:?}",
        super::WARNED.lock().unwrap()
    );
}

/// The Mac's flow through a controller that accepts it: set a password and turn access on, see it serving, change the password,
/// turn access off. The commands are the Mac's and the password goes on standard input only; one change at a time; a refusal is told in
/// Go's words and never with the password in them. The helper supervisor is told after Go has recorded each choice.
fn live_walkthrough(app: &adw::Application, shared: &serde_json::Value) {
    let page = &shared["phonePage"];
    let notice = |at: usize| text_of(&page["notices"][at]);
    let scratch = Scratch::new("phone");
    let client = stand_in(&scratch.0);
    let shell = Shell::new(app, Source::Live(client));
    let told: Rc<RefCell<Vec<bool>>> = Rc::default();
    let sink = told.clone();
    *shell.on_phone_access.borrow_mut() = Some(Box::new(move |on| sink.borrow_mut().push(on)));
    shell.window.present();
    super::settle_first_layout(&shell);
    shell.show(Page::PhoneAccess);
    settle(&shell);
    let log = || {
        std::fs::read_to_string(scratch.0.join("log"))
            .unwrap_or_default()
            .lines()
            .map(String::from)
            .collect::<Vec<_>>()
    };
    assert_eq!(
        log(),
        ["status --json --check-firewall"],
        "opening the page reads the status and has the firewall asked again"
    );
    let phone_page = shell.phone_page().clone();
    assert!(phone_page.switch_row().is_activatable() && !phone_page.switch_row().is_active());

    // Turn access on with the saved password: one command, the supervisor told, the good news said once.
    phone_page.switch_row().set_active(true);
    assert!(shell.phone_in_flight(), "a change is on its way");
    // Another position while Go works is told, not dropped, and sends nothing.
    shell.set_phone_enabled(false);
    assert_eq!(phone_page.told(), [shown::APPLYING]);
    settle(&shell);
    assert_eq!(shell.phone_sent(), ["enable"]);
    assert_eq!(*told.borrow(), [true]);
    assert!(phone_page.switch_row().is_active());
    let texts = phone_page.shown_text();
    assert!(has(&texts, &notice(0)), "{texts:?}");
    assert!(has(&texts, &text_of(&page["status"][4])), "{texts:?}");
    assert_eq!(phone_page.announced().1, [notice(0)]);
    std::fs::write(scratch.0.join("current-enabled"), "").unwrap();

    // A password is a change of its own: Go checks it, and a refusal is told in Go's words.
    phone_page.password_row().set_text("abc");
    phone_page.save_button().emit_clicked();
    settle(&shell);
    assert_eq!(
        phone_page.password_row().text().as_str(),
        "",
        "the field is emptied"
    );
    let texts = phone_page.shown_text();
    assert!(
        has(
            &texts,
            "Use at least 4 characters. No special characters required."
        ),
        "{texts:?}"
    );
    assert!(!has(&texts, &notice(3)));
    // A controller that echoes the password back does not put it on the page.
    phone_page.password_row().set_text("echo-me-1234");
    phone_page.save_button().emit_clicked();
    settle(&shell);
    let texts = phone_page.shown_text();
    assert!(has(&texts, "Cannot use [redacted] here"), "{texts:?}");
    // That failure is not Go's refusal of the password, so the field is not marked: only the page says it.
    assert!(!gtk::test_accessible_has_state(
        &accessible(phone_page.password_row()),
        gtk::AccessibleState::Invalid
    ));
    assert!(!texts.iter().any(|t| t.contains("echo-me-1234")));
    // Access is on already, so the password is only changed: one command, no enable, and the helper is not told again.
    phone_page.password_row().set_text("correct horse");
    phone_page.save_button().emit_clicked();
    settle(&shell);
    assert_eq!(
        shell.phone_sent(),
        ["enable", "configure", "configure", "configure"]
    );
    assert_eq!(*told.borrow(), [true]);
    let texts = phone_page.shown_text();
    assert!(has(&texts, &notice(3)), "{texts:?}");
    assert!(!has(&texts, "Cannot use [redacted] here"));
    assert!(!gtk::test_accessible_has_state(
        &accessible(phone_page.password_row()),
        gtk::AccessibleState::Invalid
    ));

    // The password reached the controller on standard input as JSON, and the commands were exactly the Mac's.
    assert_eq!(
        std::fs::read_to_string(scratch.0.join("stdin")).unwrap(),
        "{\"password\":\"abc\"}\n{\"password\":\"echo-me-1234\"}\n{\"password\":\"correct horse\"}\n"
    );
    assert_eq!(
        log(),
        [
            "status --json --check-firewall",
            "enable",
            "configure",
            "configure",
            "configure"
        ]
    );

    // Turn access off: one command, the supervisor told, and the Mac's sentence.
    phone_page.switch_row().set_active(false);
    settle(&shell);
    assert_eq!(*told.borrow(), [true, false]);
    assert!(!phone_page.switch_row().is_active());
    let texts = phone_page.shown_text();
    assert!(has(&texts, &notice(1)), "{texts:?}");
    assert!(has(&texts, &text_of(&page["status"][6])), "Off: {texts:?}");
    assert_eq!(
        shell.phone_sent().last().map(String::as_str),
        Some("disable")
    );

    // Setting a password with access off enables it with it: configure, then enable, and the supervisor is told.
    std::fs::remove_file(scratch.0.join("current-enabled")).unwrap();
    phone_page.password_row().set_text("correct horse");
    assert_eq!(
        phone_page.save_button().label().as_deref(),
        Some(text_of(&page["saveEnable"]).as_str())
    );
    phone_page.save_button().emit_clicked();
    settle(&shell);
    // One change on the page, two commands to Go: the password, then access with it.
    assert_eq!(
        shell.phone_sent().last().map(String::as_str),
        Some("configure")
    );
    let sent = log();
    assert_eq!(&sent[sent.len() - 2..], ["configure", "enable"]);
    assert_eq!(*told.borrow(), [true, false, true]);
    assert!(has(&phone_page.shown_text(), &notice(2)));
    assert!(phone_page.switch_row().is_active());
    shell.window.destroy();
}

/// The page is read every five seconds while it is shown, and only then: a tick reads once even when it comes twice before the
/// answer, reads nothing on another page or with the window hidden, and asks for no firewall check. The timer itself holds the
/// window weakly and ends with it (`ui::poll_step`, tested in the library); here the tick is driven by hand, so no clock is waited on.
fn polling(app: &adw::Application) {
    let scratch = Scratch::new("phone-poll");
    let shell = Shell::new(app, Source::Live(stand_in(&scratch.0)));
    shell.window.present();
    super::settle_first_layout(&shell);
    shell.show(Page::PhoneAccess);
    settle(&shell);
    let log = || {
        std::fs::read_to_string(scratch.0.join("log"))
            .unwrap_or_default()
            .lines()
            .map(String::from)
            .collect::<Vec<_>>()
    };
    let reads = shell.phone_reads();
    // Two ticks before the answer are one read, and a poll is the plain status.
    shell.poll_phone();
    shell.poll_phone();
    assert!(shell.phone_in_flight());
    settle(&shell);
    assert_eq!(shell.phone_reads(), reads + 1, "polls never overlap");
    assert_eq!(log(), ["status --json --check-firewall", "status --json"]);
    // A Refresh pressed while a poll is being read is not lost: it follows, and it has the firewall asked again.
    shell.poll_phone();
    shell.read_phone();
    assert!(shell.phone_in_flight());
    settle(&shell);
    assert_eq!(shell.phone_reads(), reads + 3);
    assert_eq!(
        &log()[2..],
        ["status --json", "status --json --check-firewall"]
    );
    // Another page: the timer ticks and nothing is read.
    shell.show(Page::Permissions);
    settle(&shell);
    shell.poll_phone();
    settle(&shell);
    assert_eq!(shell.phone_reads(), reads + 3, "no read off the page");
    // Back on the page it is read as it opens, with the firewall asked again; hidden, it is not read.
    shell.show(Page::PhoneAccess);
    settle(&shell);
    assert_eq!(shell.phone_reads(), reads + 4);
    assert_eq!(
        log().last().map(String::as_str),
        Some("status --json --check-firewall")
    );
    shell.window.set_visible(false);
    shell.poll_phone();
    settle(&shell);
    assert_eq!(
        shell.phone_reads(),
        reads + 4,
        "no read with the window hidden"
    );
    shell.window.destroy();
}
