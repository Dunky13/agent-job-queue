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
        .env("GSK_RENDERER", "cairo")
        .env("GTK_A11Y", "none");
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
        let mut args = vec!["--fixture", fixture.to_str().unwrap(), "--debug-requests"];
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

/// A later launch: runs to its end and returns its status and what it printed on standard error.
fn launch(bus: &Bus, args: &[&str]) -> (std::process::ExitStatus, String) {
    let output = command(&bus.address, &bus.dir, args)
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .output()
        .expect("the launch runs");
    (
        output.status,
        String::from_utf8_lossy(&output.stderr).into_owned(),
    )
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
    let output = command(&missing, &dir, &["--fixture", fixture.to_str().unwrap()])
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .output()
        .expect("the app runs");
    let errors = String::from_utf8_lossy(&output.stderr);
    std::fs::remove_dir_all(&dir).ok();
    assert_eq!(output.status.code(), Some(1), "{errors}");
    assert!(errors.contains("no session bus"), "{errors}");
}
