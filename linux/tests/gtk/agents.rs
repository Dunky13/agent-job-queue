//! The Agents row group (WP10): Settings > Agents. The expectations are the Mac's words and structure
//! (`native/Settings/AgentIntegration.swift`) in the shared copy (`agentsPage` in `ui-copy.json`), Go's own answer
//! (`agents-status-linux.json`, written by Go's `TestIntegrationContractGolden`) and this platform's words.

use super::{copy, fixture, pump, recorder, text_of};
use adw::prelude::*;
use agent_queue::agents;
use agent_queue::desktop::Request;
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

fn settle(shell: &Rc<Shell>) {
    while shell.is_refreshing() || shell.agents_in_flight() {
        glib::MainContext::default().iteration(true);
    }
    pump();
}

/// The text a markup string shows.
fn plain(markup: &str) -> String {
    gtk::pango::parse_markup(markup, '\0')
        .unwrap_or_else(|e| panic!("{markup:?}: {e}"))
        .1
        .to_string()
}

fn subtitle(row: &adw::SwitchRow) -> String {
    plain(&row.subtitle().map(|s| s.to_string()).unwrap_or_default())
}

fn accessible(row: &adw::SwitchRow) -> gtk::Accessible {
    row.clone().upcast::<gtk::Accessible>()
}

fn has_focus(shell: &Shell, widget: &impl IsA<gtk::Widget>) -> bool {
    gtk::prelude::GtkWindowExt::focus(&shell.window)
        .is_some_and(|f| &f == widget.upcast_ref::<gtk::Widget>() || f.is_ancestor(widget))
}

/// A window on the recorded status with Go's answer recorded for the page, on Settings > Agents once read.
fn window(app: &adw::Application, answer: Vec<u8>) -> Rc<Shell> {
    let shell = Shell::new(app, Source::Fixture(fixture(), None, None));
    shell.set_agents_recording(answer);
    shell.window.present();
    super::settle_first_layout(&shell);
    shell.show(Page::Agents);
    settle(&shell);
    shell
}

fn switch(shell: &Shell, id: &str) -> adw::SwitchRow {
    shell
        .agents_page()
        .switches()
        .into_iter()
        .find(|(runner, _)| runner == id)
        .unwrap_or_else(|| panic!("no switch for {id}"))
        .1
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

fn answer(rows: &[(&str, &str, bool)]) -> String {
    let runners: Vec<String> = rows
        .iter()
        .map(|(id, name, configured)| {
            format!(
                r#"{{"id":"{id}","name":"{name}","path":"/srv/queue-account/.{id}/INSTRUCTIONS.md","configured":{configured},"error":null}}"#
            )
        })
        .collect();
    format!(
        r###"{{"runners":[{}],"instruction":"## Agent Job Queue\n\nrun it","registry":"/srv/queue-account/.config/agent-heavy/runners.json"}}"###,
        runners.join(",")
    )
}

/// The controller stand-in: it answers `agents status` with the current answer and changes it as Go would for the commands the
/// Mac sends, and refuses one install in Go's words. Each command it is asked is logged.
fn stand_in(dir: &Path) -> agent_queue::client::Client {
    let write = |name: &str, text: String| std::fs::write(dir.join(name), text).unwrap();
    let base = [
        ("alpha", "Alpha", false),
        ("beta", "Beta", true),
        ("gamma", "Gamma", false),
    ];
    write("current", answer(&base));
    write(
        "after-install-alpha",
        answer(&[("alpha", "Alpha", true), base[1], base[2]]),
    );
    write(
        "after-install-beta",
        answer(&[("alpha", "Alpha", true), ("beta", "Beta", true), base[2]]),
    );
    write(
        "after-remove-beta",
        answer(&[("alpha", "Alpha", true), ("beta", "Beta", false), base[2]]),
    );
    let script = format!(
        r#"#!/bin/sh
d='{dir}'
echo "$*" >> "$d/log"
case "$*" in
"agents status --json") cat "$d/current" ;;
"agents install --runner alpha --json") cp "$d/after-install-alpha" "$d/current"; cat "$d/current" ;;
"agents install --runner beta --json") cp "$d/after-install-beta" "$d/current"; cat "$d/current" ;;
"agents remove --runner beta --json") cp "$d/after-remove-beta" "$d/current"; cat "$d/current" ;;
"agents install --runner gamma --json") echo "Agent integration: Another agent integration update is running; try again when it finishes" >&2; exit 1 ;;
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

/// Step 17: Settings > Agents.
pub fn agents_page(app: &adw::Application) {
    let shared = copy();
    let page = &shared["agentsPage"];
    let word = |key: &str| text_of(&page[key]);
    let state = |at: usize| text_of(&page["state"][at]);
    let other = |at: usize| text_of(&page["other"][at]);
    super::watch_allocation_warnings();
    let criticals = super::gtk_warning_count();

    // The page in the Mac's order and words, with Go's agents, their files and the reason one cannot be changed.
    let golden = read("agents-status-linux.json");
    let status = agents::parse(&golden).unwrap();
    let shell = window(app, golden.clone());
    let agents_page = shell.agents_page();
    let texts = agents_page.shown_text();
    let registry = status.registry.clone().unwrap();
    let wanted = [
        Page::Agents.subtitle().to_string(),
        word("title"),
        agents::account(),
        state(0),
        state(1),
        word("caption"),
        // The Mac's "Other harness" text, with the registry file Go reads on this machine.
        other(0),
        other(1).replace("~/.config/agent-heavy/runners.json", &registry),
        other(2),
    ];
    let mut at = 0;
    for want in &wanted {
        let found = texts[at..]
            .iter()
            .position(|t| t == want)
            .unwrap_or_else(|| panic!("the Agents page lacks {want:?} in order: {texts:?}"));
        at += found;
    }
    assert_eq!(agents::account(), "For this Linux account");

    // One switch per agent, in Go's order: Codex is installed, Claude Code's file is refused, the registry's harness is not
    // installed. Each shows the file Go reads, and the refusal in Go's words under it.
    let ids: Vec<String> = agents_page
        .switches()
        .into_iter()
        .map(|(id, _)| id)
        .collect();
    assert_eq!(ids, ["codex", "claude", "gemini"]);
    let (codex, claude, gemini) = (
        switch(&shell, "codex"),
        switch(&shell, "claude"),
        switch(&shell, "gemini"),
    );
    assert_eq!(
        (
            codex.title().as_str(),
            claude.title().as_str(),
            gemini.title().as_str()
        ),
        ("Codex", "Claude Code", "Gemini CLI")
    );
    assert!(codex.is_active() && !claude.is_active() && !gemini.is_active());
    assert_eq!(subtitle(&codex), "/srv/queue-account/.codex/AGENTS.md");
    assert_eq!(
        subtitle(&claude),
        "/srv/queue-account/.claude/CLAUDE.md\nInstructions must not be group/world-writable"
    );
    // The state is a word, never only a color or a switch position, and carries the tone.
    let words_of = |id: &str| agents_page.word_of(id).unwrap();
    assert_eq!(words_of("codex").label().as_str(), state(0));
    assert_eq!(words_of("claude").label().as_str(), state(1));
    assert!(words_of("codex").has_css_class("aq-tone-positive"));
    assert!(words_of("gemini").has_css_class("aq-tone-neutral"));
    // A refused agent cannot be switched (the Mac disables it); the others can.
    let toggle = |id: &str| agents_page.toggle_of(id).expect("a switch");
    assert!(toggle("codex").is_sensitive() && toggle("gemini").is_sensitive());
    assert!(!toggle("claude").is_sensitive());
    // The row itself stays at full contrast and focusable, so the reason is read and reachable.
    assert!(claude.is_sensitive() && claude.grab_focus());
    // Every switch is named by its agent and described by its state, file and reason, for a screen reader.
    for (row, description) in [
        (&codex, "Installed. /srv/queue-account/.codex/AGENTS.md"),
        (
            &claude,
            "Not installed. /srv/queue-account/.claude/CLAUDE.md. Instructions must not be group/world-writable",
        ),
    ] {
        assert!(gtk::test_accessible_has_property(
            &accessible(row),
            gtk::AccessibleProperty::Description
        ));
        assert!(!row.title().is_empty(), "{description}");
    }
    // The keyboard reaches a switch, and Copy.
    assert!(gemini.grab_focus() && has_focus(&shell, &gemini));
    assert!(agents_page.copy_button().is_focusable());
    assert!(
        gtk::test_accessible_has_property(
            agents_page.copy_button().upcast_ref::<gtk::Accessible>(),
            gtk::AccessibleProperty::Label
        ),
        "Copy has an accessible name"
    );
    assert_eq!(
        agents_page.copy_button().tooltip_text().as_deref(),
        Some(agents::copy::COPY)
    );
    // The instructions are collapsed, as the Mac's disclosure is, and open from the keyboard.
    assert!(!agents_page.expander().is_expanded());
    // libadwaita 1.5 gives the focus to the header row inside the expander, later versions to the expander itself.
    assert!(
        agents_page.expander().grab_focus()
            || agents_page
                .expander()
                .child_focus(gtk::DirectionType::TabForward),
        "the disclosure takes the keyboard"
    );
    agents_page.expander().set_expanded(true);
    pump();
    assert_eq!(
        agents_page.instruction().label().as_str(),
        status.instruction
    );
    // Copy puts Go's text on the clipboard through the desktop request, and says so.
    let seen = recorder(&shell);
    agents_page.copy_button().emit_clicked();
    assert!(matches!(
        &seen.borrow()[..],
        [Request::Copy(text)] if *text == status.instruction
    ));
    // Refresh reads again and keeps the widgets, so a focused switch keeps focus.
    let reads = shell.agents_reads();
    assert!(gemini.grab_focus());
    shell.show(Page::Agents);
    settle(&shell);
    assert_eq!(shell.agents_reads(), reads + 1);
    assert!(switch(&shell, "gemini") == gemini && has_focus(&shell, &gemini));
    shell.window.destroy();

    // A registry Go cannot load: the built-in agents stay and Go's reason is shown in its own row.
    let broken = read("agents-status-registry-error-linux.json");
    let shell = window(app, broken.clone());
    let status = agents::parse(&broken).unwrap();
    let ids: Vec<String> = shell
        .agents_page()
        .switches()
        .into_iter()
        .map(|(id, _)| id)
        .collect();
    assert_eq!(ids, ["codex", "claude", "runners.json"]);
    let row = switch(&shell, "runners.json");
    assert_eq!(row.title().as_str(), "Runner registry");
    assert!(
        !shell
            .agents_page()
            .toggle_of("runners.json")
            .unwrap()
            .is_sensitive()
    );
    assert!(
        subtitle(&row).contains(status.runners[2].error.as_deref().unwrap()),
        "{}",
        subtitle(&row)
    );
    shell.window.destroy();

    // An answer this app does not understand is told, with nothing else invented.
    let shell = window(
        app,
        b"{\"runners\":[],\"instruction\":\"x\",\"registry\":null}".to_vec(),
    );
    let texts = shell.agents_page().shown_text();
    assert!(texts.contains(&word("unexpected")), "{texts:?}");
    assert!(shell.agents_page().switches().is_empty());
    assert!(!texts.contains(&word("title")), "{texts:?}");
    assert!(
        shell
            .agents_page()
            .announced()
            .0
            .contains(&word("unexpected")),
        "the failure is announced from the page"
    );
    shell.window.destroy();

    live_changes(app, &word("saved"), &word("retry"));
    assert_eq!(
        super::gtk_warning_count(),
        criticals,
        "GTK logged a critical: {:?}",
        super::WARNED.lock().unwrap()
    );
}

/// Changes through a controller that accepts them: the commands are the Mac's, Go's answer is what shows afterwards, a change
/// is one at a time, and a refusal is told in Go's words with the files read again.
fn live_changes(app: &adw::Application, saved: &str, retry: &str) {
    let scratch = Scratch::new("agents");
    let client = stand_in(&scratch.0);
    let shell = Shell::new(app, Source::Live(client));
    shell.window.present();
    super::settle_first_layout(&shell);
    shell.show(Page::Agents);
    settle(&shell);
    let log = || {
        std::fs::read_to_string(scratch.0.join("log"))
            .unwrap_or_default()
            .lines()
            .filter(|line| line.starts_with("agents "))
            .map(String::from)
            .collect::<Vec<_>>()
    };
    assert_eq!(log(), ["agents status --json"]);
    let page = shell.agents_page().clone();
    let (alpha, beta, gamma) = (
        switch(&shell, "alpha"),
        switch(&shell, "beta"),
        switch(&shell, "gamma"),
    );
    assert!(!alpha.is_active() && beta.is_active() && !gamma.is_active());

    // Turning an agent on installs it; its switch keeps focus while Go works, a second change made meanwhile is refused and its
    // switch goes back, and Go's answer is what shows afterwards, with the Mac's sentence about new sessions.
    assert!(alpha.grab_focus());
    alpha.set_active(true);
    assert!(shell.agents_in_flight());
    assert!(
        has_focus(&shell, &alpha),
        "the switch keeps focus while Go works"
    );
    beta.set_active(false);
    assert!(beta.is_active(), "a second change during one is refused");
    settle(&shell);
    assert_eq!(
        shell.agents_sent(),
        [("install".to_string(), "alpha".to_string())]
    );
    assert!(alpha.is_active() && beta.is_active());
    assert_eq!(page.word_of("alpha").unwrap().label().as_str(), "Installed");
    assert!(page.shown_text().contains(&saved.to_string()));
    let (_, good) = page.announced();
    assert_eq!(good, [saved], "good news is announced once");
    assert!(has_focus(&shell, &alpha));

    // Turning it off removes only that agent's section.
    beta.set_active(false);
    settle(&shell);
    assert_eq!(
        &shell.agents_sent()[1..],
        [("remove".to_string(), "beta".to_string())]
    );
    assert!(!beta.is_active());
    assert_eq!(
        page.word_of("beta").unwrap().label().as_str(),
        "Not installed"
    );
    assert_eq!(page.announced().1, [saved, saved], "each save is announced");

    // A change Go refuses is told in Go's words with the Mac's hint, the files are read again, the switch shows what is installed
    // and is marked invalid with the sentence, and the failure is announced.
    let reads_before = log().len();
    gamma.set_active(true);
    settle(&shell);
    let why = "Agent integration: Another agent integration update is running; try again when it finishes";
    let sentence = retry.replacen("{}", why, 1);
    assert!(
        page.shown_text().contains(&sentence),
        "{:?}",
        page.shown_text()
    );
    assert!(!gamma.is_active(), "the switch shows what is installed");
    assert!(gtk::test_accessible_has_state(
        &accessible(&gamma),
        gtk::AccessibleState::Invalid
    ));
    assert_eq!(page.announced().0, [sentence.clone()]);
    assert_eq!(
        &log()[reads_before..],
        [
            "agents install --runner gamma --json".to_string(),
            "agents status --json".to_string()
        ],
        "after a refusal the files are read again"
    );
    assert!(
        !page.shown_text().contains(&saved.to_string()),
        "good news is gone"
    );
    // The next change clears the refusal and its marks. (It is not on the switch that had focus: GTK's test accessibility backend,
    // the one that keeps the states these tests read, has no announce function, and GTK 4.20 calls it for a widget whose accessible
    // is realized, which a focused one is. The real AT-SPI backend has it.)
    beta.set_active(true);
    settle(&shell);
    assert!(!gtk::test_accessible_has_state(
        &accessible(&gamma),
        gtk::AccessibleState::Invalid
    ));
    assert!(
        !page.shown_text().contains(&sentence),
        "the refusal is gone"
    );
    assert!(page.shown_text().contains(&saved.to_string()));
    assert_eq!(
        page.announced().0,
        [sentence.clone()],
        "nothing more was said of the refusal"
    );
    assert_eq!(page.announced().1.len(), 3, "each save is announced");
    shell.window.destroy();
}
