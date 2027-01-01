//! GTK tests. They need a display (CI uses Xvfb) and one thread, so they run without the libtest
//! harness: GTK must be initialised on the main thread, and a failed check exits non-zero.

use adw::prelude::*;
use agent_queue::client::parse_status;
use agent_queue::desktop::{self, Request};
use agent_queue::detail;
use agent_queue::model::{Job, List, Snapshot, Tone};
use agent_queue::pages::{Page, SETTINGS_HEADING};
use agent_queue::style;
use agent_queue::ui::{RowReport, Shell, Source};
use agent_queue::words::{self, Clock};
use gtk::glib;
use serde_json::Value;
use std::path::Path;
use std::rc::Rc;

#[path = "gtk/agents.rs"]
mod agents;
#[path = "gtk/assist.rs"]
mod assist;
#[path = "gtk/background.rs"]
mod background;
#[path = "gtk/commands.rs"]
mod commands;
#[path = "gtk/learning.rs"]
mod learning;
#[path = "gtk/permissions.rs"]
mod permissions;
#[path = "gtk/phone.rs"]
mod phone;
#[path = "support/pidfd.rs"]
mod pidfd;
#[path = "gtk/scheduling.rs"]
mod scheduling;
#[path = "gtk/setup.rs"]
mod setup;
#[path = "gtk/system.rs"]
mod system;
#[path = "gtk/updates.rs"]
mod updates;

fn fixture() -> Vec<u8> {
    std::fs::read(Path::new(env!("CARGO_MANIFEST_DIR")).join("../native/tests/fixtures/queue.json"))
        .expect("fixture")
}

/// The words the Mac and every port share (`native/tests/fixtures/ui-copy.json`).
fn copy() -> Value {
    serde_json::from_slice(
        &std::fs::read(
            Path::new(env!("CARGO_MANIFEST_DIR")).join("../native/tests/fixtures/ui-copy.json"),
        )
        .expect("ui-copy.json"),
    )
    .expect("ui-copy.json parses")
}

fn text_of(value: &Value) -> String {
    value.as_str().expect("a string in the copy").to_string()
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
    // GTK's test accessibility backend keeps what is set on each accessible, which `gtk::test_accessible_has_*` reads: with the
    // "none" backend the CI script sets for the other binaries nothing is kept, and with the real one it needs a bus.
    unsafe { std::env::set_var("GTK_A11Y", "test") };
    // The dates in the shared copy are pinned to en-US and UTC.
    unsafe {
        std::env::set_var("AGENT_QUEUE_LOCALE", "en-US");
        std::env::set_var("TZ", "UTC");
    }
    adw::init().expect("a display (run under xvfb-run)");
    // Libadwaita slides the inspector in over about 200 ms; the checks read geometry, not motion.
    if let Some(settings) = gtk::Settings::default() {
        settings.set_gtk_enable_animations(false);
    }
    style::install();
    // Every icon the app names resolves from the theme or its own resources, whichever icon theme the system has.
    let theme = gtk::IconTheme::for_display(&gtk::gdk::Display::default().expect("a display"));
    for name in agent_queue::icons::USED {
        let icon = theme.lookup_icon(
            name,
            &[],
            16,
            1,
            gtk::TextDirection::Ltr,
            gtk::IconLookupFlags::FORCE_SYMBOLIC,
        );
        assert!(
            theme.has_icon(name),
            "the icon {name} does not resolve (theme {:?})",
            theme.theme_name()
        );
        // Found is not drawn: the file behind the name has to load, which a missing SVG loader (librsvg) prevents. Which file it
        // is depends on the host: the active theme wins when it has the name, and the bundle is the fallback.
        let file = icon
            .file()
            .unwrap_or_else(|| panic!("the icon {name} has no file"));
        let stream = file
            .read(None::<&gtk::gio::Cancellable>)
            .unwrap_or_else(|e| panic!("the icon {name} ({}) cannot be read: {e}", file.uri()));
        gtk::gdk_pixbuf::Pixbuf::from_stream(&stream, None::<&gtk::gio::Cancellable>)
            .unwrap_or_else(|e| panic!("the icon {name} ({}) does not load: {e}", file.uri()));
    }
    // The bundle has every name it promises, and decodes it, whatever the host theme has.
    for name in agent_queue::icons::BUNDLED {
        let path = format!("{}/scalable/actions/{name}.svg", agent_queue::icons::PREFIX);
        let bytes = gtk::gio::resources_lookup_data(&path, gtk::gio::ResourceLookupFlags::NONE)
            .unwrap_or_else(|e| panic!("the bundle has no {path}: {e}"));
        let stream = gtk::gio::MemoryInputStream::from_bytes(&bytes);
        gtk::gdk_pixbuf::Pixbuf::from_stream(&stream, None::<&gtk::gio::Cancellable>)
            .unwrap_or_else(|e| panic!("the bundled {path} does not decode: {e}"));
    }
    // Without a theme that has the name, the bundle is what answers: a theme with no search path serves it from the resource.
    let bare = gtk::IconTheme::new();
    bare.set_search_path(&[]);
    bare.set_theme_name(Some("agent-queue-no-such-theme"));
    bare.add_resource_path(agent_queue::icons::PREFIX);
    for name in agent_queue::icons::BUNDLED {
        let file = bare
            .lookup_icon(
                name,
                &[],
                16,
                1,
                gtk::TextDirection::Ltr,
                gtk::IconLookupFlags::FORCE_SYMBOLIC,
            )
            .file()
            .unwrap_or_else(|| panic!("a theme without the icon {name} has no file for it"));
        assert!(
            file.uri()
                .starts_with(&format!("resource://{}", agent_queue::icons::PREFIX)),
            "without a theme, {name} comes from {}, not from the app's resource",
            file.uri()
        );
    }
    let app = adw::Application::builder()
        .application_id("io.went.AgentQueue.Test")
        .build();
    app.register(None::<&gtk::gio::Cancellable>)
        .expect("register");
    let shell = Shell::new(&app, Source::Fixture(fixture(), None, None));
    shell.window.present();
    // The buttons' words or icons follow the window's width; these checks are about the words, so they are fixed.
    shell.pin_compact(Some(false));
    settle_first_layout(&shell);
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
        &snapshot.jobs[0].title,
        // A waiting job's detail line names its state; a plain running job's does not say Running again.
        &snapshot
            .jobs
            .iter()
            .find(|job| job.list == List::Waiting)
            .expect("a waiting job")
            .status_word,
    ] {
        assert!(
            words.iter().any(|w| w == want),
            "queue page lacks {want:?}: {words:?}"
        );
    }
    // Go decides which actions each row shows: one visible button per visible action, in the rows' order
    // (Running, Waiting, Finished) and the Mac's action order.
    // The job rows' own buttons, list by list: the inspector's buttons are not row actions.
    let buttons: Vec<String> = shell
        .row_report()
        .into_iter()
        .flat_map(|row| row.buttons)
        .collect();
    let mut expected_buttons = Vec::new();
    for list in [List::Running, List::Waiting, List::Finished] {
        for job in snapshot.jobs.iter().filter(|job| job.list == list) {
            expected_buttons.extend(visible_labels(job));
        }
    }
    assert_eq!(
        buttons, expected_buttons,
        "row buttons follow Go's visible actions in order"
    );

    // 3. Every page opens and its title follows. A name a screen reader is meant to get is the only one it can get: a widget that
    // sets the label property and is also labelled by its own label (a button's, a drop-down's, a row's title) is named by the
    // label, not by the property, so none may have both (`AccessibleName`; seen on GTK 4.14).
    assert_no_competing_names(shell.window.upcast_ref(), "the Queue page");
    for page in Page::all() {
        shell.show(page);
        assert_no_competing_names(shell.window.upcast_ref(), page.title());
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

    // 11. The Queue row group: detail lines and tags, empty states, the fold, the detail, the context menu and the
    // desktop requests, the same flow as on the Mac.
    queue_rows(&shell);
    queue_review(&shell);
    the_overflow_guard_fires(&shell);
    tab_skips_a_closed_inspector(&shell);

    // 12. The desktop routes the Queue page uses: the clipboard, and opening or showing a file.
    desktop_routes(&shell);

    // 13. The System row group: the System page with Go's words, and the Queue page's controls above the lists, its
    // notices and its footer line.
    system::system_page(&shell, &app);
    system::queue_controls(&shell, &app);

    // 15. The Scheduling row group: Settings > Scheduling and the Queue page's pickers with the advice hint; 16. Settings >
    // General, the login item.
    scheduling::scheduling_page(&app);
    scheduling::general_page(&app);

    // 17. The keyboard shortcuts and app commands row: the accelerators, the commands, the primary menu and the shortcuts window.
    commands::commands_and_shortcuts(&shell, &app);

    // 18. The Agents row group: Settings > Agents, Go's agents and their instruction files.
    agents::agents_page(&app);

    // 19. The About and updates row: Settings > About and updates, the version, the notice that a newer build exists and the
    // one notification per new build.
    updates::updates_page(&app);

    // 20. The notifications row: a failed job and the attention state reach the person as a notification in background mode, once
    // each, and are taken back when a window or a tray host shows them; in window or tray mode nothing is sent.
    background::background_notifications(&app);

    // 21. The Phone access row: Settings > Phone access, the Mac's flow of setting a password, turning access on, finding the address and
    // the certificate, and turning it off, with Go's own answers and the host firewall's advice.
    phone::phone_access(&app);

    // 22. The Permissions row: Settings > Permissions, what this session offers (notifications, the tray host) and what closing the
    // window then means.
    permissions::permissions_page(&app);

    // 23. The Assist row: System > Ask agent, the report and the exact command before anything runs, the harness only after Send, and
    // each suggestion applied by its own click through the operation the app already has.
    assist::assist(&app);

    // 24. The Learning row: the page's groups, search and filters, a group's estimate, runs, parameters and workloads in the
    // inspector, the narrow layout, and the links to and from a job's detail.
    learning::learning(&app);

    // 25. The first-launch setup and setup window rows: the page of what is wrong with the installation, in the Mac's order and
    // words with Go's requirements, and what it does as the answers change.
    setup::setup_page(&app);

    // 26. Nothing is cut off: the narrowest window at the default text size, and the desktop's larger text sizes.
    nothing_is_cut_off(&app);

    // Steps that count before and after assert their own span; this one is the whole run, so a warning in a step that does not
    // count (or between steps) fails too.
    assert_eq!(
        gtk_warning_count(),
        0,
        "GTK, libadwaita or GLib warned during the run: {:?}",
        WARNED.lock().unwrap()
    );

    println!("ok: 26 GTK checks on libadwaita 1.{minor}, accent {accent}");
}

/// The row's trailing buttons in the Mac's order, in the shared copy's words: Run next, Start now, Pause, Resume, Cancel,
/// and Open log from Go's own action.
fn visible_labels(job: &Job) -> Vec<String> {
    let shared = copy();
    let rows = &shared["queueRows"];
    let a = &job.actions;
    let shared = rows["actions"].as_array().unwrap();
    // Pause and Resume sit between Start now and Cancel, in the words of the shared copy's `jobState`.
    let mut labels: Vec<String> = [
        (&a.next, text_of(&shared[0][1])),
        (&a.start, text_of(&shared[1][1])),
        (&a.pause, text_of(&rows["jobState"][0][1])),
        (&a.resume, text_of(&rows["jobState"][1][1])),
        (&a.cancel, text_of(&shared[2][1])),
    ]
    .into_iter()
    .filter(|(action, _)| action.visible)
    .map(|(_, label)| label)
    .collect();
    if a.open_log.visible {
        labels.push(text_of(&rows["openLog"][0]));
    }
    labels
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
            assert_eq!(
                row.title,
                words::name(job),
                "{what}: title of job {}",
                job.id
            );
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

    // Go's own paused job (the `doneResults` variant of the status contract): it offers Resume and not Pause, and its row, its
    // Resume button and its menu follow Go's words.
    let variants: Value = serde_json::from_slice(
        &std::fs::read(
            Path::new(env!("CARGO_MANIFEST_DIR"))
                .join("../native/tests/fixtures/status-variants.json"),
        )
        .expect("status-variants.json"),
    )
    .expect("status-variants.json parses");
    let paused = &variants["doneResults"];
    let id = paused["jobs"]
        .as_array()
        .unwrap()
        .iter()
        .find(|j| j["state"] == "paused")
        .expect("the variant has a paused job")["id"]
        .as_i64()
        .unwrap();
    render_and_check(shell, paused, "a paused job");
    let shared = copy();
    let state = &shared["queueRows"]["jobState"];
    let labels = shell
        .row_report()
        .into_iter()
        .find(|r| r.id == id)
        .unwrap()
        .buttons;
    assert!(
        labels.contains(&text_of(&state[1][1])) && !labels.contains(&text_of(&state[0][1])),
        "a paused job shows Resume and not Pause: {labels:?}"
    );
    let menu = shell.menu_labels(id);
    assert!(
        menu.contains(&text_of(&state[1][3])) && !menu.contains(&text_of(&state[0][3])),
        "its menu lists Resume job and not Pause job: {menu:?}"
    );
    let sent = shell.actions_sent();
    shell.menu_action("resume", id);
    assert_eq!(
        shell.actions_sent(),
        sent + 1,
        "Resume, which Go allows, is sent"
    );
    while shell.actions_locked() {
        glib::MainContext::default().iteration(true);
    }
    render_and_check(shell, &fresh(), "the fixture after the resume");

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
        "focus stays on the button whose row moved, after the frame\nthe button: {}\n{}",
        agent_queue::ui::describe_widget(Some(focused.upcast_ref())),
        shell.focus_diagnostics()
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
    let row = landed.ancestor(gtk::ListBoxRow::static_type()).or_else(|| {
        landed
            .downcast_ref::<gtk::ListBoxRow>()
            .map(|r| r.clone().upcast())
    });
    let id: Option<i64> = row.and_then(|r| r.widget_name().parse().ok());
    assert_eq!(
        shell
            .row_report()
            .into_iter()
            .find(|r| Some(r.id) == id)
            .map(|r| r.title)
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

/// Tab through the whole window with the job detail closed: focus is never in the pane. Seen on GNOME 46 (libadwaita 1.5), where
/// Tab went from the last row into six controls of the closed job detail, Done and Open log among them, with nothing on the
/// screen to show where focus was.
fn tab_skips_a_closed_inspector(shell: &Rc<Shell>) {
    shell.show(Page::Queue);
    shell.hide_inspector_as_libadwaita_does();
    frames(&shell.window, 10);
    let pane = shell.inspector_pane().expect("the job detail pane");
    for direction in [
        gtk::DirectionType::TabForward,
        gtk::DirectionType::TabBackward,
    ] {
        let mut stops = Vec::new();
        for _ in 0..80 {
            let moved = shell.window.child_focus(direction);
            let focus = gtk::prelude::GtkWindowExt::focus(&shell.window);
            // Focus is somewhere after every press: the last stop one way is followed by the first stop, not by nothing.
            let Some(focus) = focus else {
                panic!(
                    "{direction:?}: focus was lost after {} stops (child_focus said {moved}); the last was {:?}",
                    stops.len(),
                    stops.last()
                );
            };
            assert!(
                !focus.is_ancestor(&pane) && focus != pane,
                "{direction:?} moved focus into the closed job detail: a {} ({:?})",
                focus.type_().name(),
                focus.tooltip_text()
            );
            stops.push(format!(
                "{} {:?}",
                focus.type_().name(),
                focus
                    .downcast_ref::<gtk::Button>()
                    .and_then(|b| b.label())
                    .or_else(|| focus.tooltip_text())
            ));
        }
        assert!(
            stops.len() > 10,
            "{direction:?} walked through {} stops",
            stops.len()
        );
    }
}

/// The guard shown to catch, not only to pass: at 490 px, with the navigation pane held open as the old 400 sp breakpoint left it,
/// the split view needs more width than the window gives it.
fn the_overflow_guard_fires(shell: &Rc<Shell>) {
    // The window is at its 960x680 default, settled, when the checks before this one end.
    let decoration = shell.window.default_size().0 - shell.window.width();
    shell.window.set_default_size(500, 690);
    settle(shell, 500, true, decoration);
    assert!(
        shell.split.is_collapsed(),
        "the narrow layout collapses the pane"
    );
    assert_eq!(shell.layout_overflows(), None, "the narrow layout fits");
    // Held open by hand: the breakpoint applied once and does not reapply while the width stays the same.
    shell.split.set_collapsed(false);
    let mut found = None;
    for _ in 0..120 {
        found = shell.layout_overflows();
        if found.is_some() {
            break;
        }
        frames(&shell.window, 1);
    }
    let message = found.unwrap_or_else(|| {
        panic!(
            "the guard did not fire with the pane held open at 490 px\n{}",
            shell.layout_chain()
        )
    });
    assert!(
        message.contains("the split view needs"),
        "the message says the split view needs more than it has: {message}\n{}",
        shell.layout_chain()
    );
    // Back to the wide size: the breakpoints apply again and the layout is the one the other checks expect.
    shell.window.set_default_size(960, 680);
    settle(shell, 960, true, decoration);
}

/// The widget and each ancestor up to the window: type, style classes, and y, height and bottom in the window's coordinates.
fn ancestry(widget: &gtk::Widget, window: &adw::ApplicationWindow) -> String {
    let mut out = String::new();
    let mut current = Some(widget.clone());
    while let Some(w) = current {
        let at = w
            .compute_bounds(window)
            .map(|b| format!("y {} h {} (ends {})", b.y(), b.height(), b.y() + b.height()))
            .unwrap_or_else(|| "no bounds".to_string());
        out.push_str(&format!(
            "  {} {:?}: {at}, window is {} high\n",
            w.type_().name(),
            w.css_classes(),
            window.height()
        ));
        current = w.parent();
    }
    out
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

/// The first layout applies the narrow breakpoint (the window is under 1100 sp wide). Wait for that state, so a focus restore it
/// may start is over before any check moves focus on purpose.
pub(crate) fn settle_first_layout(shell: &Rc<Shell>) {
    for _ in 0..240 {
        if shell.inspector_collapsed() && !shell.restoring_focus() {
            return;
        }
        frames(&shell.window, 1);
    }
    panic!(
        "the first layout did not settle: {}",
        shell.focus_diagnostics()
    );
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

/// Fails for a button with its own label, a drop-down, a link button or a toggle that has both a label property and a labelled-by
/// relation: a screen reader takes the relation, so the name the app set never reaches it. (A button with another widget as its
/// child is named by the property, and GTK puts the relation back on it when it is shown; that one is not the case.)
fn assert_no_competing_names(widget: &gtk::Widget, on: &str) {
    let accessible = widget.upcast_ref::<gtk::Accessible>();
    let labelled_by_itself = widget.is::<gtk::DropDown>()
        || widget
            .downcast_ref::<gtk::Button>()
            .is_some_and(|b| b.label().is_some());
    assert!(
        !(labelled_by_itself
            && gtk::test_accessible_has_property(accessible, gtk::AccessibleProperty::Label)
            && gtk::test_accessible_has_relation(accessible, gtk::AccessibleRelation::LabelledBy)),
        "{on}: a {} ({:?}, {:?}) has a label property and a labelled-by relation, so a screen reader does not get the property",
        widget.type_().name(),
        widget.downcast_ref::<gtk::Button>().and_then(|b| b.label()),
        widget.tooltip_text()
    );
    let mut child = widget.first_child();
    while let Some(c) = child {
        assert_no_competing_names(&c, on);
        child = c.next_sibling();
    }
}

/// The visible row action buttons, in widget order.
fn row_buttons(widget: &gtk::Widget) -> Vec<gtk::Button> {
    let mut out = Vec::new();
    collect(widget, &mut out);
    out
}

fn collect(widget: &gtk::Widget, out: &mut Vec<gtk::Button>) {
    if let Some(button) = widget.downcast_ref::<gtk::Button>()
        && button.label().is_some()
        && button.is_visible()
    {
        out.push(button.clone());
    }
    let mut child = widget.first_child();
    while let Some(c) = child {
        collect(&c, out);
        child = c.next_sibling();
    }
}

// ---- The Queue row group ----

/// Everything the window asked of the desktop, in order.
fn recorder(shell: &Shell) -> Rc<std::cell::RefCell<Vec<Request>>> {
    let seen: Rc<std::cell::RefCell<Vec<Request>>> = Rc::default();
    let sink = seen.clone();
    shell.set_desktop(Box::new(move |request| sink.borrow_mut().push(request)));
    seen
}

fn render_value(shell: &Rc<Shell>, value: &Value, now: f64) -> Snapshot {
    // A read still in flight (the one a finished action asks for) renders when it lands, over whatever is shown by then:
    // wait for it first, on the shell's own state, so the reading under test is the last one rendered.
    while shell.is_refreshing() {
        glib::MainContext::default().iteration(true);
    }
    let bytes = value.to_string().into_bytes();
    shell.render_at(parse_status(&bytes).expect("the reading parses"), now);
    pump();
    parse_status(&bytes).unwrap()
}

fn clock_at(now: f64) -> Clock<'static> {
    // The finish words are the window's own, so the test reads them the same way.
    Clock {
        now,
        parse: &words::parse_time,
        finished: &words::finished_text,
    }
}

fn row_detail(shell: &Shell, id: i64) -> String {
    shell
        .row_report()
        .into_iter()
        .find(|r| r.id == id)
        .expect("a row")
        .detail
}

fn queue_rows(shell: &Rc<Shell>) {
    shell.show(Page::Queue);
    pump();
    let desktop = recorder(shell);
    let fresh = || -> Value { serde_json::from_slice(&fixture()).unwrap() };
    let at = words::parse_time("2026-10-18T21:07:00+02:00").unwrap() + 90.0;

    // Each row says what the Mac's row says: the detail line from Go's words and the numbers, the tags, and a waiting
    // job's position in place of its glyph.
    let snapshot = render_value(shell, &fresh(), at);
    let report = shell.row_report();
    for job in &snapshot.jobs {
        let row = report.iter().find(|r| r.id == job.id).expect("a row");
        let line = words::detail_line(job, &clock_at(at));
        let want: Vec<&str> = line.iter().map(|s| s.text.as_str()).collect();
        assert_eq!(row.detail, want.join(" "), "detail line of job {}", job.id);
        assert_eq!(
            row.tags,
            job.tags.iter().map(|t| t.text.clone()).collect::<Vec<_>>(),
            "tags of job {}",
            job.id
        );
        assert_eq!(
            row.position,
            job.queue_position
                .filter(|_| job.list == List::Waiting)
                .map(|p| p.to_string()),
            "position of job {}",
            job.id
        );
    }

    // The elapsed time moves with the clock, in place.
    let running = snapshot
        .jobs
        .iter()
        .find(|j| j.list == List::Running && j.state == "running" && j.started_at.is_some())
        .expect("a plain running job");
    let before = row_detail(shell, running.id);
    shell.tick_at(at + 35.0);
    let after = row_detail(shell, running.id);
    assert_ne!(
        before, after,
        "a running job's elapsed time moves on each tick"
    );
    assert!(
        after.starts_with("2m 5s"),
        "125 seconds after the start: {after}"
    );

    // Empty lists say so, and Running offers the command to copy only when nothing waits either.
    let mut empty = fresh();
    empty["jobs"] = serde_json::json!([]);
    render_value(shell, &empty, at);
    let shared = copy();
    let empty_copy = &shared["queueRows"]["empty"];
    let pair = |key: &str| (text_of(&empty_copy[key][0]), text_of(&empty_copy[key][1]));
    let with = |pair: (String, String), snippet| (pair.0, pair.1, snippet);
    assert_eq!(
        shell.empty_texts(),
        vec![
            with(pair("idle"), true),
            with(pair("noWaiting"), false),
            with(pair("noFinished"), false),
        ]
    );
    // Copy asks the desktop to put the command on the clipboard, as on the Mac.
    shell
        .copy_button()
        .expect("the copy button of the Running list")
        .emit_clicked();
    assert_eq!(
        desktop.borrow().last(),
        Some(&Request::Copy(text_of(&shared["queueRows"]["snippet"])))
    );
    // And says it did, with the toast that GNOME's HIG asks for after a copy that shows nothing (Linux-only words).
    assert_eq!(
        shell.toasts_shown().last().map(String::as_str),
        Some(agent_queue::ui::COMMAND_COPIED)
    );
    // A paused queue says so instead.
    let mut paused = empty.clone();
    paused["queue"]["actions"]["resume"]["enabled"] = true.into();
    render_value(shell, &paused, at);
    assert_eq!(shell.empty_texts()[0], with(pair("paused"), false));

    // The fold: past five waiting jobs the rest hide behind "Show N more waiting", then "Show fewer".
    let mut many = fresh();
    let template = many["jobs"]
        .as_array()
        .unwrap()
        .iter()
        .find(|j| j["list"] == "waiting")
        .unwrap()
        .clone();
    for (offset, id) in (100..108_i64).enumerate() {
        let mut job = template.clone();
        job["id"] = id.into();
        job["title"] = format!("Waiting {id}").into();
        job["queuePosition"] = (offset as i64 + 1).into();
        many["jobs"].as_array_mut().unwrap().push(job);
    }
    // The fixture's own waiting job goes, so the count is exactly eight.
    many["jobs"]
        .as_array_mut()
        .unwrap()
        .retain(|j| j["id"] != 2);
    render_value(shell, &many, at);
    let shown = |shell: &Rc<Shell>| -> Vec<i64> {
        shell
            .row_report()
            .into_iter()
            .filter(|r| r.group == 1 && r.shown)
            .map(|r| r.id)
            .collect()
    };
    assert_eq!(
        shown(shell),
        (100..105).collect::<Vec<_>>(),
        "five waiting jobs show"
    );
    assert_eq!(shell.fold_label().as_deref(), Some("Show 3 more waiting"));
    shell.fold_button().emit_clicked();
    assert_eq!(
        shown(shell),
        (100..108).collect::<Vec<_>>(),
        "all eight show"
    );
    assert_eq!(shell.fold_label().as_deref(), Some("Show fewer"));
    shell.fold_button().emit_clicked();
    assert_eq!(shown(shell).len(), 5, "and the fold closes again");
    // With five or fewer there is no fold.
    let mut few = many.clone();
    few["jobs"]
        .as_array_mut()
        .unwrap()
        .retain(|j| j["list"] != "waiting" || j["id"].as_i64().unwrap() < 103);
    render_value(shell, &few, at);
    assert_eq!(shell.fold_label(), None, "three waiting jobs need no fold");

    // The detail: Show details opens it with the job's words, in the Mac's order; its log is read off the main thread.
    let dir = std::env::temp_dir().join(format!("agent-queue-gtk-{}", std::process::id()));
    std::fs::create_dir_all(&dir).unwrap();
    let log = dir.join("job.log");
    std::fs::write(&log, "first line\nlast line\n").unwrap();
    let mut with_log = fresh();
    let finished_at = with_log["jobs"]
        .as_array()
        .unwrap()
        .iter()
        .position(|j| j["list"] == "finished")
        .unwrap();
    with_log["jobs"][finished_at]["logPath"] = log.display().to_string().into();
    let snapshot = render_value(shell, &with_log, at);
    let job = snapshot
        .jobs
        .iter()
        .find(|j| j.list == List::Finished)
        .unwrap();
    let words_of = copy();
    let items = words_of["queueRows"]["menu"].as_array().unwrap();
    let items_state = &words_of["queueRows"]["jobState"];
    let item = |n: usize| text_of(&items[n]);
    let mut menu = vec![item(0)];
    if job.resources.as_ref().is_some_and(|r| r.learning.is_some()) {
        menu.push(item(1));
    }
    menu.push(item(2));
    for (visible, label) in [
        (job.actions.next.visible, item(3)),
        (job.actions.last.visible, item(4)),
        (job.actions.start.visible, item(5)),
        (job.actions.pause.visible, text_of(&items_state[0][3])),
        (job.actions.resume.visible, text_of(&items_state[1][3])),
        (job.actions.cancel.visible, item(6)),
    ] {
        if visible {
            menu.push(label);
        }
    }
    assert_eq!(
        shell.menu_labels(job.id),
        menu,
        "the context menu follows the Mac's items and Go's visible actions"
    );
    shell.menu_action("details", job.id);
    assert_eq!(
        shell.detail_open(),
        Some(job.id),
        "Show details opens the detail"
    );
    let (name, status) = shell.detail().heading();
    assert_eq!(name, words::name(job));
    assert_eq!(status, format!("Job #{} · {}", job.id, job.status_word));
    assert_eq!(
        shell.detail().shown_fields(),
        detail::fields(job),
        "the grid, in the Mac's order"
    );
    while shell.detail().is_loading() {
        glib::MainContext::default().iteration(true);
    }
    assert_eq!(shell.detail().output_text(), "first line\nlast line\n");
    // Open log, from the detail and from the row's menu, asks the desktop to open the file.
    let want = Request::Open(log.clone());
    desktop.borrow_mut().clear();
    find_button(shell.detail().widget.upcast_ref(), "Open log").emit_clicked();
    shell.menu_action("log", job.id);
    assert_eq!(*desktop.borrow(), vec![want.clone(), want]);
    // A log that cannot be read says so; a job with no log says that.
    let mut missing = with_log.clone();
    missing["jobs"][finished_at]["logPath"] = dir.join("gone.log").display().to_string().into();
    render_value(shell, &missing, at);
    shell.detail().load();
    while shell.detail().is_loading() {
        glib::MainContext::default().iteration(true);
    }
    assert!(
        shell
            .detail()
            .output_text()
            .starts_with("Cannot read output: ")
    );
    let mut none = with_log.clone();
    none["jobs"][finished_at]["logPath"] = "".into();
    render_value(shell, &none, at);
    shell.detail().load();
    assert_eq!(shell.detail().output_text(), "This job has no output log.");
    // Done closes it; opening the row again shows it once more.
    find_button(shell.detail().widget.upcast_ref(), "Done").emit_clicked();
    assert_eq!(shell.detail_open(), None);
    shell.open_detail(job.id);
    assert_eq!(shell.detail_open(), Some(job.id));
    shell.close_detail();
    std::fs::remove_dir_all(&dir).ok();
}

fn find_button(widget: &gtk::Widget, text: &str) -> gtk::Button {
    fn walk(widget: &gtk::Widget, text: &str, out: &mut Option<gtk::Button>) {
        if let Some(button) = widget.downcast_ref::<gtk::Button>() {
            let label = button.label().map(|l| l.to_string()).or_else(|| {
                button
                    .child()
                    .and_then(|c| c.downcast::<adw::ButtonContent>().ok())
                    .map(|c| c.label().to_string())
            });
            if label.as_deref() == Some(text) {
                *out = Some(button.clone());
            }
        }
        let mut child = widget.first_child();
        while let Some(c) = child {
            walk(&c, text, out);
            child = c.next_sibling();
        }
    }
    let mut found = None;
    walk(widget, text, &mut found);
    found.unwrap_or_else(|| panic!("no {text} button"))
}

/// The window's own desktop routes: the clipboard really takes the text, and a file that cannot be opened is told in words.
fn desktop_routes(shell: &Rc<Shell>) {
    use std::cell::{Cell, RefCell};
    let context = glib::MainContext::default();
    let window: &gtk::Window = shell.window.upcast_ref();
    desktop::perform(
        window,
        Request::Copy("agent-heavy run -- <command>".into()),
        |text| panic!("a copy cannot fail: {text}"),
    );
    let copied: Rc<RefCell<Option<String>>> = Rc::default();
    let sink = copied.clone();
    window
        .clipboard()
        .read_text_async(gtk::gio::Cancellable::NONE, move |text| {
            *sink.borrow_mut() = Some(
                text.ok()
                    .flatten()
                    .map(|t| t.to_string())
                    .unwrap_or_default(),
            );
        });
    let expired = Rc::new(Cell::new(false));
    let flag = expired.clone();
    let guard =
        glib::timeout_add_local_once(std::time::Duration::from_secs(20), move || flag.set(true));
    while copied.borrow().is_none() && !expired.get() {
        context.iteration(true);
    }
    if !expired.get() {
        guard.remove();
    }
    assert!(
        copied.borrow().is_some(),
        "the clipboard answered within 20 seconds"
    );
    assert_eq!(
        copied.borrow().as_deref(),
        Some("agent-heavy run -- <command>")
    );

    // A missing file cannot be opened or shown, and the window says which. A guard ends the wait if nothing answers.
    for reveal in [false, true] {
        let told: Rc<RefCell<Option<String>>> = Rc::default();
        let sink = told.clone();
        let path = std::path::PathBuf::from("/nonexistent/agent-queue-test.log");
        let request = if reveal {
            Request::Reveal(path)
        } else {
            Request::Open(path)
        };
        desktop::perform(window, request, move |text| *sink.borrow_mut() = Some(text));
        let expired = Rc::new(Cell::new(false));
        let flag = expired.clone();
        let guard = glib::timeout_add_local_once(std::time::Duration::from_secs(20), move || {
            flag.set(true)
        });
        while told.borrow().is_none() && !expired.get() {
            context.iteration(true);
        }
        if !expired.get() {
            guard.remove();
        }
        let text = told.borrow().clone().expect("the failure is told");
        assert!(
            text.starts_with("Cannot open /nonexistent/agent-queue-test.log: "),
            "{text}"
        );
    }
}

// ---- The review round: layout, enabled actions, names, focus and reloads ----

/// Counts every GTK, libadwaita and GLib-GObject warning and critical from now on (see `gtk_warning_count`).
fn watch_allocation_warnings() {
    static ONCE: std::sync::Once = std::sync::Once::new();
    ONCE.call_once(install_warning_watchers);
}

fn install_warning_watchers() {
    // A GLib-GObject critical is a call GTK refused (a value of the wrong type for a property, say): none is expected.
    glib::log_set_handler(
        Some("GLib-GObject"),
        glib::LogLevels::LEVEL_WARNING | glib::LogLevels::LEVEL_CRITICAL,
        false,
        false,
        |domain, _, message| {
            WARNINGS.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
            // A counted warning is shown too, so a log reader sees it; the end of the run fails on any.
            eprintln!("warning counted ({}): {message}", domain.unwrap_or("?"));
            WARNED.lock().unwrap().push(message.to_string());
        },
    );
    glib::log_set_handler(
        Some("Gtk"),
        glib::LogLevels::LEVEL_WARNING | glib::LogLevels::LEVEL_CRITICAL,
        false,
        false,
        |domain, _, message| {
            WARNINGS.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
            // A counted warning is shown too, so a log reader sees it; the end of the run fails on any.
            eprintln!("warning counted ({}): {message}", domain.unwrap_or("?"));
            WARNED.lock().unwrap().push(message.to_string());
        },
    );
    // Every libadwaita warning counts too: a window with no stated least size logs one on each size change.
    glib::log_set_handler(
        Some("Adwaita"),
        glib::LogLevels::LEVEL_WARNING | glib::LogLevels::LEVEL_CRITICAL,
        false,
        false,
        |domain, _, message| {
            WARNINGS.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
            // A counted warning is shown too, so a log reader sees it; the end of the run fails on any.
            eprintln!("warning counted ({}): {message}", domain.unwrap_or("?"));
            WARNED.lock().unwrap().push(message.to_string());
        },
    );
}

/// The narrowest window and the desktop's text size at 1.5 and at 2, with every page holding what a real reading gives it (the
/// Mac's capture fixture and Go's recorded answers): no page has a label or button that starts inside the window and ends past
/// its right edge, and the window's least width grows with the text (360 px is for the default size). Seen on GNOME 46: at a text
/// scale of 2 the window stayed at 500 px and "1 running · 1 lease · 1 waiting", the Pause buttons and the Phone access switch
/// were cut off; and the System page ran past even the 360 px window at the default text size.
fn nothing_is_cut_off(app: &adw::Application) {
    watch_allocation_warnings();
    let fixtures =
        std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../native/tests/fixtures");
    let read =
        |name: &str| std::fs::read(fixtures.join(name)).unwrap_or_else(|e| panic!("{name}: {e}"));
    let shell = Shell::new(app, Source::Fixture(read("status-linux.json"), None, None));
    shell.set_agents_recording(read("agents-status-linux.json"));
    shell.set_phone_recording(read("remote-status-ready-linux.json"));
    shell.set_updates_recording(read("update-check-available-linux.json"));
    shell.set_learning_recording(read("learning-catalog.json"), read("learning-detail.json"));
    shell.set_permissions_recording(
        agent_queue::permissions::Environment::recorded("gnome-no-tray")
            .expect("a recorded session"),
    );
    shell.window.present();
    settle_first_layout(&shell);
    shell.render(parse_status(&read("status-linux.json")).expect("Go's status of a Linux host"));
    // A machine that has room names no app under "Using the most": the empty list keeps its whole height in a window shorter than
    // the page, where it was squeezed to the top half of its icon (libadwaita 1.5).
    let mut roomy: Value = serde_json::from_slice(&read("status-linux.json")).unwrap();
    roomy["scheduler"]["hogs"] = Value::Null;
    shell.render(parse_status(roomy.to_string().as_bytes()).expect("a reading with no hogs"));
    shell.window.set_default_size(960, 420);
    shell.show(Page::System);
    frames(&shell.window, 30);
    let empty = shell.system_page().hogs_empty_page();
    let (_, natural, _, _) = empty.measure(gtk::Orientation::Vertical, empty.width());
    assert!(
        empty.is_mapped() && empty.height() >= natural,
        "the empty list under \"Using the most\" is {} px high and needs {natural}",
        empty.height()
    );
    shell.render(parse_status(&read("status-linux.json")).expect("Go's status of a Linux host"));
    shell.window.set_default_size(960, 700);
    let settings = gtk::Settings::default().expect("settings");
    let original = settings.gtk_xft_dpi();
    let decoration = shell.window.default_size().0 - shell.window.width();
    let listed = WARNED.lock().unwrap().len();
    for (scale, asked) in [(1.0_f64, 360), (1.5, 500), (2.0, 500)] {
        settings.set_gtk_xft_dpi((scale * 96.0 * 1024.0) as i32);
        shell.window.set_default_size(asked, 700);
        // The window is as wide as it was asked or as its least allows, which grows with the text (`decoration` is what the window
        // manager or the shadow takes): waited for by what it is, not by a count of frames.
        let expected = asked.max(style::scaled(360)) - decoration;
        for _ in 0..240 {
            if shell.window.width() == expected {
                break;
            }
            frames(&shell.window, 1);
        }
        assert_eq!(
            shell.window.width(),
            expected,
            "at a text scale of {scale} the window asked for {asked} px is {} px wide, not {expected}",
            shell.window.width()
        );
        for page in Page::all() {
            shell.show(page);
            frames(&shell.window, 20);
            let mut cut = Vec::new();
            reaches_past_the_edge(&shell.pages(), &shell.window, &mut cut);
            let mut wide = Vec::new();
            widest_minimums(&shell.pages(), shell.window.width() - 24, &mut wide);
            assert!(
                cut.is_empty(),
                "at a text scale of {scale} the {} page reaches past the window's right edge ({} px): {cut:?}\nwhat cannot be narrower than that: {wide:?}",
                page.title(),
                shell.window.width()
            );
        }
    }
    settings.set_gtk_xft_dpi(original);
    shell.window.destroy();
    // Without a window manager the X11 window keeps 10 px for its shadow out of the request, so libadwaita says the page needs more
    // than the window leaves it: the least the window asks for was right, and on Wayland (a real session) the window is exactly as
    // wide as that and nothing is said. Those words are this step's, and only these.
    let mut warned = WARNED.lock().unwrap();
    let mut removed = 0;
    for message in warned.split_off(listed) {
        if message.contains("exceeds AdwApplicationWindow width") {
            removed += 1;
        } else {
            warned.push(message);
        }
    }
    WARNINGS.fetch_sub(removed, std::sync::atomic::Ordering::SeqCst);
}

/// The deepest shown widgets whose least width is over `limit`: what keeps a page from being narrower.
fn widest_minimums(widget: &gtk::Widget, limit: i32, out: &mut Vec<String>) {
    if !widget.is_mapped() {
        return;
    }
    let least = widget.measure(gtk::Orientation::Horizontal, -1).0;
    if least <= limit {
        return;
    }
    let before = out.len();
    let mut child = widget.first_child();
    while let Some(c) = child {
        widest_minimums(&c, limit, out);
        child = c.next_sibling();
    }
    if out.len() == before {
        let text = widget
            .downcast_ref::<gtk::Label>()
            .map(|l| l.text().to_string())
            .unwrap_or_default();
        let mut inside = Vec::new();
        let mut child = widget.first_child();
        while let Some(c) = child {
            let label = c.downcast_ref::<gtk::Label>().map(|l| l.text().to_string());
            inside.push(format!(
                "{} {} px {label:?} wrap {:?}",
                c.type_().name(),
                c.measure(gtk::Orientation::Horizontal, -1).0,
                c.downcast_ref::<gtk::Label>().map(|l| l.wraps())
            ));
            child = c.next_sibling();
        }
        out.push(format!(
            "{} {least} px {text:?} {:?} in {:?}: {inside:?}",
            widget.type_().name(),
            widget.css_classes(),
            widget.parent().map(|p| p.type_().name())
        ));
    }
}

/// The shown labels and buttons of the pages that run past the window's right edge: cut off.
fn reaches_past_the_edge(
    widget: &gtk::Widget,
    window: &adw::ApplicationWindow,
    out: &mut Vec<String>,
) {
    if !widget.is_mapped() {
        return;
    }
    let text = widget
        .downcast_ref::<gtk::Label>()
        .map(|l| l.text().to_string())
        .or_else(|| {
            widget
                .downcast_ref::<gtk::Button>()
                .and_then(|b| b.label().map(|l| l.to_string()))
        });
    if let Some(text) = text.filter(|text| !text.is_empty())
        && widget
            .compute_bounds(window)
            .is_some_and(|b| b.width() > 0.0 && b.x() + b.width() > window.width() as f32 + 1.0)
    {
        out.push(text);
    }
    let mut child = widget.first_child();
    while let Some(c) = child {
        reaches_past_the_edge(&c, window, out);
        child = c.next_sibling();
    }
}

/// Whether `widget` is shown and lies wholly inside `window`.
fn fits(widget: &impl IsA<gtk::Widget>, window: &adw::ApplicationWindow) -> bool {
    let widget = widget.as_ref();
    widget.is_mapped()
        && widget.compute_bounds(window).is_some_and(|b| {
            b.width() > 0.0
                && b.x() >= 0.0
                && b.x() + b.width() <= window.width() as f32 + 0.5
                && b.y() >= 0.0
                && b.y() + b.height() <= window.height() as f32 + 0.5
        })
}

/// Draws frames until the window has the asked width (0 asks for none), the inspector has the layout that width calls for
/// and focus restoring is done: a wait on state, bounded so a window that never gets there fails with what it did.
fn settle(shell: &Rc<Shell>, width: i32, overlay: bool, decoration: i32) {
    // The window must reach the width asked for: a page that cannot shrink that far is a bug, not a reason to settle for
    // the width it can manage, and the narrow layout is what these sizes exist to prove. `set_default_size` names the
    // window with its client-side frame, and `width()` is the content inside it; `decoration` is the difference GTK itself
    // reports for this window, so the two are compared like with like, exactly.
    for _ in 0..240 {
        let sized = width == 0 || shell.window.width() == width - decoration;
        if sized && shell.inspector_collapsed() == overlay && !shell.restoring_focus() {
            return;
        }
        frames(&shell.window, 1);
    }
    panic!(
        "the window did not settle (asked {width} wide, {} of frame, with the inspector {}): {}\n{}",
        decoration,
        if overlay {
            "overlaid"
        } else {
            "beside the page"
        },
        shell.size_diagnostics(),
        shell.focus_diagnostics()
    );
}

/// The largest monitor of the window's display, in pixels.
fn screen_size(window: &adw::ApplicationWindow) -> (i32, i32) {
    // `display()` is also a method of other traits in scope, so it is named by its trait.
    let monitors = gtk::prelude::WidgetExt::display(window).monitors();
    (0..monitors.n_items())
        .filter_map(|i| monitors.item(i).and_downcast::<gtk::gdk::Monitor>())
        .map(|m| (m.geometry().width(), m.geometry().height()))
        .fold((0, 0), |a, b| (a.0.max(b.0), a.1.max(b.1)))
}

/// Draws frames until `widget` has focus, within a bound: focus follows a grab only once the window is mapped and drawn.
fn wait_for_focus(shell: &Rc<Shell>, widget: &impl IsA<gtk::Widget>) {
    for _ in 0..120 {
        if widget.as_ref().has_focus() {
            return;
        }
        frames(&shell.window, 1);
    }
    panic!(
        "focus never reached the widget\n{}",
        shell.focus_diagnostics()
    );
}

fn queue_review(shell: &Rc<Shell>) {
    shell.show(Page::Queue);
    pump();
    let fresh = || -> Value { serde_json::from_slice(&fixture()).unwrap() };
    let at = words::parse_time("2026-10-18T21:07:00+02:00").unwrap() + 90.0;
    let shared = copy();
    let rows = &shared["queueRows"];

    // Row text is the Mac's words: a waiting job's line is the shared case, not Linux's own reading of itself.
    let snapshot = render_value(shell, &fresh(), at);
    let case = shared["detailLines"]
        .as_array()
        .unwrap()
        .iter()
        .find(|c| c["id"] == 2)
        .unwrap();
    assert_eq!(row_detail(shell, 2), text_of(&case["text"]));

    // A row's name for a screen reader is the shared template: no "·", no empty parts, no elapsed time.
    for case in shared["rowName"]["cases"].as_array().unwrap() {
        let id = case["id"].as_i64().unwrap();
        let mut value = fresh();
        if case["edit"].is_string() {
            let job = value["jobs"]
                .as_array_mut()
                .unwrap()
                .iter_mut()
                .find(|j| j["id"] == id)
                .unwrap();
            job.as_object_mut().unwrap().remove("resources");
            job["startedAt"] = Value::Null;
        }
        render_value(shell, &value, at);
        let name = shell.row_name(id).unwrap();
        assert!(
            !name.contains('·') && !name.contains(", ,") && !name.ends_with(','),
            "{name}"
        );
        match case["text"].as_str() {
            Some(text) => assert_eq!(name, text, "row name of job {id}"),
            None => {
                assert!(name.starts_with(case["prefix"].as_str().unwrap()), "{name}");
                assert!(name.ends_with(case["suffix"].as_str().unwrap()), "{name}");
            }
        }
    }
    render_value(shell, &fresh(), at);

    // The inspector fits the default window: Done, Refresh and Open log are on screen and fully allocated, and GTK
    // allocates nothing at a negative width.
    watch_allocation_warnings();
    let before = gtk_warning_count();
    let first = snapshot
        .jobs
        .iter()
        .find(|j| j.list == List::Running)
        .unwrap()
        .id;
    shell.open_detail(first);
    frames(&shell.window, 6);
    let detail = shell.detail().widget.clone();
    // Focus is in the inspector once it is on screen (checked before any resize moves the widgets about).
    assert!(
        gtk::prelude::GtkWindowExt::focus(&shell.window)
            .is_some_and(|f| f.is_ancestor(&detail) || f == detail.clone().upcast::<gtk::Widget>()),
        "focus moves into the inspector when it opens"
    );
    // What moves focus and the split view during the resizes, in order, for the failure message.
    let history: Rc<std::cell::RefCell<Vec<String>>> = Rc::default();
    let asked = Rc::new(std::cell::RefCell::new(String::from("before the resizes")));
    {
        let (focus_log, focus_asked) = (history.clone(), asked.clone());
        shell.window.connect_focus_widget_notify(move |window| {
            focus_log.borrow_mut().push(format!(
                "[{}] focus -> {}",
                focus_asked.borrow(),
                agent_queue::ui::describe_widget(
                    gtk::prelude::GtkWindowExt::focus(window).as_ref()
                )
            ));
        });
        let (split_log, split_asked) = (history.clone(), asked.clone());
        shell.on_inspector_change(Box::new(move |collapsed, shown| {
            split_log.borrow_mut().push(format!(
                "[{}] inspector collapsed {collapsed} shows-sidebar {shown}",
                split_asked.borrow()
            ));
        }));
    }
    // Focus sits on Refresh when the window is resized across the breakpoint; the inspector stays open and focus returns.
    // The windows below are clamped to the screen, so the screen must hold the largest of them: fail by naming it, not by a
    // wait that times out. (scripts/linux-app-checks.sh starts every Xvfb with the same 1920x1200 screen.)
    let (screen_width, screen_height) = screen_size(&shell.window);
    assert!(
        screen_width >= 1400 && screen_height >= 800,
        "the screen is {screen_width}x{screen_height}, too small for the 1400x800 window these checks open; start Xvfb with `-screen 0 1920x1200x24`"
    );
    // What the frame takes from the size asked for: the default size and the content's size, as GTK reports them now.
    let decoration = shell.window.default_size().0 - shell.window.width();
    let refresh = find_button(detail.upcast_ref(), "Refresh");
    refresh.grab_focus();
    frames(&shell.window, 2);
    assert!(refresh.has_focus());
    // Refresh keeps focus while it reloads: it stays sensitive, and a generation count drops a stale answer.
    refresh.emit_clicked();
    frames(&shell.window, 2);
    assert!(
        refresh.has_focus(),
        "Refresh keeps focus while the output loads\n{}",
        shell.focus_diagnostics()
    );
    while shell.detail().is_loading() {
        glib::MainContext::default().iteration(true);
    }
    assert!(refresh.has_focus(), "and when it has loaded");
    // At the default size, a size just under it, the smallest a person is likely to use and a wide one (where the
    // inspector sits beside the page), every control is on screen: bounds are read after drawn frames.
    // The layout each size must reach: the inspector overlays the page below the breakpoint and sits beside it above.
    for (width, height, overlay) in [
        (0, 0, true),
        (950, 670, true),
        (700, 500, true),
        (1400, 800, false),
        (500, 700, true),
        (370, 500, true),
    ] {
        *asked.borrow_mut() = format!("{width}x{height}");
        if width > 0 {
            shell.window.set_default_size(width, height);
        }
        settle(shell, width, overlay, decoration);
        if width > 0 && shell.window.width() < 560 {
            // Under the 560 sp breakpoint the navigation pane would not fit beside the page: it collapses.
            assert!(
                shell.split.is_collapsed(),
                "the navigation pane collapses below 560 sp ({} wide)",
                shell.window.width()
            );
        }
        // Whatever the size, the layout fits the window and the header bar's controls are inside it.
        if let Some(first) = shell.layout_overflows() {
            // Say whether it is a layout still moving or a standing overflow, and which widget reaches past the edge.
            let before = shell.layout_chain();
            frames(&shell.window, 60);
            let still = shell.layout_overflows().unwrap_or_else(|| "it fits".into());
            let after = shell.layout_chain();
            panic!(
                "asked {width}x{height}: {first}\nafter 60 more frames: {still}\nbefore them: {before}\nafter them: {after}"
            );
        }
        // The behaviour under test: the inspector overlays when the content is narrower than the breakpoint, and sits beside
        // the page when it is wider.
        assert_eq!(
            shell.window.width() < 1100,
            overlay,
            "the {} wide content is on the {} side of the 1100 sp breakpoint",
            shell.window.width(),
            if overlay { "narrow" } else { "wide" }
        );
        assert_eq!(shell.inspector_collapsed(), overlay);
        for label in ["Done", "Refresh", "Open log"] {
            let button = find_button(detail.upcast_ref(), label);
            // The resize and the inspector's opening settle over some frames: draw until it fits, within a bound.
            for _ in 0..120 {
                if fits(&button, &shell.window) {
                    break;
                }
                frames(&shell.window, 1);
            }
            assert!(
                fits(&button, &shell.window),
                "{label} is on screen and inside the {}x{} window (asked {width}x{height})",
                shell.window.width(),
                shell.window.height()
            );
        }
        // The inspector's opaque widget fills its pane, margins and all: a margin on it leaves a transparent band the page shows
        // through (libadwaita 1.5), so its allocation must be the pane's.
        let pane = detail.parent().expect("the inspector is in its pane");
        assert_eq!(
            (detail.width(), detail.height()),
            (pane.width(), pane.height()),
            "the inspector fills its pane at {width}x{height}"
        );
        // In window coordinates: the opaque widget runs from the top of its pane to the window's bottom, whatever the pane's own
        // container does (libadwaita 1.5 left the page showing through at the foot).
        let chain = ancestry(detail.upcast_ref(), &shell.window);
        if width == 700 {
            println!("the inspector at {width}x{height}, up to the window:\n{chain}");
        }
        let bounds = detail
            .compute_bounds(&shell.window)
            .expect("the inspector has bounds");
        let window_height = shell.window.height() as f32;
        assert!(
            bounds.y() + bounds.height() >= window_height - 0.5,
            "the inspector ends at {} in a window {window_height} high at {width}x{height}\n{chain}",
            bounds.y() + bounds.height()
        );
        // The page behind the inspector lies inside the window: it scrolls, it does not run past its allocation, and it is
        // clipped to it (the page showed at the inspector's foot on libadwaita 1.5 when it was not).
        let page = shell.page_area();
        let page_bounds = page
            .compute_bounds(&shell.window)
            .expect("the page area has bounds");
        assert!(
            page_bounds.y() + page_bounds.height() <= window_height + 0.5,
            "the page area ends at {} in a window {window_height} high at {width}x{height}\n{}",
            page_bounds.y() + page_bounds.height(),
            ancestry(&page, &shell.window)
        );
        assert_eq!(
            page.overflow(),
            gtk::Overflow::Hidden,
            "the page area is clipped to its allocation"
        );
        assert_eq!(
            shell.detail_open(),
            Some(first),
            "the inspector stays open across a resize to {width}x{height}"
        );
        // No searching for focus: a resize that moves the inspector must not change where focus is, so the answer is
        // read once, when the layout and the focus restoring have both settled (`settle` waited on that state).
        assert!(
            refresh.has_focus(),
            "focus is back on Refresh after the resize to {width}x{height}\nRefresh: {}\n{}\nwhat happened, in order:\n{}",
            agent_queue::ui::describe_widget(Some(refresh.upcast_ref())),
            shell.focus_diagnostics(),
            history.borrow().join("\n")
        );
    }
    shell.window.set_default_size(960, 680);
    settle(shell, 960, true, decoration);
    assert!(
        refresh.has_focus(),
        "wide to narrow again left focus on Refresh\n{}\nwhat happened, in order:\n{}",
        shell.focus_diagnostics(),
        history.borrow().join("\n")
    );
    assert_eq!(
        gtk_warning_count(),
        before,
        "no widget is allocated at a negative width: {:?}",
        WARNED.lock().unwrap()
    );
    // While the overlay is shown, the page behind it takes no focus, with every libadwaita (1.5 and 1.6 do not make it so
    // themselves): not by a grab, and not by Tab. The state is set up here and checked first: the Queue page, job `first`'s
    // detail open, the inspector overlaying the page.
    shell.show(Page::Queue);
    shell.open_detail(first);
    shell.window.set_default_size(960, 680);
    settle(shell, 960, true, decoration);
    let overlaid = |shell: &Rc<Shell>| {
        shell.inspector_collapsed()
            && shell.detail_open() == Some(first)
            && shell.current_page() == Page::Queue.title()
    };
    assert!(
        overlaid(shell),
        "the overlay is up on the Queue\n{}",
        shell.focus_diagnostics()
    );
    assert!(
        !shell.page_can_focus(),
        "the page behind the overlay is inert"
    );
    let covered = shell.row_widget(first).unwrap();
    covered.grab_focus();
    frames(&shell.window, 2);
    assert!(
        !covered.has_focus() && !shell.focus_is_on_page(),
        "a queue row behind the overlay took focus\n{}",
        shell.focus_diagnostics()
    );
    // Tab goes round the window; it may reach the navigation pane, whose rows select pages, and that ends the overlay on
    // the Queue. So each press is checked while the state holds, and enough presses must have been made in it.
    let mut presses = 0;
    for _ in 0..40 {
        gtk::prelude::WidgetExt::child_focus(&shell.window, gtk::DirectionType::TabForward);
        pump();
        if !overlaid(shell) {
            break;
        }
        presses += 1;
        assert!(
            !shell.focus_is_on_page(),
            "Tab reached the page behind the overlay\n{}",
            shell.focus_diagnostics()
        );
    }
    assert!(
        presses >= 3,
        "only {presses} Tab presses were made inside the overlay state"
    );
    // Back on the Queue with the overlay up, ready for what follows.
    shell.show(Page::Queue);
    shell.open_detail(first);
    settle(shell, 960, true, decoration);
    assert!(overlaid(shell));
    refresh.grab_focus();
    frames(&shell.window, 2);
    // A person who is not in the inspector when a resize crosses the breakpoint stays where they are: what had focus when the
    // layout began to change is given back, wherever it was. The sidebar is used here. (A queue row cannot hold focus while
    // the overlay is shown: the page behind it is made unfocusable, by libadwaita from 1.7 and by the window before; beside
    // the page it can, which the first step shows.)
    shell.window.set_default_size(1400, 800);
    settle(shell, 1400, false, decoration);
    let on_row = shell.row_widget(first).unwrap();
    on_row.grab_focus();
    wait_for_focus(shell, &on_row);
    let page_row = shell.sidebar.row_at_index(0).unwrap();
    page_row.grab_focus();
    wait_for_focus(shell, &page_row);
    shell.window.set_default_size(960, 680);
    settle(shell, 960, true, decoration);
    assert!(
        page_row.has_focus(),
        "a resize narrower left focus on the sidebar\n{}",
        shell.focus_diagnostics()
    );
    shell.window.set_default_size(1400, 800);
    settle(shell, 1400, false, decoration);
    assert!(
        page_row.has_focus(),
        "a resize wider left focus on the sidebar\n{}",
        shell.focus_diagnostics()
    );
    shell.window.set_default_size(960, 680);
    settle(shell, 960, true, decoration);

    // The inspector belongs to the Queue: another page does not show it (Escape there closes nothing), and the Queue shows
    // it again with the same job.
    shell.show(Page::Learning);
    frames(&shell.window, 2);
    assert_eq!(shell.detail_open(), None, "no job inspector on Learning");
    assert!(
        shell.page_can_focus(),
        "another page is not inert: no overlay is up"
    );
    assert!(!shell.escape());
    assert_eq!(
        shell.selected_job(),
        Some(first),
        "the selection is kept meanwhile"
    );
    shell.show(Page::Queue);
    frames(&shell.window, 2);
    assert_eq!(
        shell.detail_open(),
        Some(first),
        "back on the Queue it is shown again"
    );

    // Clicking the dimmed page behind the overlay makes libadwaita hide the inspector itself (released_cb calls
    // set_show_sidebar (FALSE)): the close path still runs, as for Done.
    shell.hide_inspector_as_libadwaita_does();
    frames(&shell.window, 3);
    assert_eq!(shell.detail_open(), None);
    assert_eq!(shell.selected_job(), None, "the selection is cleared");
    assert_eq!(shell.detail().output_text(), "", "the output is forgotten");
    assert!(
        gtk::prelude::GtkWindowExt::default_widget(&shell.window).is_none(),
        "Done is no longer the window's default"
    );
    assert!(
        shell.row_widget(first).unwrap().has_focus(),
        "focus returns to the row"
    );
    shell.open_detail(first);
    frames(&shell.window, 6);
    assert_eq!(shell.detail_open(), Some(first));

    // Escape closes it and focus returns to the row; a second Escape has nothing to close.
    assert!(shell.escape());
    frames(&shell.window, 3);
    assert_eq!(shell.detail_open(), None);
    assert!(!shell.escape());
    let row = shell.row_widget(first).unwrap();
    assert!(
        gtk::prelude::GtkWindowExt::focus(&shell.window)
            .is_some_and(|f| f == row.clone().upcast::<gtk::Widget>() || f.is_ancestor(&row)),
        "focus returns to the row that opened the inspector"
    );

    // A narrow page drops the buttons' words for icons, with the words as tooltips; a wide one brings them back.
    let labelled = shell.row_button_states(first);
    assert!(
        labelled
            .iter()
            .all(|(label, icon, _)| label.is_some() && icon.is_none())
    );
    shell.set_compact(true);
    let icons = shell.row_button_states(first);
    assert_eq!(icons.len(), labelled.len());
    for ((_, icon, tooltip), (label, _, _)) in icons.iter().zip(&labelled) {
        assert!(icon.is_some(), "an icon in place of the words");
        assert_eq!(tooltip, label, "the words are the tooltip");
    }
    shell.set_compact(false);
    assert_eq!(shell.row_button_states(first), labelled);
    // Setting a button's label again puts back the relation that names it by that label, over the name the row gave it: after the
    // words come back the names are still the row's.
    assert_no_competing_names(shell.window.upcast_ref(), "the rows after compact and back");

    // Actions Go shows but refuses send nothing, from the menu or the buttons.
    let mut refused = fresh();
    let waiting = refused["jobs"]
        .as_array()
        .unwrap()
        .iter()
        .position(|j| j["id"] == 2)
        .unwrap();
    refused["jobs"][waiting]["actions"]["last"] =
        serde_json::json!({"visible": true, "enabled": false, "reason": "It is already last."});
    refused["jobs"][waiting]["actions"]["next"] =
        serde_json::json!({"visible": true, "enabled": true});
    render_value(shell, &refused, at);
    assert!(
        shell.menu_labels(2).contains(&text_of(&rows["menu"][4])),
        "Move to end is listed"
    );
    assert!(
        !shell.menu_item_enabled(2, "last"),
        "Go refuses Move to end, so its item is off"
    );
    assert!(shell.menu_item_enabled(2, "next"));
    let sent = shell.actions_sent();
    shell.menu_action("last", 2);
    assert_eq!(shell.actions_sent(), sent, "a refused action is not sent");
    shell.menu_action("next", 2);
    assert_eq!(shell.actions_sent(), sent + 1, "an allowed one is");
    while shell.actions_locked() {
        glib::MainContext::default().iteration(true);
    }

    // What a screen reader hears: the position, the name, the status when the line leaves it out, the line and the tags.
    let snapshot = render_value(shell, &fresh(), at);
    let plain = snapshot
        .jobs
        .iter()
        .find(|j| j.list == List::Running && !j.status_in_line)
        .unwrap();
    let name = shell.row_name(plain.id).unwrap();
    assert!(
        name.starts_with(&format!("{}, {}", words::name(plain), plain.status_word)),
        "a plain running job is announced as Running: {name}"
    );
    for tag in &plain.tags {
        assert!(
            name.contains(&tag.text),
            "{name} lacks the tag {}",
            tag.text
        );
    }
    let waiting_job = snapshot
        .jobs
        .iter()
        .find(|j| j.list == List::Waiting)
        .unwrap();
    assert!(
        shell
            .row_name(waiting_job.id)
            .unwrap()
            .starts_with(&format!(
                "{}, {}",
                text_of(&rows["position"])
                    .replace("{}", &waiting_job.queue_position.unwrap().to_string()),
                words::name(waiting_job)
            ))
    );
    // The elapsed time ticks, the row widget stays the same object and its name does not change.
    let widget = shell.row_widget(plain.id).unwrap();
    let spoken = shell.row_name(plain.id).unwrap();
    shell.tick_at(at + 100.0);
    assert_eq!(shell.row_widget(plain.id).unwrap(), widget);
    assert_eq!(
        shell.row_name(plain.id).unwrap(),
        spoken,
        "a tick does not rename the row"
    );

    // Past the fold, a row that holds focus hands it to the fold's button when the fold closes.
    let mut many = fresh();
    let template = many["jobs"]
        .as_array()
        .unwrap()
        .iter()
        .find(|j| j["list"] == "waiting")
        .unwrap()
        .clone();
    for (offset, id) in (100..108_i64).enumerate() {
        let mut job = template.clone();
        job["id"] = id.into();
        job["title"] = format!("Waiting {id}").into();
        job["queuePosition"] = (offset as i64 + 1).into();
        many["jobs"].as_array_mut().unwrap().push(job);
    }
    many["jobs"]
        .as_array_mut()
        .unwrap()
        .retain(|j| j["id"] != 2);
    render_value(shell, &many, at);
    shell.fold_button().emit_clicked();
    frames(&shell.window, 2);
    let hidden_later = shell.row_widget(106).unwrap_or_else(|| {
        panic!(
            "looked for the row of job 106 after eight waiting jobs were rendered; the window has rows {:?}",
            shell
                .row_report()
                .iter()
                .map(|r| (r.id, r.group, r.shown))
                .collect::<Vec<_>>()
        )
    });
    hidden_later.grab_focus();
    shell.fold_button().emit_clicked();
    frames(&shell.window, 3);
    assert_eq!(
        gtk::prelude::GtkWindowExt::focus(&shell.window),
        Some(shell.fold_button().upcast::<gtk::Widget>()),
        "focus is not lost to nothing when the fold closes over it"
    );

    // Only waiting jobs: Running says so, with no command to copy.
    let mut only_waiting = fresh();
    only_waiting["jobs"]
        .as_array_mut()
        .unwrap()
        .retain(|j| j["list"] == "waiting");
    render_value(shell, &only_waiting, at);
    assert_eq!(
        shell.empty_texts()[0],
        (
            text_of(&rows["empty"]["waitingOnly"][0]),
            text_of(&rows["empty"]["waitingOnly"][1]),
            false
        )
    );

    // The detail's grid uses the shared labels, in the shared order.
    let shared_labels: Vec<String> = rows["detail"]["labels"]
        .as_array()
        .unwrap()
        .iter()
        .map(text_of)
        .collect();
    let snapshot = render_value(shell, &fresh(), at);
    for job in &snapshot.jobs {
        let fields = detail::fields(job);
        let mut last = 0;
        for field in &fields {
            let label = match field {
                detail::Field::Text { label, .. } => (*label).to_string(),
                detail::Field::Learning { .. } => "Learning".to_string(),
            };
            let at = shared_labels
                .iter()
                .position(|l| *l == label)
                .unwrap_or_else(|| panic!("{label} is not in the copy"));
            assert!(at >= last, "{label} is out of the copy's order");
            last = at;
        }
    }

    // A job's log path that changes while its detail is open is read again, with no hand to ask; closing forgets it.
    let dir = std::env::temp_dir().join(format!("agent-queue-gtk-reload-{}", std::process::id()));
    std::fs::create_dir_all(&dir).unwrap();
    let (a, b) = (dir.join("a.log"), dir.join("b.log"));
    std::fs::write(&a, "from a\n").unwrap();
    std::fs::write(&b, "from b\n").unwrap();
    let mut value = fresh();
    let finished = value["jobs"]
        .as_array()
        .unwrap()
        .iter()
        .position(|j| j["list"] == "finished")
        .unwrap();
    let id = value["jobs"][finished]["id"].as_i64().unwrap();
    value["jobs"][finished]["logPath"] = a.display().to_string().into();
    render_value(shell, &value, at);
    shell.open_detail(id);
    while shell.detail().is_loading() {
        glib::MainContext::default().iteration(true);
    }
    assert_eq!(shell.detail().output_text(), "from a\n");
    value["jobs"][finished]["logPath"] = b.display().to_string().into();
    render_value(shell, &value, at);
    while shell.detail().is_loading() {
        glib::MainContext::default().iteration(true);
    }
    assert_eq!(
        shell.detail().output_text(),
        "from b\n",
        "the changed log is read without asking"
    );
    shell.close_detail();
    assert_eq!(
        shell.detail().output_text(),
        "",
        "closing forgets the output"
    );
    shell.open_detail(id);
    while shell.detail().is_loading() {
        glib::MainContext::default().iteration(true);
    }
    assert_eq!(
        shell.detail().output_text(),
        "from b\n",
        "opening again reads it afresh"
    );
    shell.close_detail();
    std::fs::remove_dir_all(&dir).ok();
}

static WARNINGS: std::sync::atomic::AtomicUsize = std::sync::atomic::AtomicUsize::new(0);

/// What GTK and libadwaita said, so a failing count shows the words.
static WARNED: std::sync::Mutex<Vec<String>> = std::sync::Mutex::new(Vec::new());

fn gtk_warning_count() -> usize {
    WARNINGS.load(std::sync::atomic::Ordering::SeqCst)
}
