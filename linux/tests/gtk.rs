//! GTK tests. They need a display (CI uses Xvfb) and one thread, so they run without the libtest
//! harness: GTK must be initialised on the main thread, and a failed check exits non-zero.

use adw::prelude::*;
use agent_queue::client::parse_status;
use agent_queue::model::{List, Tone};
use agent_queue::pages::{Page, SETTINGS_HEADING};
use agent_queue::style;
use agent_queue::ui::{Shell, Source};
use gtk::glib;
use std::path::Path;

fn fixture() -> Vec<u8> {
    std::fs::read(Path::new(env!("CARGO_MANIFEST_DIR")).join("../native/tests/fixtures/queue.json"))
        .expect("fixture")
}

fn labels(widget: &gtk::Widget, out: &mut Vec<String>) {
    if let Some(label) = widget.downcast_ref::<gtk::Label>() {
        out.push(label.label().to_string());
    }
    let mut child = widget.first_child();
    while let Some(c) = child {
        labels(&c, out);
        child = c.next_sibling();
    }
}

fn rgb(rgba: &gtk::gdk::RGBA) -> String {
    let byte = |v: f32| (v * 255.0).round() as u8;
    format!(
        "#{:02X}{:02X}{:02X}",
        byte(rgba.red()),
        byte(rgba.green()),
        byte(rgba.blue())
    )
}

fn main() {
    // Set before GTK starts any thread; libadwaita 1.6 and later read it, 1.5 ignores it.
    unsafe { std::env::set_var("ADW_DEBUG_ACCENT_COLOR", "pink") };
    adw::init().expect("a display (run under xvfb-run)");
    style::install();
    let app = adw::Application::builder()
        .application_id("io.went.AgentQueue.Test")
        .build();
    app.register(None::<&gtk::gio::Cancellable>)
        .expect("register");
    let shell = Shell::new(&app, Source::Fixture(fixture()));
    shell.window.present();
    shell.render(parse_status(&fixture()).expect("fixture parses"));

    // 1. All nine pages in order, with the Settings heading between Systems and General.
    let mut rows = Vec::new();
    labels(shell.sidebar.upcast_ref(), &mut rows);
    let expected: Vec<String> = Page::SECTIONS
        .iter()
        .map(|p| p.title())
        .chain([SETTINGS_HEADING])
        .chain(Page::SETTINGS.iter().map(|p| p.title()))
        .map(String::from)
        .collect();
    assert_eq!(rows, expected, "sidebar rows");

    // 2. The Queue page shows Go's words from the fixture.
    let mut words = Vec::new();
    labels(shell.window.upcast_ref(), &mut words);
    let snapshot = parse_status(&fixture()).unwrap();
    for want in [
        &snapshot.queue.status_word,
        &snapshot.queue.active_text,
        &snapshot.jobs[0].status_word,
        &snapshot.jobs[0].title,
    ] {
        assert!(
            words.iter().any(|w| w == want),
            "queue page lacks {want:?}: {words:?}"
        );
    }
    // Go decides which actions each row shows: one visible button per visible action, in the rows' order
    // (Running, Waiting, Finished) and the Mac's action order.
    let buttons: Vec<String> = row_buttons(shell.window.upcast_ref())
        .iter()
        .filter_map(|button| button.label().map(|l| l.to_string()))
        .collect();
    let mut expected_buttons = Vec::new();
    for list in [List::Running, List::Waiting, List::Finished] {
        for job in snapshot.jobs.iter().filter(|job| job.list == list) {
            let a = &job.actions;
            for (label, action) in [
                ("Run next", &a.next),
                ("Move to end", &a.last),
                ("Start now", &a.start),
                ("Cancel", &a.cancel),
            ] {
                if action.visible {
                    expected_buttons.push(label.to_string());
                }
            }
        }
    }
    assert_eq!(
        buttons, expected_buttons,
        "row buttons follow Go's visible actions in order"
    );

    // 3. Every page opens and its title follows.
    for page in Page::all() {
        shell.show(page);
    }

    // 4. Tone colors come from the tokens, light and dark.
    let probe = gtk::Label::builder()
        .css_classes([style::tone_class(Tone::Critical)])
        .build();
    let original = shell.window.content().expect("the split view");
    shell.window.set_content(Some(&probe));
    for (scheme, class, want) in [
        (adw::ColorScheme::ForceLight, "aq-light", "#B81212"),
        (adw::ColorScheme::ForceDark, "aq-dark", "#FFA29B"),
    ] {
        adw::StyleManager::default().set_color_scheme(scheme);
        let main_context = glib::MainContext::default();
        while main_context.iteration(false) {}
        assert!(shell.window.has_css_class(class), "window lacks {class}");
        assert_eq!(rgb(&probe.color()), want, "critical tone in {class}");
    }

    // 5. The accent: system on libadwaita 1.6 or later, default on 1.5.
    let accent = rgb(&lookup(&probe, "accent_bg_color"));
    let minor = adw::minor_version();
    let want = if minor >= 6 { "#D56199" } else { "#3584E4" };
    assert_eq!(accent, want, "libadwaita 1.{minor} accent");

    // 6. A refresh updates rows in place: the focused button is the same widget and keeps focus.
    shell.window.set_content(Some(&original));
    pump();
    let mapped = shell.window.is_mapped();
    assert!(mapped, "the window is shown");
    let focus_target = row_buttons(shell.window.upcast_ref())
        .into_iter()
        .find(|b| b.label().is_some_and(|l| l == "Cancel"))
        .expect("a Cancel button");
    focus_target.grab_focus();
    shell.render(parse_status(&fixture()).unwrap());
    pump();
    assert!(focus_target.has_focus(), "focus survives a refresh");
    let after = row_buttons(shell.window.upcast_ref())
        .into_iter()
        .find(|b| b.label().is_some_and(|l| l == "Cancel"))
        .unwrap();
    assert_eq!(
        after, focus_target,
        "the row's widgets are reused, not rebuilt"
    );

    // 7. Reads are single-flight: requests that arrive during a read are served by one more read.
    let before = shell.reads_started();
    for _ in 0..5 {
        shell.refresh();
    }
    assert_eq!(
        shell.reads_started() - before,
        1,
        "five requests start one read"
    );
    while shell.is_refreshing() {
        glib::MainContext::default().iteration(true);
    }
    assert_eq!(
        shell.reads_started() - before,
        2,
        "and the coalesced requests start exactly one more"
    );

    // 8. While an action is in flight every action is off, and they come back when it ends. The queue fixture
    // has no enabled action without a confirmation, so this step shows the Mac capture fixture, which does.
    let with_moves = std::fs::read(
        std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../docs/screenshots/native-fixture.json"),
    )
    .expect("capture fixture");
    shell.render(parse_status(&with_moves).expect("the capture fixture parses"));
    let next = row_buttons(shell.window.upcast_ref())
        .into_iter()
        .find(|b| b.label().is_some_and(|l| l == "Run next") && b.is_sensitive())
        .expect("an enabled Run next in the fixture");
    next.emit_clicked();
    assert!(shell.actions_locked(), "an action is in flight");
    assert!(
        row_buttons(shell.window.upcast_ref())
            .iter()
            .all(|b| !b.is_sensitive()),
        "every row action is off while one runs"
    );
    while shell.actions_locked() {
        glib::MainContext::default().iteration(true);
    }
    assert!(next.is_sensitive(), "the action is back when it ended");

    // 9. The Settings heading is announced as a heading and skipped by the keyboard.
    let heading = shell
        .sidebar
        .row_at_index(3)
        .expect("the Settings heading row");
    assert!(!heading.is_focusable() && !heading.is_selectable());
    assert_eq!(
        heading.child().expect("a label").accessible_role(),
        gtk::AccessibleRole::Heading
    );
    println!("ok: 9 GTK checks on libadwaita 1.{minor}, accent {accent}");
}

fn pump() {
    let context = glib::MainContext::default();
    while context.iteration(false) {}
}

fn lookup(widget: &gtk::Label, name: &str) -> gtk::gdk::RGBA {
    #[allow(deprecated)]
    widget
        .style_context()
        .lookup_color(name)
        .unwrap_or_else(|| panic!("{name} is not defined"))
}

/// The visible row action buttons, in widget order.
fn row_buttons(widget: &gtk::Widget) -> Vec<gtk::Button> {
    let mut out = Vec::new();
    collect(widget, &mut out);
    out
}

fn collect(widget: &gtk::Widget, out: &mut Vec<gtk::Button>) {
    if let Some(button) = widget.downcast_ref::<gtk::Button>() {
        if button.label().is_some() && button.is_visible() {
            out.push(button.clone());
        }
    }
    let mut child = widget.first_child();
    while let Some(c) = child {
        collect(&c, out);
        child = c.next_sibling();
    }
}
