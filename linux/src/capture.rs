//! Fixture screenshots (spec section 4, WP10 evidence): with `--fixture`, `--screenshot FILE` renders the window once the
//! recorded reading is on screen, saves it as a PNG and quits. `--select ID` opens that job's detail first. The software
//! renderer (`GSK_RENDERER=cairo`) makes the capture the same on every machine. Nothing else uses this.

use crate::ui::Shell;
use adw::prelude::*;
use gtk::glib;
use std::cell::Cell;
use std::rc::Rc;

/// Frames to let GTK settle after the reading, the detail and its output are in place.
const SETTLE: u32 = 6;

/// Saves the window as `path` when the shell has rendered its reading (and, with `select`, the job's detail and output),
/// then calls `done` with the outcome.
pub fn when_ready(
    shell: Rc<Shell>,
    path: String,
    select: Option<i64>,
    done: impl Fn(Result<(), String>) + 'static,
) {
    let frames = Cell::new(0_u32);
    let opened = Cell::new(false);
    let window = shell.window.clone();
    window.add_tick_callback(move |window, _| {
        if shell.snapshot_ref().is_none() {
            return glib::ControlFlow::Continue;
        }
        if let (Some(id), false) = (select, opened.get()) {
            shell.open_detail(id);
            opened.set(true);
            frames.set(0);
            return glib::ControlFlow::Continue;
        }
        if shell.detail().is_loading() {
            return glib::ControlFlow::Continue;
        }
        frames.set(frames.get() + 1);
        if frames.get() < SETTLE {
            return glib::ControlFlow::Continue;
        }
        done(save(window, &path));
        glib::ControlFlow::Break
    });
}

fn save(window: &adw::ApplicationWindow, path: &str) -> Result<(), String> {
    let (width, height) = (window.width(), window.height());
    let paintable = gtk::WidgetPaintable::new(Some(window));
    let snapshot = gtk::Snapshot::new();
    paintable.snapshot(&snapshot, f64::from(width), f64::from(height));
    let node = snapshot.to_node().ok_or("the window drew nothing")?;
    let renderer = window
        .native()
        .and_then(|native| native.renderer())
        .ok_or("the window has no renderer")?;
    let texture = renderer.render_texture(&node, None);
    std::fs::write(path, texture.save_to_png_bytes())
        .map_err(|e| format!("cannot write {path}: {e}"))
}
