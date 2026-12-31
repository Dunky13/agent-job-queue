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

    /// Holds the next request of this kind (`list` or `show`) until `release`: the number of the request it will be.
    fn hold(&self, kind: &str) -> u32 {
        let seen: u32 = std::fs::read_to_string(self.0.join(format!("count-{kind}")))
            .ok()
            .and_then(|n| n.trim().parse().ok())
            .unwrap_or(0);
        let mut taken = self.0.join(format!("held-{kind}"));
        let n = std::fs::read_to_string(&taken)
            .ok()
            .and_then(|n| n.trim().parse().ok())
            .unwrap_or(0)
            .max(seen)
            + 1;
        std::fs::write(&taken, n.to_string()).unwrap();
        taken = self.0.join(format!("gate-{kind}-{n}"));
        let made = std::process::Command::new("mkfifo")
            .arg(&taken)
            .status()
            .unwrap();
        assert!(made.success(), "mkfifo");
        n
    }

    /// Lets the held request go on. The write waits for the stand-in to open the pipe, so it is made off the main loop.
    fn release(&self, kind: &str, n: u32) {
        let gate = self.0.join(format!("gate-{kind}-{n}"));
        std::thread::spawn(move || std::fs::write(gate, "go"));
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
/// and a `fail` file (or `fail-list`, `fail-show`) makes it refuse in Go's words. Each request is logged. A request waits for a named pipe
/// `gate-KIND-N` when the test made one for the Nth request of that kind, and goes on when the test writes to it: a read can be
/// held until the test says, with no waiting by the clock. `status` answers the queue.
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
  n=$(( $(cat "$d/count-$2" 2>/dev/null || echo 0) + 1 )); echo $n > "$d/count-$2"
  if [ -p "$d/gate-$2-$n" ]; then cat "$d/gate-$2-$n" > /dev/null; fi
  for f in "$d/fail-$2" "$d/fail"; do
    if [ -f "$f" ]; then echo "{{\"error\":\"$(cat "$f")\"}}"; exit 1; fi
  done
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
    // Previous counts from the page on screen, not from the one that was asked: Go answers page 50 to a request for 100 (the
    // list shrank), and the next Previous goes to 0, not to the page already shown.
    scratch.put("catalog", &page_of(120, 50));
    page.controls().previous.emit_clicked();
    settled(&shell, "back, to a page that moved");
    assert_eq!(scratch.asked()[0], list(100, "", ""));
    scratch.put("catalog", &page_of(120, 0));
    page.controls().previous.emit_clicked();
    settled(&shell, "back from the page that moved");
    let asked = scratch.asked();
    assert_eq!(asked[0], list(0, "", ""), "{asked:?}");

    // Search applies on Return, trimmed, over every page; the filters keep it.
    let controls = page.controls();
    let reads = page.reads();
    controls.search.set_text("  race tests ");
    controls.search.emit_by_name::<()>("search-changed", &[]);
    pump();
    assert_eq!(page.reads(), reads, "typing asks for nothing until Return");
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
    // The sentence is in the pane, beside Close and Reload Group, not behind it; the list's notice is left alone.
    assert_eq!(
        page.group_error_shown().as_deref(),
        Some("Could not load this workload. That group is gone.")
    );
    assert!(page.error_shown().is_none());
    assert!(controls.close.is_mapped() && controls.reload.is_mapped());
    // Reload Group asks again, and a group that answers replaces the sentence.
    std::fs::remove_file(scratch.0.join("fail")).unwrap();
    let again = page.selected().unwrap();
    let mut back = json_of("learning-detail.json");
    back["profile"]["id"] = json!(again);
    back["profile"]["label"] = json!("Back again");
    scratch.put(&format!("detail-{again}"), &back);
    scratch.asked();
    controls.reload.emit_clicked();
    settled(&shell, "reload group");
    assert_eq!(scratch.asked(), [format!("profiles show {again} --json")]);
    assert!(page.group_error_shown().is_none());
    assert_eq!(page.detail().unwrap().profile.label, "Back again");
    shell.window.destroy();
    overlapping_reads(app);
    first_read_fails(app);
}

/// The narrow layout: a group overlays the list, Escape and Close give the list back with focus on the row that opened it.
fn narrow_layout(app: &adw::Application) {
    let scratch = Scratch::new("learning-narrow");
    scratch.put("catalog", &json_of("learning-catalog.json"));
    scratch.put("detail", &json_of("learning-detail.json"));
    scratch.put("queue", &json_of("queue.json"));
    let shell = window(app, Source::Live(stand_in(&scratch)));
    // A group the page opened by itself beside the list gives the list back when the window turns narrow.
    wide(&shell);
    shell.show(Page::Learning);
    settled(&shell, "the list, wide");
    assert!(shell.learning().selected().is_some() && shell.learning().content_can_focus());
    narrow(&shell);
    settled(&shell, "the list, narrow");
    let page = shell.learning();
    assert!(page.selected().is_none() && !page.widget.shows_sidebar());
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
    // The list under the pane takes no focus, on libadwaita 1.5 and 1.6 as on 1.7 (the Queue's inspector does the same).
    assert!(!page.content_can_focus(), "the covered list is inert");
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
    // A click on the dimmed list makes libadwaita hide the pane itself; the page follows, as for Close.
    page.widget.set_show_sidebar(false);
    pump();
    assert!(page.selected().is_none(), "the group closed with its pane");
    assert!(page.content_can_focus());
    assert!(!row.has_css_class("aq-selected"));
    wait_for_focus(&shell, &row);
    assert!(!shell.escape(), "the next Escape is not swallowed");
    controls.list.emit_by_name::<()>("row-activated", &[&row]);
    settled(&shell, "open after a click on the list");
    wait_for_focus(&shell, controls.close);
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

/// A window wide enough for the group beside the list, over a stand-in, with the first read answered.
fn page_over(app: &adw::Application, name: &str) -> (Scratch, Rc<Shell>) {
    let scratch = Scratch::new(name);
    scratch.put("catalog", &json_of("learning-catalog.json"));
    scratch.put("detail", &json_of("learning-detail.json"));
    scratch.put("queue", &json_of("queue.json"));
    let shell = window(app, Source::Live(stand_in(&scratch)));
    wide(&shell);
    shell.show(Page::Learning);
    settled(&shell, "the first read");
    scratch.asked();
    (scratch, shell)
}

/// Draws frames until `done`, within a bound that fails loudly.
fn until(shell: &Rc<Shell>, what: &str, done: impl Fn() -> bool) {
    for _ in 0..600 {
        if done() {
            return;
        }
        frames(&shell.window, 1);
    }
    panic!("{what} never happened");
}

/// Draws frames until focus is on `widget` or inside it (a search entry keeps focus in the text field it holds), within a bound.
fn wait_for_focus_in(shell: &Rc<Shell>, widget: &impl IsA<gtk::Widget>) {
    for _ in 0..120 {
        let focus = gtk::prelude::GtkWindowExt::focus(&shell.window);
        if focus.is_some_and(|f| f == *widget.as_ref() || f.is_ancestor(widget)) {
            return;
        }
        frames(&shell.window, 1);
    }
    panic!(
        "focus never reached the widget\n{}",
        shell.focus_diagnostics()
    );
}

fn list_line(offset: i64, query: &str, extra: &str) -> String {
    format!("profiles list --offset {offset} --limit 50 --query {query}{extra} --json")
}

/// Reads that overlap, held by the stand-in until the test says: a request is built from what was last asked and an answer that is
/// not for the newest request is dropped, so the person's last choice is what the list ends up answering.
fn overlapping_reads(app: &adw::Application) {
    let (scratch, shell) = page_over(app, "learning-overlap");
    let page = shell.learning();
    let c = page.controls();

    // A filter and then back to "any" before the first answer: the list answers "any", not the filter.
    let told = page.announced().len();
    let held = scratch.hold("list");
    c.tool.set_selected(1);
    c.tool.set_selected(0);
    scratch.release("list", held);
    settled(&shell, "a filter taken back");
    assert_eq!(
        scratch.asked(),
        [list_line(0, "", " --tool go"), list_line(0, "", "")]
    );
    assert_eq!(c.tool.selected(), 0, "the menu shows what the list answers");
    assert_eq!(
        page.announced().len(),
        told + 1,
        "the answer for the older request was not shown"
    );

    // A filter and then a search before the first answer: the search keeps the filter.
    let held = scratch.hold("list");
    c.tool.set_selected(1);
    c.search.set_text("race");
    c.search.emit_by_name::<()>("activate", &[]);
    assert_eq!(c.tool.selected(), 1, "the menu shows what was asked");
    scratch.release("list", held);
    settled(&shell, "a filter and a search");
    assert_eq!(
        scratch.asked(),
        [
            list_line(0, "", " --tool go"),
            list_line(0, "race", " --tool go")
        ]
    );
    assert_eq!((c.tool.selected(), c.search.text().as_str()), (1, "race"));

    // A search and then a filter: the filter keeps the search that was submitted but not yet answered.
    let held = scratch.hold("list");
    c.search.set_text("build");
    c.search.emit_by_name::<()>("activate", &[]);
    c.significant.set_active(true);
    scratch.release("list", held);
    settled(&shell, "a search and a filter");
    assert_eq!(
        scratch.asked(),
        [
            list_line(0, "build", " --tool go"),
            list_line(0, "build", " --tool go --significant")
        ]
    );

    // Next pressed twice before the first answer asks once.
    scratch.put("catalog", &page_of(120, 0));
    page.reload();
    settled(&shell, "a longer list");
    scratch.asked();
    let held = scratch.hold("list");
    c.next.emit_clicked();
    c.next.emit_clicked();
    scratch.put("catalog", &page_of(120, 50));
    scratch.release("list", held);
    settled(&shell, "next twice");
    // A new page opens its first group beside the list, as the first page does.
    assert_eq!(
        scratch.asked(),
        [
            list_line(50, "build", " --tool go --significant"),
            format!(
                "profiles show {} --json",
                page.catalog().unwrap().profiles[0].id
            )
        ]
    );
    // Back on the first page the focused Previous turns itself off, and focus goes to Next.
    c.previous.grab_focus();
    wait_for_focus(&shell, c.previous);
    scratch.put("catalog", &page_of(120, 0));
    c.previous.emit_clicked();
    settled(&shell, "previous");
    wait_for_focus(&shell, c.next);
    scratch.asked();

    // Two groups chosen one after the other: one read runs at a time, and the first answer is never shown.
    let rows = page.row_widgets();
    for (n, (id, _)) in rows.iter().enumerate().take(3).skip(1) {
        let mut group = json_of("learning-detail.json");
        group["profile"]["id"] = json!(id);
        group["profile"]["label"] = json!(format!("Group {n}"));
        scratch.put(&format!("detail-{id}"), &group);
    }
    let held = scratch.hold("show");
    c.list.emit_by_name::<()>("row-activated", &[&rows[1].1]);
    c.list.emit_by_name::<()>("row-activated", &[&rows[2].1]);
    assert_eq!(page.selected().as_deref(), Some(rows[2].0.as_str()));
    scratch.release("show", held);
    settled(&shell, "two groups");
    assert_eq!(
        scratch.asked(),
        [
            format!("profiles show {} --json", rows[1].0),
            format!("profiles show {} --json", rows[2].0)
        ]
    );
    assert_eq!(page.detail().unwrap().profile.label, "Group 2");
    assert!(
        !page.announced().iter().any(|t| t.starts_with("Group 1")),
        "{:?}",
        page.announced()
    );

    // Reload Group keeps the group and focus on screen while it reads.
    c.close.grab_focus();
    wait_for_focus(&shell, c.close);
    let held = scratch.hold("show");
    c.reload.emit_clicked();
    assert!(
        c.recent.is_mapped() && c.close.has_focus(),
        "the group stays while it is read again"
    );
    scratch.release("show", held);
    settled(&shell, "reload group");
    assert!(c.close.has_focus());
    // A group chosen while another is open takes focus too, whatever had it.
    c.search.grab_focus();
    wait_for_focus_in(&shell, c.search);
    shell.open_learning(&rows[1].0);
    settled(&shell, "a group opened over another");
    wait_for_focus(&shell, c.close);
    // The row that opened a group is not where focus goes once a link has replaced it.
    c.close.emit_clicked();
    wait_for_focus_in(&shell, c.search);
    shell.window.destroy();
}

/// A first read that fails while a group read succeeds: each says its own, and the page does not say "Nothing learned yet".
fn first_read_fails(app: &adw::Application) {
    let scratch = Scratch::new("learning-first-fails");
    scratch.put("catalog", &json_of("learning-catalog.json"));
    scratch.put("detail", &json_of("learning-detail.json"));
    scratch.put("queue", &json_of("queue.json"));
    std::fs::write(scratch.0.join("fail-list"), "Learning is locked <b>&</b>.").unwrap();
    let shell = window(app, Source::Live(stand_in(&scratch)));
    wide(&shell);
    let id = json_of("learning-catalog.json")["profiles"][0]["id"]
        .as_str()
        .unwrap()
        .to_string();
    // The group's answer is held until the list's failure is on screen: the group's success must not wipe it.
    let held = scratch.hold("show");
    shell.open_learning(&id);
    let page = shell.learning();
    until(&shell, "the list's failure", || {
        !page.failures_announced().is_empty()
    });
    scratch.release("show", held);
    settled(&shell, "a link before the list");
    let c = page.controls();
    assert!(page.detail().is_some(), "the group was read");
    assert!(page.group_error_shown().is_none());
    let said = texts(c.empty);
    assert!(
        c.empty.is_visible() && !has(&said, copy::NOTHING[0]),
        "{said:?}"
    );
    assert!(has(&said, "Could not load learned workloads."), "{said:?}");
    // Go's words are text, not markup.
    assert!(has(&said, "Learning is locked <b>&</b>."), "{said:?}");
    assert!(page.error_shown().is_none(), "the status page says it once");
    assert_eq!(
        page.failures_announced(),
        ["Could not load learned workloads. Learning is locked <b>&</b>."]
    );
    // The page shown again reads again while there is no list, as the Mac's does.
    std::fs::remove_file(scratch.0.join("fail-list")).unwrap();
    let reads = page.reads();
    shell.show(Page::Queue);
    shell.show(Page::Learning);
    settled(&shell, "the page shown again");
    assert_eq!(page.reads(), reads + 1);
    assert_eq!(page.row_widgets().len(), 7);
    assert!(!c.empty.is_visible());
    // The window's own banners say Go's words as text too: a `<` or `&` in a failure is shown, not parsed.
    shell.render_error("The queue said <b>no</b> & stopped.");
    pump();
    let said = texts(&shell.window);
    assert!(
        has(
            &said,
            "Queue unavailable. The queue said <b>no</b> & stopped."
        ),
        "{said:?}"
    );
    shell.window.destroy();
    long_names_fit_and_search_is_normalised(app);
}

/// Names that are as long as Go allows do not widen a narrow window, and a search is sent as Go will answer it.
fn long_names_fit_and_search_is_normalised(app: &adw::Application) {
    let scratch = Scratch::new("learning-long");
    let mut catalog = json_of("learning-catalog.json");
    let (project, feature) = ("p".repeat(80), "f".repeat(45));
    catalog["profiles"][0]["project"] = json!(project);
    catalog["profiles"][0]["significantFeatures"] = json!([feature]);
    catalog["projects"] = json!([project]);
    scratch.put("catalog", &catalog);
    let mut paged = json_of("learning-detail.json");
    paged["memberPage"] = json!({"limit": 1, "offset": 0, "query": "", "total": 2});
    paged["members"].as_array_mut().unwrap().truncate(1);
    paged["profile"]["project"] = json!(project);
    scratch.put("detail", &paged);
    scratch.put("queue", &json_of("queue.json"));
    let shell = window(app, Source::Live(stand_in(&scratch)));
    narrow(&shell);
    shell.show(Page::Learning);
    settled(&shell, "long names");
    let page = shell.learning();
    let c = page.controls();
    assert!(
        shell.layout_overflows().is_none(),
        "{:?}",
        shell.layout_overflows()
    );
    let (_, row) = page.row_widgets()[0].clone();
    allocated(&shell, &row);
    assert!(
        row.width() <= c.list.width(),
        "a row is wider than the list: {} > {}",
        row.width(),
        c.list.width()
    );
    c.project.set_selected(1);
    settled(&shell, "the long project chosen");
    allocated(&shell, c.project);
    assert!(
        c.project.width() < 360,
        "the menu took {} px",
        c.project.width()
    );
    assert!(shell.layout_overflows().is_none());
    shell.window.destroy();

    // A search typed in decomposed form is sent composed, as Go answers it, and the answer is accepted.
    let (scratch, shell) = page_over(app, "learning-nfc");
    let mut paged = json_of("learning-detail.json");
    paged["memberPage"] = json!({"limit": 1, "offset": 0, "query": "", "total": 2});
    paged["members"].as_array_mut().unwrap().truncate(1);
    scratch.put("detail", &paged);
    let page = shell.learning();
    let id = page.catalog().unwrap().profiles[0].id.clone();
    page.row_widgets();
    shell.open_learning(&id);
    settled(&shell, "a group with workloads");
    paged["memberPage"]["query"] = json!("é");
    scratch.put("detail", &paged);
    scratch.asked();
    page.controls().member_search.set_text("e\u{301}");
    page.controls()
        .member_search
        .emit_by_name::<()>("activate", &[]);
    settled(&shell, "a decomposed search");
    assert_eq!(
        scratch.asked(),
        [format!(
            "profiles show {id} --members-query é --members-offset 0 --json"
        )]
    );
    assert!(!has(
        &texts(page.controls().sidebar),
        copy::MEMBERS_WRONG_PAGE
    ));
    shell.window.destroy();
}
