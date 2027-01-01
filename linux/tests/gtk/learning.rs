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

    /// What Go answers to a change of this kind, and the group the change must be for: a change for any other group is refused
    /// as Go refuses an unknown one, so a wrong target fails the test that made it.
    fn answer(&self, kind: &str, target: &str, value: &Value) {
        std::fs::write(self.0.join(format!("target-{kind}")), target).unwrap();
        self.put(&format!("answer-{kind}"), value);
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
/// and a `fail` file (or `fail-list`, `fail-show`) makes it refuse in Go's words. A change answers `answer-KIND` when it is for the group in
/// `target-KIND` (see `Scratch::answer`) and carries the revision in `revision`, and is refused otherwise as Go refuses it. Each request is logged. A request waits for a named pipe
/// `gate-KIND-N` when the test made one for the Nth request of that kind, and goes on when the test writes to it: a read can be
/// held until the test says, with no waiting by the clock. `status` answers the queue.
fn stand_in(scratch: &Scratch) -> agent_queue::client::Client {
    std::fs::write(scratch.0.join("log"), "").unwrap();
    std::fs::write(scratch.0.join("revision"), "3").unwrap();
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
"profiles combine"|"profiles split"|"profiles edit"|"profiles significance"|"profiles reset")
  input=$(cat)
  echo "$*" >> "$d/log"
  echo "$input" > "$d/stdin-$2"
  n=$(( $(cat "$d/count-$2" 2>/dev/null || echo 0) + 1 )); echo $n > "$d/count-$2"
  if [ -p "$d/gate-$2-$n" ]; then cat "$d/gate-$2-$n" > /dev/null; fi
  if [ "$3" != "$(cat "$d/target-$2" 2>/dev/null)" ]; then
    echo '{{"error":"No learned group with that id"}}'; exit 1
  fi
  want=$(cat "$d/revision")
  if echo "$input" | grep -Eq "\"revision\":$want([^0-9]|$)"; then
    echo $((want + 1)) > "$d/revision"; cat "$d/answer-$2"
  else
    echo '{{"error":"Learning changed since you opened it; refresh before saving"}}'; exit 125
  fi ;;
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

/// The window at this width, with the group's pane over the list below 1100.
fn at(shell: &Rc<Shell>, width: i32) {
    let decoration = shell.window.default_size().0 - shell.window.width();
    shell.window.set_default_size(width, 700);
    settle(shell, width, width < 1100, decoration);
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
    changes(app);
    outcome_of_a_merge(app);
    working_in_a_group(app);
    page_steps_during_changes(app);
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
    // A refusal shows where the person is looking: in the group that covers the list, announced once, not behind it.
    let changes = page.change_controls();
    changes.name.set_text("");
    changes.save.emit_clicked();
    let sentence = page.detail().unwrap().rules.label_invalid;
    assert_eq!(
        page.group_change_error_shown().as_deref(),
        Some(sentence.as_str())
    );
    assert!(page.error_shown().is_none() && page.group_error_shown().is_none());
    // Told once, from the group that is on screen, and not a second time from the list behind it.
    assert_eq!(page.failures_announced(), [sentence.as_str()]);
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

/// A group as Go answers a change: the group after it, at the next revision, with the sentence to show.
fn after(id: &str, label: &str, revision: i64, message: &str) -> Value {
    let mut group = json_of("learning-detail.json");
    group["profile"]["id"] = json!(id);
    group["profile"]["label"] = json!(label);
    group["revision"] = json!(revision);
    group["message"] = json!(message);
    group
}

/// Ctrl and a primary press near the start of `widget`, sent by `xdotool` to the display the test runs on: GTK has no
/// call that makes an event, and the gesture is what is under test.
fn ctrl_click(shell: &Shell, widget: &gtk::Widget) {
    let point = widget
        .compute_point(
            &shell.window,
            &gtk::graphene::Point::new(16.0, widget.height() as f32 / 2.0),
        )
        .expect("the row is in the window");
    let (left, top) = shell.window.surface_transform();
    let title = format!("^{}$", shell.window.title().expect("a title"));
    let xdotool = |arguments: &[&str]| {
        let status = std::process::Command::new("xdotool")
            .args(arguments)
            .status()
            .expect("xdotool is installed");
        assert!(status.success(), "xdotool {arguments:?}: {status}");
    };
    let x = (f64::from(point.x()) + left).round().to_string();
    let y = (f64::from(point.y()) + top).round().to_string();
    xdotool(&[
        "search",
        "--sync",
        "--onlyvisible",
        "--limit",
        "1",
        "--name",
        &title,
        "mousemove",
        "--window",
        "%1",
        &x,
        &y,
    ]);
    // On its own: after a search, xdotool sends keys to the found window, which a modifier does not survive.
    xdotool(&["keydown", "ctrl", "click", "1", "keyup", "ctrl"]);
}

/// Closes the question and then answers it, in the order libadwaita does for a button: the dialog closes (focus goes back to the
/// button that asked, and `closed` is said), and only then the response. libadwaita 1.5 opens a dialog's sheet only on the second
/// frame after it is mapped and a close asked before that does nothing, so the close is asked again each frame until the dialog
/// says it closed, within a bound.
fn respond(dialog: &adw::AlertDialog, response: &str) {
    let window = dialog
        .root()
        .and_downcast::<adw::ApplicationWindow>()
        .expect("the question is in the window");
    let closed = Rc::new(std::cell::Cell::new(false));
    dialog.connect_closed({
        let closed = closed.clone();
        move |_| closed.set(true)
    });
    for _ in 0..240 {
        if closed.get() {
            dialog.emit_by_name_with_details::<()>(
                "response",
                gtk::glib::Quark::from_str(response),
                &[&response],
            );
            pump();
            return;
        }
        dialog.force_close();
        frames(&window, 1);
    }
    panic!(
        "the question never closed (mapped {}, visible {})",
        dialog.is_mapped(),
        dialog.is_visible()
    );
}

/// Merge, split, reset, corrections and pins: each asks first where the Mac asks, goes through the operation Go has with the revision
/// of the page it was made on, and a change made elsewhere is refused in Go's words, shown, and never overwritten.
fn changes(app: &adw::Application) {
    let scratch = Scratch::new("learning-changes");
    scratch.put("catalog", &json_of("learning-catalog.json"));
    scratch.put("detail", &json_of("learning-detail.json"));
    scratch.put("queue", &json_of("queue.json"));
    let shell = window(app, Source::Live(stand_in(&scratch)));
    wide(&shell);
    shell.show(Page::Learning);
    settled(&shell, "the list");
    let page = shell.learning();
    let c = page.change_controls();
    let profiles = page.catalog().unwrap().profiles;
    let (a, b) = (profiles[0].clone(), profiles[1].clone());
    scratch.asked();

    // The selection: an add button on each row, in the Mac's words, and a bar that says what a merge will take.
    assert!(!c.bar.is_visible());
    assert_eq!(c.hint.label(), copy::MERGE_HINT);
    let (add_a, add_b) = (
        page.toggle_of(&a.id).unwrap(),
        page.toggle_of(&b.id).unwrap(),
    );
    assert_eq!(add_a.tooltip_text().as_deref(), Some(copy::ADD_TO_MERGE));
    assert!(named(&add_a) && named(&add_b));
    add_a.emit_clicked();
    assert!(c.bar.is_visible() && c.bar_text.label() == "To merge: 1 group");
    assert_eq!(
        add_a.tooltip_text().as_deref(),
        Some(copy::REMOVE_FROM_MERGE),
        "the button says what it does next"
    );
    add_b.emit_clicked();
    assert_eq!(c.bar_text.label(), "To merge: 2 groups");
    // Ctrl+click drops and picks a group, as the Mac's Command-click does: a real press, through the X server.
    let row = add_b
        .ancestor(gtk::ListBoxRow::static_type())
        .expect("the row of the group");
    for want in ["To merge: 1 group", "To merge: 2 groups"] {
        ctrl_click(&shell, &row);
        while c.bar_text.label() != want {
            gtk::glib::MainContext::default().iteration(true);
        }
    }
    assert!(c.merge.is_sensitive() && c.merge.has_css_class("suggested-action"));
    assert!(scratch.asked().is_empty(), "choosing sends nothing");

    // Merge asks first: which group to keep, what happens and which items. Cancel changes nothing.
    c.merge.emit_clicked();
    let question = page.question().expect("merge asks first");
    assert_eq!(question.heading().as_deref(), Some("Merge 2 items?"));
    assert_eq!(question.default_response().as_deref(), Some("cancel"));
    let body = question.body();
    assert!(
        body.contains(&format!("moves into ‘{}’", a.label)),
        "{body}"
    );
    assert!(
        body.contains(&format!("Group: {} (kept)", a.label))
            && body.contains(&format!("Group: {}", b.label)),
        "{body}"
    );
    let chooser = question
        .extra_child()
        .and_then(|row| row.last_child())
        .and_downcast::<gtk::DropDown>()
        .expect("the group to keep is chosen");
    assert!(named(&chooser));
    chooser.set_selected(1);
    assert!(
        question
            .body()
            .contains(&format!("moves into ‘{}’", b.label))
    );
    respond(&question, "cancel");
    assert!(
        scratch.asked().is_empty() && c.bar.is_visible(),
        "a declined merge changes nothing"
    );

    // Accepted: the other group goes into the one kept, at the revision of the list, and the answer is the kept group.
    scratch.answer(
        "combine",
        &b.id,
        &after(&b.id, &b.label, 4, "Merged 1 group into ‘Go bench’."),
    );
    c.merge.emit_clicked();
    let question = page.question().unwrap();
    question
        .extra_child()
        .and_then(|row| row.last_child())
        .and_downcast::<gtk::DropDown>()
        .unwrap()
        .set_selected(1);
    respond(&question, "accept");
    settled(&shell, "a merge");
    let asked = scratch.asked();
    assert_eq!(
        asked.first(),
        Some(&format!("profiles combine {} --json", b.id)),
        "{asked:?}; error {:?}; group error {:?}",
        page.change_error_shown(),
        page.group_error_shown()
    );
    let sent: Value =
        serde_json::from_slice(&std::fs::read(scratch.0.join("stdin-combine")).unwrap()).unwrap();
    assert_eq!(
        sent,
        json!({"revision": 3, "profileIds": [a.id], "families": []})
    );
    assert!(
        asked.iter().any(|line| line.starts_with("profiles list")),
        "the list is read again after a change: {asked:?}"
    );
    assert!(!c.bar.is_visible(), "the selection is spent");
    assert_eq!(
        page.applied_shown().as_deref(),
        Some("Merged 1 group into ‘Go bench’.")
    );
    assert_eq!(page.selected().as_deref(), Some(b.id.as_str()));
    assert_eq!(page.detail().unwrap().revision, 4);

    // The menu says what the buttons say, and a merge can start from it.
    let rows = page.row_widgets();
    page.open_group_menu(&rows[2].1);
    assert_eq!(page.menu_labels(), [copy::SHOW_GROUP_ITEM, copy::ADD_ITEM]);
    page.choose_menu_item(copy::ADD_ITEM);
    pump();
    assert_eq!(c.bar_text.label(), "To merge: 1 group");
    page.open_group_menu(&rows[3].1);
    assert_eq!(
        page.menu_labels(),
        [copy::SHOW_GROUP_ITEM, copy::ADD_ITEM, copy::MERGE_INTO_ITEM]
    );
    page.choose_menu_item(copy::MERGE_INTO_ITEM);
    let question = page.question().expect("the menu asks the same question");
    assert!(
        question
            .body()
            .contains(&format!("moves into ‘{}’", rows_label(&page, &rows[3].0)))
    );
    respond(&question, "cancel");
    // A selection that changed under the question is refused in Go's words, and nothing is sent.
    c.merge.emit_clicked();
    let question = page.question().unwrap();
    page.toggle_of(&rows[3].0).unwrap().emit_clicked();
    scratch.asked();
    respond(&question, "accept");
    settled(&shell, "a stale question");
    assert!(scratch.asked().is_empty());
    assert_eq!(
        page.change_error_shown().as_deref(),
        Some(page.detail().unwrap().rules.selection_changed.as_str())
    );

    c.clear.emit_clicked();
    // Corrections that are unsaved hold a merge back, in Go's sentence.
    c.name.set_text("A name that was not saved");
    page.toggle_of(&rows[2].0).unwrap().emit_clicked();
    page.toggle_of(&rows[3].0).unwrap().emit_clicked();
    c.merge.emit_clicked();
    respond(&page.question().unwrap(), "accept");
    settled(&shell, "an unsaved draft");
    assert!(scratch.asked().is_empty());
    assert_eq!(
        page.change_error_shown().as_deref(),
        Some(page.detail().unwrap().rules.draft_unsaved.as_str())
    );
    assert_eq!(
        c.name.text(),
        "A name that was not saved",
        "the person's edits stay"
    );
    c.clear.emit_clicked();
    // Go answers for the group the merge kept, now.
    scratch.put("detail", &after(&b.id, "Edited tests", 4, ""));
    page.controls().reload.emit_clicked();
    settled(&shell, "reload group");
    scratch.asked();

    // Corrections: the fields start from the group, a blank minimum is an explicit null, and Go's sentence refuses what it would.
    let group = page.detail().unwrap();
    assert_eq!(
        (
            c.name.text().as_str(),
            c.memory.text().as_str(),
            c.cpu.text().as_str()
        ),
        ("Edited tests", "4", "3.5")
    );
    assert!(named(c.unit) && named(c.save));
    c.name.set_text("");
    c.save.emit_clicked();
    settled(&shell, "a refused name");
    assert!(scratch.asked().is_empty());
    assert_eq!(
        page.change_error_shown().as_deref(),
        Some(group.rules.label_invalid.as_str())
    );
    assert!(
        c.name.text().is_empty(),
        "nothing was reset under the person's hands"
    );
    c.name.set_text("Renamed tests");
    c.memory.set_text("");
    scratch.answer(
        "edit",
        &group.profile.id,
        &after(&group.profile.id, "Renamed tests", 5, "Group saved."),
    );
    scratch.put("revision", &json!(4));
    c.save.emit_clicked();
    settled(&shell, "a save");
    let sent: Value =
        serde_json::from_slice(&std::fs::read(scratch.0.join("stdin-edit")).unwrap()).unwrap();
    assert_eq!(
        sent,
        json!({"revision": 4, "label": "Renamed tests", "memoryFloorBytes": null, "cpuFloorCores": 3.5}),
    );
    assert_eq!(page.applied_shown().as_deref(), Some("Group saved."));
    scratch.asked();

    // A change made elsewhere: Go refuses it, the page shows Go's sentence after the Mac's, keeps the edits, retries nothing and
    // overwrites nothing.
    scratch.put("revision", &json!(9));
    c.name.set_text("Typed against an old page");
    c.reset.emit_clicked();
    let question = page.question().expect("a reset asks first");
    assert_eq!(question.heading().as_deref(), Some(copy::RESET_TITLE));
    assert_eq!(
        question.response_appearance("accept"),
        adw::ResponseAppearance::Destructive
    );
    assert_eq!(
        question.default_response().as_deref(),
        Some("cancel"),
        "destructive is never the default"
    );
    assert!(c.reset.has_css_class("destructive-action"));
    assert_eq!(question.body(), copy::RESET_BODY);
    respond(&question, "cancel");
    assert!(scratch.asked().is_empty());
    let current = page.detail().unwrap().profile.id;
    scratch.answer("reset", &current, &after(&current, "Never shown", 10, ""));
    c.reset.emit_clicked();
    respond(&page.question().unwrap(), "accept");
    settled(&shell, "a refused reset");
    let asked = scratch.asked();
    assert_eq!(
        asked
            .iter()
            .filter(|l| l.starts_with("profiles reset"))
            .count(),
        1,
        "no retry: {asked:?}"
    );
    assert_eq!(
        page.change_error_shown().as_deref(),
        Some(
            "Could not confirm the correction. Learning changed since you opened it; refresh before saving Reload to check whether it was applied before retrying. Your edits are preserved."
        )
    );
    assert_eq!(c.name.text(), "Typed against an old page");
    assert_eq!(
        page.detail().unwrap().revision,
        5,
        "what was on screen is still what was read"
    );
    assert_eq!(
        std::fs::read_to_string(scratch.0.join("revision"))
            .unwrap()
            .trim(),
        "9",
        "Go's data was not overwritten"
    );
    assert!(page.applied_shown().is_none());
    assert_eq!(
        page.failures_announced().last().map(String::as_str),
        page.change_error_shown().as_deref()
    );

    // A reset that Go takes.
    scratch.put("revision", &json!(5));
    scratch.answer(
        "reset",
        &group.profile.id,
        &after(
            &group.profile.id,
            "Renamed tests",
            6,
            "Measured runs reset.",
        ),
    );
    page.controls().reload.emit_clicked();
    scratch.put("detail", &after(&group.profile.id, "Renamed tests", 5, ""));
    settled(&shell, "reload before the reset");
    c.reset.emit_clicked();
    respond(&page.question().unwrap(), "accept");
    settled(&shell, "a reset");
    let sent: Value =
        serde_json::from_slice(&std::fs::read(scratch.0.join("stdin-reset")).unwrap()).unwrap();
    assert_eq!(sent, json!({"revision": 5, "confirm": true}));
    assert_eq!(
        page.applied_shown().as_deref(),
        Some("Measured runs reset.")
    );

    // Split: the workload asks first, goes to a group of its own, and the group it left is one step back.
    let family = page.detail().unwrap().members[0].family.clone();
    let new_id = "c".repeat(64);
    scratch.put("revision", &json!(6));
    scratch.answer(
        "split",
        &page.detail().unwrap().profile.id,
        &after(&new_id, "Go tests", 7, "Moved ‘Go tests’ to its own group."),
    );
    let split = page
        .named_control(&format!("member-split:{family}"))
        .expect("a split button per workload");
    assert_eq!(split.tooltip_text().as_deref(), Some(copy::SPLIT_OUT));
    // The group the workload goes to has the one workload: nothing to split there, so focus goes to the link back.
    let mut alone = after(&new_id, "Go tests", 7, "Moved ‘Go tests’ to its own group.");
    alone["profile"]["memberCount"] = json!(1);
    scratch.answer("split", &page.detail().unwrap().profile.id, &alone);
    let split = split.downcast::<gtk::Button>().unwrap();
    split.grab_focus();
    wait_for_focus(&shell, &split);
    split.emit_clicked();
    let question = page.question().unwrap();
    assert_eq!(question.heading().as_deref(), Some(copy::SPLIT_TITLE));
    assert_eq!(question.body(), copy::SPLIT_BODY.replace("{}", "Go tests"));
    respond(&question, "accept");
    settled(&shell, "a split");
    let sent: Value =
        serde_json::from_slice(&std::fs::read(scratch.0.join("stdin-split")).unwrap()).unwrap();
    assert_eq!(sent, json!({"revision": 6, "family": family}));
    assert_eq!(page.selected().as_deref(), Some(new_id.as_str()));
    assert!(c.back.is_visible() && c.back.label().as_deref() == Some("Back to Renamed tests"));
    assert!(named(c.back));
    assert!(
        page.named_control(&format!("member-split:{family}"))
            .is_none()
    );
    wait_for_focus(&shell, c.back);
    scratch.asked();
    scratch.put(
        &format!("detail-{}", group.profile.id),
        &after(&group.profile.id, "Renamed tests", 7, ""),
    );
    c.back.emit_clicked();
    settled(&shell, "back to the group");
    assert_eq!(page.selected().as_deref(), Some(group.profile.id.as_str()));
    assert!(!c.back.is_visible());
    assert_eq!(
        scratch.asked(),
        [format!("profiles show {} --json", group.profile.id)]
    );
    shell.window.destroy();
    pins(app);
    pending_changes(app);
}

fn rows_label(page: &agent_queue::learning_page::LearningPage, id: &str) -> String {
    page.catalog()
        .unwrap()
        .profiles
        .iter()
        .find(|p| p.id == id)
        .unwrap()
        .label
        .clone()
}

/// A parameter's buttons: pin it, ignore it or let the runs decide again, each through the operation Go has. Their state follows what
/// the page is doing, not the order in which the group and the list answer: the same checks run with either held back.
fn pins(app: &adw::Application) {
    for held in ["list", "show"] {
        pins_with(app, held);
    }
}

fn pins_with(app: &adw::Application, held_kind: &str) {
    let scratch = Scratch::new("learning-pins");
    let found = json_of("learning-significance.json");
    let id = found["profile"]["id"].as_str().unwrap().to_string();
    scratch.put("catalog", &json_of("learning-catalog.json"));
    scratch.put("detail", &found);
    scratch.put("queue", &json_of("queue.json"));
    let shell = window(app, Source::Live(stand_in(&scratch)));
    std::fs::write(scratch.0.join("revision"), "4").unwrap();
    wide(&shell);
    let page = shell.learning();
    let button = |name: &str| {
        page.named_control(name)
            .map(|w| w.downcast::<gtk::Button>().unwrap())
    };
    // One answer is held while the other arrives: the buttons are off while a read is on its way, and on when it ends.
    let held = scratch.hold(held_kind);
    shell.open_learning(&id);
    if held_kind == "list" {
        // A list that is being read does not turn off what acts on the group (it never replaces the group).
        until(&shell, "the group", || page.detail().is_some());
        let pin = button("pin:scope:all:0").expect("Pin is drawn");
        assert!(pin.is_sensitive(), "a list is being read");
    } else {
        until(&shell, "the list", || page.catalog().is_some());
        assert!(page.detail().is_none());
    }
    scratch.release(held_kind, held);
    settled(&shell, "a group with parameters");
    for name in ["pin:scope:all:0", "pin:scope:all:1", "pin:flag:-race:0"] {
        assert!(
            button(name).expect(name).is_sensitive(),
            "{name} is on once nothing is being read"
        );
    }
    scratch.asked();
    let mut after_pin = found.clone();
    after_pin["revision"] = json!(5);
    after_pin["message"] = json!("Parameter pinned.");
    scratch.answer("significance", &id, &after_pin);
    // A parameter with no pin offers Pin and Ignore; one that is pinned offers Unpin; each says which parameter it is for.
    let pin = button("pin:scope:all:0").expect("Pin");
    let ignore = button("pin:scope:all:1").expect("Ignore");
    let unpin = button("pin:flag:-race:0").expect("Unpin");
    assert_eq!(pin.label().as_deref(), Some(copy::PIN));
    assert_eq!(ignore.label().as_deref(), Some(copy::IGNORE));
    assert_eq!(unpin.label().as_deref(), Some(copy::UNPIN));
    assert_eq!(pin.tooltip_text().as_deref(), Some(copy::PIN_HELP));
    assert_eq!(ignore.tooltip_text().as_deref(), Some(copy::IGNORE_HELP));
    assert_eq!(unpin.tooltip_text().as_deref(), Some(copy::UNPIN_HELP));
    assert!(named(&pin) && named(&ignore) && named(&unpin));
    pin.grab_focus();
    super::wait_for_focus(&shell, &pin);
    pin.emit_clicked();
    settled(&shell, "a pin");
    let sent: Value =
        serde_json::from_slice(&std::fs::read(scratch.0.join("stdin-significance")).unwrap())
            .unwrap();
    assert_eq!(
        sent,
        json!({"revision": 4, "feature": "scope:all", "pin": "significant"})
    );
    assert_eq!(page.applied_shown().as_deref(), Some("Parameter pinned."));
    // Focus stays with the parameter's first button through the redraw.
    let again = page.named_control("pin:scope:all:0").unwrap();
    super::wait_for_focus(&shell, &again);
    let mut then = after_pin.clone();
    then["revision"] = json!(6);
    // Go answers that the parameter is ignored now: it has one button, the first, and focus goes to it from the second.
    then["significance"][1]["pinned"] = json!("ignored");
    scratch.answer("significance", &id, &then);
    press_with_focus(&shell, &page, "pin:scope:all:1");
    settled(&shell, "an ignore");
    super::wait_for_focus(
        &shell,
        &page
            .named_control("pin:scope:all:0")
            .expect("Stop ignoring"),
    );
    assert!(page.named_control("pin:scope:all:1").is_none());
    let sent: Value =
        serde_json::from_slice(&std::fs::read(scratch.0.join("stdin-significance")).unwrap())
            .unwrap();
    assert_eq!(
        (sent["pin"].as_str(), sent["revision"].as_i64()),
        (Some("ignored"), Some(5))
    );
    then["revision"] = json!(7);
    scratch.answer("significance", &id, &then);
    ignore_clicked(&page, "pin:flag:-race:0");
    settled(&shell, "an unpin");
    let sent: Value =
        serde_json::from_slice(&std::fs::read(scratch.0.join("stdin-significance")).unwrap())
            .unwrap();
    assert_eq!(
        sent,
        json!({"revision": 6, "feature": "flag:-race", "pin": null})
    );
    // Two results in a row are both told to a screen reader.
    assert_eq!(
        page.successes_announced().len(),
        3,
        "{:?}",
        page.successes_announced()
    );
    shell.window.destroy();
}

/// Takes keyboard focus on the control, then presses it.
fn press_with_focus(
    shell: &Rc<Shell>,
    page: &agent_queue::learning_page::LearningPage,
    name: &str,
) {
    let button = page
        .named_control(name)
        .unwrap_or_else(|| panic!("no {name}"))
        .downcast::<gtk::Button>()
        .unwrap();
    button.grab_focus();
    wait_for_focus(shell, &button);
    button.emit_clicked();
}

/// Picks two groups of the list and merges them into the second, as the person does: the add buttons, Merge, the question.
fn merge_two(page: &agent_queue::learning_page::LearningPage, first: &str, second: &str) {
    let c = page.change_controls();
    // A refused merge keeps the selection, so asking again picks nothing again.
    if !c.bar.is_visible() {
        page.toggle_of(first).unwrap().emit_clicked();
        page.toggle_of(second).unwrap().emit_clicked();
    }
    assert!(
        c.merge.is_sensitive(),
        "Merge is on with two groups picked: bar {:?}, error {:?}",
        c.bar_text.label(),
        page.change_error_shown()
    );
    c.merge.emit_clicked();
    let question = page.question().expect("a merge asks first");
    question
        .extra_child()
        .and_then(|row| row.last_child())
        .and_downcast::<gtk::DropDown>()
        .unwrap()
        .set_selected(1);
    respond(&question, "accept");
}

/// A merge is asked from the list, with no group open, so what it says belongs where the person is looking: beside the list, or in
/// the pane of the group that was kept when that pane covers the list. At 500 px, at 960 px (the width the window opens at: the
/// pane covers the list) and at 1400 px (the pane is beside it), a refusal stays until the person acts, whatever is read after it, and a result is shown, told once,
/// and does not leave the next Escape with nothing to close.
fn outcome_of_a_merge(app: &adw::Application) {
    // The narrow width, the width the window opens at, and a wide one with the pane beside the list.
    for width in [500, 960, 1400] {
        let narrow_window = width < 1100;
        let (scratch, shell) = page_over(app, "learning-outcome");
        let page = shell.learning();
        if narrow_window {
            at(&shell, width);
        } else {
            assert!(shell.escape(), "the first group opens beside the list");
        }
        assert!(page.selected().is_none() && !page.widget.shows_sidebar());
        let ids: Vec<String> = page
            .row_widgets()
            .iter()
            .map(|(id, _)| id.clone())
            .collect();
        let (a, b) = (ids[0].clone(), ids[1].clone());
        scratch.asked();
        let said = |text: &str| copy::CONFIRM_FAILED.replace("{}", text);

        // Go refuses the merge (the list changed since): its sentence is beside the list, with no group opened for it.
        scratch.put("revision", &json!(9));
        scratch.answer("combine", &b, &after(&b, "Never shown", 10, "Not applied."));
        merge_two(&page, &a, &b);
        settled(&shell, "a refused merge");
        let refused = said("Learning changed since you opened it; refresh before saving");
        assert_eq!(page.change_error_shown().as_deref(), Some(refused.as_str()));
        assert!(
            !page.outcome_in_pane() && page.selected().is_none() && !page.widget.shows_sidebar()
        );
        assert_eq!(
            page.failures_announced(),
            std::slice::from_ref(&refused),
            "told once"
        );
        // Reads do not take it away, and the next Escape has nothing to close.
        page.reload();
        settled(&shell, "Refresh after a refusal");
        if narrow_window {
            // (Beside the list a new page opens its first group, which is the person's own doing.)
            page.controls().next.emit_clicked();
            settled(&shell, "a page step after a refusal");
        }
        assert_eq!(page.change_error_shown().as_deref(), Some(refused.as_str()));
        assert!(page.selected().is_none() && !shell.escape());
        assert_eq!(
            page.failures_announced().len(),
            1,
            "a read does not tell it again"
        );
        // The person acts: opening a group reads it, and the sentence is theirs to have read.
        let rows = page.row_widgets();
        page.controls()
            .list
            .emit_by_name::<()>("row-activated", &[&rows[0].1]);
        settled(&shell, "a group opened");
        assert!(page.change_error_shown().is_none());
        assert!(shell.escape());
        wait_for_focus_in(&shell, &rows[0].1);

        // The merge is applied: the group that was kept opens, its result is on screen and told once.
        scratch.put("revision", &json!(3));
        scratch.answer(
            "combine",
            &b,
            &after(
                &b,
                &rows_label(&page, &b),
                4,
                "Merged 1 group into ‘Go bench’.",
            ),
        );
        merge_two(&page, &a, &b);
        settled(&shell, "a merge");
        assert_eq!(page.selected().as_deref(), Some(b.as_str()));
        assert!(
            page.widget.shows_sidebar(),
            "the group that was kept is shown"
        );
        until(&shell, "the result shown", || {
            page.applied_shown().is_some()
        });
        assert_eq!(
            page.applied_shown().as_deref(),
            Some("Merged 1 group into ‘Go bench’.")
        );
        assert_eq!(
            page.outcome_in_pane(),
            narrow_window,
            "the result is in the pane when it covers the list, beside the list when not"
        );
        assert_eq!(
            page.successes_announced(),
            ["Merged 1 group into ‘Go bench’."]
        );
        if narrow_window {
            wait_for_focus_in(&shell, page.controls().close);
        }
        // Escape closes what the merge opened, and the one after has nothing left to close.
        assert!(shell.escape());
        assert!(page.selected().is_none() && !shell.escape());
        shell.window.destroy();
    }
}

/// What a change said belongs to its group, and a page step does not hide a change or tell a false sentence: another group that
/// opens takes the old group's sentence with it, and a page that arrives while a change runs opens nothing.
fn page_steps_during_changes(app: &adw::Application) {
    // Beside the list: a refused save, then Next, which opens another group, and the sentence about the first goes.
    let (scratch, shell) = page_over(app, "learning-step");
    let page = shell.learning();
    let c = page.change_controls();
    let first = page.detail().unwrap().profile.id.clone();
    let mut other_first = json_of("learning-catalog.json");
    other_first["profiles"].as_array_mut().unwrap().reverse();
    let other = other_first["profiles"][0]["id"]
        .as_str()
        .unwrap()
        .to_string();
    assert_ne!(other, first);
    scratch.put("catalog", &other_first);
    scratch.put(
        &format!("detail-{other}"),
        &after(&other, "Other group", 3, ""),
    );
    scratch.put("revision", &json!(9));
    scratch.answer("edit", &first, &after(&first, "Never shown", 10, ""));
    c.name.set_text("Typed");
    c.save.emit_clicked();
    settled(&shell, "a refused save");
    assert!(page.change_error_shown().is_some());
    page.controls().next.emit_clicked();
    settled(&shell, "Next after a refusal");
    assert_eq!(page.selected().as_deref(), Some(other.as_str()));
    assert!(
        page.change_error_shown().is_none(),
        "a sentence about the first group's edits does not stay with another group"
    );
    assert_eq!(c.name.text(), "Other group");
    // The same after a save that was applied.
    scratch.put("revision", &json!(3));
    scratch.answer("edit", &other, &after(&other, "Renamed", 4, "Group saved."));
    c.name.set_text("Renamed");
    c.save.emit_clicked();
    settled(&shell, "an applied save");
    assert_eq!(page.applied_shown().as_deref(), Some("Group saved."));
    scratch.put("catalog", &json_of("learning-catalog.json"));
    page.controls().next.emit_clicked();
    settled(&shell, "Next after a save");
    assert_eq!(page.selected().as_deref(), Some(first.as_str()));
    assert!(page.applied_shown().is_none());
    // A new search or filter opens the first match when no group is open, as on the Mac.
    assert!(page.close());
    page.controls().significant.set_active(true);
    settled(&shell, "a filter with no group open");
    assert_eq!(page.selected().as_deref(), Some(first.as_str()));
    shell.window.destroy();

    // Next is on its way when a save is made, and the page arrives while the save runs: nothing opens, nothing is told.
    let (scratch, shell) = page_over(app, "learning-step-save");
    let page = shell.learning();
    let c = page.change_controls();
    let held_list = scratch.hold("list");
    page.controls().next.emit_clicked();
    scratch.answer("edit", &first, &after(&first, "Renamed", 4, "Group saved."));
    let held_edit = scratch.hold("edit");
    c.name.set_text("Renamed");
    c.save.emit_clicked();
    scratch.put("catalog", &page_of(120, 50));
    scratch.release("list", held_list);
    until(&shell, "the page to arrive", || {
        page.catalog().is_some_and(|c| c.offset == 50)
    });
    scratch.release("edit", held_edit);
    settled(&shell, "a save with a page arriving");
    assert_eq!(page.selected().as_deref(), Some(first.as_str()));
    assert_eq!(page.applied_shown().as_deref(), Some("Group saved."));
    assert!(
        !page
            .failures_announced()
            .iter()
            .any(|t| t == copy::OPEN_WHEN_DONE),
        "{:?}",
        page.failures_announced()
    );
    // A person who left the page while a change ran does not have focus taken into it when the answer comes.
    scratch.answer("edit", &first, &after(&first, "Again", 5, "Group saved."));
    let held_edit = scratch.hold("edit");
    c.name.set_text("Again");
    c.save.grab_focus();
    wait_for_focus(&shell, c.save);
    c.save.emit_clicked();
    shell.show(Page::Queue);
    scratch.release("edit", held_edit);
    settled(&shell, "a save while on another page");
    let focus = gtk::prelude::GtkWindowExt::focus(&shell.window);
    assert!(
        focus.is_none_or(|f| !f.is_ancestor(&page.widget)),
        "focus is not taken into a page that is not shown"
    );
    shell.window.destroy();

    // The same beside nothing: a narrow window, no group open, a merge while Next is on its way. Its result is shown.
    let (scratch, shell) = page_over(app, "learning-step-merge");
    at(&shell, 960);
    let page = shell.learning();
    let ids: Vec<String> = page
        .row_widgets()
        .iter()
        .map(|(id, _)| id.clone())
        .collect();
    let (a, b) = (ids[0].clone(), ids[1].clone());
    assert!(page.selected().is_none());
    let held_list = scratch.hold("list");
    page.controls().next.emit_clicked();
    scratch.answer(
        "combine",
        &b,
        &after(
            &b,
            &rows_label(&page, &b),
            4,
            "Merged 1 group into ‘Go bench’.",
        ),
    );
    let held_merge = scratch.hold("combine");
    merge_two(&page, &a, &b);
    scratch.put("catalog", &page_of(120, 50));
    scratch.release("list", held_list);
    until(&shell, "the page to arrive", || {
        page.catalog().is_some_and(|c| c.offset == 50)
    });
    scratch.release("combine", held_merge);
    settled(&shell, "a merge with a page arriving");
    assert_eq!(page.selected().as_deref(), Some(b.as_str()));
    until(&shell, "the result shown", || {
        page.applied_shown().is_some()
    });
    assert_eq!(
        page.applied_shown().as_deref(),
        Some("Merged 1 group into ‘Go bench’.")
    );
    shell.window.destroy();
}

/// Working in a group: a narrower window does not close it over typed corrections or a change on its way, a group's add buttons
/// are made once however often it is drawn again, and the focus of a parameter or a workload that leaves is kept. (Each window
/// narrows once: libadwaita 1.5 logs a GTK critical on a second narrow, wide and narrow again, with no Learning change in play.)
fn working_in_a_group(app: &adw::Application) {
    // Typed and not saved: the window narrows and the group stays, with the text.
    let (_scratch, shell) = page_over(app, "learning-typed");
    let page = shell.learning();
    let c = page.change_controls();
    let id = page.detail().unwrap().profile.id.clone();
    c.name.set_text("Typed and not saved");
    narrow(&shell);
    assert_eq!(page.selected().as_deref(), Some(id.as_str()));
    assert!(page.widget.shows_sidebar());
    assert_eq!(c.name.text(), "Typed and not saved");
    shell.window.destroy();

    // A change on its way: the group it is about stays open, and its result is shown.
    let (scratch, shell) = page_over(app, "learning-mutating");
    let page = shell.learning();
    let c = page.change_controls();
    scratch.answer("edit", &id, &after(&id, "Renamed tests", 4, "Group saved."));
    let held = scratch.hold("edit");
    c.name.set_text("Renamed tests");
    c.save.emit_clicked();
    narrow(&shell);
    assert_eq!(page.selected().as_deref(), Some(id.as_str()));
    scratch.release("edit", held);
    settled(&shell, "a save while the window narrowed");
    assert_eq!(page.selected().as_deref(), Some(id.as_str()));
    until(&shell, "the result shown", || {
        page.applied_shown().is_some()
    });
    assert_eq!(page.applied_shown().as_deref(), Some("Group saved."));
    shell.window.destroy();

    // A group asked for while a change runs (a row, a job's link) is not opened, and the person is told so.
    let (scratch, shell) = page_over(app, "learning-after");
    let page = shell.learning();
    let c = page.change_controls();
    let other = page.row_widgets()[1].0.clone();
    scratch.put(
        &format!("detail-{other}"),
        &after(&other, "Other group", 3, ""),
    );
    scratch.answer("edit", &id, &after(&id, "Renamed tests", 4, "Group saved."));
    let held = scratch.hold("edit");
    c.name.set_text("Renamed tests");
    c.save.emit_clicked();
    shell.open_learning(&other);
    assert_eq!(
        page.selected().as_deref(),
        Some(id.as_str()),
        "the group the change is about stays until it is answered"
    );
    assert_eq!(
        page.change_error_shown().as_deref(),
        Some(copy::OPEN_WHEN_DONE)
    );
    scratch.release("edit", held);
    settled(&shell, "a link followed during a change");
    assert_eq!(page.selected().as_deref(), Some(id.as_str()));
    assert_eq!(page.applied_shown().as_deref(), Some("Group saved."));
    assert!(page.change_error_shown().is_none());
    shell.window.destroy();

    // Once the person has worked in a group it is theirs: a narrow window does not close it for them either.
    let (scratch, shell) = page_over(app, "learning-worked");
    let page = shell.learning();
    let c = page.change_controls();
    scratch.answer("edit", &id, &after(&id, "Renamed tests", 4, "Group saved."));
    c.name.set_text("Renamed tests");
    c.save.emit_clicked();
    settled(&shell, "a save");
    narrow(&shell);
    assert_eq!(page.selected().as_deref(), Some(id.as_str()));
    shell.window.destroy();

    let (scratch, shell) = page_over(app, "learning-working");
    let page = shell.learning();
    let c = page.change_controls();
    // The add buttons: as many as the group has workloads, however often it is drawn again.
    let members = page.detail().unwrap().members.len();
    assert!(members > 0);
    assert_eq!(page.member_toggle_count(), members);
    for round in 0..6 {
        page.controls().reload.emit_clicked();
        settled(&shell, "Reload Group");
        assert_eq!(page.member_toggle_count(), members, "draw {round}");
    }
    scratch.answer("edit", &id, &after(&id, "Again", 4, "Group saved."));
    c.name.set_text("Again");
    c.save.emit_clicked();
    settled(&shell, "a second save");
    assert_eq!(page.member_toggle_count(), members, "after a change");

    // A list read that was on its way when a change was applied does not use up what the change said: the read after it, which
    // fails, says the correction was saved. An add button works while the list is being read.
    let held = scratch.hold("list");
    page.reload();
    let first = page.row_widgets()[0].0.clone();
    page.toggle_of(&first).unwrap().emit_clicked();
    assert!(c.bar.is_visible(), "a list being read does not stop a pick");
    c.clear.emit_clicked();
    scratch.answer("edit", &id, &after(&id, "While reading", 5, "Group saved."));
    c.name.set_text("While reading");
    c.save.emit_clicked();
    std::fs::write(scratch.0.join("fail-list"), "Learning is locked.").unwrap();
    scratch.release("list", held);
    settled(&shell, "a save while the list was read");
    assert_eq!(
        page.error_shown().as_deref(),
        Some("The correction was saved, but the list could not refresh. Learning is locked.")
    );
    std::fs::remove_file(scratch.0.join("fail-list")).unwrap();
    page.reload();
    settled(&shell, "the list again");

    // A minimum that would read as a thousand if it were typed (1152 MiB is "1.125" GiB) is shown so that the page can read it
    // back; the unit switch converts the number Go sent, and a save sends that number whatever was edited beside it.
    let mut found = json_of("learning-detail.json");
    found["profile"]["id"] = json!(id);
    found["profile"]["memoryFloorBytes"] = json!(1152 * 1_048_576_i64);
    found["profile"]["cpuFloorCores"] = json!(2.125);
    scratch.put("detail", &found);
    scratch.put("revision", &json!(3));
    page.controls().reload.emit_clicked();
    settled(&shell, "a group with minimums");
    assert_eq!(
        (c.memory.text().as_str(), c.cpu.text().as_str()),
        ("1.1250", "2.1250")
    );
    c.unit.set_selected(1);
    assert_eq!(c.memory.text(), "1152");
    c.unit.set_selected(0);
    assert_eq!(c.memory.text(), "1.1250");
    assert!(
        !page.has_unsaved_corrections(),
        "what the page shows is not an edit"
    );
    c.name.set_text("Renamed again");
    assert!(page.has_unsaved_corrections());
    scratch.answer("edit", &id, &after(&id, "Renamed again", 4, "Group saved."));
    c.save.emit_clicked();
    settled(&shell, "a save with minimums");
    let sent: Value =
        serde_json::from_slice(&std::fs::read(scratch.0.join("stdin-edit")).unwrap()).unwrap();
    assert_eq!(
        sent,
        json!({"revision": 3, "label": "Renamed again", "memoryFloorBytes": 1152 * 1_048_576_i64, "cpuFloorCores": 2.125})
    );
    shell.window.destroy();
}

fn ignore_clicked(page: &agent_queue::learning_page::LearningPage, name: &str) {
    page.named_control(name)
        .unwrap_or_else(|| panic!("no {name}"))
        .downcast::<gtk::Button>()
        .unwrap()
        .emit_clicked();
}

/// A change that is on its way, held by the stand-in, and what the person does meanwhile and after: what would replace the page is
/// not available, a refusal stays until the person acts, edits survive every read, a number is never guessed, and a question that was
/// confirmed always sends or says why not.
fn pending_changes(app: &adw::Application) {
    let (scratch, shell) = page_over(app, "learning-pending");
    let page = shell.learning();
    let (c, ctl) = (page.change_controls(), page.controls());
    let group = page.detail().expect("the first group is open");
    let id = group.profile.id.clone();
    assert!(named(c.save));
    let refused = "Could not confirm the correction. Learning changed since you opened it; refresh before saving Reload to check whether it was applied before retrying. Your edits are preserved.";

    // Unsaved edits survive Refresh, which reads the list only; Reload Group is what discards them, and says so.
    c.name.set_text("Typed and not saved");
    page.reload();
    settled(&shell, "refresh");
    assert_eq!(c.name.text(), "Typed and not saved");
    assert!(
        scratch
            .asked()
            .iter()
            .all(|line| line.starts_with("profiles list")),
        "Refresh reads the list only"
    );
    assert_eq!(
        ctl.reload.tooltip_text().as_deref(),
        Some(copy::RELOAD_HELP)
    );

    // A save that Go will refuse is held; everything that would replace the page waits for it.
    scratch.put("revision", &json!(9));
    scratch.answer("edit", &id, &after(&id, "Never shown", 10, "Not applied."));
    let held = scratch.hold("edit");
    c.save.grab_focus();
    wait_for_focus(&shell, c.save);
    c.save.emit_clicked();
    for control in [
        ctl.search.upcast_ref::<gtk::Widget>(),
        ctl.significant.upcast_ref(),
        ctl.project.upcast_ref(),
        ctl.tool.upcast_ref(),
        ctl.confidence.upcast_ref(),
        ctl.next.upcast_ref(),
        ctl.previous.upcast_ref(),
        ctl.reload.upcast_ref(),
    ] {
        assert!(
            !control.is_sensitive(),
            "a control that reads is on while a change runs"
        );
    }
    page.reload();
    ctl.list
        .emit_by_name::<()>("row-activated", &[&page.row_widgets()[2].1]);
    ctl.reload.emit_clicked();
    assert!(
        shell.escape(),
        "Escape is taken, and Close does nothing while a change runs"
    );
    assert_eq!(
        page.selected().as_deref(),
        Some(id.as_str()),
        "the group a change is about stays"
    );
    scratch.release("edit", held);
    settled(&shell, "a refused change");
    let asked = scratch.asked();
    assert_eq!(
        asked
            .iter()
            .map(|l| l.split(' ').take(2).collect::<Vec<_>>().join(" "))
            .collect::<Vec<_>>(),
        ["profiles edit", "profiles list"],
        "nothing read over the change; the list is read once after it: {asked:?}"
    );
    assert_eq!(page.change_error_shown().as_deref(), Some(refused));
    wait_for_focus(&shell, c.save);
    assert_eq!(c.name.text(), "Typed and not saved", "the edits stay");
    // The refusal stays through reads, until the person acts.
    page.reload();
    settled(&shell, "a read after the refusal");
    assert_eq!(page.change_error_shown().as_deref(), Some(refused));
    ctl.reload.emit_clicked();
    settled(&shell, "Reload Group");
    assert!(
        page.change_error_shown().is_none(),
        "the person read the group again"
    );
    assert_eq!(
        c.name.text(),
        group.profile.label,
        "Reload Group discards the edits"
    );

    // A list that cannot be read after a change that was not applied says so as a read, not as "the correction was saved".
    scratch.put("revision", &json!(9));
    let held = scratch.hold("edit");
    c.name.set_text("Another try");
    c.save.emit_clicked();
    std::fs::write(scratch.0.join("fail-list"), "Learning is locked.").unwrap();
    scratch.release("edit", held);
    settled(&shell, "a refused change and a failed list");
    assert_eq!(page.change_error_shown().as_deref(), Some(refused));
    assert_eq!(
        page.error_shown().as_deref(),
        Some("Could not load learned workloads. Learning is locked.")
    );
    // After one that was applied it says what the Mac says.
    std::fs::remove_file(scratch.0.join("fail-list")).unwrap();
    scratch.put("revision", &json!(3));
    scratch.answer("edit", &id, &after(&id, "Another try", 4, "Group saved."));
    c.save.emit_clicked();
    std::fs::write(scratch.0.join("fail-list"), "Learning is locked.").unwrap();
    settled(&shell, "an applied change and a failed list");
    assert_eq!(page.applied_shown().as_deref(), Some("Group saved."));
    assert_eq!(
        page.error_shown().as_deref(),
        Some("The correction was saved, but the list could not refresh. Learning is locked.")
    );
    assert!(
        page.change_error_shown().is_none(),
        "an applied change clears what an earlier one was refused with"
    );
    std::fs::remove_file(scratch.0.join("fail-list")).unwrap();
    page.reload();
    settled(&shell, "the list again");

    // A number that could be a thousand or a fraction is not guessed, and the unit switch leaves it as it is.
    scratch.asked();
    c.memory.set_text("1,024");
    c.save.emit_clicked();
    settled(&shell, "an ambiguous number");
    assert!(scratch.asked().is_empty(), "nothing is sent");
    let said = page.change_error_shown().expect("the refusal says why");
    assert!(
        said.starts_with("‘1,024’ could mean a thousand or a fraction.") && said.contains("1.0240"),
        "{said}"
    );
    assert_eq!(c.memory.text(), "1,024");
    c.unit.set_selected(1);
    assert_eq!(
        c.memory.text(),
        "1,024",
        "a number that is not understood is not rewritten"
    );
    c.memory.set_text("1,5");
    c.unit.set_selected(0);
    assert_eq!(c.memory.text(), "0.00146484375", "MiB to GiB, as a number");
    c.unit.set_selected(1);
    assert_eq!(c.memory.text(), "1.5");

    // A question that was confirmed while the page was reading says why it did nothing.
    c.memory.set_text("4");
    c.unit.set_selected(0);
    page.controls().reload.emit_clicked();
    settled(&shell, "reload group for the question");
    let rows = page.row_widgets();
    page.toggle_of(&rows[1].0).unwrap().emit_clicked();
    page.toggle_of(&rows[2].0).unwrap().emit_clicked();
    c.merge.emit_clicked();
    let question = page.question().expect("merge asks first");
    assert_eq!(question.response_label("accept").as_str(), copy::MERGE);
    // The group is being read again when the question is confirmed.
    let held = scratch.hold("show");
    ctl.reload.emit_clicked();
    respond(&question, "accept");
    assert_eq!(page.change_error_shown().as_deref(), Some(copy::BUSY));
    scratch.release("show", held);
    settled(&shell, "the busy question");
    c.clear.emit_clicked();
    // The words on each question's confirm button are the Mac's, not an ellipsis that promises another question.
    c.reset.emit_clicked();
    assert_eq!(
        page.question().unwrap().response_label("accept").as_str(),
        copy::RESET
    );
    respond(&page.question().unwrap(), "cancel");
    let family = page.detail().unwrap().members[0].family.clone();
    page.named_control(&format!("member-split:{family}"))
        .unwrap()
        .downcast::<gtk::Button>()
        .unwrap()
        .emit_clicked();
    assert_eq!(
        page.question().unwrap().response_label("accept").as_str(),
        copy::SPLIT
    );
    respond(&page.question().unwrap(), "cancel");
    shell.window.destroy();
}
