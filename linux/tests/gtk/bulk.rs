//! Moving several waiting jobs at once, as the Mac does (`QueueSection.swift`): a checkbox on waiting rows and a bar with
//! Move to top, Move to end and Clear. The controller is a stand-in that reads the status the test writes and logs each move.
//! The checkboxes and buttons are driven with `activate`, which is what Space and Enter do.

use super::{fixture, pump, settle_first_layout, step};
use adw::prelude::*;
use agent_queue::client::{Client, parse_status};
use agent_queue::pages::Page;
use agent_queue::ui::{Shell, Source};
use gtk::glib;
use serde_json::Value;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::rc::Rc;

const REFUSAL: &str = "Job 8 is no longer waiting; no job was moved";
const MOVED: &str = "2 jobs moved to the front of their lanes.";

/// The controller: `status` answers with the file `status`; `next` and `last` are logged, and refused in Go's words while
/// the file `refuse` is there.
fn stand_in(dir: &Path) -> Client {
    let script = format!(
        r#"#!/bin/sh
d='{dir}'
case "$1" in
status) cat "$d/status" ;;
next|last)
  echo "$*" >> "$d/log"
  if [ -e "$d/refuse" ]; then echo '{REFUSAL}' >&2; exit 125; fi
  if [ -e "$d/after" ]; then mv "$d/after" "$d/status"; fi
  printf '{{"message":"{MOVED}"}}\n' ;;
*) exit 9 ;;
esac
"#,
        dir = dir.display(),
    );
    let path = dir.join("agent-heavy");
    std::fs::write(&path, script).unwrap();
    std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o755)).unwrap();
    Client::new(path)
}

/// The fixture with its one waiting job (2) copied for each of `waiting`, in that order.
fn waiting(ids: &[i64]) -> Value {
    let mut value: Value = serde_json::from_slice(&fixture()).unwrap();
    let jobs = value["jobs"].as_array_mut().unwrap();
    let at = jobs
        .iter()
        .position(|job| job["list"] == "waiting")
        .unwrap();
    let model = jobs.remove(at);
    for (rank, id) in ids.iter().enumerate() {
        let mut job = model.clone();
        job["id"] = (*id).into();
        job["queuePosition"] = (rank + 1).into();
        jobs.insert(at + rank, job);
    }
    value
}

fn settle(shell: &Rc<Shell>) {
    while shell.is_refreshing() || shell.actions_locked() {
        glib::MainContext::default().iteration(true);
    }
    pump();
}

fn focus(shell: &Shell) -> Option<gtk::Widget> {
    gtk::prelude::GtkWindowExt::focus(&shell.window)
}

fn is_focused(shell: &Shell, widget: &impl IsA<gtk::Widget>) -> bool {
    focus(shell).as_ref() == Some(widget.upcast_ref())
}

pub fn several_waiting_jobs(app: &adw::Application) {
    let dir: PathBuf =
        std::env::temp_dir().join(format!("agent-queue-bulk-{}", std::process::id()));
    std::fs::create_dir_all(&dir).unwrap();
    let shell = Shell::new(app, Source::Live(stand_in(&dir)));
    shell.window.set_default_size(900, 700);
    shell.window.present();
    shell.pin_compact(Some(false));
    settle_first_layout(&shell);
    let show = |value: &Value| {
        std::fs::write(dir.join("status"), value.to_string()).unwrap();
        shell.refresh();
        settle(&shell);
    };
    let log = || std::fs::read_to_string(dir.join("log")).unwrap_or_default();
    let pick = |id: i64| shell.pick_box(id).expect("a row");
    let bar = shell.selection_bar();
    let [top, end] = &bar.moves;
    let count = || bar.count.label().to_string();

    step("bulk: checkboxes");
    // One waiting job has nowhere to move: no checkbox, no bar.
    show(&waiting(&[2]));
    shell.show(Page::Queue);
    pump();
    assert!(!pick(2).get_visible() && !bar.widget.is_revealed());

    // With more, each waiting row has one, named for a screen reader; no other row has.
    show(&waiting(&[2, 7, 8]));
    for id in [2, 7, 8] {
        let check = pick(id);
        assert!(check.get_visible() && !check.is_active(), "job {id}");
        assert!(gtk::test_accessible_has_property(
            &check,
            gtk::AccessibleProperty::Label
        ));
    }
    for job in &parse_status(&fixture()).unwrap().jobs {
        if job.id != 2 {
            assert!(!pick(job.id).get_visible(), "job {} does not wait", job.id);
        }
    }

    // The keyboard picks: the bar appears with the count, and focus stays on the checkbox.
    for id in [8, 2] {
        assert!(pick(id).grab_focus());
        assert!(pick(id).activate());
        assert!(is_focused(&shell, &pick(id)), "focus stays on job {id}");
    }
    pump();
    assert!(bar.widget.is_revealed());
    assert_eq!(count(), "2 selected");
    // Each pick is told to a screen reader, with the count.
    let heard_picks = shell.copy_announced();
    assert_eq!(
        heard_picks[heard_picks.len() - 2..],
        ["1 selected", "2 selected"]
    );
    assert_eq!(
        (
            bar.clear.label().as_deref(),
            top.label().as_deref(),
            end.label().as_deref()
        ),
        (Some("Clear"), Some("Move to top"), Some("Move to end"))
    );
    assert_eq!(
        top.tooltip_text().as_deref(),
        Some("Run the selected jobs next, in the order they have")
    );

    step("bulk: refresh");
    // The selection survives a refresh that reorders the queue.
    show(&waiting(&[8, 7, 2]));
    assert!(pick(8).is_active() && pick(2).is_active() && !pick(7).is_active());
    assert_eq!(count(), "2 selected");

    // A job that stopped waiting leaves it, and its focused checkbox hands focus to its row. Waiting again, it is not picked.
    let mut started = waiting(&[2, 7, 8]);
    let job = started["jobs"]
        .as_array_mut()
        .unwrap()
        .iter_mut()
        .find(|job| job["id"] == 8)
        .unwrap();
    job["list"] = "running".into();
    job["state"] = "running".into();
    job["actions"]["next"]["enabled"] = false.into();
    assert!(pick(8).grab_focus());
    show(&started);
    assert_eq!(count(), "1 selected");
    assert!(!pick(8).get_visible() && !pick(8).is_active());
    assert!(is_focused(&shell, &shell.row_widget(8).unwrap()));
    show(&waiting(&[2, 7, 8]));
    assert!(!pick(8).is_active());

    step("bulk: clear");
    // Clear empties the selection; the bar goes and focus returns to the first job it stood for.
    assert!(pick(8).activate());
    assert!(bar.clear.grab_focus());
    assert!(bar.clear.activate());
    // `activate` clicks a button a moment later, as a key press shows it pressed first.
    while bar.widget.is_revealed() {
        glib::MainContext::default().iteration(true);
    }
    assert!([2, 7, 8].iter().all(|id| !pick(*id).is_active()));
    assert!(is_focused(&shell, &pick(2)), "{:?}", focus(&shell));

    step("bulk: refused move");
    // A refused move keeps the selection and focus, and shows Go's words once. The IDs go in the queue's order.
    assert!(pick(8).activate() && pick(2).activate());
    std::fs::write(dir.join("refuse"), "").unwrap();
    let (toasts, announced) = (shell.toasts_shown().len(), shell.copy_announced().len());
    let click = |button: &gtk::Button| {
        let before = shell.actions_sent();
        assert!(button.grab_focus() && button.activate());
        while shell.actions_sent() == before {
            glib::MainContext::default().iteration(true);
        }
        settle(&shell);
    };
    click(end);
    assert_eq!(log(), "last 2 8 --json\n");
    assert_eq!(count(), "2 selected");
    assert!(is_focused(&shell, end));
    let told = shell.toasts_shown();
    assert_eq!(told.len(), toasts + 1, "{told:?}");
    assert!(told[toasts].contains(REFUSAL), "{told:?}");
    // The whole refusal is on the bar, where the person is looking.
    assert!(bar.refused.is_mapped() && bar.refused.label().contains(REFUSAL));
    let heard = usize::from(adw::minor_version() < 6);
    assert_eq!(shell.copy_announced().len(), announced + heard);

    step("bulk: accepted move");
    // An accepted move is one command for all, says so once, empties the selection and puts focus back on the first job.
    std::fs::remove_file(dir.join("refuse")).unwrap();
    click(top);
    assert_eq!(log(), "last 2 8 --json\nnext 2 8 --json\n");
    assert!(!bar.widget.is_revealed() && !bar.refused.get_visible());
    assert!(is_focused(&shell, &pick(2)), "{:?}", focus(&shell));
    let told = shell.toasts_shown();
    assert_eq!(told.len(), toasts + 2, "{told:?}");
    assert_eq!(told[toasts + 1], MOVED);
    assert_eq!(shell.copy_announced().len(), announced + 2 * heard);

    step("bulk: move to end past the screen");
    // More waiting jobs than the screen holds. Move to end: the keyboard goes with the moved jobs, which are then behind
    // the fold and far below, so the fold opens and the first of them is on screen.
    let many: Vec<i64> = (20..50).collect();
    show(&waiting(&many));
    assert!(pick(20).activate() && pick(21).activate());
    let moved: Vec<i64> = (22..50).chain([20, 21]).collect();
    std::fs::write(dir.join("after"), waiting(&moved).to_string()).unwrap();
    assert!(end.grab_focus());
    let before = shell.actions_sent();
    assert!(end.activate());
    while shell.actions_sent() == before {
        glib::MainContext::default().iteration(true);
    }
    settle(&shell);
    let scroll = shell.queue_scroll();
    let on_screen = |widget: &gtk::Widget| {
        widget.is_mapped()
            && widget.compute_bounds(scroll).is_some_and(|bounds| {
                bounds.y() >= 0.0 && bounds.y() + bounds.height() <= scroll.height() as f32
            })
    };
    let first = shell.row_widget(20).unwrap().upcast::<gtk::Widget>();
    while !on_screen(&first) {
        glib::MainContext::default().iteration(true);
    }
    assert!(is_focused(&shell, &pick(20)), "{:?}", focus(&shell));
    assert_eq!(shell.fold_label().as_deref(), Some("Show fewer"));
    show(&waiting(&[2, 7, 8]));

    step("bulk: offline");
    // A failed read turns the moves off, and focus on one goes to Clear, which only changes the window.
    assert!(pick(2).activate());
    assert!(end.grab_focus());
    shell.render_error("the queue did not answer");
    assert!(!top.is_sensitive() && !end.is_sensitive() && bar.clear.is_sensitive());
    assert!(is_focused(&shell, &bar.clear));
    show(&waiting(&[2, 7, 8]));
    assert!(top.is_sensitive() && end.is_sensitive());

    // Every picked job stops waiting while focus is in the bar: it goes to one of the jobs, not away.
    assert!(bar.clear.grab_focus());
    show(&waiting(&[7, 8]));
    assert!(!bar.widget.is_revealed());
    let now = focus(&shell).expect("focus is not lost");
    assert!(!now.is_ancestor(&bar.widget) && now.is_mapped(), "{now:?}");

    step("bulk: 360 px");
    // At 360 px, with the checkboxes and the bar, everything fits; the moves show icons under the same names. The size asked
    // for includes the window's 10 px frame.
    assert!(pick(7).activate());
    shell.pin_compact(None);
    shell.window.set_default_size(370, 600);
    shell.split.set_show_content(true);
    while shell.window.width() > 360 || top.icon_name().is_none() || !top.is_mapped() {
        glib::MainContext::default().iteration(true);
    }
    pump();
    assert_eq!(shell.window.width(), 360);
    assert_eq!(top.icon_name().as_deref(), Some("go-top-symbolic"));
    assert_eq!(end.icon_name().as_deref(), Some("go-bottom-symbolic"));
    assert!(gtk::test_accessible_has_property(
        top,
        gtk::AccessibleProperty::Label
    ));
    for button in [top, end] {
        assert!(
            !gtk::test_accessible_has_relation(button, gtk::AccessibleRelation::LabelledBy),
            "the label the button dropped still names it"
        );
    }
    assert_eq!(shell.layout_overflows(), None);
    for widget in [
        bar.count.upcast_ref::<gtk::Widget>(),
        bar.clear.upcast_ref(),
        top.upcast_ref(),
        end.upcast_ref(),
    ] {
        let bounds = widget.compute_bounds(&shell.window).expect("on screen");
        assert!(
            widget.is_mapped()
                && bounds.x() >= 0.0
                && bounds.x() + bounds.width() <= shell.window.width() as f32,
            "{widget:?} {bounds:?}"
        );
    }
    shell.window.destroy();
    std::fs::remove_dir_all(&dir).unwrap();
}
