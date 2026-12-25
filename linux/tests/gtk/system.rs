//! The System row group (WP10): the System page, the Queue page's controls above the lists (the status notes that open System,
//! Drain, the host meters), the paused, drain and legacy notices, and the footer line. The expectations are the Mac's words and
//! structure (`native/System/SystemSection.swift`, `QueueSection.swift`, `JobRows.swift`), in the shared copy
//! (`systemPage` and `queueControls` in `ui-copy.json`) and Go's own words, in this platform's words.

use super::{copy, fixture, pump, render_value, text_of};
use adw::prelude::*;
use agent_queue::client::{QueueAction, parse_status};
use agent_queue::pages::Page;
use agent_queue::ui::{Shell, Source};
use agent_queue::words;
use gtk::glib;
use serde_json::{Value, json};
use std::path::Path;
use std::rc::Rc;

/// A reading time that is not now, so nothing here depends on the clock.
const NOW: f64 = 1_792_404_000.0;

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

/// The Mac's static copy in this platform's words, by the pairs in the shared copy.
fn platform(text: &str) -> String {
    let shared = copy();
    shared["platformWords"]
        .as_array()
        .unwrap()
        .iter()
        .fold(text.to_string(), |text, pair| {
            text.replace(pair[0].as_str().unwrap(), pair[1].as_str().unwrap())
        })
}

fn settle_advice(shell: &Rc<Shell>) {
    while shell.advice_in_flight() {
        glib::MainContext::default().iteration(true);
    }
    pump();
}

/// Waits, on the window's own state, for every read and change it has started.
fn settle_reads(shell: &Rc<Shell>) {
    while shell.is_refreshing() || shell.advice_in_flight() || shell.actions_locked() {
        glib::MainContext::default().iteration(true);
    }
    pump();
}

/// Activates one of the window's actions by its full name, as a menu item or an accelerator does.
fn activate(shell: &Shell, name: &str) {
    gtk::prelude::WidgetExt::activate_action(&shell.window, name, None).expect(name);
}

/// A second window on a recorded status and recorded advice, with the System page read once.
fn window_with(app: &adw::Application, status: &Value, advice: Option<&Value>) -> Rc<Shell> {
    let shell = Shell::new(
        app,
        Source::Fixture(
            status.to_string().into_bytes(),
            advice.map(|a| a.to_string().into_bytes()),
            None,
        ),
    );
    shell.window.present();
    shell.render_at(parse_status(status.to_string().as_bytes()).unwrap(), NOW);
    shell.show(Page::System);
    settle_advice(&shell);
    shell
}

/// The button inside an `AdwBanner`.
fn banner_button(banner: &adw::Banner) -> gtk::Button {
    fn find(widget: &gtk::Widget) -> Option<gtk::Button> {
        if let Some(button) = widget.downcast_ref::<gtk::Button>() {
            return Some(button.clone());
        }
        let mut child = widget.first_child();
        while let Some(c) = child {
            if let Some(found) = find(&c) {
                return Some(found);
            }
            child = c.next_sibling();
        }
        None
    }
    find(banner.upcast_ref()).expect("a banner has its button")
}

/// How light the window is where `widget` is, at `x` (0 to 1 of the widget's width) and its middle height, as drawn: the whole
/// window painted by its own renderer, so what lies behind a translucent bar counts.
fn lightness_at(widget: &gtk::Widget, window: &adw::ApplicationWindow, x: f64) -> f64 {
    let bounds = widget
        .compute_bounds(window)
        .expect("the bar is inside the window");
    let (width, height) = (window.width(), window.height());
    let snapshot = gtk::Snapshot::new();
    gtk::WidgetPaintable::new(Some(window)).snapshot(
        &snapshot,
        f64::from(width),
        f64::from(height),
    );
    let node = snapshot.to_node().expect("the window draws something");
    let renderer = window
        .native()
        .and_then(|n| n.renderer())
        .expect("a renderer");
    let texture = renderer.render_texture(&node, None);
    let (w, h) = (texture.width() as usize, texture.height() as usize);
    let mut data = vec![0_u8; w * h * 4];
    texture.download(&mut data, w * 4);
    let px = ((f64::from(bounds.x()) + x * f64::from(bounds.width())) as usize).min(w - 1);
    let py = ((f64::from(bounds.y()) + f64::from(bounds.height()) / 2.0) as usize).min(h - 1);
    let at = (py * w + px) * 4;
    (f64::from(data[at]) + f64::from(data[at + 1]) + f64::from(data[at + 2])) / (3.0 * 255.0)
}

fn count(texts: &[String], text: &str) -> usize {
    texts.iter().filter(|t| t.as_str() == text).count()
}

fn assert_shows(texts: &[String], wanted: &[&str], what: &str) {
    for want in wanted {
        assert!(
            texts.iter().any(|t| t == want),
            "{what} lacks {want:?}: {texts:?}"
        );
    }
}

fn assert_lacks(texts: &[String], unwanted: &[&str], what: &str) {
    for text in unwanted {
        assert!(
            !texts.iter().any(|t| t == text),
            "{what} shows {text:?}: {texts:?}"
        );
    }
}

fn near(a: f64, b: f64, what: &str) {
    assert!((a - b).abs() < 1e-6, "{what}: {a} is not {b}");
}

/// Step 13: the System page.
pub fn system_page(shell: &Rc<Shell>, app: &adw::Application) {
    let shared = copy();
    let page = &shared["systemPage"];
    let hogs = &page["hogs"];
    let advice = &page["advice"];
    let system = shell.system_page().clone();
    shell.show(Page::System);
    settle_reads(shell);

    // Before any reading the page says the queue cannot be read, as the Mac does without a snapshot.
    let early = Shell::new(app, Source::Fixture(fixture(), None, None));
    // A widget in a window that was never presented is not visible, whatever its own flag says.
    early.window.present();
    early.show(Page::System);
    settle_advice(&early);
    let texts = early.system_page().shown_text();
    if texts.is_empty() {
        panic!(
            "the early page shows nothing:\n{}",
            early.system_page().all_text()
        );
    }
    assert_shows(
        &texts,
        &[
            &text_of(&page["unavailable"][0]),
            &text_of(&page["unavailable"][1]),
        ],
        "the page before a reading",
    );
    assert_eq!(
        early
            .system_page()
            .groups_shown()
            .iter()
            .filter(|(_, shown)| *shown)
            .map(|(name, _)| *name)
            .collect::<Vec<_>>(),
        ["unavailable"]
    );
    early.window.destroy();

    // The fixture: every group in the Mac's order, with Go's numbers and words.
    render_value(shell, &fresh(), NOW);
    let texts = system.shown_text();
    let over = "Over headroom: 2 queue jobs are running and 1.2 GiB of memory is free (7%), less than your 10% headroom. The jobs your limit guarantees keep running; no extra job starts until it clears.";
    assert_shows(
        &texts,
        &[
            &text_of(&page["resources"]),
            "Adaptive · Resource monitoring active",
            &text_of(&page["memory"]),
            "Pressure high",
            "Queue jobs 1 GiB · other apps 13.8 GiB · 1.2 GiB free of 16 GiB",
            &text_of(&page["cpu"]),
            "Queue jobs 1.5 CPU cores · other apps 1 CPU core · 8 cores",
            "Swap 1 GiB used · disk 20 GiB free · collecting rates",
            &text_of(&page["swapBrake"]),
            "Holding extra jobs",
            "Paused extra jobs: the Mac is swapping",
            over,
            &text_of(&page["overHeadroomLink"]),
            &text_of(&hogs["title"]),
            &platform(&text_of(&hogs["subtitle"])),
            "Docker",
            "Containers",
            "4 GiB · 1.3 CPU cores · 5 processes",
            "Music",
            "App",
            "2 GiB · 0 CPU cores · 1 process",
            &text_of(&advice["title"]),
            &text_of(&advice["subtitle"]),
            &text_of(&advice["none"]),
        ],
        "the System page",
    );
    assert_eq!(
        count(&texts, "Headroom 10%"),
        2,
        "both meters mark their headroom"
    );
    assert_lacks(
        &texts,
        &[
            &text_of(&page["schedulerNow"]),
            &text_of(&page["hostUnavailable"]),
        ],
        "the System page",
    );
    // The page says what it is under its title, as the Mac's header does.
    assert_shows(
        &texts,
        &[agent_queue::pages::Page::System.subtitle()],
        "the System page",
    );
    // The Resources group follows the Mac's order: the meters, the swap brake, then the swap line.
    let at = |want: &str| {
        texts
            .iter()
            .position(|t| t == want)
            .unwrap_or_else(|| panic!("{want}"))
    };
    assert!(
        at("Memory") < at("CPU")
            && at("CPU") < at(&text_of(&page["swapBrake"]))
            && at(&text_of(&page["swapBrake"]))
                < at("Swap 1 GiB used · disk 20 GiB free · collecting rates"),
        "{texts:?}"
    );
    // The groups follow the Mac's order: resources, the notice, the apps using the most, the advice.
    let order: Vec<usize> = [
        text_of(&page["resources"]),
        over.to_string(),
        text_of(&hogs["title"]),
        text_of(&advice["title"]),
    ]
    .iter()
    .map(|want| {
        texts
            .iter()
            .position(|t| t == want)
            .unwrap_or_else(|| panic!("{want}"))
    })
    .collect();
    assert!(order.windows(2).all(|pair| pair[0] < pair[1]), "{order:?}");
    // The bars: the queue's share, then other apps' on top of it, and the headroom mark where the free part begins.
    let [(queue, all, mark), (cpu_queue, cpu_all, cpu_mark)] = system.meter_fractions();
    near(queue, 1_073_741_824.0 / 17_179_869_184.0, "queue memory");
    near(
        all,
        (17_179_869_184.0 - 1_288_490_188.0) / 17_179_869_184.0,
        "used memory",
    );
    near(mark.expect("the memory mark"), 0.9, "memory headroom mark");
    near(cpu_queue, 1.5 / 8.0, "queue CPU");
    near(cpu_all, 2.5 / 8.0, "busy CPU");
    near(cpu_mark.expect("the CPU mark"), 0.9, "CPU headroom mark");
    // A screen reader hears each meter as one thing, as on the Mac: its name, the state, the legend and the headroom.
    assert_eq!(
        system.meter_names(),
        [
            "Memory. Pressure high. Queue jobs 1 GiB · other apps 13.8 GiB · 1.2 GiB free of 16 GiB. Headroom 10%",
            "CPU. Queue jobs 1.5 CPU cores · other apps 1 CPU core · 8 cores. Headroom 10%"
        ]
    );
    assert_eq!(
        system.meter_value_texts(),
        [
            "Queue jobs 1 GiB · other apps 13.8 GiB · 1.2 GiB free of 16 GiB",
            "Queue jobs 1.5 CPU cores · other apps 1 CPU core · 8 cores"
        ]
    );
    // What was set is on the widgets: each meter is a progress bar with a name and a value text.
    let (bars, hidden) = system.meter_accessibles();
    assert_eq!(bars.len(), 2);
    for bar in &bars {
        assert!(gtk::test_accessible_has_role(
            bar,
            gtk::AccessibleRole::ProgressBar
        ));
        assert!(gtk::test_accessible_has_property(
            bar,
            gtk::AccessibleProperty::Label
        ));
        assert!(gtk::test_accessible_has_property(
            bar,
            gtk::AccessibleProperty::ValueText
        ));
    }
    // A meter owns six widgets that `Meter::new` marks hidden. GTK's test API only says whether a state was set, and a visible
    // widget has its hidden state set (to false) by default, so it cannot tell the two apart: only the count is checked.
    assert_eq!(hidden.len(), 12);
    let suggestion = fresh()["scheduler"]["hogs"][0]["suggestion"]
        .as_str()
        .unwrap()
        .to_string();
    assert_eq!(
        system.hog_names(),
        [
            format!("Docker, Containers, 4 GiB · 1.3 CPU cores · 5 processes, {suggestion}"),
            "Music, App, 2 GiB · 0 CPU cores · 1 process".to_string()
        ]
    );
    // Its link opens Scheduling, with the sidebar on it.
    system
        .link(&text_of(&page["overHeadroomLink"]))
        .expect("the link")
        .emit_clicked();
    pump();
    assert_eq!(shell.current_page(), "Scheduling");
    shell.show(Page::System);

    // No measurement: the meters give way to the Mac's one line; the brake stays.
    let mut value = fresh();
    for key in ["headroom", "pressure"] {
        value["scheduler"].as_object_mut().unwrap().remove(key);
    }
    value["scheduler"]["host"] = Value::Null;
    render_value(shell, &value, NOW);
    let texts = system.shown_text();
    assert_shows(
        &texts,
        &[&text_of(&page["hostUnavailable"])],
        "a page without a host",
    );
    // The swap brake is part of the host's measurements on the Mac, so it goes with them.
    assert_lacks(
        &texts,
        &[
            &text_of(&page["memory"]),
            &text_of(&page["cpu"]),
            &text_of(&page["swapBrake"]),
            "Holding extra jobs",
        ],
        "a page without a host",
    );

    // The controller unavailable: the Mac labels its word on this moment, so it is not read as the 7-day advice.
    let mut value = fresh();
    value["scheduler"]["available"] = json!(false);
    value["scheduler"]["reason"] = json!("Resource sampling is starting");
    render_value(shell, &value, NOW);
    assert_shows(
        &system.shown_text(),
        &[
            &text_of(&page["schedulerNow"]),
            "Resource sampling is starting",
        ],
        "an unavailable controller",
    );

    // Under its headroom or not: the notice is there only while Go says so.
    let mut value = fresh();
    for key in ["overHeadroomText", "overHeadroomValues", "overHeadroom"] {
        value["scheduler"].as_object_mut().unwrap().remove(key);
    }
    value["scheduler"]["floorOverHeadroom"] = json!(false);
    render_value(shell, &value, NOW);
    assert_lacks(
        &system.shown_text(),
        &[over, &text_of(&page["overHeadroomLink"])],
        "a page within its headroom",
    );
    assert!(
        !system
            .groups_shown()
            .iter()
            .any(|(name, shown)| *name == "notice" && *shown)
    );

    // The hog list while the machine has room (none published), and short but with no app large enough to name.
    let mut value = fresh();
    value["scheduler"].as_object_mut().unwrap().remove("hogs");
    render_value(shell, &value, NOW);
    let texts = system.shown_text();
    assert_shows(
        &texts,
        &[
            &text_of(&hogs["none"][0]),
            &platform(&text_of(&hogs["none"][1])),
        ],
        "no hogs published",
    );
    assert_lacks(&texts, &["Docker", "Music"], "no hogs published");
    assert!(system.hog_names().is_empty());
    value["scheduler"]["hogs"] = json!([]);
    render_value(shell, &value, NOW);
    let texts = system.shown_text();
    assert_shows(
        &texts,
        &[
            &text_of(&hogs["unnamed"][0]),
            &platform(&text_of(&hogs["unnamed"][1])),
        ],
        "an empty hog list",
    );
    assert_lacks(&texts, &[&text_of(&hogs["none"][0])], "an empty hog list");

    // An older controller has no scheduler: the page says so in the Mac's words.
    let mut value = fresh();
    value.as_object_mut().unwrap().remove("scheduler");
    render_value(shell, &value, NOW);
    assert_shows(
        &system.shown_text(),
        &[
            &text_of(&page["unavailable"][0]),
            &text_of(&page["unavailable"][2]),
        ],
        "a reading without a scheduler",
    );
    assert!(
        system
            .groups_shown()
            .iter()
            .all(|(name, shown)| (*name == "unavailable") == *shown || *name == "error" && !*shown)
    );

    // A Linux host's own status: the platform's words from Go, its hog table, and no Mac anywhere on the page or the meters.
    let linux = read("status-linux.json");
    shell.render_at(parse_status(&linux).unwrap(), NOW);
    pump();
    let texts = [system.shown_text(), shell.host_meters().shown_text()].concat();
    for text in &texts {
        assert!(
            !["Mac", "macOS", "Docker Desktop", "xcrun", ".app"]
                .iter()
                .any(|word| text.contains(word)),
            "the Linux page says {text:?}"
        );
    }
    assert_shows(
        &texts,
        &[
            "Paused extra jobs: the computer is swapping",
            "Containers and VMs",
            "Firefox",
            "rhythmbox",
            "Browsers",
            "Listed while the computer is short of memory or CPU",
            "Using the most: Containers and VMs 4 GiB",
        ],
        "the Linux status",
    );
    let names = system.hog_names();
    assert_eq!(names.len(), 3);
    assert!(names[0].starts_with("Containers and VMs, Containers, 4 GiB · 1.3 CPU cores · 5 processes, Stop idle containers"), "{names:?}");
    assert!(
        names[1].starts_with(
            "Firefox, Browsers, 2.5 GiB · 0.4 CPU cores · 12 processes, Close unused tabs"
        ),
        "{names:?}"
    );
    assert_eq!(names[2], "rhythmbox, App, 2 GiB · 0 CPU cores · 1 process");
    render_value(shell, &fresh(), NOW);

    // The advice: read when the page opens, shown in Go's word, tone and reason, with the Mac's counts line.
    let recorded: Value = serde_json::from_slice(&read("learning-advice.json")).unwrap();
    let reader = window_with(app, &fresh(), Some(&recorded));
    assert_eq!(
        reader.advice_reads(),
        1,
        "opening the page reads the advice once"
    );
    let texts = reader.system_page().shown_text();
    assert_shows(
        &texts,
        &[
            "Lower",
            "Lower the limit to 1: queue jobs put memory under pressure for 20% of the time at the limit.",
            "40 finished jobs · at the limit 15% of the time · 5m waiting · 0 kills",
            &text_of(&advice["only"]),
            &text_of(&advice["link"]),
        ],
        "the advice",
    );
    assert_lacks(
        &texts,
        &[
            &text_of(&advice["none"]),
            &platform(&text_of(&advice["otherApps"])),
        ],
        "the advice",
    );
    // Refresh reads it again; the link goes to Scheduling.
    activate(&reader, "win.refresh");
    settle_reads(&reader);
    assert_eq!(reader.advice_reads(), 2, "Refresh reads the advice again");
    reader
        .system_page()
        .link(&text_of(&advice["link"]))
        .expect("the link")
        .emit_clicked();
    pump();
    assert_eq!(reader.current_page(), "Scheduling");
    reader.window.destroy();
    // Pressure from other apps adds the sentence that points at the list below, and one kill reads in the singular.
    let mut other = recorded.clone();
    other["otherAppsPressure"] = json!(true);
    other["signals"]["kills"] = json!(1);
    let reader = window_with(app, &fresh(), Some(&other));
    let texts = reader.system_page().shown_text();
    assert_shows(
        &texts,
        &[
            &platform(&text_of(&advice["otherApps"])),
            "40 finished jobs · at the limit 15% of the time · 5m waiting · 1 kill",
        ],
        "advice with pressure from other apps",
    );
    reader.window.destroy();
    // A read that fails says why, in the Mac's place for it (the foot of the page), and keeps what was shown.
    let reader = window_with(app, &fresh(), Some(&json!({"action": "keep"})));
    let texts = reader.system_page().shown_text();
    assert!(
        texts
            .iter()
            .any(|t| t.starts_with(
                "Could not read the queue advice. The queue answered with a response this app does not understand"
            )),
        "{texts:?}"
    );
    assert_shows(&texts, &[&text_of(&advice["none"])], "a failed advice read");
    assert!(
        reader
            .system_page()
            .groups_shown()
            .iter()
            .any(|(name, shown)| *name == "error" && *shown)
    );
    reader.window.destroy();

    // The segments of a meter read apart in light and dark: the other apps' share is darker than the free part in light and
    // lighter in dark, by enough to see (a segment in the progress node's own colour was a faint band in light).
    shell.show(Page::System);
    render_value(shell, &fresh(), NOW);
    let bars = system.meter_bars();
    for (scheme, name) in [
        (adw::ColorScheme::ForceLight, "light"),
        (adw::ColorScheme::ForceDark, "dark"),
    ] {
        adw::StyleManager::default().set_color_scheme(scheme);
        pump();
        super::frames(&shell.window, 3);
        let queue = 1_073_741_824.0 / 17_179_869_184.0;
        let used = (17_179_869_184.0 - 1_288_490_188.0) / 17_179_869_184.0;
        let other = lightness_at(bars[0].upcast_ref(), &shell.window, (queue + used) / 2.0);
        let free = lightness_at(bars[0].upcast_ref(), &shell.window, 0.97);
        let seen = if name == "light" {
            free - other
        } else {
            other - free
        };
        assert!(
            seen >= 0.12,
            "other apps' share is not told from the free part in {name}: {other:.2} against {free:.2}"
        );
    }
}

/// Step 14: the controls above the Queue page's lists, the notices and the footer line.
pub fn queue_controls(shell: &Rc<Shell>, app: &adw::Application) {
    let shared = copy();
    let controls = &shared["queueControls"];
    shell.show(Page::Queue);
    settle_reads(shell);
    pump();

    // The fixture: the notes the scheduler adds sit beside the counts and open System; the meters show Go's numbers.
    let snapshot = render_value(shell, &fresh(), NOW);
    let widgets = shell.controls();
    assert!(widgets.notes.is_visible());
    assert_eq!(widgets.notes_text.label(), "Over headroom · Swap brake");
    let tip = widgets.notes.tooltip_text().unwrap().to_string();
    assert!(
        tip.ends_with(" Opens System.") && tip.contains("Paused extra jobs: the Mac is swapping"),
        "{tip}"
    );
    let meters = shell.host_meters();
    let texts = meters.shown_text();
    assert_shows(
        &texts,
        &[
            &text_of(&controls["meters"]["memory"]),
            "1.2 GiB free",
            " · pressure high",
            &text_of(&controls["meters"]["cpu"]),
            "2.5/8 cores",
            "Using the most: Docker 4 GiB",
        ],
        "the host meters",
    );
    let (memory, cpu) = meters.fractions();
    near(
        memory,
        1.0 - 1_288_490_188.0 / 17_179_869_184.0,
        "memory bar",
    );
    near(cpu, 2.5 / 8.0, "CPU bar");
    assert_eq!(
        meters.spoken(),
        "Pressure high · 1.2 GiB available · CPU 2.5/8 cores · Collecting rates. Using the most: Docker 4 GiB. Fixture resource controller"
    );
    let scheduler = snapshot.scheduler.as_ref().unwrap();
    assert_eq!(scheduler.notes.len(), 2);
    widgets.notes.emit_clicked();
    pump();
    assert_eq!(shell.current_page(), "System", "the notes open System");
    shell.show(Page::Queue);

    // A queue whose controller reports no scheduler says so under the status, as the Mac does.
    let mut value = fresh();
    value.as_object_mut().unwrap().remove("scheduler");
    render_value(shell, &value, NOW);
    assert_shows(
        &shell.host_meters().shown_text(),
        &[&text_of(&controls["meters"]["unavailable"])],
        "a queue without a scheduler",
    );
    assert!(!shell.controls().notes.is_visible());
    render_value(shell, &fresh(), NOW);

    // The Drain menu holds Go's choices under the Mac's heading, and each one drains for that long.
    let widgets = shell.controls();
    assert!(widgets.drain_button.is_visible());
    assert_eq!(
        widgets.drain_button.label().as_deref(),
        Some(text_of(&controls["drain"][0]).as_str())
    );
    let (heading, items) = shell.drain_menu_words();
    assert_eq!(
        heading.as_deref(),
        Some(text_of(&controls["drain"][1]).as_str())
    );
    assert_eq!(items, ["30 minutes", "1 hour", "2 hours", "4 hours"]);
    activate(shell, "win.drain-60");
    settle_reads(shell);
    assert_eq!(shell.queue_actions_sent(), [QueueAction::Drain(60)]);
    // Resume is refused while the queue is not paused, and Stop draining while it is not draining: nothing is sent.
    shell.queue_action(QueueAction::Resume);
    shell.queue_action(QueueAction::Undrain);
    assert_eq!(shell.queue_actions_sent(), [QueueAction::Drain(60)]);
    assert!(
        !shell.controls().paused.is_revealed()
            && !shell.controls().drain.is_revealed()
            && !shell.controls().legacy.is_visible()
    );

    // The footer: the time of the last reading in the platform's clock, and that a change is being applied.
    render_value(shell, &fresh(), NOW);
    let time =
        words::Style::platform().short_time(&glib::DateTime::from_unix_local(NOW as i64).unwrap());
    assert_eq!(
        shell.controls().footer.label(),
        words::fill(&text_of(&controls["footer"][1]), &[time])
    );
    shell.queue_action(QueueAction::Drain(30));
    assert_eq!(
        shell.controls().footer.label(),
        text_of(&controls["footer"][0]),
        "while a change is applied"
    );
    settle_reads(shell);
    assert!(shell.controls().footer.label().starts_with("Last change "));
    let before = Shell::new(app, Source::Fixture(fixture(), None, None));
    before.window.present();
    assert_eq!(
        before.controls().footer.label(),
        text_of(&controls["footer"][2]),
        "before the first reading"
    );
    // A first read that fails says so in the Mac's heading and turns the footer's dot orange; a good one turns it green.
    let dot = |shell: &Shell| {
        ["aq-tone-caution", "aq-tone-positive"]
            .into_iter()
            .filter(|class| shell.controls().footer_dot.has_css_class(class))
            .collect::<Vec<_>>()
    };
    assert_eq!(dot(&before), ["aq-tone-positive"]);
    before.render_error("The queue did not respond within 8 seconds.");
    assert_eq!(
        before.controls().error.title(),
        format!(
            "{}. The queue did not respond within 8 seconds.",
            text_of(&controls["error"][0])
        )
    );
    assert_eq!(
        dot(&before),
        ["aq-tone-caution"],
        "the dot after a first read that failed"
    );
    assert_eq!(
        before.controls().footer.label(),
        text_of(&controls["footer"][2])
    );
    before.render_at(parse_status(&fixture()).unwrap(), NOW);
    assert_eq!(
        dot(&before),
        ["aq-tone-positive"],
        "and after one that worked"
    );
    before.window.destroy();

    // The page for a queue that cannot be read: connecting while the first read runs, "Cannot load the queue" once it failed,
    // in the Mac's words; a read that worked takes it away.
    let unreadable = &controls["unreadable"];
    let cold = Shell::new(app, Source::Fixture(fixture(), None, None));
    cold.window.present();
    cold.refresh();
    assert!(cold.controls().unreadable.is_visible());
    assert_eq!(cold.controls().unreadable.title(), text_of(&unreadable[0]));
    settle_reads(&cold);
    assert!(
        !cold.controls().unreadable.is_visible(),
        "a read that worked takes the page away"
    );
    cold.window.destroy();
    let failed = Shell::new(app, Source::Fixture(fixture(), None, None));
    failed.window.present();
    failed.render_error("The queue did not respond within 8 seconds.");
    assert!(failed.controls().unreadable.is_visible());
    assert_eq!(
        failed.controls().unreadable.title(),
        text_of(&unreadable[1])
    );
    assert_eq!(
        failed.controls().unreadable.description().as_deref(),
        Some(text_of(&unreadable[2]).as_str())
    );
    failed.window.destroy();

    // Paused: the banner says why in Go's words and offers Resume, which asks for it.
    let variants: Value = serde_json::from_slice(&read("status-variants.json")).unwrap();
    for case in ["pausedWithPublishedLanes", "pausedByRestart"] {
        let before = shell.queue_actions_sent().len();
        render_value(shell, &variants[case], NOW);
        let widgets = shell.controls();
        assert!(widgets.paused.is_revealed(), "{case}");
        assert_eq!(
            widgets.paused.title(),
            variants[case]["queue"]["pausedText"].as_str().unwrap()
        );
        assert_eq!(
            widgets.paused.button_label().as_deref(),
            Some(text_of(&controls["resume"][0]).as_str())
        );
        // The Mac's accessibility label and help for Resume.
        assert_eq!(widgets.resume_name, text_of(&controls["resume"][2]));
        assert_eq!(
            banner_button(widgets.paused).tooltip_text().as_deref(),
            Some(text_of(&controls["resume"][3]).as_str())
        );
        widgets.paused.emit_by_name::<()>("button-clicked", &[]);
        settle_reads(shell);
        assert_eq!(shell.queue_actions_sent().len(), before + 1, "{case}");
        assert_eq!(
            shell.queue_actions_sent().last(),
            Some(&QueueAction::Resume)
        );
        assert_eq!(
            shell.controls().paused.button_label().as_deref(),
            Some(text_of(&controls["resume"][0]).as_str()),
            "the button is back once the change was answered"
        );
    }

    // Draining: the end as the Mac words it, Go's effect, Stop draining; a drain file that cannot be trusted says so and
    // offers Remove drain; both stay out of Drain's way (the menu then restarts the drain).
    let at = words::parse_time("2099-01-01T00:00:00Z").unwrap();
    render_value(shell, &variants["draining"], NOW);
    let widgets = shell.controls();
    let effect = variants["draining"]["queue"]["actions"]["drain"]["effect"]
        .as_str()
        .unwrap();
    let end = {
        let until = glib::DateTime::from_unix_local(at as i64).unwrap();
        let style = words::Style::platform();
        format!("{} at {}", style.date(&until), style.short_time(&until))
    };
    assert!(widgets.drain.is_revealed());
    assert_eq!(
        widgets.drain.title(),
        words::fill(
            &text_of(&controls["drainBanner"][0]),
            &[end, effect.to_string()]
        )
    );
    assert_eq!(
        widgets.drain.button_label().as_deref(),
        Some(text_of(&controls["undrain"][0]).as_str())
    );
    assert_eq!(widgets.drain_name, text_of(&controls["undrain"][0]));
    assert_eq!(
        banner_button(widgets.drain).tooltip_text().as_deref(),
        Some(text_of(&controls["undrain"][3]).as_str())
    );
    assert_eq!(
        shell.drain_menu_words().0.as_deref(),
        Some(text_of(&controls["drain"][2]).as_str())
    );
    let before = shell.queue_actions_sent().len();
    widgets.drain.emit_by_name::<()>("button-clicked", &[]);
    settle_reads(shell);
    assert_eq!(shell.queue_actions_sent().len(), before + 1);
    assert_eq!(
        shell.queue_actions_sent().last(),
        Some(&QueueAction::Undrain)
    );
    render_value(shell, &variants["invalidDrainFile"], NOW);
    let widgets = shell.controls();
    assert_eq!(
        widgets.drain.title(),
        variants["invalidDrainFile"]["queue"]["drainError"]
            .as_str()
            .unwrap()
    );
    assert_eq!(
        widgets.drain.button_label().as_deref(),
        Some(text_of(&controls["undrain"][1]).as_str())
    );
    assert_eq!(
        widgets.drain_name,
        text_of(&controls["undrain"][2]),
        "a drain file that cannot be trusted is removed, not stopped"
    );
    // A drain that ends tomorrow, and later today, in the Mac's words.
    let mut value = variants["draining"].clone();
    let now = words::parse_time("2026-12-20T10:00:00Z").unwrap();
    let local = glib::DateTime::from_unix_local(now as i64).unwrap();
    let style = words::Style::platform();
    for (hours, tomorrow) in [(2, false), (26, true)] {
        let until = glib::DateTime::from_unix_local(now as i64 + hours * 3600).unwrap();
        value["queue"]["drainUntil"] = json!(
            until
                .to_utc()
                .unwrap()
                .format_iso8601()
                .unwrap()
                .to_string()
        );
        shell.render_at(parse_status(value.to_string().as_bytes()).unwrap(), now);
        pump();
        let time = style.short_time(&until);
        let end = if tomorrow {
            format!("tomorrow {time}")
        } else {
            time
        };
        assert_eq!(
            shell.controls().drain.title(),
            words::fill(
                &text_of(&controls["drainBanner"][0]),
                &[end, effect.to_string()]
            ),
            "{local:?} + {hours}h"
        );
    }
    // A drain time this app cannot read still says it is draining, as the Mac does.
    value["queue"]["drainUntil"] = json!("soon");
    shell.render_at(parse_status(value.to_string().as_bytes()).unwrap(), now);
    pump();
    assert_eq!(
        shell.controls().drain.title(),
        words::fill(
            &text_of(&controls["drainBanner"][0]),
            &["soon".to_string(), effect.to_string()]
        )
    );

    // The legacy slot with no owner record: the Mac's sentence, and no way to clear it from here.
    let mut value = fresh();
    value["queue"]["legacyOccupied"] = json!(true);
    render_value(shell, &value, NOW);
    assert!(shell.controls().legacy.is_visible());
    assert_eq!(
        shell.controls().legacy.label(),
        text_of(&controls["legacy"])
    );

    // A read that fails keeps the last reading with its actions off and says so; the next good read brings them back.
    render_value(shell, &fresh(), NOW);
    shell.render_error("The queue did not respond within 8 seconds.");
    pump();
    let widgets = shell.controls();
    assert!(widgets.error.is_revealed());
    assert_eq!(
        widgets.error.title(),
        format!(
            "{}. The queue did not respond within 8 seconds. {}",
            text_of(&controls["error"][1]),
            text_of(&controls["error"][2])
        )
    );
    assert!(!widgets.drain_button.is_sensitive() && !widgets.notes.is_visible());
    let before = shell.queue_actions_sent().len();
    shell.queue_action(QueueAction::Drain(30));
    assert_eq!(
        shell.queue_actions_sent().len(),
        before,
        "an offline window sends nothing"
    );
    render_value(shell, &fresh(), NOW);
    assert!(shell.controls().drain_button.is_sensitive() && !shell.controls().error.is_revealed());
    assert!(shell.controls().notes.is_visible());
}
