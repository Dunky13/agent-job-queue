use adw::prelude::*;
use agent_queue::buildinfo;
use agent_queue::client::QueueAction;
use agent_queue::commands;
use agent_queue::instance::{self, Options, Request};
use agent_queue::notify;
use agent_queue::pages::Page;
use agent_queue::supervisor::{self, Handle as Supervisor, Settings, Update};
use agent_queue::tray::{self, AgentTray, Event, Reading, Summary};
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
    /// Sends the failures and attention states nothing else shows (background mode).
    background: RefCell<Option<Rc<notify::Background>>>,
    supervisor: RefCell<Option<Supervisor>>,
    summary: RefCell<Summary>,
    /// The startup text already shown, so a failure that lasts is told once, not on every update.
    reported: RefCell<Option<String>>,
    quitting: Cell<bool>,
    /// The update notification was sent, so Quit takes it back: a click after Quit would reach no one.
    update_notified: Cell<bool>,
    log_requests: Cell<bool>,
}

impl App {
    /// The window, unless the app is quitting: a request that arrives while the helpers stop must not show it again.
    fn shell(&self) -> Option<Rc<Shell>> {
        if self.quitting.get() {
            return None;
        }
        self.shell.borrow().clone()
    }

    /// Pushes the current summary to the tray, which renders it as its menu.
    fn publish(&self) {
        if let Some(tray) = self.tray.borrow().as_ref() {
            let _ = tray.send(TrayCommand::Summary(Box::new(
                self.summary.borrow().clone(),
            )));
        }
    }

    /// Quit: the window goes at once, the helpers stop on the supervisor's own thread, and the
    /// application ends when it says it is done. Queue jobs are not helpers and keep running.
    fn quit(&self, app: &adw::Application) {
        if self.quitting.replace(true) {
            return;
        }
        // The notifications go with the app: nothing would take them back once it has ended.
        if let Some(background) = self.background.borrow().as_ref() {
            background.withdraw_all();
        }
        if self.update_notified.get() {
            app.withdraw_notification(agent_queue::updates::NOTIFICATION_ID);
            told(
                self.log_requests.get(),
                "notification update-available withdrawn",
            );
        }
        if let Some(shell) = self.shell.borrow().as_ref() {
            // Quit with the window open: no close request will come.
            shell.save_window_state();
            // An Ask agent run is not a supervised helper: nothing else would enforce its limits once the app is gone.
            if let Some(assist) = shell.assist_dialog() {
                assist.stop_for_quit();
            }
            shell.window.set_visible(false);
            shell.setup_window().window.set_visible(false);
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
    // `--background` and `--setup` are what a launch can ask of the app; `--page TITLE` opens that page; `--fixture FILE` shows a
    // recorded status instead of asking agent-heavy (and starts no helpers) and `--appearance light|dark` forces the color
    // scheme. The rest exist for the screenshots and the tests; everything else is a normal launch (`instance.rs`).
    let options = match Options::parse(std::env::args().skip(1)) {
        Ok(options) => Rc::new(options),
        Err(error) => {
            eprintln!("agent-queue: {error}");
            return ExitCode::from(2);
        }
    };
    // A recording's run keeps nothing of the person's, its crash included.
    agent_queue::report::install(if options.fixture.is_some() {
        agent_queue::report::Store::none()
    } else {
        agent_queue::report::Store::for_this_user()
    });
    // The app runs once per user, and that is the session bus's doing: without a bus a second app would start a second set of
    // helpers, so it does not start at all.
    if let Err(error) = gio::bus_get_sync(gio::BusType::Session, gio::Cancellable::NONE) {
        eprintln!(
            "agent-queue: there is no session bus ({error}). Agent Queue needs it to run only once per user. Start it from your desktop session, or under dbus-run-session."
        );
        return ExitCode::FAILURE;
    }
    // A second launch's arguments are forwarded to the running app (`HANDLES_COMMAND_LINE`), which serves them as it does its own.
    let app = adw::Application::builder()
        .application_id(APP_ID)
        .flags(gio::ApplicationFlags::HANDLES_COMMAND_LINE)
        .build();
    let ctx = Rc::new(App::default());
    ctx.log_requests.set(options.log_requests);
    let (events, inbox) = async_channel::unbounded::<Event>();
    let (updates, updates_inbox) = async_channel::unbounded::<Update>();
    let (tray_ready, tray_ready_inbox) = async_channel::unbounded::<bool>();
    {
        let (ctx, events, tray_ready, options) = (
            ctx.clone(),
            events.clone(),
            tray_ready.clone(),
            options.clone(),
        );
        app.connect_startup(move |app| {
            // Only the running app needs the status (a second launch never gets here), so it is read now.
            let source = match options.source() {
                Ok(source) => source,
                Err(error) => {
                    eprintln!("agent-queue: {error}");
                    std::process::exit(1);
                }
            };
            style::install();
            // A capture is taken once everything is in place, not while the inspector slides in.
            if options.screenshot.is_some()
                && let Some(settings) = gtk::Settings::default()
            {
                settings.set_gtk_enable_animations(false);
            }
            if let (Some(name), Some(settings)) = (&options.icon_theme, gtk::Settings::default()) {
                settings.set_gtk_icon_theme_name(Some(name));
            }
            match options.appearance.as_deref() {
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
            let (shell_ctx, quit_ctx, quit_app) = (ctx.clone(), ctx.clone(), app.clone());
            let log = options.log_requests;
            commands::install(
                app,
                move || shell_ctx.shell(),
                move || quit_ctx.quit(&quit_app),
                move |said| told(log, said),
            );

            let window = Shell::new(app, source.clone());
            if let Some((width, height)) = options.size {
                window.window.set_default_size(width, height);
                window.setup_window().window.set_default_size(width, height);
            }
            // A login launch shows no page by itself; opening the app does (`Presenter`).
            window.setup_window().set_windowed(options.shows_window());
            if let (Some(path), Source::Fixture(..)) = (&options.setup_answer, &source) {
                let recorded = std::fs::read(path)
                    .map_err(|error| format!("cannot read {path}: {error}"))
                    .and_then(|bytes| agent_queue::setup::recorded(&bytes));
                match recorded {
                    Ok(outcome) => window.setup_window().set_recording(outcome),
                    Err(error) => {
                        eprintln!("agent-queue: {error}");
                        std::process::exit(1);
                    }
                }
            }
            if let (Some(path), Source::Fixture(..)) = (&options.agents, &source) {
                match std::fs::read(path) {
                    Ok(bytes) => window.set_agents_recording(bytes),
                    Err(error) => {
                        eprintln!("agent-queue: cannot read {path}: {error}");
                        std::process::exit(1);
                    }
                }
            }
            if let (Some(path), Source::Fixture(..)) = (&options.phone, &source) {
                match std::fs::read(path) {
                    Ok(bytes) => window.set_phone_recording(bytes),
                    Err(error) => {
                        eprintln!("agent-queue: cannot read {path}: {error}");
                        std::process::exit(1);
                    }
                }
            }
            if let (Some(name), Source::Fixture(..)) = (&options.permissions, &source) {
                match agent_queue::permissions::Environment::recorded(name) {
                    Some(env) => window.set_permissions_recording(env),
                    None => {
                        eprintln!("agent-queue: {name:?} is not a recorded session");
                        std::process::exit(1);
                    }
                }
            }
            if let (Some(path), Source::Fixture(..)) = (&options.assist_prepared, &source) {
                let read = |path: &str| {
                    std::fs::read(path).unwrap_or_else(|error| {
                        eprintln!("agent-queue: cannot read {path}: {error}");
                        std::process::exit(1);
                    })
                };
                let answer = options.assist_answer.as_deref().map(read);
                let send = answer.is_some();
                window.set_assist_recording(read(path), answer.unwrap_or_default());
                window.open_assist_when_shown(send);
            }
            if let (Some(catalog), Some(detail), Source::Fixture(..)) =
                (&options.learning_catalog, &options.learning_detail, &source)
            {
                let read = |path: &str| {
                    std::fs::read(path).unwrap_or_else(|error| {
                        eprintln!("agent-queue: cannot read {path}: {error}");
                        std::process::exit(1);
                    })
                };
                window.set_learning_recording(read(catalog), read(detail));
            }
            if let (Some(id), Source::Fixture(..)) = (&options.select_group, &source) {
                window.open_learning(id);
            }
            if let (Some(path), Source::Fixture(..)) = (&options.updates, &source) {
                match std::fs::read(path) {
                    Ok(bytes) => window.set_updates_recording(bytes),
                    Err(error) => {
                        eprintln!("agent-queue: cannot read {path}: {error}");
                        std::process::exit(1);
                    }
                }
            }
            if let (Some(mode), Source::Fixture(..)) = (&options.login, &source) {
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
            *ctx.shell.borrow_mut() = Some(window.clone());
            let background = notify::Background::new(
                window.window.upcast_ref(),
                options.shows_main_window(),
                AppSink {
                    app: app.clone(),
                    log: options.log_requests,
                },
            );
            *ctx.background.borrow_mut() = Some(background.clone());
            *ctx.tray.borrow_mut() = Some(start_tray(&events, &tray_ready));
            let hook_ctx = ctx.clone();
            *window.on_reading.borrow_mut() = Some(Box::new(move |next| {
                {
                    let mut summary = hook_ctx.summary.borrow_mut();
                    summary.reading = Reading::of(next);
                    summary.unreadable = false;
                }
                hook_ctx.publish();
                background.reading(next);
            }));
            let hook_ctx = ctx.clone();
            *window.on_unreadable.borrow_mut() = Some(Box::new(move || {
                hook_ctx.summary.borrow_mut().unreadable = true;
                hook_ctx.publish();
            }));
            let hook_ctx = ctx.clone();
            *window.on_update_line.borrow_mut() = Some(Box::new(move |line| {
                if hook_ctx.summary.borrow().update != line {
                    hook_ctx.summary.borrow_mut().update = line;
                    hook_ctx.publish();
                }
            }));
            if let Source::Live(client) = &source {
                // The helpers start on the supervisor's thread; nothing here waits for them.
                let (supervisor, _manager) = supervisor::start(
                    Settings {
                        client: client.clone(),
                        env: Vec::new(),
                        throttle: RESTART_THROTTLE,
                        grace: supervisor::STOP_GRACE,
                        own_build: buildinfo::embedded(),
                    },
                    updates.clone(),
                );
                // Check again, and `--setup`, ask the supervisor's thread; the answer comes back as `Update::Setup`.
                let asker = supervisor.clone();
                *window.setup_window().on_check.borrow_mut() =
                    Some(Box::new(move || asker.check_setup()));
                *ctx.supervisor.borrow_mut() = Some(supervisor);
                // Go has recorded the choice on the Phone access page: the helper supervisor starts or stops the service, as the
                // Mac's store does with `supervisor?.start(.remote)` and `stop`.
                let phone_ctx = ctx.clone();
                *window.on_phone_access.borrow_mut() = Some(Box::new(move |enabled| {
                    if let Some(supervisor) = phone_ctx.supervisor.borrow().as_ref() {
                        supervisor.phone_access(enabled);
                    }
                }));
                window.start_phone_poll();
            }
            // The notification for a new build: one per build, sent whether or not a window or a tray shows, because the daily check
            // may be the only thing that tells the person (background mode).
            let sink = AppSink {
                app: app.clone(),
                log: options.log_requests,
            };
            let sent_ctx = ctx.clone();
            *window.on_update.borrow_mut() = Some(Box::new(move |outcome| match outcome {
                agent_queue::updates::Outcome::Send(text) => {
                    sent_ctx.update_notified.set(true);
                    notify::Sink::send(&sink, &agent_queue::updates::alert(text));
                }
                agent_queue::updates::Outcome::Withdraw => {
                    notify::Sink::withdraw(&sink, agent_queue::updates::NOTIFICATION_ID)
                }
                agent_queue::updates::Outcome::Nothing => {}
            }));
            if matches!(source, Source::Live(_)) {
                window.start_update_schedule();
            }
            window.refresh();
            // The Queue page shows the advice hint and Scheduling the headroom: both are read as the window starts (a request that
            // is on its way is not repeated).
            window.read_advice();
            window.read_settings();
            // A capture of a refused headroom: the text is typed into the row once Go's range has been read, as a person would.
            if let (Some((name, text)), Source::Fixture(..)) = (
                options.typed.as_deref().and_then(|t| t.split_once('=')),
                &source,
            ) {
                let (name, text) = (name.to_string(), text.to_string());
                window.once_settings_read(Box::new(move |shell| {
                    let (_, _, memory, cpu) = shell.scheduling_page().rows();
                    let row = if name == "memory" { memory } else { cpu };
                    row.set_text(&text);
                    row.update();
                }));
            }
            if options.placeholder
                && let Some(page) = options.page
            {
                window.show_placeholder_for_debug(page);
            }
            if options.hide_page {
                window.hide_page_for_debug();
            }
            if matches!(source, Source::Fixture(..)) {
                window.preselect(&options.pick);
            }
            if options.probe {
                window.probe_inspector();
            }
            if let (Some(folder), Source::Fixture(..)) = (&options.crash, &source) {
                window.capture_crash(agent_queue::report::Store::at(folder.into()));
            }
            if let Some(message) = options.panic.clone() {
                glib::idle_add_local_once(move || panic!("{message}"));
            }
            if options.shortcuts {
                app.activate_action("shortcuts", None);
            }
            if let (Some(path), Source::Fixture(..)) = (options.screenshot.clone(), &source) {
                let quit_app = app.clone();
                let done = move |outcome: Result<(), String>| {
                    if let Err(error) = outcome {
                        eprintln!("agent-queue: screenshot failed: {error}");
                        std::process::exit(1);
                    }
                    quit_app.quit();
                };
                // The shortcuts window is the picture when it was asked for, and so is the setup window; otherwise the main window is.
                let shortcuts = app
                    .windows()
                    .into_iter()
                    .find(|w| w.is::<gtk::ShortcutsWindow>())
                    .or_else(|| {
                        options
                            .setup
                            .then(|| window.setup_window().window.clone().upcast())
                    });
                match shortcuts {
                    Some(shortcuts) => {
                        agent_queue::capture::window_when_ready(shortcuts, path, done)
                    }
                    None => agent_queue::capture::when_ready(
                        window.clone(),
                        path,
                        options.select,
                        options.size,
                        done,
                    ),
                }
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
        let (ctx, app_handle, options) = (ctx.clone(), app.clone(), options.clone());
        glib::spawn_future_local(async move {
            let mut notice = notify::BackgroundNotice::new(!options.shows_main_window());
            while let Ok(up) = tray_ready_inbox.recv().await {
                ctx.tray_state
                    .set(if up { TrayState::Up } else { TrayState::Absent });
                if let Some(background) = ctx.background.borrow().as_ref() {
                    background.tray(up);
                }
                if let Some(shell) = ctx.shell() {
                    shell.set_tray_host(up);
                }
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
                    Update::Setup(found) => {
                        if let Some(shell) = ctx.shell.borrow().as_ref() {
                            shell.setup_window().result(found);
                        }
                    }
                    Update::Stopped => app_handle.quit(),
                }
            }
        });
    }
    {
        let (ctx, app_handle, log) = (ctx.clone(), app.clone(), options.log_requests);
        glib::spawn_future_local(async move {
            while let Ok(event) = inbox.recv().await {
                match event {
                    Event::OpenWindow
                    | Event::Settings
                    | Event::Job(_)
                    | Event::System
                    | Event::Failed => {
                        if let Some(shell) = ctx.shell() {
                            let request = match event {
                                Event::Settings => Request::Settings,
                                Event::Job(id) => Request::Job(id),
                                Event::System => Request::Page(Page::System),
                                Event::Failed => Request::Finished,
                                _ => Request::Present,
                            };
                            told(log, &instance::serve(&shell, request, true, None));
                        }
                    }
                    Event::Resume | Event::Undrain => {
                        if let Some(shell) = ctx.shell() {
                            shell.queue_action_from_tray(match event {
                                Event::Resume => QueueAction::Resume,
                                _ => QueueAction::Undrain,
                            });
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
        // The launcher, a notification or the desktop reaching the running app with no command line: show the window.
        let (ctx, log) = (ctx.clone(), options.log_requests);
        app.connect_activate(move |_| {
            if let Some(shell) = ctx.shell() {
                told(log, &instance::serve(&shell, Request::Present, true, None));
            }
        });
    }
    {
        // Every launch's arguments, the first launch's own and a second launch's forwarded ones, arrive here in the running app
        // (`HANDLES_COMMAND_LINE`) and are served alike. The launch that sent them gets this status back.
        let (ctx, log) = (ctx.clone(), options.log_requests);
        app.connect_command_line(move |_, command_line| {
            let arguments = command_line
                .arguments()
                .into_iter()
                .skip(1)
                .map(|argument| argument.to_string_lossy().into_owned());
            // What this app refuses is told to the launch that asked (its terminal), not to this app's own stderr.
            let refuse = |status: u8, text: &str| {
                command_line.printerr_literal(&format!(
                    "agent-queue: the running app refused this launch: {text}\n"
                ));
                glib::ExitCode::from(status)
            };
            let launch = match Options::parse(arguments) {
                Ok(launch) => launch,
                // A launch is checked where it is made, so this is a different version of the app talking to this one.
                Err(error) => return refuse(2, &error),
            };
            // A forwarded line never configures this running app: a fixture, a capture or a test hook belongs to a process
            // of its own.
            if command_line.is_remote() && launch.has_test_options() {
                return refuse(2, FORWARDED_TEST_OPTIONS);
            }
            let Some(shell) = ctx.shell() else {
                return refuse(
                    1,
                    "Agent Queue is quitting. Start it again once it has stopped.",
                );
            };
            told(
                log,
                &instance::serve(
                    &shell,
                    launch.request(),
                    launch.shows_window(),
                    instance::activation_of(command_line.platform_data().as_ref()).as_deref(),
                ),
            );
            glib::ExitCode::SUCCESS
        });
    }
    {
        // A quit that did not go through `App::quit` (the supervisor ended) takes the notifications back too.
        let ctx = ctx.clone();
        app.connect_shutdown(move |_| {
            if let Some(background) = ctx.background.borrow().as_ref() {
                background.withdraw_all();
            }
        });
    }
    // Registered here, after the handlers above are connected: registering is what starts the primary instance and emits its
    // `startup`. A launch that finds the app already running (a remote) is checked before anything is forwarded.
    // The program name is the desktop file's (and X11's WM_CLASS): GApplication sets it from argv[0] only inside `run`.
    glib::set_prgname(Some("agent-queue"));
    if let Err(error) = app.register(gio::Cancellable::NONE) {
        eprintln!("agent-queue: {error}");
        return ExitCode::FAILURE;
    }
    if app.is_remote() {
        if options.has_test_options() {
            eprintln!("agent-queue: {REMOTE_TEST_OPTIONS}");
            return ExitCode::from(2);
        }
        // A login launch while the app already runs has nothing to show: it ends without waking the window.
        if !options.shows_window() {
            return ExitCode::SUCCESS;
        }
        // GTK 4.14 and 4.16 put the launcher's startup id into the forwarded platform data only through an open display (4.18
        // and later write it without one; `instance::activation_of`). With no display there is nothing to open.
        let _ = gtk::init();
    }
    let arguments: Vec<String> = std::env::args().collect();
    let status = app.run_with_args(&arguments);
    if let Some(tray) = ctx.tray.borrow().as_ref() {
        let _ = tray.send(TrayCommand::Shutdown);
    }
    status.into()
}

/// What the running app says to a forwarded line that carries a test option (the launching side checks first, with its own words).
const FORWARDED_TEST_OPTIONS: &str = "a fixture, a capture or another test option configures a process of its own, never the running app.";

const REMOTE_TEST_OPTIONS: &str = "Agent Queue is already running in this session, so this launch cannot carry --fixture, --screenshot or the other test options. Run them under their own session bus (dbus-run-session).";

/// The request log (`--debug-requests`): what the running app did, one line each, for a test to read.
fn told(log: bool, what: &str) {
    if log {
        println!("request: {what}");
    }
}

/// The startup failure's notification, while no tray host shows it.
fn send_notification(app: &adw::Application, title: &str, body: &str) {
    let notification = gio::Notification::new(title);
    notification.set_body(Some(body));
    app.send_notification(Some("startup-failure"), &notification);
}

/// Sends the background-mode notifications through the application, and says each in the request log (`--debug-requests`).
struct AppSink {
    app: adw::Application,
    log: bool,
}

impl notify::Sink for AppSink {
    fn send(&self, alert: &notify::Alert) {
        told(
            self.log,
            &format!("notification {} opens {}", alert.id, alert.opens.said()),
        );
        self.app
            .send_notification(Some(&alert.id), &alert.notification());
    }

    fn withdraw(&self, id: &str) {
        told(self.log, &format!("notification {id} withdrawn"));
        self.app.withdraw_notification(id);
    }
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
    Summary(Box<Summary>),
    Shutdown,
}

/// Runs the tray on its own thread, where its blocking D-Bus calls (registering, and waiting for the
/// service on every update) cannot stall the window. `ready` says whether a host took the icon, at the start and then each
/// time a host comes or goes: stock GNOME has none, and the app then runs in background mode with notifications.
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
                    handle.update(|t| t.summary = *summary);
                }
                TrayCommand::Shutdown => break,
            }
        }
        let _ = handle.shutdown();
    });
    commands
}
