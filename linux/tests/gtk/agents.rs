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

/// The text a row draws in its label with this style class ("title" or "subtitle"): what a person reads, after markup.
fn drawn(row: &adw::SwitchRow, class: &str) -> String {
    fn find(widget: &gtk::Widget, class: &str) -> Option<String> {
        if let Some(label) = widget.downcast_ref::<gtk::Label>()
            && label.has_css_class(class)
            && widget.is_visible()
        {
            return Some(label.text().to_string());
        }
        let mut child = widget.first_child();
        while let Some(c) = child {
            if let Some(found) = find(&c, class) {
                return Some(found);
            }
            child = c.next_sibling();
        }
        None
    }
    find(row.upcast_ref(), class).unwrap_or_else(|| panic!("the row draws no {class}"))
}

fn subtitle(row: &adw::SwitchRow) -> String {
    drawn(row, "subtitle")
}

fn accessible(row: &adw::SwitchRow) -> gtk::Accessible {
    row.clone().upcast::<gtk::Accessible>()
}

/// Whether GTK itself holds this string for the row's accessible property (`gtk_test_accessible_check_property` answers NULL when
/// it does), rather than the app's own record of what it set.
fn holds(row: &adw::SwitchRow, property: gtk::ffi::GtkAccessibleProperty, value: &str) -> bool {
    use gtk::glib::translate::ToGlibPtr;
    let value = std::ffi::CString::new(value).unwrap();
    let accessible = accessible(row);
    // SAFETY: the accessible is alive, and a string property takes one NUL-terminated string.
    let said = unsafe {
        gtk::ffi::gtk_test_accessible_check_property(
            accessible.to_glib_none().0,
            property,
            value.as_ptr(),
        )
    };
    if said.is_null() {
        return true;
    }
    // SAFETY: GTK returns a newly allocated message, which this frees.
    let message = unsafe { std::ffi::CStr::from_ptr(said) }
        .to_string_lossy()
        .into_owned();
    unsafe { gtk::glib::ffi::g_free(said.cast()) };
    eprintln!("GTK holds another value: {message}");
    false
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

/// Step 18: Settings > Agents.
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
    // Every switch is named by its agent alone and described by its state, file and reason, for a screen reader.
    for (id, name, description) in [
        (
            "codex",
            "Codex",
            "Installed. /srv/queue-account/.codex/AGENTS.md",
        ),
        (
            "claude",
            "Claude Code",
            "Not installed. /srv/queue-account/.claude/CLAUDE.md. Instructions must not be group/world-writable",
        ),
        (
            "gemini",
            "Gemini CLI",
            "Not installed. /srv/queue-account/.gemini/GEMINI.md",
        ),
    ] {
        let row = switch(&shell, id);
        for property in [
            gtk::AccessibleProperty::Label,
            gtk::AccessibleProperty::Description,
        ] {
            assert!(gtk::test_accessible_has_property(
                &accessible(&row),
                property
            ));
        }
        assert_eq!(
            agents_page.spoken_of(id),
            Some((name.to_string(), description.to_string())),
            "{id}"
        );
        // And what GTK holds is the same, so a wrong value passed to GTK cannot hide behind the app's own record.
        assert!(
            holds(&row, gtk::ffi::GTK_ACCESSIBLE_PROPERTY_LABEL, name),
            "{id} name"
        );
        assert!(
            holds(
                &row,
                gtk::ffi::GTK_ACCESSIBLE_PROPERTY_DESCRIPTION,
                description
            ),
            "{id} description"
        );
        assert!(!holds(
            &row,
            gtk::ffi::GTK_ACCESSIBLE_PROPERTY_LABEL,
            "not the name"
        ));
    }
    // A refused agent is disabled on the row itself, which is what assistive technology reads as the switch; the others are not.
    let disabled = |row: &adw::SwitchRow| {
        gtk::test_accessible_has_state(&accessible(row), gtk::AccessibleState::Disabled)
    };
    assert!(disabled(&claude) && !claude.is_activatable());
    assert!(!disabled(&codex) && codex.is_activatable());
    assert!(!disabled(&gemini) && gemini.is_activatable());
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
    // Copy, clicked as a person does (the button takes focus), puts Go's text on the clipboard through the desktop request, says
    // so in a toast and, where libadwaita's toast overlay does not announce toasts itself (before 1.6), to a screen reader.
    // GTK's fallback accessible context has no announce function, so the app never calls it there (`announce_is_skipped`). The
    // app announces a copy on the window, whose context GTK realizes once it is mapped; the guard is checked on that widget.
    let seen = recorder(&shell);
    assert!(agents_page.copy_button().grab_focus());
    assert!(agent_queue::system::announce_is_skipped(&shell.window));
    agents_page.copy_button().emit_clicked();
    assert!(matches!(
        &seen.borrow()[..],
        [Request::Copy(text)] if *text == status.instruction
    ));
    assert_eq!(shell.toasts_shown(), [agents::copy::COPIED]);
    let expected: Vec<String> = if adw::minor_version() < 6 {
        vec![agents::copy::COPIED.to_string()]
    } else {
        vec![]
    };
    assert_eq!(shell.copy_announced(), expected);
    // Refresh reads again and keeps the widgets, so a focused switch keeps focus.
    let reads = shell.agents_reads();
    assert!(gemini.grab_focus());
    shell.show(Page::Agents);
    settle(&shell);
    assert_eq!(shell.agents_reads(), reads + 1);
    assert!(switch(&shell, "gemini") == gemini && has_focus(&shell, &gemini));
    shell.window.destroy();

    // The first read shows the Mac's progress lines in the Mac's order, with no agent rows yet: "Checking instruction files…",
    // "Updating…", then the caption; and none of them once Go has answered.
    let shell = Shell::new(app, Source::Fixture(fixture(), None, None));
    shell.set_agents_recording(golden.clone());
    shell.window.present();
    super::settle_first_layout(&shell);
    shell.show(Page::Agents);
    let texts = shell.agents_page().shown_text();
    let at = |want: String| {
        texts
            .iter()
            .position(|t| *t == want)
            .unwrap_or_else(|| panic!("the first read lacks {want:?}: {texts:?}"))
    };
    assert!(
        at(word("checking")) < at(word("updating")) && at(word("updating")) < at(word("caption")),
        "{texts:?}"
    );
    assert!(shell.agents_page().switches().is_empty());
    settle(&shell);
    let texts = shell.agents_page().shown_text();
    assert!(
        !texts.contains(&word("checking")) && !texts.contains(&word("updating")),
        "{texts:?}"
    );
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
    // The card and its caption stay, with no rows, and the failure is told under it, as on the Mac.
    assert!(
        texts.contains(&word("title")) && texts.contains(&word("caption")),
        "{texts:?}"
    );
    assert!(
        !texts.contains(&state(0)) && !texts.contains(&state(1)),
        "{texts:?}"
    );
    assert!(
        shell
            .agents_page()
            .announced()
            .0
            .contains(&word("unexpected")),
        "the failure is announced from the page"
    );
    shell.window.destroy();

    // Names and paths come from the user's files and libadwaita reads titles and descriptions as markup: `&` and `<` show as
    // themselves.
    let markup = br##"{"runners":[{"id":"rnd","name":"R&D <x>","path":"/srv/a&b/<c>.md","configured":false,"error":null}],"instruction":"x","registry":"/srv/a&b/.config/agent-heavy/runners.json"}"##;
    let shell = window(app, markup.to_vec());
    let row = switch(&shell, "rnd");
    assert_eq!(drawn(&row, "title"), "R&D <x>");
    assert_eq!(subtitle(&row), "/srv/a&b/<c>.md");
    let texts = shell.agents_page().shown_text();
    let want = other(1).replace(
        "~/.config/agent-heavy/runners.json",
        "/srv/a&b/.config/agent-heavy/runners.json",
    );
    assert!(texts.contains(&want), "{texts:?}");
    assert_eq!(
        shell.agents_page().spoken_of("rnd").map(|s| s.0),
        Some("R&D <x>".to_string())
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
    // One change tells nothing.
    assert!(page.told().is_empty(), "{:?}", page.told());
    assert!(
        has_focus(&shell, &alpha),
        "the switch keeps focus while Go works"
    );
    // The switch shows what was asked for, disabled, until Go answers, as the Mac's does: it does not spring back.
    assert!(
        alpha.is_active(),
        "the requested position shows while Go works"
    );
    assert_eq!(
        page.word_of("alpha").unwrap().label().as_str(),
        "Not installed"
    );
    for id in ["alpha", "beta", "gamma"] {
        let row = switch(&shell, id);
        assert!(
            !page.toggle_of(id).unwrap().is_sensitive()
                && !row.is_activatable()
                && gtk::test_accessible_has_state(
                    &accessible(&row),
                    gtk::AccessibleState::Disabled
                ),
            "{id} is disabled while Go works"
        );
    }
    // A change that still arrives (an assistive technology activating the row) is told, not dropped, and its switch goes back.
    beta.set_active(false);
    assert!(beta.is_active(), "a second change during one is refused");
    // Exactly once: without the rule in `change_agent` that ignores a notification carrying the position the page already shows,
    // this list held the sentence twice on libadwaita 1.5 and on 1.7 (observed in local runs when the rule was added).
    assert_eq!(page.told(), [agents::copy::UPDATING]);
    settle(&shell);
    for id in ["alpha", "beta", "gamma"] {
        let row = switch(&shell, id);
        assert!(
            page.toggle_of(id).unwrap().is_sensitive()
                && row.is_activatable()
                && !gtk::test_accessible_has_state(
                    &accessible(&row),
                    gtk::AccessibleState::Disabled
                ),
            "{id} works again once Go has answered"
        );
    }
    assert_eq!(
        shell.agents_sent(),
        [("install".to_string(), "alpha".to_string())]
    );
    assert!(alpha.is_active() && beta.is_active());
    assert_eq!(page.word_of("alpha").unwrap().label().as_str(), "Installed");
    assert!(page.shown_text().contains(&saved.to_string()));
    let (_, good) = page.announced();
    assert_eq!(good, [saved], "good news is announced once");
    assert_eq!(
        page.notice_priority(),
        Some(gtk::AccessibleAnnouncementPriority::Medium),
        "good news is said politely"
    );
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
    // On the switch the person just turned, which has focus: where GTK has no accessibility backend this is the announcement
    // that used to end the app (see `announce_is_skipped`).
    assert!(gamma.grab_focus());
    assert!(agent_queue::system::announce_is_skipped(&gamma));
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
    assert!(has_focus(&shell, &gamma));
    assert!(gtk::test_accessible_has_state(
        &accessible(&gamma),
        gtk::AccessibleState::Invalid
    ));
    assert_eq!(page.announced().0, std::slice::from_ref(&sentence));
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
    // The next change clears the refusal and its marks.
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
        std::slice::from_ref(&sentence),
        "nothing more was said of the refusal"
    );
    assert_eq!(page.announced().1.len(), 3, "each save is announced");
    shell.window.destroy();
}
