//! Fixture screenshots (spec section 4, WP10 evidence): with `--fixture`, `--screenshot FILE` renders the window once the
//! recorded reading is on screen, saves it as a PNG and quits. `--select ID` opens that job's detail first, and `--size
//! WxH` asks for the window size (a narrow one overlays the inspector, a wide one sits it beside the page). The software
//! renderer (`GSK_RENDERER=cairo`) makes the capture the same on every machine, and animations are off, so no capture is
//! taken while the inspector is still sliding in. Nothing else uses this.

use crate::ui::Shell;
use adw::prelude::*;
use gtk::glib;
use std::cell::Cell;
use std::rc::Rc;

/// Frames to let GTK repaint after everything is in place.
const SETTLE: u32 = 3;

/// Saves the window as `path` when the shell has rendered its reading and, with `select`, the job's detail and output are
/// shown in full, and with `size` the window has that size; then calls `done` with the outcome.
pub fn when_ready(
    shell: Rc<Shell>,
    path: String,
    select: Option<i64>,
    size: Option<(i32, i32)>,
    done: impl Fn(Result<(), String>) + 'static,
) {
    let frames = Cell::new(0_u32);
    let opened = Cell::new(false);
    let attempts = Cell::new(0_u32);
    let window = shell.window.clone();
    window.add_tick_callback(move |window, _| {
        // The System, Scheduling and General pages read the advice, the headroom, the login item, the agents and phone access too: a capture of them waits
        // for the readings.
        if shell.snapshot_ref().is_none()
            || shell.advice_in_flight()
            || shell.settings_in_flight()
            || shell.login_in_flight()
            || shell.agents_in_flight()
            || shell.phone_in_flight()
            || shell.assist_in_flight()
            || shell.crash_in_flight()
            || shell.learning().in_flight()
        {
            return glib::ControlFlow::Continue;
        }
        if let Some((width, _)) = size {
            // The window's content is a frame narrower than the size asked for (the client-side shadow).
            if window.width() + FRAME < width {
                return glib::ControlFlow::Continue;
            }
        }
        if let (Some(id), false) = (select, opened.get()) {
            shell.open_detail(id);
            opened.set(true);
            return glib::ControlFlow::Continue;
        }
        // The inspector is in its place when Done is on screen inside the window; its output has loaded.
        if select.is_some() && (shell.detail().is_loading() || !done_is_shown(&shell, window)) {
            frames.set(0);
            return glib::ControlFlow::Continue;
        }
        frames.set(frames.get() + 1);
        if frames.get() < SETTLE {
            return glib::ControlFlow::Continue;
        }
        // A window cannot be smaller than its minimum, and a capture of a bigger window than was asked for is cropped by the
        // screen the size names: the size asked for must be one the window really has.
        if let Some((width, height)) = size.filter(|&(w, h)| window.width() > w || window.height() > h) {
            done(Err(format!(
                "the window is {}x{} and the capture asked for {width}x{height}: the window's minimum size is above it",
                window.width(),
                window.height()
            )));
            return glib::ControlFlow::Break;
        }
        if let Some(problem) = shell.layout_overflows() {
            done(Err(format!("the window does not fit its size: {problem}")));
            return glib::ControlFlow::Break;
        }
        // The window's paintable has nothing to draw until a frame at this size has been painted: wait for it, within a bound,
        // and when it never comes say what state the window was in.
        let Some(node) = node_of(window.upcast_ref()) else {
            attempts.set(attempts.get() + 1);
            if attempts.get() < PAINT_ATTEMPTS {
                return glib::ControlFlow::Continue;
            }
            done(Err(format!(
                "the window drew nothing in {PAINT_ATTEMPTS} frames: {}",
                state_of(window.upcast_ref())
            )));
            return glib::ControlFlow::Break;
        };
        done(write(window.upcast_ref(), &node, &path));
        glib::ControlFlow::Break
    });
}

/// Saves a window of its own (the keyboard shortcuts window) as `path` once it is on screen and has been painted, then calls
/// `done` with the outcome.
pub fn window_when_ready(
    window: gtk::Window,
    path: String,
    done: impl Fn(Result<(), String>) + 'static,
) {
    let (frames, attempts) = (Cell::new(0_u32), Cell::new(0_u32));
    window.add_tick_callback(move |window, _| {
        if !window.is_mapped() {
            return glib::ControlFlow::Continue;
        }
        frames.set(frames.get() + 1);
        if frames.get() < SETTLE {
            return glib::ControlFlow::Continue;
        }
        let Some(node) = node_of(window) else {
            attempts.set(attempts.get() + 1);
            if attempts.get() < PAINT_ATTEMPTS {
                return glib::ControlFlow::Continue;
            }
            done(Err(format!(
                "the window drew nothing in {PAINT_ATTEMPTS} frames: {}",
                state_of(window)
            )));
            return glib::ControlFlow::Break;
        };
        done(write(window, &node, &path));
        glib::ControlFlow::Break
    });
}

/// The most a client-side frame takes from a window's size, in pixels.
const FRAME: i32 = 24;

fn done_is_shown(shell: &Shell, window: &adw::ApplicationWindow) -> bool {
    let done = shell.detail().done_button();
    done.is_mapped()
        && done.compute_bounds(window).is_some_and(|b| {
            b.width() > 0.0
                && b.x() >= 0.0
                && b.x() + b.width() <= window.width() as f32
                && b.y() + b.height() <= window.height() as f32
        })
}

/// The frames to wait for the window to have something painted before giving up.
const PAINT_ATTEMPTS: u32 = 120;

/// What the window has drawn, if anything.
fn node_of(window: &gtk::Window) -> Option<gtk::gsk::RenderNode> {
    let paintable = gtk::WidgetPaintable::new(Some(window));
    let snapshot = gtk::Snapshot::new();
    paintable.snapshot(
        &snapshot,
        f64::from(window.width()),
        f64::from(window.height()),
    );
    snapshot.to_node()
}

/// The window's state, for the error when it draws nothing.
fn state_of(window: &gtk::Window) -> String {
    let paintable = gtk::WidgetPaintable::new(Some(window));
    format!(
        "{}x{}, mapped {}, visible {}, paintable {}x{}, frame {:?}",
        window.width(),
        window.height(),
        window.is_mapped(),
        window.is_visible(),
        paintable.intrinsic_width(),
        paintable.intrinsic_height(),
        window.frame_clock().map(|clock| clock.frame_counter())
    )
}

fn write(window: &gtk::Window, node: &gtk::gsk::RenderNode, path: &str) -> Result<(), String> {
    let renderer = window
        .native()
        .and_then(|native| native.renderer())
        .ok_or("the window has no renderer")?;
    let texture = renderer.render_texture(node, None);
    std::fs::write(path, texture.save_to_png_bytes())
        .map_err(|e| format!("cannot write {path}: {e}"))
}
