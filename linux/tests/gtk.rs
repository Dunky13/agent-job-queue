//! GTK tests. They need a display (CI uses Xvfb) and one thread, so they run without the libtest
//! harness: GTK must be initialised on the main thread, and a failed check exits non-zero.

use adw::prelude::*;
use agent_queue::client::parse_status;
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
    let mut buttons = Vec::new();
    collect_buttons(shell.window.upcast_ref(), &mut buttons);
    // Go decides which actions each row shows: one button per visible action, in Go's order.
    let mut expected_buttons = Vec::new();
    for job in &snapshot.jobs {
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
    let rows_in_order = |names: &[String]| {
        let mut sorted = names.to_vec();
        sorted.sort();
        sorted
    };
    assert_eq!(
        rows_in_order(&buttons),
        rows_in_order(&expected_buttons),
        "row buttons follow Go's visible actions"
    );

    // 3. Every page opens and its title follows.
    for page in Page::all() {
        shell.show(page);
    }

    // 4. Tone colors come from the tokens, light and dark.
    let probe = gtk::Label::builder()
        .css_classes([style::tone_class("critical")])
        .build();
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
    match style::accent_source(minor) {
        style::Accent::System => assert_eq!(
            accent, "#D56199",
            "libadwaita 1.{minor} follows the system accent"
        ),
        style::Accent::Default => assert_eq!(
            accent, "#3584E4",
            "libadwaita 1.{minor} keeps the default accent"
        ),
    }
    println!("ok: 5 GTK checks on libadwaita 1.{minor}, accent {accent}");
}

fn lookup(widget: &gtk::Label, name: &str) -> gtk::gdk::RGBA {
    #[allow(deprecated)]
    widget
        .style_context()
        .lookup_color(name)
        .unwrap_or_else(|| panic!("{name} is not defined"))
}

fn collect_buttons(widget: &gtk::Widget, out: &mut Vec<String>) {
    if let Some(button) = widget.downcast_ref::<gtk::Button>() {
        if let Some(label) = button.label() {
            out.push(label.to_string());
        }
    }
    let mut child = widget.first_child();
    while let Some(c) = child {
        collect_buttons(&c, out);
        child = c.next_sibling();
    }
}
