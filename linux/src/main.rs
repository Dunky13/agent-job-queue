use adw::prelude::*;
use agent_queue::buildinfo;
use agent_queue::client::Client;
use agent_queue::notify;
use agent_queue::pages::Page;
use agent_queue::supervisor::{self, Handle as Supervisor, Settings, Update};
use agent_queue::tray::{self, AgentTray, Event, Summary};
use agent_queue::ui::{Shell, Source};
use agent_queue::{APP_ID, style};
use gtk::{gio, glib};
use ksni::blocking::{Handle, TrayMethods};
use std::cell::{Cell, RefCell};
use std::process::ExitCode;
use std::rc::Rc;
use std::time::Duration;

/// How often the window and the tray read the queue.
const POLL_SECONDS: u32 = 2;
/// The least time between two starts of `supervise`, as on the Mac.
const RESTART_THROTTLE: Duration = Duration::from_secs(10);

/// Everything the main thread shares: the window, the tray, the helper supervisor and what it said.
#[derive(Default)]
struct App {
    shell: RefCell<Option<Rc<Shell>>>,
    tray: RefCell<Option<Handle<AgentTray>>>,
    supervisor: RefCell<Option<Supervisor>>,
    summary: RefCell<Summary>,
    /// The startup text already shown, so a failure that lasts is told once, not on every update.
    reported: RefCell<Option<String>>,
    quitting: Cell<bool>,
}

impl App {
    /// Pushes the current summary to the tray, which renders it as its menu.
    fn publish(&self) {
        if let Some(handle) = self.tray.borrow().as_ref() {
            let summary = self.summary.borrow().clone();
            handle.update(|t| t.summary = summary);
        }
    }

    /// Quit: the window goes at once, the helpers stop on the supervisor's own thread, and the
    /// application ends when it says it is done. Queue jobs are not helpers and keep running.
    fn quit(&self, app: &adw::Application) {
        if self.quitting.replace(true) {
            return;
        }
        if let Some(shell) = self.shell.borrow().as_ref() {
            shell.window.set_visible(false);
        }
        match self.supervisor.borrow().as_ref() {
            Some(supervisor) => supervisor.quit(),
            None => app.quit(),
        }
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
    let (updates, updates_inbox) = async_channel::unbounded::<Update>();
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
            let (quit_ctx, quit_app) = (ctx.clone(), app.clone());
            quit.connect_activate(move |_, _| quit_ctx.quit(&quit_app));
            app.add_action(&quit);
            let settings = gio::SimpleAction::new("settings", None);
            let settings_ctx = ctx.clone();
            settings.connect_activate(move |_, _| {
                if let Some(shell) = settings_ctx.shell.borrow().as_ref() {
                    shell.show(Page::General);
                    shell.window.present();
                }
            });
            app.add_action(&settings);
            app.set_accels_for_action("app.quit", &["<Control>q"]);
            app.set_accels_for_action("app.settings", &["<Control>comma"]);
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
                // The helpers start on the supervisor's thread; nothing here waits for them.
                *ctx.supervisor.borrow_mut() = Some(supervisor::start(
                    Settings {
                        client: client.clone(),
                        env: Vec::new(),
                        throttle: RESTART_THROTTLE,
                        own_build: buildinfo::embedded(),
                    },
                    updates.clone(),
                ));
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
        // What the supervisor says: the tray's startup line, and each failure told once.
        let (ctx, app_handle) = (ctx.clone(), app.clone());
        glib::spawn_future_local(async move {
            while let Ok(update) = updates_inbox.recv().await {
                match update {
                    Update::View(view) => {
                        {
                            let mut summary = ctx.summary.borrow_mut();
                            summary.startup = view.status.clone();
                            summary.can_retry = view.can_retry;
                            summary.can_stop_waiting = view.can_stop_waiting;
                        }
                        ctx.publish();
                        if ctx.reported.replace(view.status.clone()) != view.status {
                            if let Some(text) = &view.status {
                                eprintln!("agent-queue: {text}");
                                if let Some(shell) = ctx.shell.borrow().as_ref() {
                                    shell.toast(text);
                                }
                                if ctx.tray.borrow().is_none() {
                                    send_notification(&app_handle, "Agent Queue", text);
                                }
                            }
                        }
                    }
                    Update::Error(text) => {
                        if let Some(shell) = ctx.shell.borrow().as_ref() {
                            shell.toast(&text);
                        }
                    }
                    Update::Stopped => app_handle.quit(),
                }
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
                    Event::Retry => {
                        if let Some(supervisor) = ctx.supervisor.borrow().as_ref() {
                            supervisor.retry();
                        }
                    }
                    Event::StopWaiting => {
                        if let Some(supervisor) = ctx.supervisor.borrow().as_ref() {
                            supervisor.stop_waiting();
                        }
                    }
                    Event::Quit => ctx.quit(&app_handle),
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

fn send_notification(app: &adw::Application, title: &str, body: &str) {
    let notification = gio::Notification::new(title);
    notification.set_body(Some(body));
    app.send_notification(Some("queue-state"), &notification);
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
