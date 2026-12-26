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
use std::cell::{Cell, RefCell};
use std::process::ExitCode;
use std::rc::Rc;
use std::sync::mpsc;
use std::time::Duration;

/// How often the window and the tray read the queue.
const POLL_SECONDS: u32 = 2;
/// The least time between two starts of `supervise`, as on the Mac.
const RESTART_THROTTLE: Duration = Duration::from_secs(10);

/// Everything the main thread shares: the window, the tray, the helper supervisor and what it said.
#[derive(Default)]
struct App {
    shell: RefCell<Option<Rc<Shell>>>,
    /// The tray lives on its own thread, because every D-Bus call to it can block.
    tray: RefCell<Option<mpsc::Sender<TrayCommand>>>,
    tray_state: Cell<TrayState>,
    supervisor: RefCell<Option<Supervisor>>,
    summary: RefCell<Summary>,
    /// The startup text already shown, so a failure that lasts is told once, not on every update.
    reported: RefCell<Option<String>>,
    quitting: Cell<bool>,
}

impl App {
    /// Pushes the current summary to the tray, which renders it as its menu.
    fn publish(&self) {
        if let Some(tray) = self.tray.borrow().as_ref() {
            let _ = tray.send(TrayCommand::Summary(self.summary.borrow().clone()));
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
        // Without a supervisor, or with one whose thread is gone, no `Stopped` will come: end the app now.
        if !self
            .supervisor
            .borrow()
            .as_ref()
            .is_some_and(Supervisor::quit)
        {
            app.quit();
        }
    }
}

fn main() -> ExitCode {
    // `--fixture FILE` shows a recorded status instead of asking agent-heavy (and starts no
    // helpers); `--page TITLE` opens that page; `--appearance light|dark` forces the color scheme.
    // They exist for the screenshots and the tests; everything else is a normal launch.
    let mut args = std::env::args().skip(1);
    let (mut fixture, mut page, mut appearance) = (None, None, None);
    let (mut advice, mut settings, mut login, mut typed) = (None, None, None, None);
    let mut agents = None;
    // A login launch (the autostart entry, `autostart.rs`) starts with no window: the tray, or a notification, says it runs.
    let mut background = false;
    let (mut screenshot, mut select, mut size) = (None, None, None);
    let mut icon_theme = None;
    let mut hide_page = false;
    let mut placeholder = false;
    let mut probe = false;
    while let Some(arg) = args.next() {
        if arg == agent_queue::autostart::BACKGROUND {
            background = true;
            continue;
        }
        let value = args.next();
        match (arg.as_str(), value) {
            ("--fixture", Some(value)) => fixture = Some(value),
            ("--advice", Some(value)) => advice = Some(value),
            ("--settings", Some(value)) => settings = Some(value),
            ("--login", Some(value)) => login = Some(value),
            ("--agents", Some(value)) => agents = Some(value),
            ("--typed-headroom", Some(value)) => typed = Some(value),
            ("--page", Some(value)) => page = Some(value),
            ("--appearance", Some(value)) => appearance = Some(value),
            ("--screenshot", Some(value)) => screenshot = Some(value),
            ("--icon-theme", Some(value)) => icon_theme = Some(value),
            ("--debug-hide-page", Some(_)) => hide_page = true,
            ("--debug-placeholder", Some(_)) => placeholder = true,
            ("--debug-probe", Some(_)) => probe = true,
            ("--select", Some(value)) => select = value.parse::<i64>().ok(),
            ("--size", Some(value)) => {
                size = value
                    .split_once('x')
                    .and_then(|(w, h)| Some((w.parse::<i32>().ok()?, h.parse::<i32>().ok()?)));
            }
            _ => {
                eprintln!(
                    "agent-queue: unknown or incomplete option {arg}. Options: --background (no window at start), --fixture FILE, --advice FILE and --settings FILE (the advice and the headroom that go with the fixture), --agents FILE (the recorded answer of `agents status` the Agents page shows), --login on|off|unavailable|turned-off|broken (the recorded login item), --typed-headroom memory|cpu=TEXT (text typed into that headroom once it is read), --page TITLE, --appearance light|dark, --screenshot FILE (with --fixture), --select JOB_ID, --size WIDTHxHEIGHT, --icon-theme NAME (a theme without the icons shows the bundled ones)"
                );
                return ExitCode::from(2);
            }
        }
    }
    let agents = match agents.as_deref().map(std::fs::read).transpose() {
        Ok(agents) => agents,
        Err(error) => {
            eprintln!("agent-queue: cannot read the agents file: {error}");
            return ExitCode::FAILURE;
        }
    };
    let source = match fixture {
        Some(path) => {
            let read = |path: &str| {
                std::fs::read(path)
                    .map_err(|error| eprintln!("agent-queue: cannot read {path}: {error}"))
            };
            let Ok(bytes) = read(&path) else {
                return ExitCode::FAILURE;
            };
            let advice = match advice.as_deref().map(read).transpose() {
                Ok(advice) => advice,
                Err(()) => return ExitCode::FAILURE,
            };
            let settings = match settings.as_deref().map(read).transpose() {
                Ok(settings) => settings,
                Err(()) => return ExitCode::FAILURE,
            };
            Source::Fixture(bytes, advice, settings)
        }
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
    let (tray_ready, tray_ready_inbox) = async_channel::unbounded::<bool>();
    {
        let (ctx, events, source, tray_ready) = (
            ctx.clone(),
            events.clone(),
            source.clone(),
            tray_ready.clone(),
        );
        app.connect_startup(move |app| {
            style::install();
            // A capture is taken once everything is in place, not while the inspector slides in.
            if screenshot.is_some() {
                if let Some(settings) = gtk::Settings::default() {
                    settings.set_gtk_enable_animations(false);
                }
            }
            if let (Some(name), Some(settings)) = (&icon_theme, gtk::Settings::default()) {
                settings.set_gtk_icon_theme_name(Some(name));
            }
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
            if let Some((width, height)) = size {
                window.window.set_default_size(width, height);
            }
            if let (Some(bytes), Source::Fixture(..)) = (agents.clone(), &source) {
                window.set_agents_recording(bytes);
            }
            if let (Some(mode), Source::Fixture(..)) = (&login, &source) {
                window.set_login_item(agent_queue::autostart::LoginItem::recorded(
                    agent_queue::autostart::State {
                        status: match mode.as_str() {
                            "on" => agent_queue::autostart::Status::Enabled,
                            "turned-off" => agent_queue::autostart::Status::TurnedOff,
                            "broken" => agent_queue::autostart::Status::Broken(
                                "/usr/bin/agent-queue".into(),
                            ),
                            _ => agent_queue::autostart::Status::NotRegistered,
                        },
                        can_enable: mode != "unavailable",
                    },
                ));
            }
            if let Some(page) = page
                .as_deref()
                .and_then(|title| Page::all().find(|p| p.title() == title))
            {
                window.show(page);
            }
            *ctx.shell.borrow_mut() = Some(window.clone());
            *ctx.tray.borrow_mut() = Some(start_tray(&events, &tray_ready));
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
                if hook_ctx.tray_state.get() == TrayState::Absent {
                    if let Some(notice) = notify::notice(previous, next) {
                        send_notification(&hook_app, &notice.title, &notice.body);
                    }
                }
            }));
            if let Source::Live(client) = &source {
                // The helpers start on the supervisor's thread; nothing here waits for them.
                let (supervisor, _manager) = supervisor::start(
                    Settings {
                        client: client.clone(),
                        env: Vec::new(),
                        throttle: RESTART_THROTTLE,
                        own_build: buildinfo::embedded(),
                    },
                    updates.clone(),
                );
                *ctx.supervisor.borrow_mut() = Some(supervisor);
            }
            window.refresh();
            // The Queue page shows the advice hint and Scheduling the headroom: both are read as the window starts (a page
            // chosen with --page has asked already, and a request that is on its way is not repeated).
            window.read_advice();
            window.read_settings();
            // A capture of a refused headroom: the text is typed into the row once Go's range has been read, as a person would.
            if let (Some((name, text)), Source::Fixture(..)) =
                (typed.as_deref().and_then(|t| t.split_once('=')), &source)
            {
                let (name, text) = (name.to_string(), text.to_string());
                window.once_settings_read(Box::new(move |shell| {
                    let (_, _, memory, cpu) = shell.scheduling_page().rows();
                    let row = if name == "memory" { memory } else { cpu };
                    row.set_text(&text);
                    row.update();
                }));
            }
            if placeholder {
                if let Some(page) = page
                    .as_deref()
                    .and_then(|title| Page::all().find(|p| p.title() == title))
                {
                    window.show_placeholder_for_debug(page);
                }
            }
            if hide_page {
                window.hide_page_for_debug();
            }
            if probe {
                window.probe_inspector();
            }
            if let (Some(path), Source::Fixture(..)) = (screenshot.clone(), &source) {
                let quit_app = app.clone();
                agent_queue::capture::when_ready(
                    window.clone(),
                    path,
                    select,
                    size,
                    move |outcome| {
                        if let Err(error) = outcome {
                            eprintln!("agent-queue: screenshot failed: {error}");
                            std::process::exit(1);
                        }
                        quit_app.quit();
                    },
                );
            }
            let polled = window.clone();
            glib::timeout_add_seconds_local(POLL_SECONDS, move || {
                polled.refresh();
                glib::ControlFlow::Continue
            });
        });
    }
    {
        // Whether a tray host holds the icon, followed as it comes and goes: without one the app runs in background mode,
        // with notifications.
        let (ctx, app_handle) = (ctx.clone(), app.clone());
        glib::spawn_future_local(async move {
            let mut notice = notify::BackgroundNotice::new(background);
            while let Ok(up) = tray_ready_inbox.recv().await {
                ctx.tray_state
                    .set(if up { TrayState::Up } else { TrayState::Absent });
                // A login launch with no tray host shows nothing at all: say once that the app runs, and take it back
                // when a host appears (ADR 0016).
                match notice.host_changed(up) {
                    Some(notify::BackgroundAction::Send) => {
                        let text = notify::background_started();
                        let notification = gio::Notification::new(&text.title);
                        notification.set_body(Some(&text.body));
                        app_handle.send_notification(Some(notify::BACKGROUND_ID), &notification);
                    }
                    Some(notify::BackgroundAction::Withdraw) => {
                        app_handle.withdraw_notification(notify::BACKGROUND_ID)
                    }
                    None => {}
                }
            }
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
                        // Only a failure is told, once per text (View::failure_to_tell).
                        let told = view.failure_to_tell(&mut ctx.reported.borrow_mut());
                        if let Some(text) = told {
                            eprintln!("agent-queue: {text}");
                            if let Some(shell) = ctx.shell.borrow().as_ref() {
                                shell.toast(&text);
                            }
                            // Until a tray host has taken the icon, nothing else shows it.
                            if ctx.tray_state.get() != TrayState::Up {
                                send_notification(&app_handle, "Agent Queue", &text);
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
        // A second launch, or the launcher while the app runs, opens the window; the first activation of a login launch does not.
        let ctx = ctx.clone();
        let activations = agent_queue::autostart::Activations::new(background);
        app.connect_activate(move |_| {
            if !activations.shows_window() {
                return;
            }
            if let Some(shell) = ctx.shell.borrow().as_ref() {
                shell.window.present();
            }
        });
    }
    // A login launch while the app already runs has nothing to show: it ends without waking the window. (A launch that is
    // not a login launch reaches the running app, which opens its window.) Registered here, after the handlers above are
    // connected: registering is what starts the primary instance and emits its `startup`.
    if background && app.register(gio::Cancellable::NONE).is_ok() && app.is_remote() {
        return ExitCode::SUCCESS;
    }
    let status = app.run_with_args::<&str>(&[]);
    if let Some(tray) = ctx.tray.borrow().as_ref() {
        let _ = tray.send(TrayCommand::Shutdown);
    }
    status.into()
}

fn send_notification(app: &adw::Application, title: &str, body: &str) {
    let notification = gio::Notification::new(title);
    notification.set_body(Some(body));
    app.send_notification(Some("queue-state"), &notification);
}

#[derive(Clone, Copy, PartialEq, Eq, Default)]
enum TrayState {
    /// The tray is still registering on the bus.
    #[default]
    Pending,
    Up,
    /// No StatusNotifierHost: background mode, with notifications.
    Absent,
}

enum TrayCommand {
    Summary(Summary),
    Shutdown,
}

/// Runs the tray on its own thread, where its blocking D-Bus calls (registering, and waiting for the
/// service on every update) cannot stall the window. `ready` says once whether a host took the icon:
/// stock GNOME has none, and the app then runs in background mode with notifications.
fn start_tray(
    events: &async_channel::Sender<Event>,
    ready: &async_channel::Sender<bool>,
) -> mpsc::Sender<TrayCommand> {
    let (commands, inbox) = mpsc::channel();
    let (events, ready) = (events.clone(), ready.clone());
    std::thread::spawn(move || {
        let icon_dir = tray::install_icons().unwrap_or_default();
        let handle = match tray::spawn(AgentTray::new(events, icon_dir, ready.clone())) {
            Ok((handle, host_is_up)) => {
                // A host that is not there yet has been told as absent by the service itself, and is told again when it comes.
                if host_is_up {
                    let _ = ready.send_blocking(true);
                }
                handle
            }
            Err(error) => {
                // No session bus: nothing to follow.
                let _ = ready.send_blocking(false);
                eprintln!(
                    "agent-queue: no tray ({error}); running in background mode with notifications"
                );
                return;
            }
        };
        while let Ok(command) = inbox.recv() {
            match command {
                TrayCommand::Summary(mut summary) => {
                    // Only the newest summary matters; the ones queued behind a slow call are skipped.
                    while let Ok(next) = inbox.try_recv() {
                        match next {
                            TrayCommand::Summary(newer) => summary = newer,
                            TrayCommand::Shutdown => {
                                let _ = handle.shutdown();
                                return;
                            }
                        }
                    }
                    handle.update(|t| t.summary = summary);
                }
                TrayCommand::Shutdown => break,
            }
        }
        let _ = handle.shutdown();
    });
    commands
}
