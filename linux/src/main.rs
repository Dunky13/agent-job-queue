use adw::prelude::*;
use agent_queue::client::Client;
use agent_queue::notify;
use agent_queue::pages::Page;
use agent_queue::supervisor::{NotWired, Supervisor};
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

fn main() -> ExitCode {
    // `--fixture FILE` shows a recorded status instead of asking agent-heavy; `--page TITLE`
    // opens that page; `--appearance light|dark` forces the color scheme. They exist for the
    // screenshots and the tests, and everything else is a normal launch.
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
    let shell: Rc<RefCell<Option<Rc<Shell>>>> = Rc::default();
    let tray: Rc<RefCell<Option<Handle<AgentTray>>>> = Rc::default();
    let (events, inbox) = async_channel::unbounded::<Event>();
    {
        let (app, shell, tray, events, source) = (
            app.clone(),
            shell.clone(),
            tray.clone(),
            events.clone(),
            source.clone(),
        );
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
            // A supervisor child is deferred to the supervise protocol (WP6b); the seam refuses visibly.
            if let Err(error) = NotWired.start() {
                eprintln!("agent-queue: {error}");
            }
            *tray.borrow_mut() = start_tray(&events).ok();
            let background = tray.borrow().is_none();
            let (app_for_hook, tray_for_hook) = (app.clone(), tray.clone());
            *window.on_reading.borrow_mut() = Some(Box::new(move |previous, next| {
                if let Some(handle) = tray_for_hook.borrow().as_ref() {
                    let summary = Summary::of(next);
                    handle.update(|t| t.summary = summary);
                } else if background {
                    if let Some(notice) = notify::notice(previous, next) {
                        let notification = gio::Notification::new(&notice.title);
                        notification.set_body(Some(&notice.body));
                        app_for_hook.send_notification(Some("queue-state"), &notification);
                    }
                }
            }));
            window.refresh();
            let polled = window.clone();
            glib::timeout_add_seconds_local(POLL_SECONDS, move || {
                polled.refresh();
                glib::ControlFlow::Continue
            });
            *shell.borrow_mut() = Some(window);
        });
    }
    {
        let (shell, app_handle) = (shell.clone(), app.clone());
        glib::spawn_future_local(async move {
            while let Ok(event) = inbox.recv().await {
                match event {
                    Event::OpenWindow | Event::Settings => {
                        if let Some(shell) = shell.borrow().as_ref() {
                            if event == Event::Settings {
                                shell.show(Page::General);
                            }
                            shell.window.present();
                        }
                    }
                    Event::Quit => app_handle.quit(),
                }
            }
        });
    }
    {
        let shell = shell.clone();
        // A second launch, or the launcher while the app runs, opens the window.
        app.connect_activate(move |_| {
            if let Some(shell) = shell.borrow().as_ref() {
                shell.window.present();
            }
        });
    }
    let status = app.run_with_args::<&str>(&[]);
    if let Some(handle) = tray.borrow().as_ref() {
        handle.shutdown();
    }
    status.into()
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
