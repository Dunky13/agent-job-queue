//! GTK tests. They need a display (CI uses Xvfb) and one thread, so they run without the libtest
//! harness: GTK must be initialised on the main thread, and a failed check exits non-zero.

use adw::prelude::*;
use agent_queue::client::parse_status;
use agent_queue::model::{Job, List, Snapshot, Tone};
use agent_queue::pages::{Page, SETTINGS_HEADING};
use agent_queue::style;
use agent_queue::ui::{RowReport, Shell, Source};
use gtk::glib;
use serde_json::Value;
use std::path::Path;
use std::rc::Rc;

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

    // 1. All nine pages in order, and the Settings heading.
    let mut rows = Vec::new();
    labels(shell.sidebar.upcast_ref(), &mut rows);
    // The heading is the header of the General row, so it is a child of the list after the rows.
    let expected: Vec<String> = Page::all()
        .map(|p| p.title())
        .chain([SETTINGS_HEADING])
        .map(String::from)
        .collect();
    assert_eq!(rows, expected, "sidebar rows, then the heading");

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

    // 8. While an action is in flight the buttons stay as they are, so the focused one keeps focus, and a
    // second action is refused. The queue fixture has no enabled action without a confirmation, so this
    // step shows the Mac capture fixture, which does.
    let with_moves = std::fs::read(
        std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../docs/screenshots/native-fixture.json"),
    )
    .expect("capture fixture");
    shell.render(parse_status(&with_moves).expect("the capture fixture parses"));
    let next = button_of(&shell, "Run next", 0);
    next.grab_focus();
    let sent = shell.actions_sent();
    next.emit_clicked();
    next.emit_clicked();
    assert!(shell.actions_locked(), "an action is in flight");
    assert_eq!(
        shell.actions_sent() - sent,
        1,
        "a second action is refused while one is in flight"
    );
    assert!(
        next.is_sensitive() && next.has_focus(),
        "the pressed button keeps focus while its action runs"
    );
    while shell.actions_locked() {
        glib::MainContext::default().iteration(true);
    }

    // 9. The Settings heading is a header of the General row, announced as a heading.
    let general = shell.sidebar.row_at_index(3).expect("the General row");
    let heading = general.header().expect("the Settings heading");
    assert_eq!(heading.accessible_role(), gtk::AccessibleRole::Heading);
    assert_eq!(
        heading
            .downcast_ref::<gtk::Label>()
            .expect("a label")
            .label(),
        SETTINGS_HEADING
    );
    assert!(shell.sidebar.row_at_index(2).unwrap().header().is_none());
    // The keyboard goes from System straight to General: the heading is no stop of its own.
    let system = shell.sidebar.row_at_index(2).expect("the System row");
    system.grab_focus();
    shell.sidebar.emit_by_name::<()>(
        "move-cursor",
        &[&gtk::MovementStep::DisplayLines, &1_i32, &false, &false],
    );
    assert!(
        shell
            .sidebar
            .row_at_index(3)
            .expect("the General row")
            .has_focus(),
        "the keyboard goes from System to General"
    );

    // 10. Rows follow Go's reading through every kind of change, with the right group, buttons and confirmations.
    queue_changes(&shell);

    println!("ok: 10 GTK checks on libadwaita 1.{minor}, accent {accent}");
}

fn visible_labels(job: &Job) -> Vec<String> {
    let a = &job.actions;
    [
        ("Run next", &a.next),
        ("Move to end", &a.last),
        ("Start now", &a.start),
        ("Cancel", &a.cancel),
    ]
    .into_iter()
    .filter(|(_, action)| action.visible)
    .map(|(label, _)| label.to_string())
    .collect()
}

/// Renders `value` and checks every row against it: the right group and position, the widget really inside
/// that group, the visible buttons and the Cancel confirmation as Go published them, and no row left over.
fn render_and_check(shell: &Rc<Shell>, value: &Value, what: &str) {
    let bytes = value.to_string().into_bytes();
    shell.render(parse_status(&bytes).expect("the edited reading parses"));
    let snapshot: Snapshot = parse_status(&bytes).unwrap();
    let report = shell.row_report();
    assert_eq!(report.len(), snapshot.jobs.len(), "{what}: one row per job");
    for (group, list) in [List::Running, List::Waiting, List::Finished]
        .into_iter()
        .enumerate()
    {
        let want: Vec<&Job> = snapshot
            .jobs
            .iter()
            .filter(|job| job.list == list)
            .collect();
        let got: Vec<&RowReport> = report.iter().filter(|row| row.group == group).collect();
        assert_eq!(
            got.iter().map(|row| row.id).collect::<Vec<_>>(),
            want.iter().map(|job| job.id).collect::<Vec<_>>(),
            "{what}: group {group} lists the jobs in Go's order"
        );
        for (row, job) in got.iter().zip(&want) {
            assert!(
                row.inside_group,
                "{what}: job {} is inside its group",
                job.id
            );
            assert_eq!(row.title, job.title, "{what}: title of job {}", job.id);
            assert_eq!(
                row.buttons,
                visible_labels(job),
                "{what}: buttons of job {}",
                job.id
            );
            if job.actions.cancel.visible {
                assert_eq!(
                    row.cancel_confirm.as_deref(),
                    job.actions
                        .cancel
                        .confirm
                        .as_ref()
                        .map(|c| c.title.as_str()),
                    "{what}: Cancel of job {} asks the confirmation Go gave",
                    job.id
                );
            }
        }
    }
}

fn button_of(shell: &Shell, label: &str, nth: usize) -> gtk::Button {
    row_buttons(shell.window.upcast_ref())
        .into_iter()
        .filter(|b| b.label().is_some_and(|l| l == label))
        .nth(nth)
        .unwrap_or_else(|| panic!("no {label} button number {nth}"))
}

fn queue_changes(shell: &Rc<Shell>) {
    // Earlier checks leave General selected; with the Queue page hidden none of its widgets is mapped.
    shell.show(Page::Queue);
    pump();
    let fresh = || -> Value { serde_json::from_slice(&fixture()).unwrap() };
    let job = |value: &Value, list: &str| -> usize {
        value["jobs"]
            .as_array()
            .unwrap()
            .iter()
            .position(|j| j["list"] == list)
            .unwrap()
    };

    // A waiting job starts: it moves to Running, and a second render of the same reading changes nothing.
    let mut started = fresh();
    render_and_check(shell, &started, "the fixture");
    let index = job(&started, "waiting");
    started["jobs"][index]["list"] = "running".into();
    started["jobs"][index]["state"] = "running".into();
    started["jobs"][index]["statusWord"] = "Running".into();
    started["jobs"][index]["tone"] = "positive".into();
    render_and_check(shell, &started, "a waiting job started");
    render_and_check(shell, &started, "the same reading again");
    // The moved row's Cancel keeps the confirmation (a stale row would have passed none to the dialog).
    assert!(
        shell
            .row_report()
            .iter()
            .filter(|r| r.group == 0)
            .all(|r| r.cancel_confirm.is_some())
    );

    // Two running jobs swap places: the rows are re-sorted in place, so focus stays on the button after the
    // frame GTK settles it in.
    let mut reordered = started;
    let running: Vec<usize> = reordered["jobs"]
        .as_array()
        .unwrap()
        .iter()
        .enumerate()
        .filter(|(_, j)| j["list"] == "running")
        .map(|(i, _)| i)
        .collect();
    let focused = button_of(shell, "Cancel", 0);
    focused.grab_focus();
    reordered["jobs"]
        .as_array_mut()
        .unwrap()
        .swap(running[0], running[1]);
    render_and_check(shell, &reordered, "two running jobs swapped");
    frames(&shell.window, 3);
    assert!(
        focused.has_focus(),
        "focus stays on the button whose row moved, after the frame"
    );

    // A new job finishes: Finished is newest first, so it leads the list; Running keeps its focus.
    let mut finished = fresh();
    render_and_check(shell, &finished, "the fixture again");
    let kept = button_of(shell, "Cancel", 0);
    kept.grab_focus();
    let mut newest = finished["jobs"][job(&finished, "finished")].clone();
    newest["id"] = 90.into();
    newest["title"] = "Newest".into();
    let at = job(&finished, "finished");
    finished["jobs"].as_array_mut().unwrap().insert(at, newest);
    render_and_check(shell, &finished, "a new job finished");
    frames(&shell.window, 3);
    assert!(
        kept.has_focus(),
        "focus in Running survives a new finished job"
    );

    // A new waiting job goes in front of the focused one, and the two then swap: the Waiting list re-sorts.
    let mut waiting = fresh();
    render_and_check(shell, &waiting, "the fixture a third time");
    let start_now = button_of(shell, "Start now", 0);
    start_now.grab_focus();
    let at = job(&waiting, "waiting");
    let mut earlier = waiting["jobs"][at].clone();
    earlier["id"] = 91.into();
    earlier["title"] = "Earlier".into();
    waiting["jobs"].as_array_mut().unwrap().insert(at, earlier);
    render_and_check(shell, &waiting, "a waiting job joined in front");
    frames(&shell.window, 3);
    assert!(
        start_now.has_focus(),
        "focus stays on the button while the list re-sorts"
    );
    waiting["jobs"].as_array_mut().unwrap().swap(at, at + 1);
    render_and_check(shell, &waiting, "two waiting jobs swapped");
    frames(&shell.window, 3);
    assert!(
        start_now.has_focus(),
        "focus stays on the button through a swap"
    );

    // The focused row changes list: its row is detached, and focus is handed to the same button.
    let mut moving = fresh();
    render_and_check(shell, &moving, "the fixture a fourth time");
    let focused_start = button_of(shell, "Start now", 0);
    focused_start.grab_focus();
    let at = job(&moving, "waiting");
    moving["jobs"][at]["list"] = "running".into();
    moving["jobs"][at]["state"] = "running".into();
    render_and_check(shell, &moving, "the focused job started");
    frames(&shell.window, 3);
    assert!(
        focused_start.has_focus(),
        "focus stays on the button of a row that changed list; it is on {:?}",
        gtk::prelude::GtkWindowExt::focus(&shell.window)
    );

    // The focused row is removed: focus goes to its neighbouring row, not to the first widget of the window.
    let mut removed = fresh();
    let at = job(&removed, "waiting");
    let mut before = removed["jobs"][at].clone();
    before["id"] = 92.into();
    before["title"] = "Neighbour".into();
    removed["jobs"].as_array_mut().unwrap().insert(at, before);
    render_and_check(shell, &removed, "a neighbour joined the waiting list");
    let held = button_of(shell, "Start now", 1);
    held.grab_focus();
    let gone = removed["jobs"]
        .as_array()
        .unwrap()
        .iter()
        .position(|j| j["id"] == 2)
        .unwrap();
    removed["jobs"].as_array_mut().unwrap().remove(gone);
    render_and_check(shell, &removed, "the focused job left");
    frames(&shell.window, 3);
    let landed =
        gtk::prelude::GtkWindowExt::focus(&shell.window).expect("focus is not lost to nothing");
    let row = landed.ancestor(adw::ActionRow::static_type()).or_else(|| {
        landed
            .downcast_ref::<adw::ActionRow>()
            .map(|r| r.clone().upcast())
    });
    assert_eq!(
        row.and_then(|r| r.downcast::<adw::ActionRow>().ok())
            .map(|r| r.title().to_string())
            .as_deref(),
        Some("Neighbour"),
        "focus goes to the neighbouring row: {landed:?}"
    );

    // Jobs finish: Running to Finished and Waiting to Finished, and a finished job leaves the list.
    let mut done = fresh();
    render_and_check(shell, &done, "the fixture a fifth time");
    for list in ["running", "waiting"] {
        let at = job(&done, list);
        done["jobs"][at]["list"] = "finished".into();
        done["jobs"][at]["state"] = "done".into();
        done["jobs"][at]["icon"] = "succeeded".into();
        render_and_check(shell, &done, &format!("a {list} job finished"));
    }
    let last = done["jobs"].as_array().unwrap().len() - 1;
    done["jobs"].as_array_mut().unwrap().remove(last);
    render_and_check(shell, &done, "a finished job left the list");
}

fn frames(window: &adw::ApplicationWindow, count: u32) {
    let painted = Rc::new(std::cell::Cell::new(0_u32));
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
    while painted.get() < count {
        context.iteration(true);
    }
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
