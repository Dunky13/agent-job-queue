//! The Learning page (WP10): the groups Go has learned, searched and filtered, and a group's estimate, runs, parameters and workloads
//! in the window's inspector. The expectations are the Mac's words and flow (`native/Learning`) over Go's own answers
//! (`native/tests/fixtures/learning-*.json`): what the page sends is read from a stand-in controller's log, what it shows from its
//! widgets, and every wait is a condition with a bound that fails loudly.

use super::{find_button, frames, pump, settle, settle_first_layout, wait_for_focus};
use adw::prelude::*;
use agent_queue::learning::copy;
use agent_queue::pages::Page;
use agent_queue::ui::{Shell, Source};
use serde_json::{Value, json};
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

fn json_of(name: &str) -> Value {
    serde_json::from_slice(&read(name)).unwrap()
}

/// What a widget tree shows as text, in order, from the widgets that are visible.
fn shown(widget: &gtk::Widget, out: &mut Vec<String>) {
    if !widget.is_visible() {
        return;
    }
    if let Some(label) = widget.downcast_ref::<gtk::Label>()
        && !label.text().is_empty()
    {
        out.push(label.text().to_string());
    }
    if let Some(expander) = widget.downcast_ref::<gtk::Expander>()
        && let Some(label) = expander.label()
    {
        out.push(label.to_string());
    }
    let mut child = widget.first_child();
    while let Some(c) = child {
        shown(&c, out);
        child = c.next_sibling();
    }
}

fn texts(widget: &impl IsA<gtk::Widget>) -> Vec<String> {
    let mut out = Vec::new();
    shown(widget.upcast_ref(), &mut out);
    out
}

fn has(texts: &[String], want: &str) -> bool {
    texts.iter().any(|t| t == want)
}

fn named(widget: &impl IsA<gtk::Accessible>) -> bool {
    gtk::test_accessible_has_property(
        &widget.clone().upcast::<gtk::Accessible>(),
        gtk::AccessibleProperty::Label,
    )
}

/// A scratch directory for the stand-in controller, removed when the test ends.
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

    fn put(&self, name: &str, value: &Value) {
        std::fs::write(self.0.join(name), value.to_string()).unwrap();
    }

    fn lines(&self) -> Vec<String> {
        std::fs::read_to_string(self.0.join("log"))
            .unwrap_or_default()
            .lines()
            .map(String::from)
            .collect()
    }

    /// The commands asked since the last call.
    fn asked(&self) -> Vec<String> {
        let lines = self.lines();
        std::fs::write(self.0.join("log"), "").unwrap();
        lines
    }
}

impl Drop for Scratch {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.0);
    }
}

/// `agent-heavy` as far as Learning uses it: `profiles list` answers `catalog`, `profiles show ID` answers `detail-ID` or `detail`,
/// and a `fail` file makes either refuse in Go's words. Each request is logged; `status` answers the queue.
fn stand_in(scratch: &Scratch) -> agent_queue::client::Client {
    std::fs::write(scratch.0.join("log"), "").unwrap();
    let d = scratch.0.display();
    let path = scratch.0.join("agent-heavy");
    std::fs::write(
        &path,
        format!(
            r#"#!/bin/sh
d='{d}'
case "$1 $2" in
"profiles list"|"profiles show")
  echo "$*" >> "$d/log"
  if [ -f "$d/fail" ]; then echo "{{\"error\":\"$(cat "$d/fail")\"}}"; exit 1; fi
  if [ "$2" = list ]; then cat "$d/catalog"
  elif [ -f "$d/detail-$3" ]; then cat "$d/detail-$3"
  else cat "$d/detail"; fi ;;
"status --json") cat "$d/queue" ;;
*) exit 9 ;;
esac
"#
        ),
    )
    .unwrap();
    std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o755)).unwrap();
    agent_queue::client::Client::new(path)
}

/// A group of `ids` read as one page of a longer list.
fn page_of(total: i64, offset: i64) -> Value {
    let mut catalog = json_of("learning-catalog.json");
    catalog["total"] = json!(total);
    catalog["offset"] = json!(offset);
    catalog["limit"] = json!(50);
    catalog
}

fn window(app: &adw::Application, source: Source) -> Rc<Shell> {
    let shell = Shell::new(app, source);
    shell.window.present();
    settle_first_layout(&shell);
    shell
}

/// Waits, drawing frames, until the widget has been given a size: a layout follows the change that shows it by a frame.
fn allocated(shell: &Rc<Shell>, widget: &impl IsA<gtk::Widget>) {
    for _ in 0..240 {
        if widget.as_ref().width() > 0 {
            return;
        }
        frames(&shell.window, 1);
    }
    panic!("the widget was never given a size");
}

/// Waits, drawing frames, until the page has nothing on its way: a bound, and a failure that says what it was waiting for.
fn settled(shell: &Rc<Shell>, what: &str) {
    for _ in 0..1200 {
        if !shell.learning().in_flight() {
            pump();
            return;
        }
        frames(&shell.window, 1);
    }
    panic!("the Learning page was still reading after 1200 frames ({what})");
}

fn wide(shell: &Rc<Shell>) {
    let decoration = shell.window.default_size().0 - shell.window.width();
    shell.window.set_default_size(1400, 800);
    settle(shell, 1400, false, decoration);
}

fn narrow(shell: &Rc<Shell>) {
    let decoration = shell.window.default_size().0 - shell.window.width();
    shell.window.set_default_size(500, 700);
    settle(shell, 500, true, decoration);
}

pub fn learning(app: &adw::Application) {
    super::watch_allocation_warnings();
    let criticals = super::gtk_warning_count();
    recorded(app);
    live(app);
    narrow_layout(app);
    links(app);
    assert_eq!(
        super::gtk_warning_count(),
        criticals,
        "GTK logged a critical: {:?}",
        super::WARNED.lock().unwrap()
    );
}

/// What the page shows from the recorded answers of Go: the words, the order, the first group beside the list.
fn recorded(app: &adw::Application) {
    // A recording with no answers has nothing to read: the empty state, not an error.
    let bare = window(app, Source::Fixture(read("queue.json"), None, None));
    bare.show(Page::Learning);
    settled(&bare, "no recording");
    let controls = bare.learning();
    let controls = controls.controls();
    assert!(controls.empty.is_visible() && controls.empty.title() == copy::NOTHING[0]);
    bare.window.destroy();

    let shell = Shell::new(app, Source::Fixture(read("queue.json"), None, None));
    shell.set_learning_recording(
        read("learning-catalog.json"),
        read("learning-significance.json"),
    );
    shell.window.present();
    settle_first_layout(&shell);
    wide(&shell);
    shell.show(Page::Learning);
    settled(&shell, "the recorded list and group");
    let page = shell.learning();
    let catalog = page.catalog().expect("the list was read");
    let controls = page.controls();

    // The list: one row per group in Go's order, each named for a screen reader by what it says.
    let rows = page.row_widgets();
    assert_eq!(
        rows.iter().map(|(id, _)| id.clone()).collect::<Vec<_>>(),
        catalog
            .profiles
            .iter()
            .map(|p| p.id.clone())
            .collect::<Vec<_>>()
    );
    for ((_, row), profile) in rows.iter().zip(&catalog.profiles) {
        let all = texts(row);
        assert!(has(&all, &profile.label), "{all:?}");
        assert!(has(&all, &profile.confidence_text), "{all:?}");
        assert!(named(row), "a group row has an accessible name");
        assert_eq!(row.tooltip_text().as_deref(), Some(copy::SHOW_GROUP));
    }
    let first = &texts(&rows[0].1);
    assert!(
        has(
            first,
            "4 runs · 2 incomplete · peak 1 GiB · 1 CPU core · last run Sep 21, 2026"
        ),
        "{first:?}"
    );
    assert!(
        has(first, "big") && has(first, "Go") && has(first, "tests"),
        "{first:?}"
    );
    assert_eq!(controls.page_label.text(), "1–7 of 7");
    assert!(!controls.previous.is_sensitive() && !controls.next.is_sensitive());

    // Beside the list the window shows the first group, as the Mac does: the recording's group is the one opened from a link.
    assert!(!page.widget.is_collapsed() && page.widget.shows_sidebar());
    let group = texts(controls.sidebar);
    for want in [
        "project · go tests",
        "Low confidence",
        "Estimate on this computer",
        "Runs",
        "Parameters",
        "Workloads",
        copy::PARAMETERS_HELP,
        "Successful",
        "Incomplete or failed",
        "Peak memory",
        "Peak CPU",
        "Last run",
    ] {
        assert!(has(&group, want), "{want}: {group:?}");
    }
    assert!(!group.iter().any(|t| t.contains("Mac")), "{group:?}");
    // A parameter: the chip, its state in words and what it does, never by color alone.
    for want in [
        "flag:-race",
        "Pinned as significant",
        "Kept apart by your pin. Only one workload has it.",
        "scope:all",
        "Significant",
        "Runs with it use 8× more memory than runs without it (8 against 8 runs).",
        "Runs with it use 8× less memory than runs without it (8 against 8 runs).",
    ] {
        assert!(has(&group, want), "{want}: {group:?}");
    }
    assert!(
        has(
            &group,
            "Low confidence, from 16 successful runs on this computer in the last 30 days. A workload new to the group borrows this estimate."
        ),
        "{group:?}"
    );
    // The history: counted in the label, and recent runs closed until opened.
    assert!(
        controls
            .variants
            .label()
            .is_some_and(|l| l.starts_with("Variants ("))
    );
    assert!(
        controls
            .recent
            .label()
            .is_some_and(|l| l.starts_with("Recent runs ("))
    );
    assert!(!controls.recent.is_expanded());
    // The workloads are searchable when there are more than a page of them.
    assert!(
        controls.member_search.is_mapped(),
        "four workloads, one a page"
    );

    // Every control has a name and a role.
    for named_control in [
        controls.search.upcast_ref::<gtk::Accessible>(),
        controls.significant.upcast_ref(),
        controls.project.upcast_ref(),
        controls.tool.upcast_ref(),
        controls.confidence.upcast_ref(),
        controls.previous.upcast_ref(),
        controls.next.upcast_ref(),
        controls.close.upcast_ref(),
        controls.member_search.upcast_ref(),
        controls.member_previous.upcast_ref(),
        controls.member_next.upcast_ref(),
        controls.list.upcast_ref(),
    ] {
        assert!(named(named_control), "a control has no accessible name");
    }
    assert_eq!(
        controls.tool.tooltip_text().as_deref(),
        Some(copy::TOOL_FILTER)
    );
    assert_eq!(
        controls.significant.tooltip_text().as_deref(),
        Some(copy::SIGNIFICANT_HELP)
    );
    assert_eq!(
        controls.search.tooltip_text().as_deref(),
        Some(copy::SEARCH_HELP)
    );
    shell.window.destroy();
}

/// Asks through a stand-in controller: what the page sends, in which order, and what it does with the answers.
fn live(app: &adw::Application) {
    let scratch = Scratch::new("learning");
    scratch.put("catalog", &page_of(120, 0));
    scratch.put("detail", &json_of("learning-detail.json"));
    scratch.put("queue", &json_of("queue.json"));
    let shell = window(app, Source::Live(stand_in(&scratch)));
    wide(&shell);
    shell.show(Page::Learning);
    settled(&shell, "the first read");
    let page = shell.learning();
    let first = page.catalog().unwrap().profiles[0].id.clone();
    let asked = scratch.asked();
    let list = |offset: i64, query: &str, extra: &str| {
        format!("profiles list --offset {offset} --limit 50 --query {query}{extra} --json")
    };
    assert_eq!(asked[0], list(0, "", ""), "{asked:?}");
    assert_eq!(
        asked[1],
        format!("profiles show {first} --json"),
        "a wide window opens the first group"
    );
    assert_eq!(page.selected().as_deref(), Some(first.as_str()));
    assert!(
        !page.controls().member_search.is_mapped(),
        "all of a group's workloads fit one page"
    );
    assert_eq!(page.controls().page_label.text(), "1–7 of 120");
    assert!(page.controls().next.is_sensitive() && !page.controls().previous.is_sensitive());

    // Coming back to the page keeps its place and reads nothing again.
    shell.show(Page::Queue);
    shell.show(Page::Learning);
    settled(&shell, "returning");
    assert!(scratch.asked().is_empty(), "the page loads itself once");

    // Paging: Next asks for the page after, Previous for the one before; the last page's Next is off.
    scratch.put("catalog", &page_of(120, 50));
    page.controls().next.emit_clicked();
    settled(&shell, "next page");
    assert_eq!(scratch.asked()[0], list(50, "", ""));
    assert_eq!(page.controls().page_label.text(), "51–57 of 120");
    assert!(page.controls().previous.is_sensitive());
    scratch.put("catalog", &page_of(120, 0));
    page.controls().previous.emit_clicked();
    settled(&shell, "previous page");
    assert_eq!(scratch.asked()[0], list(0, "", ""));

    // A page past the end after a merge reads the last page once more.
    scratch.put("catalog", &page_of(120, 150));
    page.controls().next.emit_clicked();
    settled(&shell, "past the end");
    let asked = scratch.asked();
    assert_eq!(asked[0], list(50, "", ""), "{asked:?}");
    assert_eq!(asked[1], list(100, "", ""), "{asked:?}");
    scratch.put("catalog", &page_of(120, 0));
    page.controls().previous.emit_clicked();
    settled(&shell, "back to the first");
    scratch.asked();

    // Search applies on Return, trimmed, over every page; the filters keep it.
    let controls = page.controls();
    controls.search.set_text("  race tests ");
    pump();
    assert!(
        scratch.asked().is_empty(),
        "typing asks for nothing until Return"
    );
    controls.search.emit_by_name::<()>("activate", &[]);
    settled(&shell, "search");
    assert_eq!(scratch.asked()[0], list(0, "race tests", ""));
    controls.significant.set_active(true);
    settled(&shell, "significant");
    assert_eq!(scratch.asked()[0], list(0, "race tests", " --significant"));
    // The project menu offers Go's projects after "Any project"; the tool and confidence menus the Mac's.
    let model = controls
        .project
        .model()
        .and_downcast::<gtk::StringList>()
        .unwrap();
    let projects: Vec<String> = (0..model.n_items())
        .map(|i| model.string(i).unwrap().to_string())
        .collect();
    assert_eq!(projects, [copy::ANY_PROJECT, "big", "legacy", "small"]);
    controls.project.set_selected(1);
    settled(&shell, "project");
    assert_eq!(
        scratch.asked()[0],
        list(0, "race tests", " --project big --significant")
    );
    controls.tool.set_selected(1);
    settled(&shell, "tool");
    assert_eq!(
        scratch.asked()[0],
        list(0, "race tests", " --project big --tool go --significant")
    );
    controls.confidence.set_selected(3);
    settled(&shell, "confidence");
    assert_eq!(
        scratch.asked()[0],
        list(
            0,
            "race tests",
            " --project big --tool go --confidence low --significant"
        )
    );
    // Clearing the filters and the search lists everything again.
    controls.significant.set_active(false);
    settled(&shell, "clear significant");
    for drop in [controls.project, controls.tool, controls.confidence] {
        drop.set_selected(0);
        settled(&shell, "clear a menu");
    }
    controls.search.set_text("");
    controls.search.emit_by_name::<()>("activate", &[]);
    settled(&shell, "clear search");
    assert_eq!(scratch.asked().last().unwrap(), &list(0, "", ""));

    // A filter nothing matches says so, in the Mac's words, and announces it.
    let mut none = json_of("learning-empty-catalog.json");
    none["rules"] = json_of("learning-catalog.json")["rules"].clone();
    scratch.put("catalog", &none);
    controls.search.set_text("nothing like this");
    controls.search.emit_by_name::<()>("activate", &[]);
    settled(&shell, "no match");
    assert!(controls.empty.is_visible() && controls.empty.title() == copy::NO_MATCH[0]);
    assert_eq!(
        controls.empty.description().as_deref(),
        Some(copy::NO_MATCH[1])
    );
    assert!(!controls.list.is_visible());
    assert_eq!(
        page.announced().last().map(String::as_str),
        Some(copy::NO_MATCH[0])
    );
    assert_eq!(controls.page_label.text(), copy::NO_WORKLOADS);
    scratch.put("catalog", &page_of(7, 0));
    controls.search.set_text("");
    controls.search.emit_by_name::<()>("activate", &[]);
    settled(&shell, "list again");
    assert!(controls.list.is_visible() && !controls.empty.is_visible());
    assert_eq!(
        page.announced().last().map(String::as_str),
        Some("1–7 of 7")
    );

    // Go refuses a read in its own words, which the page shows and announces; a filter that was refused snaps back.
    scratch.asked();
    std::fs::write(scratch.0.join("fail"), "The learning data is locked.").unwrap();
    controls.tool.set_selected(2);
    settled(&shell, "a refused filter");
    assert_eq!(
        page.error_shown().as_deref(),
        Some("Could not load learned workloads. The learning data is locked.")
    );
    assert_eq!(
        controls.tool.selected(),
        0,
        "the menu shows what the list answers"
    );
    assert_eq!(page.failures_announced().len(), 1);
    assert!(
        page.catalog().is_some() && !page.row_widgets().is_empty(),
        "the last good list stays on screen"
    );
    std::fs::remove_file(scratch.0.join("fail")).unwrap();
    page.reload();
    settled(&shell, "reload after a failure");
    assert!(page.error_shown().is_none());

    // Focus stays on a row through a refresh.
    let rows = page.row_widgets();
    rows[2].1.grab_focus();
    wait_for_focus(&shell, &rows[2].1);
    page.reload();
    settled(&shell, "refresh");
    wait_for_focus(&shell, &rows[2].1);
    assert!(
        page.row_widgets()[2].1.has_focus(),
        "focus stays on the row through a refresh"
    );
    scratch.asked();

    // A group: its read, and the Mac's two refusals when the group changes under a search of its workloads.
    let mut paged = json_of("learning-detail.json");
    paged["memberPage"] = json!({"limit": 1, "offset": 0, "query": "", "total": 2});
    paged["members"].as_array_mut().unwrap().truncate(1);
    let id = paged["profile"]["id"].as_str().unwrap().to_string();
    scratch.put("detail", &paged);
    let rows = page.row_widgets();
    let target = rows[0].0.clone();
    assert_eq!(target, id);
    controls
        .list
        .emit_by_name::<()>("row-activated", &[&rows[0].1]);
    settled(&shell, "open a group");
    assert_eq!(scratch.asked(), [format!("profiles show {id} --json")]);
    assert!(
        controls.member_search.is_mapped(),
        "more workloads than a page"
    );
    assert!(!controls.member_previous.is_sensitive() && controls.member_next.is_sensitive());
    let mut second = json_of("learning-members.json");
    second["memberPage"]["query"] = json!("");
    scratch.put("detail", &second);
    controls.member_next.emit_clicked();
    settled(&shell, "next workloads");
    assert_eq!(
        scratch.asked(),
        [format!(
            "profiles show {id} --members-query  --members-offset 1 --json"
        )]
    );
    assert!(controls.member_previous.is_sensitive() && !controls.member_next.is_sensitive());
    // Another revision: Go says the group changed; the page says so and keeps what it had.
    let mut changed = second.clone();
    changed["revision"] = json!(9);
    scratch.put("detail", &changed);
    controls.member_previous.emit_clicked();
    settled(&shell, "a changed group");
    assert!(has(&texts(controls.sidebar), copy::MEMBERS_CHANGED));
    assert_eq!(page.detail().unwrap().revision, 3);
    // A page other than the one asked for is refused too.
    scratch.put("detail", &second);
    controls.member_previous.emit_clicked();
    settled(&shell, "a wrong page");
    assert!(has(&texts(controls.sidebar), copy::MEMBERS_WRONG_PAGE));
    // A search Go would refuse is not sent, and Go's sentence says why.
    scratch.asked();
    controls.member_search.set_text("tab\there");
    controls.member_search.emit_by_name::<()>("activate", &[]);
    settled(&shell, "an invalid search");
    assert!(scratch.asked().is_empty());
    assert!(has(
        &texts(controls.sidebar),
        &page.detail().unwrap().rules.search_invalid
    ));
    controls.member_search.set_text("");

    // A group Go cannot read: the Mac's words in the inspector and Go's in the notice.
    std::fs::write(scratch.0.join("fail"), "That group is gone.").unwrap();
    controls
        .list
        .emit_by_name::<()>("row-activated", &[&page.row_widgets()[1].1]);
    settled(&shell, "an unreadable group");
    let group = texts(controls.sidebar);
    assert!(
        has(&group, copy::UNAVAILABLE[0]) && has(&group, copy::UNAVAILABLE[1]),
        "{group:?}"
    );
    assert_eq!(
        page.error_shown().as_deref(),
        Some("Could not load this workload. That group is gone.")
    );
    shell.window.destroy();
}

/// The narrow layout: a group overlays the list, Escape and Close give the list back with focus on the row that opened it.
fn narrow_layout(app: &adw::Application) {
    let scratch = Scratch::new("learning-narrow");
    scratch.put("catalog", &json_of("learning-catalog.json"));
    scratch.put("detail", &json_of("learning-detail.json"));
    scratch.put("queue", &json_of("queue.json"));
    let shell = window(app, Source::Live(stand_in(&scratch)));
    narrow(&shell);
    shell.show(Page::Learning);
    settled(&shell, "the list");
    let page = shell.learning();
    assert!(page.widget.is_collapsed());
    assert!(
        !page.widget.shows_sidebar(),
        "a narrow window leaves the list alone until a group is chosen"
    );
    assert!(page.selected().is_none());
    assert!(
        !shell.escape(),
        "Escape with nothing open goes on to whatever else wants it"
    );
    let controls = page.controls();
    let (id, row) = page.row_widgets()[3].clone();
    let mut group = json_of("learning-detail.json");
    group["profile"]["id"] = json!(id);
    scratch.put(&format!("detail-{id}"), &group);
    row.grab_focus();
    wait_for_focus(&shell, &row);
    controls.list.emit_by_name::<()>("row-activated", &[&row]);
    settled(&shell, "open a group");
    assert!(page.widget.shows_sidebar() && page.selected().as_deref() == Some(id.as_str()));
    wait_for_focus(&shell, controls.close);
    assert!(row.has_css_class("aq-selected"));
    // The group fits the window, and the Close button is on screen.
    allocated(&shell, controls.close);
    assert!(
        shell.layout_overflows().is_none(),
        "{:?}",
        shell.layout_overflows()
    );
    let bounds = controls
        .close
        .compute_bounds(&shell.window)
        .expect("Close has bounds");
    let mut chain = Vec::new();
    let mut walk = Some(controls.close.clone().upcast::<gtk::Widget>());
    while let Some(widget) = walk {
        if widget.is::<adw::ApplicationWindow>() {
            break;
        }
        chain.push(format!(
            "{} {:?} {}x{}",
            widget.type_().name(),
            widget
                .compute_bounds(&shell.window)
                .map(|b| (b.x(), b.y(), b.width())),
            widget.width(),
            widget.height()
        ));
        walk = widget.parent();
    }
    assert!(
        bounds.x() >= 0.0 && bounds.x() + bounds.width() <= shell.window.width() as f32,
        "Close is outside the window:\n{}",
        chain.join("\n")
    );
    // Escape closes it and focus goes back to the row.
    assert!(shell.escape());
    assert!(!page.widget.shows_sidebar() && page.selected().is_none());
    wait_for_focus(&shell, &row);
    assert!(!row.has_css_class("aq-selected"));
    // The Close button does the same.
    controls.list.emit_by_name::<()>("row-activated", &[&row]);
    settled(&shell, "open again");
    wait_for_focus(&shell, controls.close);
    controls.close.emit_clicked();
    assert!(!page.widget.shows_sidebar());
    wait_for_focus(&shell, &row);
    // Widening the window shows the group beside the list without a click.
    controls.list.emit_by_name::<()>("row-activated", &[&row]);
    settled(&shell, "open before widening");
    wide(&shell);
    assert!(!page.widget.is_collapsed() && page.widget.shows_sidebar());
    shell.window.destroy();
}

/// A job's detail links to its learned workload and back: the Mac's "Learning" field and "Open learned workload".
fn links(app: &adw::Application) {
    let scratch = Scratch::new("learning-links");
    let id = "a".repeat(64);
    let mut group = json_of("learning-detail.json");
    group["profile"]["id"] = json!(id);
    group["profile"]["label"] = json!("Browser tests");
    scratch.put("catalog", &json_of("learning-catalog.json"));
    scratch.put("detail", &json_of("learning-detail.json"));
    scratch.put(&format!("detail-{id}"), &group);
    scratch.put("queue", &json_of("queue.json"));
    let shell = window(app, Source::Live(stand_in(&scratch)));
    wide(&shell);
    shell.refresh();
    for _ in 0..600 {
        if shell.snapshot_ref().is_some() {
            break;
        }
        frames(&shell.window, 1);
    }
    assert!(shell.snapshot_ref().is_some(), "the queue was never read");
    scratch.asked();

    // The job's detail names the learned workload as a link; following it opens the group on the Learning page.
    shell.open_detail(1);
    let link = find_button(shell.detail().widget.upcast_ref(), "Browser tests");
    link.emit_clicked();
    settled(&shell, "the link");
    assert_eq!(shell.current_page(), Page::Learning.title());
    let page = shell.learning();
    assert_eq!(page.selected().as_deref(), Some(id.as_str()));
    assert_eq!(page.detail().unwrap().profile.label, "Browser tests");
    assert!(
        scratch
            .asked()
            .iter()
            .any(|line| line == &format!("profiles show {id} --json"))
    );
    // The group a link opened stays open when the list read that began with the page ends.
    assert!(page.widget.shows_sidebar());
    assert!(has(&texts(page.controls().sidebar), "Browser tests"));

    // The row's context menu offers the same, for a job that has a learning.
    shell.show(Page::Queue);
    let mut other = json_of("learning-detail.json");
    other["profile"]["label"] = json!("Opened by the menu");
    other["profile"]["id"] = json!(id);
    scratch.put(&format!("detail-{id}"), &other);
    shell.menu_action("learning", 1);
    settled(&shell, "the menu");
    assert_eq!(shell.current_page(), Page::Learning.title());
    assert_eq!(page.detail().unwrap().profile.label, "Opened by the menu");
    // A job with no learning opens nothing.
    shell.show(Page::Queue);
    scratch.asked();
    shell.menu_action("learning", 2);
    pump();
    assert!(scratch.asked().is_empty() && shell.current_page() == Page::Queue.title());
    shell.window.destroy();
}
