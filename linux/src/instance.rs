//! One app per user (spec section 2, "Single instance and reopen"). `GApplication` owns `io.went.AgentQueue` on the session
//! bus: the first launch is the primary instance and every later launch is a remote that forwards its command line to it and
//! exits (`HANDLES_COMMAND_LINE`). This module is what a launch asks for (`Options`, `Request`) and what the running app does
//! with it (`serve`); the same code answers the first launch's own arguments and a second launch's, so the two cannot differ.
//!
//! Without a session bus there is no uniqueness to offer, and a second app would start a second set of helpers: the app
//! refuses to start and says so (`main.rs`), rather than running unguarded.

use crate::autostart::BACKGROUND;
use crate::pages::Page;
use crate::ui::{Shell, Source};
use adw::prelude::*;
use gtk::glib;
use std::rc::Rc;

/// The Mac's `--setup`: show the setup window.
pub const SETUP: &str = "--setup";

/// What a launch asks the running app to show.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Request {
    /// The launcher, a second start, a notification: show the window.
    Present,
    /// `--page TITLE`: show that page.
    Page(Page),
    /// `--setup`: show the setup window with a fresh answer, whatever it is, and keep it until Done (the Mac's `--setup`).
    Setup,
    /// A failure's notification: the Queue page with that job's detail open, or the Queue page when the job is gone.
    Job(i64),
    /// The tray's "N failed recently": the Queue page at its Finished list.
    Finished,
    /// Settings… (Ctrl+Comma, the tray): the Settings page the window is on, else General, as the Mac's `show(.settings)` does.
    Settings,
}

/// A launch's options. A normal launch has `--background`, `--setup`, `--open-window` or `--page`, and those are the only ones a
/// second launch may forward. The rest are options for the captures and the tests: they
/// configure the process that starts the app (the `--debug-*` ones are not in `USAGE`), so a launch that reaches an app already running is refused when it carries any
/// (`has_test_options`), and a forwarded line that carries one is refused by the running app. A forwarded command line can
/// therefore never make the running app read a fixture or write a file.
#[derive(Debug, Default)]
pub struct Options {
    pub fixture: Option<String>,
    pub advice: Option<String>,
    pub settings: Option<String>,
    pub login: Option<String>,
    /// The recorded answer of `agents status` the Agents page shows (a capture, a test).
    pub agents: Option<String>,
    /// The recorded answer of `update-check` the About and updates page shows (a capture, a test).
    pub updates: Option<String>,
    /// The recorded answer of `agent-remote status` the Phone access page shows (a capture, a test).
    pub phone: Option<String>,
    /// The recorded answer of `setup next` the setup window shows (a capture or a test).
    pub setup_answer: Option<String>,
    /// The recorded answer of `assist prepare` (and, with `assist_answer`, of `assist parse`): the capture opens Ask agent over the
    /// System page and, with an answer, clicks Send (a capture, a test).
    pub assist_prepared: Option<String>,
    pub assist_answer: Option<String>,
    /// The recorded answers of `profiles list` and `profiles show` the Learning page shows, and the group it opens (a capture, a test).
    pub learning_catalog: Option<String>,
    pub learning_detail: Option<String>,
    pub select_group: Option<String>,
    /// The recorded session (`gnome-no-tray`, `kde`, ...) the Permissions page shows (a capture, a test).
    pub permissions: Option<String>,
    pub typed: Option<String>,
    pub page: Option<Page>,
    pub appearance: Option<String>,
    pub screenshot: Option<String>,
    pub select: Option<i64>,
    /// Waiting jobs picked to move together (a capture).
    pub pick: Vec<i64>,
    pub size: Option<(i32, i32)>,
    pub icon_theme: Option<String>,
    pub hide_page: bool,
    /// Swaps the page for the placeholder the scaffold showed in its place (the "before" capture of a page).
    pub placeholder: bool,
    pub probe: bool,
    /// A login launch (the autostart entry, `autostart.rs`) starts with no window: the tray, or a notification, says it runs.
    pub background: bool,
    pub setup: bool,
    /// The Mac's `--open-window`: always show the window, even for a login launch.
    pub open_window: bool,
    /// Prints one line to standard output for each request the running app serves, so a test sees what reached it.
    pub log_requests: bool,
    /// Opens the keyboard shortcuts window (for its capture).
    pub shortcuts: bool,
    /// Panics with this message once the app is up, as a crash would (a test).
    pub panic: Option<String>,
    /// The folder of a recorded crash the window offers (a capture).
    pub crash: Option<String>,
}

pub const USAGE: &str = "Options: --background (no window at start), --setup (the setup window, with a fresh answer), --open-window (show the window), --page TITLE, --fixture FILE, --advice FILE and --settings FILE (the advice and the headroom that go with the fixture), --agents FILE (the recorded answer of `agents status` the Agents page shows), --updates FILE (the recorded answer of `update-check`), --phone FILE (the recorded answer of `agent-remote status` the Phone access page shows), --setup-answer FILE (the recorded answer of `setup next` the setup window shows), --assist-prepared FILE and --assist-answer FILE (the recorded answers of `assist prepare` and `assist parse` Ask agent shows over the System page), --permissions NAME (the recorded session the Permissions page shows: gnome-no-tray, gnome-tray, gnome-no-notifications, kde or other-no-tray), --login on|off|unavailable|turned-off|broken (the recorded login item), --typed-headroom memory|cpu=TEXT (text typed into that headroom once it is read), --appearance light|dark, --screenshot FILE (with --fixture), --select JOB_ID, --pick JOB_ID,JOB_ID, --size WIDTHxHEIGHT, --crash FOLDER (a recorded crash the window offers), --icon-theme NAME (a theme without the icons shows the bundled ones)";

impl Options {
    /// Reads a launch's arguments (without the program name). An option this app does not know, or one with no value, is an
    /// error: a second launch learns it from its own process, before anything is forwarded.
    pub fn parse(args: impl IntoIterator<Item = String>) -> Result<Self, String> {
        let mut options = Self::default();
        let mut args = args.into_iter();
        while let Some(arg) = args.next() {
            match arg.as_str() {
                BACKGROUND => {
                    options.background = true;
                    continue;
                }
                SETUP => {
                    options.setup = true;
                    continue;
                }
                "--open-window" => {
                    options.open_window = true;
                    continue;
                }
                "--debug-requests" => {
                    options.log_requests = true;
                    continue;
                }
                "--debug-shortcuts" => {
                    options.shortcuts = true;
                    continue;
                }
                _ => {}
            }
            let value = args.next();
            match (arg.as_str(), value) {
                ("--fixture", Some(value)) => options.fixture = Some(value),
                ("--advice", Some(value)) => options.advice = Some(value),
                ("--settings", Some(value)) => options.settings = Some(value),
                ("--login", Some(value)) => options.login = Some(value),
                ("--agents", Some(value)) => options.agents = Some(value),
                ("--updates", Some(value)) => options.updates = Some(value),
                ("--phone", Some(value)) => options.phone = Some(value),
                ("--setup-answer", Some(value)) => options.setup_answer = Some(value),
                ("--assist-prepared", Some(value)) => options.assist_prepared = Some(value),
                ("--assist-answer", Some(value)) => options.assist_answer = Some(value),
                ("--learning-catalog", Some(value)) => options.learning_catalog = Some(value),
                ("--learning-detail", Some(value)) => options.learning_detail = Some(value),
                ("--select-group", Some(value)) => options.select_group = Some(value),
                ("--permissions", Some(value)) => options.permissions = Some(value),
                ("--typed-headroom", Some(value)) => options.typed = Some(value),
                ("--page", Some(value)) => {
                    options.page = Some(Page::all().find(|page| page.title() == value).ok_or_else(
                        || {
                            let titles: Vec<_> = Page::all().map(Page::title).collect();
                            format!(
                                "unknown page {value:?}. The pages are {}",
                                titles.join(", ")
                            )
                        },
                    )?)
                }
                ("--appearance", Some(value)) => options.appearance = Some(value),
                ("--screenshot", Some(value)) => options.screenshot = Some(value),
                ("--icon-theme", Some(value)) => options.icon_theme = Some(value),
                ("--debug-hide-page", Some(_)) => options.hide_page = true,
                ("--debug-placeholder", Some(_)) => options.placeholder = true,
                ("--debug-probe", Some(_)) => options.probe = true,
                ("--debug-panic", Some(value)) => options.panic = Some(value),
                ("--crash", Some(value)) => options.crash = Some(value),
                ("--select", Some(value)) => options.select = value.parse::<i64>().ok(),
                ("--pick", Some(value)) => {
                    options.pick = value.split(',').filter_map(|id| id.parse().ok()).collect();
                }
                ("--size", Some(value)) => {
                    options.size = value
                        .split_once('x')
                        .and_then(|(w, h)| Some((w.parse::<i32>().ok()?, h.parse::<i32>().ok()?)));
                }
                _ => return Err(format!("unknown or incomplete option {arg}. {USAGE}")),
            }
        }
        if options.setup && options.page.is_some() {
            return Err("--setup and --page ask for different things; use one".into());
        }
        Ok(options)
    }

    pub fn request(&self) -> Request {
        match (self.setup, self.page) {
            (true, _) => Request::Setup,
            (false, Some(page)) => Request::Page(page),
            (false, None) => Request::Present,
        }
    }

    /// Whether the launch wants anything shown. A login launch (`--background`) that asks for nothing else does not: it starts
    /// the app with no window, and a login launch while the app already runs has nothing to add (so it is not even forwarded).
    pub fn shows_window(&self) -> bool {
        self.open_window || !(self.background && self.request() == Request::Present)
    }

    /// Whether the launch will show the main window. `--setup` shows the setup window only, so the main one is not expected, and
    /// background mode (notifications, the notice that the app runs) must not wait for it.
    pub fn shows_main_window(&self) -> bool {
        self.shows_window() && self.request() != Request::Setup
    }

    /// Whether the launch carries an option that only configures a new process (a fixture, a capture, a test hook).
    pub fn has_test_options(&self) -> bool {
        self.fixture.is_some()
            || self.advice.is_some()
            || self.settings.is_some()
            || self.login.is_some()
            || self.agents.is_some()
            || self.updates.is_some()
            || self.phone.is_some()
            || self.setup_answer.is_some()
            || self.assist_prepared.is_some()
            || self.assist_answer.is_some()
            || self.learning_catalog.is_some()
            || self.learning_detail.is_some()
            || self.select_group.is_some()
            || self.permissions.is_some()
            || self.typed.is_some()
            || self.appearance.is_some()
            || self.screenshot.is_some()
            || self.select.is_some()
            || !self.pick.is_empty()
            || self.size.is_some()
            || self.icon_theme.is_some()
            || self.hide_page
            || self.placeholder
            || self.probe
            || self.log_requests
            || self.shortcuts
            || self.panic.is_some()
            || self.crash.is_some()
    }

    /// The status to read: a recording with `--fixture`, else the `agent-heavy` beside the app. Only the running app needs it,
    /// so a second launch never looks for it.
    pub fn source(&self) -> Result<Source, String> {
        let read = |path: &str| {
            std::fs::read(path).map_err(|error| format!("cannot read {path}: {error}"))
        };
        match &self.fixture {
            Some(path) => Ok(Source::Fixture(
                read(path)?,
                self.advice.as_deref().map(read).transpose()?,
                self.settings.as_deref().map(read).transpose()?,
            )),
            // Without `agent-heavy` beside the app the window still opens, and the setup page says to reinstall (the build check
            // finds the file unreadable and asks again until it reads): a silent exit tells a person nothing.
            None => Ok(Source::Live(
                crate::client::Client::locate().unwrap_or_else(|error| {
                    eprintln!("agent-queue: {error}");
                    crate::client::Client::expected()
                }),
            )),
        }
    }
}

/// The launcher's startup id from a forwarded launch's platform data: the activation token (Wayland) or the startup-notification
/// id (X11), under the keys `GtkApplication` writes (`add_platform_data`, gtk/gtkapplication.c in 4.14 and later). A library
/// constructor in GDK reads `XDG_ACTIVATION_TOKEN` and `DESKTOP_STARTUP_ID` and unsets both before `main` runs, so the
/// environment holds neither; GTK 4.18 and later write the id from that copy, and 4.14 and 4.16 only from an open display
/// (`main.rs` opens one in a launch that finds the app running).
pub fn activation_of(platform_data: Option<&glib::Variant>) -> Option<String> {
    let data = glib::VariantDict::new(platform_data);
    ["activation-token", "desktop-startup-id"]
        .into_iter()
        .find_map(|key| data.lookup::<String>(key).ok().flatten())
        .filter(|id| !id.is_empty())
}

/// What a request did, in the words the request log prints. `activation` is the launcher's startup id, which is only reported:
/// `GtkApplication` has already given it to the display (`before_emit`, before the signal that brought the request here) and
/// `present()` uses it, so the window is not given it a second time (a Wayland token is single use).
pub fn serve(
    shell: &Rc<Shell>,
    request: Request,
    shows_window: bool,
    activation: Option<&str>,
) -> String {
    if !shows_window {
        return "background".into();
    }
    if matches!(request, Request::Job(_) | Request::Finished) {
        shell.decline_question();
    }
    if !matches!(request, Request::Present | Request::Setup) {
        shell.show_content();
    }
    let mut said = match request {
        Request::Present => "present".to_string(),
        Request::Page(page) => {
            shell.show(page);
            format!("page {}", page.title())
        }
        Request::Finished => {
            shell.show(Page::Queue);
            "finished".to_string()
        }
        Request::Job(id) => {
            shell.show(Page::Queue);
            if shell.has_job(id) {
                shell.open_detail(id);
                format!("job {id}")
            } else {
                format!("page Queue (job {id} is gone)")
            }
        }
        // The setup window is its own window: the main one stays as it is.
        Request::Setup => {
            shell.setup_window().open_asked();
            "setup".to_string()
        }
        Request::Settings => {
            let current = shell.current_page();
            let page = Page::SETTINGS
                .into_iter()
                .find(|page| page.title() == current)
                .unwrap_or(Page::General);
            if page.title() != current {
                shell.show(page);
            }
            format!("settings {}", page.title())
        }
    };
    if let Some(id) = activation {
        said = format!("{said} (activation {id})");
    }
    if request != Request::Setup {
        shell.window.present();
        // A person opening the app sees a refusal that is still standing, in front of the window they opened.
        shell.setup_window().opened_app();
    }
    // After `present`: a window that was never shown has no frame to lay the list out in.
    if request == Request::Finished {
        shell.reveal_finished();
    }
    said
}

#[cfg(test)]
mod tests {
    use super::*;

    fn parse(args: &[&str]) -> Result<Options, String> {
        Options::parse(args.iter().map(|a| (*a).to_string()))
    }

    #[test]
    fn a_launch_with_no_arguments_asks_for_the_window() {
        let options = parse(&[]).unwrap();
        assert_eq!(options.request(), Request::Present);
        assert!(options.shows_window());
    }

    #[test]
    fn a_login_launch_asks_for_nothing_unless_it_names_a_request() {
        let login = parse(&["--background"]).unwrap();
        assert!(!login.shows_window());
        // `--setup` and `--page` are asks: a login launch that carries one still shows the window for it.
        assert!(parse(&["--background", "--setup"]).unwrap().shows_window());
        assert!(
            parse(&["--background", "--page", "System"])
                .unwrap()
                .shows_window()
        );
    }

    #[test]
    fn the_macs_open_window_always_shows_the_window() {
        assert!(parse(&["--open-window"]).unwrap().shows_window());
        assert!(
            parse(&["--background", "--open-window"])
                .unwrap()
                .shows_window()
        );
        assert_eq!(
            parse(&["--open-window"]).unwrap().request(),
            Request::Present
        );
    }

    #[test]
    fn only_a_normal_launch_may_be_forwarded() {
        for args in [
            &[][..],
            &["--background"],
            &["--setup"],
            &["--open-window"],
            &["--page", "System"],
        ] {
            assert!(!parse(args).unwrap().has_test_options(), "{args:?}");
        }
        for args in [
            &["--fixture", "f.json"][..],
            &["--screenshot", "p.png"],
            &["--advice", "a.json"],
            &["--settings", "s.json"],
            &["--login", "on"],
            &["--agents", "a.json"],
            &["--updates", "u.json"],
            &["--phone", "p.json"],
            &["--setup-answer", "s.json"],
            &["--assist-prepared", "a.json"],
            &["--assist-answer", "a.json"],
            &["--learning-catalog", "c.json"],
            &["--learning-detail", "d.json"],
            &["--select-group", "g"],
            &["--permissions", "kde"],
            &["--typed-headroom", "memory=5"],
            &["--appearance", "dark"],
            &["--select", "1"],
            &["--pick", "1,2"],
            &["--size", "1x1"],
            &["--icon-theme", "x"],
            &["--debug-hide-page", "y"],
            &["--debug-placeholder", "y"],
            &["--debug-probe", "y"],
            &["--debug-requests"],
            &["--debug-shortcuts"],
        ] {
            assert!(parse(args).unwrap().has_test_options(), "{args:?}");
        }
    }

    #[test]
    fn the_launchers_startup_id_is_the_token_first() {
        let data = |pairs: &[(&str, &str)]| {
            let dict = glib::VariantDict::new(None);
            for (key, value) in pairs {
                dict.insert(key, value);
            }
            dict.end()
        };
        assert_eq!(activation_of(None), None);
        assert_eq!(activation_of(Some(&data(&[]))), None);
        assert_eq!(
            activation_of(Some(&data(&[("desktop-startup-id", "x11-id")]))).as_deref(),
            Some("x11-id")
        );
        assert_eq!(
            activation_of(Some(&data(&[
                ("desktop-startup-id", "x11-id"),
                ("activation-token", "token")
            ])))
            .as_deref(),
            Some("token")
        );
        assert_eq!(
            activation_of(Some(&data(&[("activation-token", "")]))),
            None
        );
    }

    #[test]
    fn a_setup_launch_expects_no_main_window() {
        assert!(parse(&[]).unwrap().shows_main_window());
        assert!(parse(&["--page", "Queue"]).unwrap().shows_main_window());
        assert!(!parse(&["--setup"]).unwrap().shows_main_window());
        assert!(!parse(&["--background"]).unwrap().shows_main_window());
        // Both still ask for a window to show.
        assert!(parse(&["--setup"]).unwrap().shows_window());
    }

    #[test]
    fn setup_and_pages_are_requests() {
        assert_eq!(parse(&["--setup"]).unwrap().request(), Request::Setup);
        assert_eq!(
            parse(&["--page", "Phone access"]).unwrap().request(),
            Request::Page(Page::PhoneAccess)
        );
    }

    #[test]
    fn what_cannot_be_served_is_refused_in_words() {
        assert!(
            parse(&["--page", "Nowhere"])
                .unwrap_err()
                .contains("The pages are Queue")
        );
        assert!(parse(&["--setup", "--page", "Queue"]).is_err());
        assert!(parse(&["--nonsense"]).unwrap_err().contains("--nonsense"));
        assert!(parse(&["--page"]).is_err());
    }

    #[test]
    fn the_options_of_a_capture_do_not_become_requests() {
        let options = parse(&[
            "--fixture",
            "f.json",
            "--size",
            "1400x800",
            "--select",
            "7",
            "--appearance",
            "dark",
        ])
        .unwrap();
        assert_eq!(options.request(), Request::Present);
        assert_eq!(options.size, Some((1400, 800)));
        assert_eq!(options.select, Some(7));
    }
}
