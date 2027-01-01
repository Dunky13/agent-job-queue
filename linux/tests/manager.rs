//! The supervisor manager against a stand-in `agent-heavy`: relaunch on the throttle, the build pin
//! before every attempt, Retry for the app's own failures, and nothing launched after Quit.
//! (The real Go `supervise` is exercised in tests/supervise.rs.)

use agent_queue::client::Client;
use agent_queue::setup::{Found, Kind, Outcome, Reinstall};
use agent_queue::supervisor::{
    self, Handle, STOPPED_UNEXPECTEDLY, Settings, UNREADABLE_BUILD, Update, View, changed_build,
};
use async_channel::Receiver;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::sync::OnceLock;
use std::thread::JoinHandle;
use std::time::{Duration, Instant};

/// The first `supervise` exits at once; every later one reaches ready and stays until its input closes.
const EXIT_THEN_STAY: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup) echo '{"schemaVersion":1,"action":"none"}' ;;
  version) cat "$dir/build" ;;
  supervise)
    count=$(wc -l < "$dir/launches" 2>/dev/null || echo 0)
    echo launched $(date +%s%N) >> "$dir/launches"
    echo '{"type":"startup","state":"starting"}'
    if [ "$count" -ge 1 ]; then
      echo '{"type":"startup","state":"ready"}'
      while read -r command; do case "$command" in *'"stop"'*) break ;; esac; done
    fi
    ;;
esac
"#;

/// Like `EXIT_THEN_STAY`, but the first launch also replaces the build on disk, as an update does
/// while the app runs: the pin before the relaunch must see it, with no help from the test.
const UPDATE_DURING_THE_FIRST_RUN: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup) echo '{"schemaVersion":1,"action":"none"}' ;;
  version) cat "$dir/build" ;;
  supervise)
    count=$(wc -l < "$dir/launches" 2>/dev/null || echo 0)
    echo launched >> "$dir/launches"
    echo '{"type":"startup","state":"starting"}'
    if [ "$count" -ge 1 ]; then
      echo '{"type":"startup","state":"ready"}'
      while read -r command; do case "$command" in *'"stop"'*) break ;; esac; done
    else
      echo 8 > "$dir/build"
    fi
    ;;
esac
"#;

/// Every launch exits at once.
const ALWAYS_EXITS: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup) echo '{"schemaVersion":1,"action":"none"}' ;;
  version) cat "$dir/build" ;;
  supervise)
    echo launched >> "$dir/launches"
    echo '{"type":"startup","state":"starting"}'
    ;;
esac
"#;

/// The build check waits on two FIFOs the test owns: it says it is inside the check, then blocks until the
/// test releases it. Quit can then be sent at exactly that point.
const BLOCKED_BUILD_CHECK: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup) echo '{"schemaVersion":1,"action":"none"}' ;;
  version) echo checking > "$dir/at-check"; read go < "$dir/release"; cat "$dir/build" ;;
  supervise) echo launched >> "$dir/launches" ;;
esac
"#;

/// Setup first says `install`, which `setup` completes; only then does `supervise` start.
const SETUP_THEN_LAUNCH: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup)
    if [ "$2" = next ]; then
      if [ -e "$dir/done" ]; then echo '{"schemaVersion":1,"action":"none"}'; else echo '{"schemaVersion":1,"action":"install","reason":"Setting up"}'; fi
    else
      echo setup >> "$dir/steps"; touch "$dir/done"
    fi ;;
  version) cat "$dir/build" ;;
  supervise)
    echo launched >> "$dir/launches"
    echo '{"type":"startup","state":"starting"}'
    echo '{"type":"startup","state":"ready"}'
    while read -r command; do case "$command" in *'"stop"'*) break ;; esac; done
    ;;
esac
"#;

/// Setup says a job must finish first: nothing launches, and the reason is the failure shown.
const SETUP_WAITS: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup) echo '{"schemaVersion":1,"action":"wait","reason":"Waiting for a job"}' ;;
  version) cat "$dir/build" ;;
  supervise) echo launched >> "$dir/launches" ;;
esac
"#;

/// Setup waits on two FIFOs the test owns, as the build check does: Quit can be sent while it runs.
const BLOCKED_SETUP: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup) echo checking > "$dir/at-setup"; read go < "$dir/release-setup"; echo '{"schemaVersion":1,"action":"none"}' ;;
  version) cat "$dir/build" ;;
  supervise) echo launched >> "$dir/launches" ;;
esac
"#;

/// Setup refuses (a requirement) until the test creates `cleared`. Every question is counted, and one whose number has a FIFO pair
/// (`at-N`, `release-N`) made by the test waits on it, so the test can be exactly inside that question.
const SETUP_ASKS: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup)
    echo q >> "$dir/asks"
    n=$(wc -l < "$dir/asks")
    if [ -p "$dir/at-$n" ]; then echo inside > "$dir/at-$n"; read go < "$dir/release-$n"; fi
    if [ -e "$dir/cleared" ]; then
      echo '{"schemaVersion":1,"action":"none"}'
    else
      echo '{"schemaVersion":1,"action":"ask","reason":"Review it","issues":[{"id":"queue-holder","title":"Review the running queue process","detail":"Quit that process.","actions":[]}]}'
    fi ;;
  version) cat "$dir/build" ;;
  supervise)
    echo launched >> "$dir/launches"
    echo '{"type":"startup","state":"starting"}'
    echo '{"type":"startup","state":"ready"}'
    while read -r command; do case "$command" in *'"stop"'*) break ;; esac; done
    ;;
esac
"#;

/// Setup refuses while the test has created `refuse`, and is sound otherwise; `supervise` stays up.
const SETUP_FLIPS: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup)
    if [ -e "$dir/refuse" ]; then
      echo '{"schemaVersion":1,"action":"ask","reason":"Review it","issues":[{"id":"queue-holder","title":"Review the running queue process","detail":"Quit that process.","actions":[]}]}'
    else echo '{"schemaVersion":1,"action":"none"}'; fi ;;
  version) cat "$dir/build" ;;
  supervise)
    echo launched >> "$dir/launches"
    echo '{"type":"startup","state":"starting"}'
    echo '{"type":"startup","state":"ready"}'
    while read -r command; do case "$command" in *'"stop"'*) break ;; esac; done
    ;;
esac
"#;

/// Setup is sound; the second question waits on `at-2` and `release-2` when the test made them, and `supervise` answers each command
/// it is sent with a status line.
const SETUP_UP_SLOW: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup)
    echo q >> "$dir/asks"
    n=$(wc -l < "$dir/asks")
    if [ -p "$dir/at-$n" ]; then
      if [ -p "$dir/alive" ]; then exec 3>"$dir/alive"; fi
      echo inside > "$dir/at-$n"; read go < "$dir/release-$n"
    fi
    echo '{"schemaVersion":1,"action":"none"}' ;;
  version) cat "$dir/build" ;;
  supervise)
    echo launched >> "$dir/launches"
    echo '{"type":"startup","state":"starting"}'
    echo '{"type":"startup","state":"ready"}'
    while read line; do case "$line" in *'"stop"'*) break ;; esac; echo '{"type":"startup","state":"failed","message":"nudged"}'; done
    ;;
esac
"#;

/// Setup refuses once the first launch has been made, and the first launch ends at once: the helpers crash, then a refusal.
const CRASH_THEN_REFUSE: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup)
    if [ -e "$dir/launches" ]; then
      echo '{"schemaVersion":1,"action":"ask","reason":"Review it"}'
    else echo '{"schemaVersion":1,"action":"none"}'; fi ;;
  version) cat "$dir/build" ;;
  supervise) echo launched >> "$dir/launches"; echo '{"type":"startup","state":"ready"}' ;;
esac
"#;

/// The second question may be held; the helpers end when they are sent a command, as a crash would.
const SETUP_UP_CRASH: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup)
    echo q >> "$dir/asks"
    n=$(wc -l < "$dir/asks")
    if [ -p "$dir/at-$n" ]; then echo inside > "$dir/at-$n"; read go < "$dir/release-$n"; fi
    echo '{"schemaVersion":1,"action":"none"}' ;;
  version) cat "$dir/build" ;;
  supervise)
    echo launched >> "$dir/launches"
    echo '{"type":"startup","state":"starting"}'
    echo '{"type":"startup","state":"ready"}'
    read line
    ;;
esac
"#;

/// Setup refuses for a different reason each time it is asked.
const SETUP_ALTERNATES: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup)
    echo q >> "$dir/asks"
    n=$(wc -l < "$dir/asks")
    echo '{"schemaVersion":1,"action":"ask","reason":"Reason '$((n % 2))'"}' ;;
  version) cat "$dir/build" ;;
esac
"#;

/// Setup fails with a sentence.
const SETUP_FAILS: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup) echo boom >&2; exit 1 ;;
  version) cat "$dir/build" ;;
esac
"#;

/// Setup is sound and removes the program, so that the launch that follows cannot start it.
const LAUNCH_FAILS: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup) rm -f "$0"; echo '{"schemaVersion":1,"action":"none"}' ;;
  version) cat "$dir/build" ;;
esac
"#;

/// Setup is sound, and the first launch ends at once: the helpers stop by themselves.
const STARTS_THEN_STOPS: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup) echo '{"schemaVersion":1,"action":"none"}' ;;
  version) cat "$dir/build" ;;
  supervise) echo '{"type":"startup","state":"ready"}' ;;
esac
"#;

/// Setup is sound, and the first question waits on two FIFOs the test owns: the manager is busy while the test asks again.
const SETUP_BUSY: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup)
    echo q >> "$dir/asks"
    if [ "$(wc -l < "$dir/asks")" -eq 1 ]; then echo busy > "$dir/at-first"; read go < "$dir/release-first"; fi
    echo '{"schemaVersion":1,"action":"none"}' ;;
  version) cat "$dir/build" ;;
  supervise)
    echo launched >> "$dir/launches"
    echo '{"type":"startup","state":"starting"}'
    echo '{"type":"startup","state":"ready"}'
    while read -r command; do case "$command" in *'"stop"'*) break ;; esac; done
    ;;
esac
"#;

/// Every stand-in is written once, before any test spawns anything: a script written while another
/// thread forks leaks its open file into that child, and Linux then refuses to run it.
const SCENARIOS: &[(&str, &str)] = &[
    ("restart", EXIT_THEN_STAY),
    ("pin", UPDATE_DURING_THE_FIRST_RUN),
    ("retry", EXIT_THEN_STAY),
    ("quit", EXIT_THEN_STAY),
    ("pending", ALWAYS_EXITS),
    ("slow", BLOCKED_BUILD_CHECK),
    ("setup", SETUP_THEN_LAUNCH),
    ("setup-check", SETUP_THEN_LAUNCH),
    ("setup-wait", SETUP_WAITS),
    ("setup-slow", BLOCKED_SETUP),
    ("setup-asks", SETUP_ASKS),
    ("setup-flips", SETUP_FLIPS),
    ("stale", EXIT_THEN_STAY),
    ("up-mismatch", SETUP_FLIPS),
    ("up-slow", SETUP_UP_SLOW),
    ("up-quit", SETUP_UP_SLOW),
    ("up-nudge", SETUP_UP_SLOW),
    ("up-crash", SETUP_UP_CRASH),
    ("crash-refuse", CRASH_THEN_REFUSE),
    ("pin-setup", UPDATE_DURING_THE_FIRST_RUN),
    ("alternate", SETUP_ALTERNATES),
    ("table-junk", EXIT_THEN_STAY),
    ("table-refuse", SETUP_ASKS),
    ("table-fails", SETUP_FAILS),
    ("table-launch", LAUNCH_FAILS),
    ("table-start", SETUP_FLIPS),
    ("table-stop", STARTS_THEN_STOPS),
    ("unreadable", EXIT_THEN_STAY),
    ("changed", ALWAYS_EXITS),
    ("setup-pace", SETUP_ASKS),
    ("setup-busy", SETUP_BUSY),
    ("deaf", IGNORES_STOP),
];

fn scenario(name: &str) -> PathBuf {
    static DIR: OnceLock<PathBuf> = OnceLock::new();
    let root = DIR.get_or_init(|| {
        let root = std::env::temp_dir().join(format!(
            "agent-queue-manager-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .map_or(0, |d| d.as_nanos())
        ));
        // Named by process id and time: a process id repeats from one container run to the next, and a cached
        // temporary directory can still hold the last run's `launches` files, which would make a first launch
        // look like a later one.
        for (name, script) in SCENARIOS {
            let dir = root.join(name);
            std::fs::create_dir_all(&dir).unwrap();
            let path = dir.join("agent-heavy");
            std::fs::write(&path, script).unwrap();
            std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o755)).unwrap();
        }
        root
    });
    root.join(name)
}

/// When each launch ran, in nanoseconds, as the stand-in's own clock wrote it.
fn launch_times(dir: &Path) -> Vec<u128> {
    std::fs::read_to_string(dir.join("launches"))
        .unwrap_or_default()
        .lines()
        .filter_map(|line| line.split_whitespace().nth(1)?.parse().ok())
        .collect()
}

fn launches(dir: &Path) -> usize {
    std::fs::read_to_string(dir.join("launches")).map_or(0, |text| text.lines().count())
}

struct Run {
    dir: PathBuf,
    handle: Handle,
    updates: Receiver<Update>,
    thread: JoinHandle<()>,
}

fn manager(name: &str, own_build: u32, build_on_disk: &str, throttle: Duration) -> Run {
    let dir = scenario(name);
    // Written before the manager starts, which reads it at once.
    std::fs::write(dir.join("build"), build_on_disk).unwrap();
    let (sender, updates) = async_channel::unbounded();
    let settings = Settings {
        client: Client::new(dir.join("agent-heavy")),
        env: Vec::new(),
        throttle,
        // Short: only a stand-in that ignores `stop` ever uses it up.
        grace: Duration::from_millis(100),
        own_build,
    };
    let (handle, thread) = supervisor::start(settings, sender);
    Run {
        dir,
        handle,
        updates,
        thread,
    }
}

impl Run {
    /// The next update matching `want`, and when it arrived; every other one on the way is shown if
    /// the wait is given up.
    fn until(&self, what: &str, want: impl Fn(&Update) -> bool) -> Instant {
        let deadline = Instant::now() + Duration::from_secs(60);
        let mut seen = Vec::new();
        loop {
            let next = futures_lite::future::block_on(futures_lite::future::or(
                async { self.updates.recv().await.ok() },
                async {
                    async_io::Timer::at(deadline).await;
                    None
                },
            ));
            match next {
                Some(update) if want(&update) => return Instant::now(),
                Some(update) => seen.push(update),
                None => panic!("gave up waiting for {what}; updates seen: {seen:#?}"),
            }
        }
    }

    /// The next answer for the setup page, whatever it says.
    fn next_setup(&self) -> Found {
        let found = std::cell::RefCell::new(None);
        self.until("an answer for the setup page", |update| {
            let told = match update {
                Update::Setup(found) => Some(found.clone()),
                _ => None,
            };
            let is_one = told.is_some();
            if is_one {
                *found.borrow_mut() = told;
            }
            is_one
        });
        found.into_inner().expect("an answer was found")
    }

    /// A launch that reached ready: its "Starting…" line, then no status at all. (The view published at
    /// the moment of launch is also quiet, which is why that alone does not prove the script ran.)
    fn ready(&self, what: &str) {
        self.until(what, status("Starting…"));
        self.until(what, quiet);
    }

    /// Quit, wait for `Stopped`, and join the manager thread: after that nothing can launch.
    fn finish(self) -> usize {
        assert!(self.handle.quit(), "the manager is running");
        self.until("quit", |u| *u == Update::Stopped);
        self.thread.join().expect("the manager thread ends cleanly");
        launches(&self.dir)
    }
}

fn status(text: &str) -> impl Fn(&Update) -> bool + '_ {
    move |update| matches!(update, Update::View(View { status: Some(s), .. }) if s == text)
}

fn quiet(update: &Update) -> bool {
    matches!(
        update,
        Update::View(View {
            status: None,
            can_retry: false,
            ..
        })
    )
}

#[test]
fn an_unexpected_exit_is_told_and_supervise_is_relaunched_after_the_throttle() {
    let throttle = Duration::from_millis(400);
    let run = manager("restart", 0, "0\n", throttle);
    run.until("the unexpected exit", status(STOPPED_UNEXPECTEDLY));
    run.ready("the relaunch reaching ready");
    // Measured on the stand-in's own clock at each launch; a relaunch scheduled at once would come within
    // milliseconds. The slack covers the time from the start being recorded to the script running.
    let times = launch_times(&run.dir);
    assert_eq!(times.len(), 2, "two launches: {times:?}");
    let gap = Duration::from_nanos(u64::try_from(times[1] - times[0]).unwrap());
    assert!(
        gap >= throttle - Duration::from_millis(100),
        "relaunched after {gap:?}"
    );
    assert_eq!(run.finish(), 2);
}

#[test]
fn the_build_is_pinned_before_every_relaunch_and_retry_tries_again() {
    // The first run replaces the build on disk with 8, as an update does while the app runs.
    let run = manager("pin", 7, "7\n", Duration::from_millis(200));
    run.until("the unexpected exit", status(STOPPED_UNEXPECTEDLY));
    run.until("the refusal", status(&changed_build(8, 7)));
    assert_eq!(launches(&run.dir), 1, "a changed build is never launched");
    std::fs::write(run.dir.join("build"), "7\n").unwrap();
    run.handle.retry();
    run.ready("the launch after Retry");
    assert_eq!(run.finish(), 2);
}

#[test]
fn an_unreadable_build_offers_retry_and_a_retry_launches() {
    let run = manager("retry", 7, "not a number\n", Duration::from_secs(600));
    run.until("the unreadable build", |u| {
        matches!(u, Update::View(View { status: Some(s), can_retry: true, .. }) if s == UNREADABLE_BUILD)
    });
    assert_eq!(launches(&run.dir), 0);
    std::fs::write(run.dir.join("build"), "7\n").unwrap();
    run.handle.retry();
    // The first launch of this stand-in exits at once; what matters is that Retry launched it.
    run.until("the launch after Retry", status(STOPPED_UNEXPECTEDLY));
    assert_eq!(run.finish(), 1);
}

#[test]
fn nothing_launches_after_quit() {
    let run = manager("quit", 0, "0\n", Duration::from_millis(50));
    run.until("the unexpected exit", status(STOPPED_UNEXPECTEDLY));
    run.ready("the relaunch reaching ready");
    let handle = run.handle.clone();
    let at_quit = run.finish();
    handle.retry();
    assert!(!handle.quit(), "the manager is gone after Quit");
    assert_eq!(
        launches(&scenario("quit")),
        at_quit,
        "Retry after Quit must not launch anything"
    );
}

#[test]
fn quit_while_a_relaunch_is_pending_cancels_it() {
    let run = manager("pending", 0, "0\n", Duration::from_secs(600));
    run.until("the unexpected exit", status(STOPPED_UNEXPECTEDLY));
    assert_eq!(
        run.finish(),
        1,
        "the relaunch due in ten minutes never happens"
    );
}

#[test]
fn quit_during_the_build_check_launches_nothing() {
    // A hang here must not wait for the CI timeout; the end of the test cancels the watchdog.
    let (done, watching) = std::sync::mpsc::channel::<()>();
    std::thread::spawn(move || {
        if watching.recv_timeout(Duration::from_secs(60))
            == Err(std::sync::mpsc::RecvTimeoutError::Timeout)
        {
            eprintln!("quit_during_the_build_check_launches_nothing hung");
            std::process::exit(2);
        }
    });
    let dir = scenario("slow");
    for name in ["at-check", "release"] {
        let path = std::ffi::CString::new(dir.join(name).to_str().unwrap()).unwrap();
        let _ = std::fs::remove_file(dir.join(name));
        // SAFETY: path is a valid C string and mkfifo only creates the file.
        assert_eq!(
            unsafe { libc::mkfifo(path.as_ptr(), 0o600) },
            0,
            "mkfifo {name}"
        );
    }
    let run = manager("slow", 0, "0\n", Duration::from_secs(600));
    // Blocks until the stand-in is inside its build check: the manager is mid-attempt.
    let mut line = String::new();
    std::io::BufRead::read_line(
        &mut std::io::BufReader::new(std::fs::File::open(dir.join("at-check")).unwrap()),
        &mut line,
    )
    .unwrap();
    assert_eq!(line.trim(), "checking");
    assert!(run.handle.quit());
    // Only now does the check finish: the flag, not luck, keeps the launch from happening.
    std::io::Write::write_all(
        &mut std::fs::OpenOptions::new()
            .write(true)
            .open(dir.join("release"))
            .unwrap(),
        b"go\n",
    )
    .unwrap();
    // Not `finish()`: the manager may already have returned, and a second quit() then reports it.
    run.until("quit", |u| *u == Update::Stopped);
    run.thread.join().expect("the manager thread ends cleanly");
    assert_eq!(
        launches(&run.dir),
        0,
        "a launch must not follow the check that Quit interrupted"
    );
    drop(done);
}

#[test]
fn setup_runs_before_supervise_when_go_says_install() {
    let run = manager("setup", 7, "7\n", Duration::from_secs(600));
    run.ready("the launch after setup");
    assert_eq!(
        std::fs::read_to_string(run.dir.join("steps")).unwrap(),
        "setup\n"
    );
    assert_eq!(run.finish(), 1);
}

#[test]
fn a_setup_wait_is_the_failure_and_launches_nothing() {
    let run = manager("setup-wait", 7, "7\n", Duration::from_secs(600));
    run.until("the wait", status("Setup is waiting: Waiting for a job"));
    assert_eq!(launches(&run.dir), 0);
    assert_eq!(run.finish(), 0);
}

#[test]
fn quit_during_setup_launches_nothing() {
    // A hang here must not wait for the CI timeout; the end of the test cancels the watchdog.
    let (done, watching) = std::sync::mpsc::channel::<()>();
    std::thread::spawn(move || {
        if watching.recv_timeout(Duration::from_secs(60))
            == Err(std::sync::mpsc::RecvTimeoutError::Timeout)
        {
            eprintln!("quit_during_setup_launches_nothing hung");
            std::process::exit(2);
        }
    });
    let dir = scenario("setup-slow");
    for name in ["at-setup", "release-setup"] {
        let path = std::ffi::CString::new(dir.join(name).to_str().unwrap()).unwrap();
        let _ = std::fs::remove_file(dir.join(name));
        // SAFETY: path is a valid C string and mkfifo only creates the file.
        assert_eq!(
            unsafe { libc::mkfifo(path.as_ptr(), 0o600) },
            0,
            "mkfifo {name}"
        );
    }
    let run = manager("setup-slow", 7, "7\n", Duration::from_secs(600));
    let mut line = String::new();
    std::io::BufRead::read_line(
        &mut std::io::BufReader::new(std::fs::File::open(dir.join("at-setup")).unwrap()),
        &mut line,
    )
    .unwrap();
    assert_eq!(line.trim(), "checking");
    // The stand-in is never released: Quit itself ends the question in flight, so the manager stops without waiting out
    // the question's deadline, and nothing is launched.
    assert!(run.handle.quit());
    run.until("quit", |u| *u == Update::Stopped);
    run.thread.join().expect("the manager thread ends cleanly");
    assert_eq!(
        launches(&run.dir),
        0,
        "a launch must not follow the setup that Quit interrupted"
    );
    drop(done);
}

fn fifo(dir: &Path, names: &[&str]) {
    for name in names {
        let path = std::ffi::CString::new(dir.join(name).to_str().unwrap()).unwrap();
        let _ = std::fs::remove_file(dir.join(name));
        // SAFETY: path is a valid C string and mkfifo only creates the file.
        assert_eq!(
            unsafe { libc::mkfifo(path.as_ptr(), 0o600) },
            0,
            "mkfifo {name}"
        );
    }
}

/// Runs a blocking step and fails loudly when it does not return within a minute: a stand-in that never arrives is a failure, not a
/// hang.
fn within_a_minute<T: Send + 'static>(what: &str, work: impl FnOnce() -> T + Send + 'static) -> T {
    let (done, result) = std::sync::mpsc::channel();
    std::thread::spawn(move || {
        let _ = done.send(work());
    });
    result
        .recv_timeout(Duration::from_secs(60))
        .unwrap_or_else(|_| panic!("gave up waiting for {what}"))
}

/// Lets a stand-in that waits on this FIFO go on.
fn release(dir: &Path, name: &str) {
    let path = dir.join(name);
    within_a_minute(name, move || {
        std::io::Write::write_all(
            &mut std::fs::OpenOptions::new().write(true).open(path).unwrap(),
            b"go\n",
        )
        .unwrap();
    });
}

/// Waits for the stand-in to say something on a FIFO, which the stand-in does only when it reaches that point.
fn rendezvous(dir: &Path, name: &str) {
    let path = dir.join(name);
    let line = within_a_minute(name, move || {
        let mut line = String::new();
        std::io::BufRead::read_line(
            &mut std::io::BufReader::new(std::fs::File::open(path).unwrap()),
            &mut line,
        )
        .unwrap();
        line
    });
    assert!(!line.trim().is_empty(), "{name} said nothing");
}

fn setup_update(update: &Update) -> Option<&Outcome> {
    match update {
        Update::Setup(found) => Some(&found.outcome),
        _ => None,
    }
}

/// The supervisor counts the asks: a refusal is told when it is first found and again when it is found a second time in a row
/// (`standing`, which opens the page), and not after that; a person's own Check again is answered even then.
#[test]
fn a_refusal_is_told_twice_then_only_when_asked() {
    let dir = scenario("setup-asks");
    fifo(&dir, &["at-3", "release-3", "at-4", "release-4"]);
    let run = manager("setup-asks", 7, "7\n", Duration::from_secs(600));
    let first = run.next_setup();
    let Outcome::Needs(report) = &first.outcome else {
        panic!("a requirement: {first:?}")
    };
    assert_eq!(report.kind, Kind::Attention);
    assert_eq!(report.issues[0].id, "queue-holder");
    assert!(!first.standing, "found once");
    assert_eq!(launches(&dir), 0, "nothing starts while it stands");
    // Retry stands in for the supervisor's throttle: asked again, the same refusal is now standing.
    run.handle.retry();
    let second = run.next_setup();
    assert_eq!(second.outcome, first.outcome);
    assert!(second.standing);
    // A third ask with the same answer tells nothing. The manager is held inside it while the person asks too, and again inside
    // that ask, so everything the third one published is in the channel by then.
    run.handle.retry();
    rendezvous(&dir, "at-3");
    run.handle.check_setup();
    release(&dir, "release-3");
    rendezvous(&dir, "at-4");
    while let Ok(update) = run.updates.try_recv() {
        assert!(
            setup_update(&update).is_none(),
            "the third sighting was told: {update:?}"
        );
    }
    release(&dir, "release-4");
    let asked = run.next_setup();
    assert_eq!(asked.outcome, first.outcome, "the person's ask is answered");
    assert!(asked.standing);
    run.finish();
}

/// Asked again at the supervisor's own pace, a refusal stands on its second sighting and clears by itself once its cause is gone,
/// and `supervise` then starts.
#[test]
fn a_refusal_stands_and_clears_by_itself_at_the_supervisors_pace() {
    let dir = scenario("setup-pace");
    let run = manager("setup-pace", 7, "7\n", Duration::from_millis(20));
    let first = run.next_setup();
    assert!(matches!(first.outcome, Outcome::Needs(_)) && !first.standing);
    let second = run.next_setup();
    assert!(matches!(second.outcome, Outcome::Needs(_)) && second.standing);
    assert_eq!(launches(&dir), 0);
    std::fs::write(dir.join("cleared"), "").unwrap();
    assert_eq!(run.next_setup().outcome, Outcome::Clear);
    run.ready("the launch once it cleared");
    assert_eq!(run.finish(), 1);
}

/// A refusal found while the helpers run is asked again at the pace until it clears, with no press of Check again.
#[test]
fn a_refusal_found_with_helpers_running_clears_by_itself() {
    let dir = scenario("setup-flips");
    let run = manager("setup-flips", 7, "7\n", Duration::from_millis(20));
    assert_eq!(run.next_setup().outcome, Outcome::Clear);
    run.ready("the launch");
    std::fs::write(dir.join("refuse"), "").unwrap();
    run.handle.check_setup();
    let found = run.next_setup();
    assert!(matches!(found.outcome, Outcome::Needs(_)) && !found.standing);
    // Nobody pressed anything: the second sighting comes by itself, and so does the end of it.
    let again = run.next_setup();
    assert!(matches!(again.outcome, Outcome::Needs(_)) && again.standing);
    std::fs::remove_file(dir.join("refuse")).unwrap();
    assert_eq!(run.next_setup().outcome, Outcome::Clear);
    assert_eq!(run.finish(), 1, "the helpers were never launched again");
}

/// A manager on a controller that is not there at all.
fn manager_without_a_program(throttle: Duration) -> Run {
    let dir = scenario("unreadable").join("absent");
    let (sender, updates) = async_channel::unbounded();
    let (handle, thread) = supervisor::start(
        Settings {
            client: Client::new(dir.join("agent-heavy")),
            env: Vec::new(),
            throttle,
            grace: Duration::from_millis(100),
            own_build: 7,
        },
        sender,
    );
    Run {
        dir,
        handle,
        updates,
        thread,
    }
}

fn refusal(found: &Found) -> &agent_queue::setup::Report {
    match &found.outcome {
        Outcome::Needs(report) => report,
        Outcome::Clear => panic!("a refusal was expected: {found:?}"),
    }
}

/// A program that is missing, or that prints no build, is a refusal that stands and clears like the others, and names the reinstall.
#[test]
fn a_program_that_cannot_be_read_is_a_refusal_that_names_the_reinstall() {
    let run = manager("unreadable", 7, "not a number\n", Duration::from_millis(20));
    let first = run.next_setup();
    let report = refusal(&first);
    assert_eq!(report.kind, Kind::Unavailable);
    assert_eq!(report.reinstall, Reinstall::Yes);
    assert_eq!(report.reason, UNREADABLE_BUILD, "the line stays short");
    assert!(!report.cause.is_empty(), "the page says what was found");
    assert!(run.next_setup().standing);
    std::fs::write(run.dir.join("build"), "7\n").unwrap();
    assert_eq!(run.next_setup().outcome, Outcome::Clear);
    run.finish();

    let run = manager_without_a_program(Duration::from_millis(20));
    let first = run.next_setup();
    let report = refusal(&first);
    assert_eq!(report.reinstall, Reinstall::Yes);
    assert_eq!(report.reason, UNREADABLE_BUILD);
    assert!(run.next_setup().standing);
    assert!(run.handle.quit());
    run.until("quit", |u| *u == Update::Stopped);
    run.thread.join().unwrap();
}

/// An open refusal page is never left stale: an attempt that finds the build is not the app's tells it, whoever asked, and a
/// person who then reopens the app is told what to do after an upgrade. (An upgrade that nobody asked about, with nothing shown, is the
/// update flow and shows no page: the mismatch does not stand, since nothing asks again.)
#[test]
fn a_refusal_page_that_is_up_is_told_when_the_build_changes_under_it() {
    let run = manager("stale", 7, "junk\n", Duration::from_millis(20));
    run.next_setup();
    assert!(run.next_setup().standing, "the page is up");
    std::fs::write(run.dir.join("build"), "8\n").unwrap();
    let found = run.next_setup();
    let report = refusal(&found);
    assert_eq!(report.reason, changed_build(8, 7));
    assert_eq!(report.reinstall, Reinstall::IfItStays);
    run.finish();
}

/// With the helpers up, which is the normal state after an upgrade, the build check still comes first: a mismatch is told and not
/// "set up", the newer build's `setup` is never run by the older app, and the helpers are left alone.
#[test]
fn a_mismatch_found_with_helpers_running_is_told_and_changes_nothing() {
    let run = manager("up-mismatch", 7, "7\n", Duration::from_secs(600));
    assert_eq!(run.next_setup().outcome, Outcome::Clear);
    run.ready("the launch");
    std::fs::write(run.dir.join("build"), "8\n").unwrap();
    run.handle.check_setup();
    let found = run.next_setup();
    assert_eq!(refusal(&found).reason, changed_build(8, 7));
    // The startup line reads the same outcome, beside the helpers' own.
    run.until("the line", status(&changed_build(8, 7)));
    assert_eq!(
        run.finish(),
        1,
        "the helpers were neither stopped nor started again"
    );
}

/// A build that is not the app's, found by an attempt nobody asked about and with nothing shown, is the update flow: the line, and no
/// page by itself (it does not stand). A person who asks is told it first, with the reinstall for a mismatch that stays.
#[test]
fn a_mismatched_build_does_not_stand_but_is_told_to_a_person_who_asks() {
    let run = manager("changed", 7, "8\n", Duration::from_secs(600));
    let found = run.next_setup();
    let report = refusal(&found);
    assert_eq!(report.reason, changed_build(8, 7));
    assert_eq!(report.reinstall, Reinstall::IfItStays);
    assert!(!found.standing);
    run.until("the line", status(&changed_build(8, 7)));
    run.handle.check_setup();
    let asked = run.next_setup();
    assert_eq!(refusal(&asked).reason, changed_build(8, 7));
    run.finish();
}

/// Every attempt has exactly one outcome, and the startup line and the setup page say the same of it: the agent-heavy that is
/// missing, a build that cannot be read, a mismatch, a refusal, a question that failed, a launch that failed, helpers that stopped,
/// and the helpers started.
#[test]
fn every_attempt_has_one_outcome_that_the_line_and_the_page_share() {
    struct Row {
        scenario: &'static str,
        build: &'static str,
        /// The outcome's text, which is also the startup line (None: the helpers started and there is no line).
        line: Option<&'static str>,
        kind: Option<Kind>,
        reinstall: Reinstall,
    }
    let rows = [
        Row {
            scenario: "table-junk",
            build: "junk\n",
            line: Some(UNREADABLE_BUILD),
            kind: Some(Kind::Unavailable),
            reinstall: Reinstall::Yes,
        },
        Row {
            scenario: "table-refuse",
            build: "7\n",
            line: Some("Setup needs attention: Review it"),
            kind: Some(Kind::Attention),
            reinstall: Reinstall::No,
        },
        Row {
            scenario: "table-fails",
            build: "7\n",
            line: Some("Setup failed: boom"),
            kind: Some(Kind::Unavailable),
            reinstall: Reinstall::No,
        },
        Row {
            scenario: "table-launch",
            build: "7\n",
            line: Some("Agent Queue could not start its helpers (error 2)."),
            kind: Some(Kind::Unavailable),
            reinstall: Reinstall::No,
        },
        Row {
            scenario: "table-start",
            build: "7\n",
            line: None,
            kind: None,
            reinstall: Reinstall::No,
        },
    ];
    for row in rows {
        let run = manager(row.scenario, 7, row.build, Duration::from_secs(600));
        let told = std::cell::RefCell::new(Vec::new());
        let line_seen = std::cell::RefCell::new(None);
        let wanted = row.line;
        run.until(row.scenario, |update| {
            if let Update::Setup(found) = update {
                told.borrow_mut().push(found.clone());
            }
            if let Update::View(View { status, .. }) = update {
                *line_seen.borrow_mut() = status.clone();
            }
            match wanted {
                Some(line) => {
                    matches!(update, Update::View(View { status: Some(s), .. }) if s == line)
                }
                None => {
                    matches!(update, Update::View(View { status: None, .. }))
                        && !told.borrow().is_empty()
                }
            }
        });
        // Everything the attempt told is counted, including what came after its startup line: up to the end.
        assert!(run.handle.quit());
        run.until("quit", |update| {
            if let Update::Setup(found) = update {
                told.borrow_mut().push(found.clone());
            }
            *update == Update::Stopped
        });
        run.thread.join().unwrap();
        let told = told.into_inner();
        assert_eq!(
            told.len(),
            1,
            "{}: one outcome for one attempt: {told:?}",
            row.scenario
        );
        match (&told[0].outcome, row.kind) {
            (Outcome::Needs(report), Some(kind)) => {
                assert_eq!(report.kind, kind, "{}", row.scenario);
                assert_eq!(report.reinstall, row.reinstall, "{}", row.scenario);
                assert_eq!(
                    Some(report.status_line()),
                    line_seen.into_inner(),
                    "{}: the line is the outcome",
                    row.scenario
                );
            }
            (Outcome::Clear, None) => {}
            other => panic!("{}: {other:?}", row.scenario),
        }
    }
    // The program that is not there, and the helpers that stopped by themselves, are outcomes too.
    let run = manager_without_a_program(Duration::from_secs(600));
    let found = run.next_setup();
    assert_eq!(refusal(&found).reason, UNREADABLE_BUILD);
    run.until("the line", status(UNREADABLE_BUILD));
    assert!(run.handle.quit());
    run.until("quit", |u| *u == Update::Stopped);
    run.thread.join().unwrap();

    // Helpers that stop by themselves are their own failure, not an answer to a setup question: the startup line says so, as on main,
    // and the setup page is told nothing (nor does it count as a refusal).
    let run = manager("table-stop", 0, "0\n", Duration::from_secs(600));
    assert_eq!(run.next_setup().outcome, Outcome::Clear, "started");
    let told = std::cell::Cell::new(0);
    run.until("the line", |update| {
        told.set(told.get() + usize::from(setup_update(update).is_some()));
        status(STOPPED_UNEXPECTEDLY)(update)
    });
    assert!(run.handle.quit());
    run.until("quit", |update| {
        told.set(told.get() + usize::from(setup_update(update).is_some()));
        *update == Update::Stopped
    });
    run.thread.join().unwrap();
    assert_eq!(
        told.get(),
        0,
        "a crash of the helpers tells the page nothing"
    );
}

/// A crash is not a sighting: the first refusal found after one is the first, so a holder that is only exiting does not open the page.
#[test]
fn a_crash_does_not_make_the_next_refusal_stand() {
    let run = manager("crash-refuse", 7, "7\n", Duration::from_millis(20));
    assert_eq!(run.next_setup().outcome, Outcome::Clear);
    let refused = run.next_setup();
    assert_eq!(
        refusal(&refused).reason,
        "Review it",
        "setup's refusal, not the crash"
    );
    assert!(!refused.standing, "the first refusal after a crash");
    run.finish();
}

/// The same for a mismatch: files replaced while the helpers run, the helpers end, and the relaunch finds the new build. It is the
/// update flow and stands only for a person who asks.
#[test]
fn a_mismatch_found_after_a_crash_does_not_stand() {
    let run = manager("pin-setup", 7, "7\n", Duration::from_millis(20));
    assert_eq!(run.next_setup().outcome, Outcome::Clear);
    let found = run.next_setup();
    assert_eq!(refusal(&found).reason, changed_build(8, 7));
    assert!(!found.standing);
    run.finish();
}

/// A person who asks while an old question is still held, and whose helpers were replaced under it, is still answered.
#[test]
fn an_ask_is_not_lost_to_an_answer_from_before_a_crash() {
    let dir = scenario("up-crash");
    fifo(&dir, &["at-2", "release-2"]);
    let run = manager("up-crash", 7, "7\n", Duration::from_millis(20));
    assert_eq!(run.next_setup().outcome, Outcome::Clear);
    run.ready("the first launch");
    run.handle.check_setup();
    rendezvous(&dir, "at-2");
    // The helpers end while that question is held, and are started again.
    run.handle.retry();
    run.until("the crash", status(STOPPED_UNEXPECTEDLY));
    run.until("the relaunch", status("Starting…"));
    // The person asks: the held question is still the one in flight, and its answer is from before the relaunch.
    run.handle.check_setup();
    release(&dir, "release-2");
    assert_eq!(
        run.next_setup().outcome,
        Outcome::Clear,
        "the ask is answered"
    );
    run.finish();
}

/// The helpers' own failure is told when it is current, and never with the words of a setup refusal.
#[test]
fn a_helper_failure_is_not_hidden_by_a_refusal_of_setup() {
    let run = manager("up-nudge", 7, "7\n", Duration::from_secs(600));
    assert_eq!(run.next_setup().outcome, Outcome::Clear);
    run.ready("the launch");
    std::fs::write(run.dir.join("build"), "8\n").unwrap();
    run.handle.check_setup();
    run.next_setup();
    run.until("the mismatch line", status(&changed_build(8, 7)));
    run.handle.retry();
    run.until("the helpers' failure", status("nudged"));
    run.finish();
}

/// Two refusals that differ in their words still make one stand: the count is of refusals in a row, and the page shows the latest.
#[test]
fn refusals_that_alternate_stand() {
    let run = manager("alternate", 7, "7\n", Duration::from_millis(20));
    let first = run.next_setup();
    assert!(!first.standing);
    let second = run.next_setup();
    assert!(second.standing, "two in a row, whatever their reasons");
    assert_ne!(first.outcome, second.outcome);
    run.finish();
}

/// A slow question with the helpers up is on a thread of its own: while it waits, the manager still serves the helpers' status
/// lines (here the answer to Retry) and Quit.
#[test]
fn a_slow_question_with_helpers_up_blocks_nothing() {
    let dir = scenario("up-slow");
    fifo(&dir, &["at-2", "release-2"]);
    let run = manager("up-slow", 7, "7\n", Duration::from_secs(600));
    assert_eq!(run.next_setup().outcome, Outcome::Clear);
    run.ready("the launch");
    run.handle.check_setup();
    rendezvous(&dir, "at-2");
    // The question is held inside `setup next`. Retry reaches `supervise`, whose answer is a status line the manager must read now.
    run.handle.retry();
    run.until("a status line while the question is held", status("nudged"));
    release(&dir, "release-2");
    assert_eq!(
        run.next_setup().outcome,
        Outcome::Clear,
        "the held question is answered"
    );
    run.finish();
}

/// Quit ends a question that is held with the helpers up, and the process of that question with it: the stand-in holds a pipe open for
/// as long as it lives, so the pipe's end says when it is gone.
#[test]
fn quit_ends_a_question_held_with_helpers_up() {
    let dir = scenario("up-quit");
    fifo(&dir, &["at-2", "release-2", "alive"]);
    let (gone, ended) = std::sync::mpsc::channel();
    let alive = dir.join("alive");
    std::thread::spawn(move || {
        // Opens when the stand-in does, and reads until every writer is gone.
        let mut text = String::new();
        let _ = std::io::Read::read_to_string(&mut std::fs::File::open(alive).unwrap(), &mut text);
        let _ = gone.send(());
    });
    let run = manager("up-quit", 7, "7\n", Duration::from_secs(600));
    assert_eq!(run.next_setup().outcome, Outcome::Clear);
    run.ready("the launch");
    run.handle.check_setup();
    rendezvous(&dir, "at-2");
    // Never released: only Quit can end it, and the question's own deadline is longer than this wait.
    assert!(run.handle.quit());
    run.until("quit", |u| *u == Update::Stopped);
    run.thread.join().unwrap();
    ended
        .recv_timeout(Duration::from_secs(30))
        .expect("the question's process was left running after Quit");
}

/// With the helpers up, Check again only asks: the answer is published even though it is the one shown, and nothing is relaunched.
#[test]
fn checking_again_with_helpers_running_asks_and_launches_nothing() {
    let run = manager("setup-check", 7, "7\n", Duration::from_secs(600));
    run.until("the first answer", |u| {
        setup_update(u) == Some(&Outcome::Clear)
    });
    run.ready("the launch");
    run.handle.check_setup();
    run.until("the answer to Check again", |u| {
        setup_update(u) == Some(&Outcome::Clear)
    });
    assert_eq!(run.finish(), 1, "the helpers were not launched again");
}

/// One question is never asked twice at once: while the manager is inside a question, any number of asks add one more, afterwards.
#[test]
fn asks_while_a_question_is_in_flight_are_one_more_question() {
    let dir = scenario("setup-busy");
    fifo(&dir, &["at-first", "release-first"]);
    let run = manager("setup-busy", 7, "7\n", Duration::from_secs(600));
    rendezvous(&dir, "at-first");
    run.handle.check_setup();
    run.handle.check_setup();
    run.handle.check_setup();
    release(&dir, "release-first");
    run.until("the first answer", |u| {
        setup_update(u) == Some(&Outcome::Clear)
    });
    // Asked: the same answer, published again for the person who is waiting.
    run.until("the answer to the asks", |u| {
        setup_update(u) == Some(&Outcome::Clear)
    });
    assert_eq!(run.finish(), 1);
    assert_eq!(
        std::fs::read_to_string(dir.join("asks"))
            .unwrap()
            .lines()
            .count(),
        2,
        "the question in flight and one for all the asks that came meanwhile"
    );
}

/// `supervise` ignores `stop`: it keeps a FIFO open for as long as it lives, and waits on another for good.
const IGNORES_STOP: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  setup) echo '{"schemaVersion":1,"action":"none"}' ;;
  version) cat "$dir/build" ;;
  supervise)
    exec 3>"$dir/alive"
    echo '{"type":"startup","state":"starting"}'
    echo '{"type":"startup","state":"ready"}'
    exec cat <>"$dir/never" ;;
esac
"#;

#[test]
fn quit_ends_a_supervise_that_ignores_stop_once_the_grace_is_up() {
    let dir = scenario("deaf");
    for fifo in ["alive", "never"] {
        let made = std::process::Command::new("mkfifo")
            .arg(dir.join(fifo))
            .status()
            .unwrap();
        assert!(made.success());
    }
    let alive = dir.join("alive");
    // Opening waits for `supervise`, and reading ends when it is gone.
    let (gone, ended) = async_channel::bounded(1);
    std::thread::spawn(move || {
        let _ = std::fs::read(alive);
        let _ = gone.send_blocking(());
    });
    let run = manager("deaf", 7, "7\n", Duration::from_secs(600));
    run.ready("supervise up");
    run.finish();
    within_a_minute("the deaf supervise to be ended", move || {
        ended.recv_blocking().unwrap()
    });
}
