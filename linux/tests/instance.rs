//! One app per user, with the real binary (spec section 2, "Single instance and reopen"): the first launch is the running app and
//! every later launch forwards what it asks for and exits. Each test runs its own private session bus, so nothing here touches
//! the host's, and waits on what the running app prints (`--debug-requests`, one line per request it serves), never on time.
//! The app needs a display (CI runs the tests under Xvfb).

use std::io::{BufRead, BufReader, Read};
use std::path::Path;
use std::process::{Child, Command, Stdio};
use std::sync::mpsc::{Receiver, RecvTimeoutError, channel};
use std::sync::{Mutex, MutexGuard};
use std::time::Duration;

/// A step that never ends is a failure that says what it awaited, not a hung job. A passing run never waits this long.
const WATCHDOG: Duration = Duration::from_secs(90);

/// One run at a time: each starts two GTK processes, and the container is small.
static ONE_AT_A_TIME: Mutex<()> = Mutex::new(());

fn serial() -> MutexGuard<'static, ()> {
    ONE_AT_A_TIME
        .lock()
        .unwrap_or_else(|poisoned| poisoned.into_inner())
}

/// A private session bus, stopped when it goes out of scope.
struct Bus {
    daemon: Child,
    address: String,
    dir: std::path::PathBuf,
}

impl Bus {
    fn start(name: &str) -> Self {
        let mut daemon = Command::new("dbus-daemon")
            .args(["--session", "--nofork", "--print-address=1", "--nopidfile"])
            .stdout(Stdio::piped())
            .spawn()
            .expect("dbus-daemon (the dbus package) starts");
        let mut address = String::new();
        BufReader::new(daemon.stdout.take().expect("stdout"))
            .read_line(&mut address)
            .expect("the bus prints its address");
        let dir = std::env::temp_dir().join(format!(
            "agent-queue-instance-{name}-{}",
            std::process::id()
        ));
        std::fs::create_dir_all(&dir).unwrap();
        Self {
            daemon,
            address: address.trim().to_string(),
            dir,
        }
    }
}

impl Drop for Bus {
    fn drop(&mut self) {
        let _ = self.daemon.kill();
        let _ = self.daemon.wait();
        let _ = std::fs::remove_dir_all(&self.dir);
    }
}

fn command(bus_address: &str, dir: &Path, args: &[&str]) -> Command {
    let mut command = Command::new(env!("CARGO_BIN_EXE_agent-queue"));
    command
        .args(args)
        .env("DBUS_SESSION_BUS_ADDRESS", bus_address)
        .env("XDG_CONFIG_HOME", dir.join("config"))
        .env("XDG_RUNTIME_DIR", dir)
        .env("XDG_STATE_HOME", dir.join("state"))
        .env("GSK_RENDERER", "cairo")
        .env("GTK_A11Y", "none")
        // A debug build honors this; the live app must look only beside itself, where a test build has no `agent-heavy`.
        .env_remove("AGENT_QUEUE_HEAVY");
    command
}

/// The running app: its request log arrives on `lines`, and it is killed when it goes out of scope.
struct Running {
    child: Child,
    lines: Receiver<String>,
}

impl Running {
    fn start(bus: &Bus, extra: &[&str]) -> Self {
        let fixture =
            Path::new(env!("CARGO_MANIFEST_DIR")).join("../native/tests/fixtures/queue.json");
        Self::start_on(bus, Some(&fixture), extra)
    }

    /// The live app: no recording, so it looks for `agent-heavy` beside itself.
    fn start_live(bus: &Bus, extra: &[&str]) -> Self {
        Self::start_on(bus, None, extra)
    }

    fn start_on(bus: &Bus, fixture: Option<&Path>, extra: &[&str]) -> Self {
        let mut args = vec!["--debug-requests"];
        if let Some(fixture) = fixture {
            args.extend(["--fixture", fixture.to_str().unwrap()]);
        }
        args.extend_from_slice(extra);
        let mut child = command(&bus.address, &bus.dir, &args)
            .stdout(Stdio::piped())
            .spawn()
            .expect("the app starts");
        let mut stdout = child.stdout.take().expect("stdout");
        let (send, lines) = channel();
        std::thread::spawn(move || {
            let mut text = String::new();
            let mut reader = BufReader::new(&mut stdout);
            while reader.read_line(&mut text).is_ok_and(|n| n > 0) {
                let _ = send.send(text.trim_end().to_string());
                text.clear();
            }
            let mut rest = String::new();
            let _ = stdout.read_to_string(&mut rest);
        });
        Self { child, lines }
    }

    /// The next thing the running app says it did.
    fn next(&mut self, awaiting: &str) -> String {
        match self.lines.recv_timeout(WATCHDOG) {
            Ok(line) => line,
            Err(RecvTimeoutError::Timeout) => panic!("the running app never said: {awaiting}"),
            Err(RecvTimeoutError::Disconnected) => {
                let status = self.child.try_wait().ok().flatten();
                panic!("the running app ended ({status:?}) before it said: {awaiting}")
            }
        }
    }

    fn is_running(&mut self) -> bool {
        self.child
            .try_wait()
            .expect("the app can be asked")
            .is_none()
    }
}

impl Drop for Running {
    fn drop(&mut self) {
        let _ = self.child.kill();
        let _ = self.child.wait();
    }
}

/// Runs a launch to its end and returns its status and what it printed on standard error. A launch that never ends (a
/// regression that leaves the app running, or a forward nobody answers) is killed and fails saying what was awaited: the wait
/// is on the process's own end, with the watchdog only for the failing case.
fn finish(mut command: Command, awaiting: &str) -> (std::process::ExitStatus, String) {
    let child = command
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .spawn()
        .expect("the launch runs");
    let pid = child.id();
    let (send, ended) = channel();
    std::thread::spawn(move || {
        let _ = send.send(child.wait_with_output());
    });
    match ended.recv_timeout(WATCHDOG) {
        Ok(output) => {
            let output = output.expect("the launch can be waited for");
            (
                output.status,
                String::from_utf8_lossy(&output.stderr).into_owned(),
            )
        }
        Err(_) => {
            // SAFETY: the process was started above and its wait is still pending, so the pid is still its own.
            unsafe { libc::kill(pid as i32, libc::SIGKILL) };
            panic!("the launch never ended: {awaiting}")
        }
    }
}

fn launch(bus: &Bus, args: &[&str]) -> (std::process::ExitStatus, String) {
    launch_with(bus, args, &[])
}

fn launch_with(
    bus: &Bus,
    args: &[&str],
    env: &[(&str, &str)],
) -> (std::process::ExitStatus, String) {
    let mut launch = command(&bus.address, &bus.dir, args);
    launch.envs(env.iter().copied());
    finish(launch, &format!("agent-queue {}", args.join(" ")))
}

/// What the running app answers to a command line sent straight to it over D-Bus, as a launch that skipped its own checks
/// would: `org.gtk.Application.CommandLine` with these arguments (the first is the program's name). The test stands in for
/// the launching process: it serves the `org.gtk.private.CommandLine` object GLib calls back to print what the running app
/// says to the launcher, so what a terminal would read is read here. Returns the exit status and what was printed to the
/// launcher's standard error.
fn forward(bus: &Bus, args: &[&str]) -> (i32, Vec<String>) {
    use futures_lite::future::or;
    use gtk::gio;
    use gtk::glib::{self, prelude::ToVariant};
    const PRIVATE: &str = r#"<node><interface name="org.gtk.private.CommandLine">
        <method name="Print"><arg type="s" direction="in"/></method>
        <method name="PrintError"><arg type="s" direction="in"/></method>
    </interface></node>"#;
    const PATH: &str = "/io/went/AgentQueue/CommandLine/1";
    let connection = gio::DBusConnection::for_address_sync(
        &bus.address,
        gio::DBusConnectionFlags::AUTHENTICATION_CLIENT
            | gio::DBusConnectionFlags::MESSAGE_BUS_CONNECTION,
        None,
        gio::Cancellable::NONE,
    )
    .expect("the test joins the private bus");
    let (printed, errors) = async_channel::unbounded::<String>();
    let info = gio::DBusNodeInfo::for_xml(PRIVATE).expect("the private interface");
    let interface = info
        .lookup_interface("org.gtk.private.CommandLine")
        .expect("the interface");
    let _registered = connection
        .register_object(PATH, &interface)
        .method_call(move |_, _, _, _, method, parameters, invocation| {
            if method == "PrintError" {
                let text = parameters.child_value(0);
                let _ = printed.send_blocking(text.str().unwrap_or_default().to_string());
            }
            invocation.return_value(None);
        })
        .build()
        .expect("the launcher's object");
    let arguments: Vec<Vec<u8>> = args
        .iter()
        .map(|a| a.bytes().chain(Some(0)).collect())
        .collect();
    let parameters = glib::Variant::tuple_from_iter([
        glib::variant::ObjectPath::try_from(PATH)
            .unwrap()
            .to_variant(),
        arguments.to_variant(),
        glib::VariantDict::new(None).end(),
    ]);
    // The main context runs while the call is out, so the callback above is served; a running app that never answers is a
    // failure that says so.
    let watchdog = async {
        glib::timeout_future_seconds(WATCHDOG.as_secs() as u32).await;
        panic!("the running app never answered the command line");
    };
    let context = glib::MainContext::default();
    let call = connection.call_future(
        Some("io.went.AgentQueue"),
        "/io/went/AgentQueue",
        "org.gtk.Application",
        "CommandLine",
        Some(&parameters),
        None,
        gio::DBusCallFlags::NONE,
        -1,
    );
    let reply = context.block_on(or(
        async { call.await.expect("the running app answers") },
        watchdog,
    ));
    let status = reply.child_value(0).get::<i32>().expect("an exit status");
    let mut said = Vec::new();
    // A refusal prints before it answers; the print arrives on its own event, so a non-zero status waits for it.
    if status != 0 {
        let watchdog = async {
            glib::timeout_future_seconds(WATCHDOG.as_secs() as u32).await;
            panic!("the running app refused but told the launcher nothing");
        };
        said.push(context.block_on(or(
            async { errors.recv().await.expect("the launcher's object is open") },
            watchdog,
        )));
    }
    while let Ok(more) = errors.try_recv() {
        said.push(more);
    }
    (status, said)
}

#[test]
fn a_second_launch_reaches_the_app_that_is_open_and_asks_it_for_what_it_wants() {
    let _one = serial();
    let bus = Bus::start("open");
    let mut app = Running::start(&bus, &[]);
    assert_eq!(app.next("its own launch"), "request: present");

    // No arguments: the window comes forward. The second launch ends with the running app's own success.
    let (status, errors) = launch(&bus, &[]);
    assert!(status.success(), "{status:?}: {errors}");
    assert_eq!(app.next("the second launch"), "request: present");

    // A page, and the setup window, are served by the app that is running, not by a second one.
    let (status, errors) = launch(&bus, &["--page", "Scheduling"]);
    assert!(status.success(), "{status:?}: {errors}");
    assert_eq!(app.next("--page Scheduling"), "request: page Scheduling");
    let (status, errors) = launch(&bus, &["--setup"]);
    assert!(status.success(), "{status:?}: {errors}");
    assert_eq!(app.next("--setup"), "request: setup");
    assert!(app.is_running(), "the first app is still the one running");
}

/// The program is missing (a test build has none beside it): the app does not exit silently, it opens and serves its requests, and the
/// setup page (which the manager tests show it gets) says what to do.
#[test]
fn an_app_started_without_agent_heavy_still_opens_and_is_served() {
    let _one = serial();
    let bus = Bus::start("noheavy");
    let mut app = Running::start_live(&bus, &[]);
    assert_eq!(app.next("its own launch"), "request: present");
    let (status, errors) = launch(&bus, &["--setup"]);
    assert!(status.success(), "{status:?}: {errors}");
    assert_eq!(app.next("--setup"), "request: setup");
    assert!(
        app.is_running(),
        "the app did not exit for want of agent-heavy"
    );
}

#[test]
fn a_login_launch_runs_without_a_window_and_a_later_launch_shows_it() {
    let _one = serial();
    let bus = Bus::start("login");
    let mut app = Running::start(&bus, &["--background"]);
    assert_eq!(app.next("its own login launch"), "request: background");

    // A second login launch has nothing to show: it ends at once and reaches no one. The launch after it is the next thing
    // the app serves, which it could not be if the login launch had been forwarded.
    let (status, errors) = launch(&bus, &["--background"]);
    assert!(status.success(), "{status:?}: {errors}");
    let (status, errors) = launch(&bus, &[]);
    assert!(status.success(), "{status:?}: {errors}");
    assert_eq!(
        app.next("the launch after the login launch"),
        "request: present"
    );
    // A login launch that names something to show is served.
    let (status, errors) = launch(&bus, &["--background", "--page", "General"]);
    assert!(status.success(), "{status:?}: {errors}");
    assert_eq!(
        app.next("a login launch with a page"),
        "request: page General"
    );
    assert!(app.is_running());
}

#[test]
fn a_launch_the_app_cannot_understand_is_refused_where_it_was_made() {
    let _one = serial();
    let bus = Bus::start("refused");
    let mut app = Running::start(&bus, &[]);
    assert_eq!(app.next("its own launch"), "request: present");
    let (status, errors) = launch(&bus, &["--page", "Nowhere"]);
    assert_eq!(status.code(), Some(2), "{errors}");
    assert!(errors.contains("unknown page"), "{errors}");
    // The refused launch reached no one: the next request is the next thing the app serves.
    let (status, errors) = launch(&bus, &["--page", "System"]);
    assert!(status.success(), "{errors}");
    assert_eq!(
        app.next("the launch after the refused one"),
        "request: page System"
    );
}

#[test]
fn without_a_session_bus_the_app_says_so_and_does_not_start() {
    let _one = serial();
    let dir = std::env::temp_dir().join(format!("agent-queue-nobus-{}", std::process::id()));
    std::fs::create_dir_all(&dir).unwrap();
    let missing = format!("unix:path={}", dir.join("no-bus").display());
    let fixture = Path::new(env!("CARGO_MANIFEST_DIR")).join("../native/tests/fixtures/queue.json");
    let (status, errors) = finish(
        command(&missing, &dir, &["--fixture", fixture.to_str().unwrap()]),
        "the app started without a session bus",
    );
    std::fs::remove_dir_all(&dir).ok();
    assert_eq!(status.code(), Some(1), "{errors}");
    assert!(errors.contains("no session bus"), "{errors}");
}

#[test]
fn the_launchers_startup_id_and_the_macs_open_window_reach_the_running_app() {
    let _one = serial();
    let bus = Bus::start("startup-id");
    let mut app = Running::start(&bus, &["--background"]);
    assert_eq!(app.next("its own login launch"), "request: background");

    // The id a launcher hands a second launch (an activation token on Wayland, a startup-notification id on X11) reaches the
    // running app in the platform data GTK forwards (GTK 4.14 and 4.16 only with a display open in the launch).
    let (status, errors) = launch_with(&bus, &[], &[("XDG_ACTIVATION_TOKEN", "test-token")]);
    assert!(status.success(), "{status:?}: {errors}");
    assert_eq!(
        app.next("a launch with a token"),
        "request: present (activation test-token)"
    );
    let (status, errors) = launch_with(&bus, &[], &[("DESKTOP_STARTUP_ID", "test-x11-id")]);
    assert!(status.success(), "{status:?}: {errors}");
    assert_eq!(
        app.next("a launch with a startup id"),
        "request: present (activation test-x11-id)"
    );
    // The Mac's `--open-window` shows the window even from a login launch.
    let (status, errors) = launch(&bus, &["--background", "--open-window"]);
    assert!(status.success(), "{status:?}: {errors}");
    assert_eq!(app.next("--open-window"), "request: present");
}

#[test]
fn a_running_app_is_never_configured_by_a_launch() {
    let _one = serial();
    let bus = Bus::start("test-options");
    let mut app = Running::start(&bus, &[]);
    assert_eq!(app.next("its own launch"), "request: present");
    let fixture = Path::new(env!("CARGO_MANIFEST_DIR")).join("../native/tests/fixtures/queue.json");
    let picture = bus.dir.join("never-written.png");

    // The launching side refuses first, in words, and nothing is forwarded.
    let (status, errors) = launch(
        &bus,
        &[
            "--fixture",
            fixture.to_str().unwrap(),
            "--screenshot",
            picture.to_str().unwrap(),
        ],
    );
    assert_eq!(status.code(), Some(2), "{errors}");
    assert!(errors.contains("already running"), "{errors}");
    assert!(
        !errors.contains("the running app refused"),
        "the launching side refused it before anything was forwarded: {errors}"
    );
    assert!(!picture.exists());

    // And the running app refuses the same line when it is sent to it directly, whoever sent it.
    let (status, said) = forward(
        &bus,
        &[
            "agent-queue",
            "--fixture",
            fixture.to_str().unwrap(),
            "--screenshot",
            picture.to_str().unwrap(),
        ],
    );
    assert_eq!(status, 2);
    assert!(!picture.exists(), "a forwarded line writes no file");
    // The launcher's terminal reads the running app's own words for it, not the launching side's.
    let told = said.join("");
    assert!(
        told.contains("the running app refused this launch"),
        "{told}"
    );
    assert!(told.contains("test option"), "{told}");
    assert!(!told.contains("already running"), "{told}");
    let (status, said) = forward(&bus, &["agent-queue", "--page", "Nowhere"]);
    assert_eq!(status, 2);
    assert!(said.join("").contains("unknown page"), "{said:?}");

    // Neither reached the window: the next request is the next thing the app serves.
    let (status, said) = forward(&bus, &["agent-queue", "--page", "System"]);
    assert_eq!((status, said.len()), (0, 0));
    assert_eq!(app.next("a forwarded page"), "request: page System");
}

/// Go's own attention state (`invalidDrainFile` in `status-variants.json`) as a status file of its own, in the bus's directory.
fn attention_fixture(bus: &Bus) -> std::path::PathBuf {
    let variants: serde_json::Value = serde_json::from_slice(
        &std::fs::read(
            Path::new(env!("CARGO_MANIFEST_DIR"))
                .join("../native/tests/fixtures/status-variants.json"),
        )
        .expect("status-variants.json"),
    )
    .expect("status-variants.json parses");
    let path = bus.dir.join("attention.json");
    std::fs::write(
        &path,
        serde_json::to_vec(&variants["invalidDrainFile"]).unwrap(),
    )
    .unwrap();
    path
}

#[test]
fn a_state_that_needs_attention_is_a_notification_while_nothing_shows_it_and_the_window_takes_it_back()
 {
    let _one = serial();
    let bus = Bus::start("attention-background");
    let fixture = attention_fixture(&bus);
    // A login launch has no window, and the private bus has no tray host: background mode. The queue needs attention from the
    // first reading, so the one notification is sent, with the Queue page as what it opens. Which of the two lines comes first
    // is the app's own order, so both are awaited.
    let mut app = Running::start_on(&bus, Some(&fixture), &["--background"]);
    let mut first = [app.next("its login launch"), app.next("the notification")];
    first.sort();
    assert_eq!(
        first,
        [
            "request: background",
            "request: notification queue-attention opens page Queue"
        ]
    );
    // The window appears: the notification is withdrawn (said before the request, which is told once the window is up).
    let (status, errors) = launch(&bus, &["--open-window"]);
    assert!(status.success(), "{status:?}: {errors}");
    assert_eq!(
        app.next("the notification taken back"),
        "request: notification queue-attention withdrawn"
    );
    assert_eq!(app.next("--open-window"), "request: present");
}

#[test]
fn a_launch_that_shows_the_window_sends_no_notification() {
    let _one = serial();
    let bus = Bus::start("attention-window");
    let fixture = attention_fixture(&bus);
    let mut app = Running::start_on(&bus, Some(&fixture), &[]);
    assert_eq!(app.next("its own launch"), "request: present");
    // The next thing the app says is the next request it serves: a notification sent before it would be said first.
    let (status, errors) = launch(&bus, &["--page", "Scheduling"]);
    assert!(status.success(), "{status:?}: {errors}");
    assert_eq!(app.next("--page Scheduling"), "request: page Scheduling");
}

#[test]
fn a_panic_writes_one_entry_without_its_message() {
    let _one = serial();
    let bus = Bus::start("panic");
    let planted = [
        "jdoe",
        "jdoe-laptop",
        "secret",
        "/srv/jdoe/secret",
        "ghp_0123456789abcdef",
    ];
    let message = planted.join(" ");
    // Live, so that it keeps a crash: a recording's run does not. There is no `agent-heavy` beside a test build.
    let mut app = Running::start_live(&bus, &["--debug-panic", &message]);
    // The output closes when the app ends.
    loop {
        match app.lines.recv_timeout(WATCHDOG) {
            Ok(_) => {}
            Err(RecvTimeoutError::Disconnected) => break,
            Err(RecvTimeoutError::Timeout) => panic!("the app never crashed"),
        }
    }
    assert!(!app.child.wait().expect("the app ends").success());
    let state = bus.dir.join("state/agent-queue");
    let read = |name: &str| std::fs::read_to_string(state.join(name)).expect(name);
    assert!(
        read("crash.log").contains(&message),
        "the local text has it"
    );
    let entry = read("crash.json");
    for secret in planted {
        assert!(!entry.contains(secret), "{secret} in {entry}");
    }
    // The real backtrace of this build, and the place in this crate that panicked.
    let crash = agent_queue::report::Store::at(state.clone())
        .pending()
        .expect("a crash to offer");
    assert!(
        crash
            .location
            .as_deref()
            .is_some_and(|at| at.starts_with("src/main.rs:")),
        "{crash:?}"
    );
    assert!(
        crash.functions.iter().any(|name| name.contains("::main")),
        "{crash:?}"
    );
}
