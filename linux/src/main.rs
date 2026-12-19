use adw::prelude::*;
use agent_queue::client::Client;
use agent_queue::notify;
use agent_queue::pages::Page;
use agent_queue::supervisor::{Control, State, Supervise};
use agent_queue::tray::{self, AgentTray, Event, Summary};
use agent_queue::ui::{Shell, Source};
use agent_queue::{APP_ID, style};
use gtk::{gio, glib};
use ksni::blocking::{Handle, TrayMethods};
use std::cell::RefCell;
use std::process::ExitCode;
use std::rc::Rc;

/// How often the window and the tray read the queue.
const POLL_SECONDS: u32 = 2;

/// Everything the main thread shares: the window, the tray, the helper supervisor and what it said.
#[derive(Default)]
struct App {
    shell: RefCell<Option<Rc<Shell>>>,
    tray: RefCell<Option<Handle<AgentTray>>>,
    supervise: RefCell<Option<Supervise>>,
    summary: RefCell<Summary>,
    state: RefCell<State>,
}

impl App {
    /// Pushes the current summary to the tray, which renders it as its menu.
    fn publish(&self) {
        if let Some(handle) = self.tray.borrow().as_ref() {
            let summary = self.summary.borrow().clone();
            handle.update(|t| t.summary = summary);
        }
    }

    fn supervisor_changed(&self) {
        let state = self.state.borrow();
        let mut summary = self.summary.borrow_mut();
        summary.startup = state.status_line();
        summary.can_retry = state.failed();
        summary.can_stop_waiting = state.stopping();
    }
}

fn main() -> ExitCode {
    // `--fixture FILE` shows a recorded status instead of asking agent-heavy (and starts no
    // helpers); `--page TITLE` opens that page; `--appearance light|dark` forces the color scheme.
    // They exist for the screenshots and the tests; everything else is a normal launch.
    let mut args = std::env::args().skip(1);
    let (mut fixture, mut page, mut appearance) = (None, None, None);
    while let Some(arg) = args.next() {
        let value = args.next();
        match (arg.as_str(), value) {
            ("--fixture", Some(value)) => fixture = Some(value),
            ("--page", Some(value)) => page = Some(value),
            ("--appearance", Some(value)) => appearance = Some(value),
            _ => {
                eprintln!(
                    "agent-queue: unknown or incomplete option {arg}. Options: --fixture FILE, --page TITLE, --appearance light|dark"
                );
                return ExitCode::from(2);
            }
        }
    }
    let source = match fixture {
        Some(path) => match std::fs::read(&path) {
            Ok(bytes) => Source::Fixture(bytes),
            Err(error) => {
                eprintln!("agent-queue: cannot read {path}: {error}");
                return ExitCode::FAILURE;
            }
        },
        None => match Client::locate() {
            Ok(client) => Source::Live(client),
            Err(error) => {
                eprintln!("agent-queue: {error}");
                return ExitCode::FAILURE;
            }
        },
    };
    let app = adw::Application::builder().application_id(APP_ID).build();
    let ctx = Rc::new(App::default());
    let (events, inbox) = async_channel::unbounded::<Event>();
    {
        let (ctx, events, source) = (ctx.clone(), events.clone(), source.clone());
        app.connect_startup(move |app| {
            style::install();
            match appearance.as_deref() {
                Some("dark") => {
                    adw::StyleManager::default().set_color_scheme(adw::ColorScheme::ForceDark)
                }
                Some("light") => {
                    adw::StyleManager::default().set_color_scheme(adw::ColorScheme::ForceLight)
                }
                _ => {}
            }
            // The app keeps running after its window closes; only Quit ends it.
            std::mem::forget(app.hold());
            let quit = gio::SimpleAction::new("quit", None);
            let quitting = app.clone();
            quit.connect_activate(move |_, _| quitting.quit());
            app.add_action(&quit);
            app.set_accels_for_action("app.quit", &["<Control>q"]);
            app.set_accels_for_action("window.close", &["<Control>w"]);

            let window = Shell::new(app, source.clone());
            if let Some(page) = page
                .as_deref()
                .and_then(|title| Page::all().find(|p| p.title() == title))
            {
                window.show(page);
            }
            *ctx.shell.borrow_mut() = Some(window.clone());
            *ctx.tray.borrow_mut() = start_tray(&events).ok();
            let background = ctx.tray.borrow().is_none();
            let (hook_ctx, hook_app) = (ctx.clone(), app.clone());
            *window.on_reading.borrow_mut() = Some(Box::new(move |previous, next| {
                let reading = Summary::of(next);
                {
                    let mut summary = hook_ctx.summary.borrow_mut();
                    (
                        summary.mark,
                        summary.status_word,
                        summary.active_text,
                        summary.jobs,
                    ) = (
                        reading.mark,
                        reading.status_word,
                        reading.active_text,
                        reading.jobs,
                    );
                }
                hook_ctx.publish();
                if background {
                    if let Some(notice) = notify::notice(previous, next) {
                        send_notification(&hook_app, &notice.title, &notice.body);
                    }
                }
            }));
            if let Source::Live(client) = &source {
                start_supervisor(&ctx, client, app, background);
            }
            window.refresh();
            let polled = window.clone();
            glib::timeout_add_seconds_local(POLL_SECONDS, move || {
                polled.refresh();
                glib::ControlFlow::Continue
            });
        });
    }
    {
        // Quit stops the helpers gracefully; running queue jobs are not helpers and keep running.
        let ctx = ctx.clone();
        app.connect_shutdown(move |_| {
            if let Some(supervise) = ctx.supervise.borrow_mut().take() {
                supervise.stop();
            }
        });
    }
    {
        let (ctx, app_handle) = (ctx.clone(), app.clone());
        glib::spawn_future_local(async move {
            while let Ok(event) = inbox.recv().await {
                match event {
                    Event::OpenWindow | Event::Settings => {
                        if let Some(shell) = ctx.shell.borrow().as_ref() {
                            if event == Event::Settings {
                                shell.show(Page::General);
                            }
                            shell.window.present();
                        }
                    }
                    Event::Retry => control(&ctx, Control::Retry),
                    Event::StopWaiting => control(&ctx, Control::StopWaiting),
                    Event::Quit => app_handle.quit(),
                }
            }
        });
    }
    {
        // A second launch, or the launcher while the app runs, opens the window.
        let ctx = ctx.clone();
        app.connect_activate(move |_| {
            if let Some(shell) = ctx.shell.borrow().as_ref() {
                shell.window.present();
            }
        });
    }
    let status = app.run_with_args::<&str>(&[]);
    if let Some(handle) = ctx.tray.borrow().as_ref() {
        handle.shutdown();
    }
    status.into()
}

fn control(ctx: &Rc<App>, command: Control) {
    if let Some(supervise) = ctx.supervise.borrow_mut().as_mut() {
        if let Err(error) = supervise.send(command) {
            eprintln!("agent-queue: {error}");
        }
    }
}

fn send_notification(app: &adw::Application, title: &str, body: &str) {
    let notification = gio::Notification::new(title);
    notification.set_body(Some(body));
    app.send_notification(Some("queue-state"), &notification);
}

/// Starts `agent-heavy supervise` and follows its status channel: the tray shows "Starting…" or the
/// failure with Retry, the window toasts failures, and background mode notifies.
fn start_supervisor(ctx: &Rc<App>, client: &Client, app: &adw::Application, background: bool) {
    let report = move |ctx: &Rc<App>, app: &adw::Application, text: &str| {
        eprintln!("agent-queue: {text}");
        ctx.summary.borrow_mut().startup = Some(text.to_string());
        ctx.publish();
        if let Some(shell) = ctx.shell.borrow().as_ref() {
            shell.toast(text);
        }
        if background {
            send_notification(app, "Agent Queue", text);
        }
    };
    let (supervise, lines) = match Supervise::start(client, &[]) {
        Ok(started) => started,
        Err(error) => return report(ctx, app, &error.to_string()),
    };
    *ctx.supervise.borrow_mut() = Some(supervise);
    let (ctx, app) = (ctx.clone(), app.clone());
    glib::spawn_future_local(async move {
        while let Ok(line) = lines.recv().await {
            match line {
                Ok(line) => {
                    ctx.state.borrow_mut().apply(&line);
                    let failed = ctx.state.borrow().failed();
                    ctx.supervisor_changed();
                    ctx.publish();
                    if failed {
                        if let Some(text) = ctx.state.borrow().status_line() {
                            report(&ctx, &app, &text);
                        }
                    }
                }
                Err(text) => report(&ctx, &app, &text),
            }
        }
    });
}

/// Starts the tray, or says why it cannot: stock GNOME has no StatusNotifierHost, and the app then
/// runs in background mode with notifications.
fn start_tray(events: &async_channel::Sender<Event>) -> Result<Handle<AgentTray>, ksni::Error> {
    let icon_dir = tray::install_icons().unwrap_or_default();
    AgentTray {
        events: events.clone(),
        summary: Summary::default(),
        icon_dir,
    }
    .spawn()
    .inspect_err(|error| {
        eprintln!("agent-queue: no tray ({error}); running in background mode with notifications");
    })
}
