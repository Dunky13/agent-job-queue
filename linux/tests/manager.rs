//! The supervisor manager against a stand-in `agent-heavy`: relaunch on the throttle, the build pin
//! before every attempt, Retry for the app's own failures, and nothing launched after Quit.
//! (The real Go `supervise` is exercised in tests/supervise.rs.)

use agent_queue::client::Client;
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
  version) cat "$dir/build" ;;
  supervise)
    count=$(wc -l < "$dir/launches" 2>/dev/null || echo 0)
    echo launched >> "$dir/launches"
    echo '{"type":"startup","state":"starting"}'
    if [ "$count" -ge 1 ]; then
      echo '{"type":"startup","state":"ready"}'
      cat > /dev/null
    fi
    ;;
esac
"#;

/// Like `EXIT_THEN_STAY`, but the first launch also replaces the build on disk, as an update does
/// while the app runs: the pin before the relaunch must see it, with no help from the test.
const UPDATE_DURING_THE_FIRST_RUN: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  version) cat "$dir/build" ;;
  supervise)
    count=$(wc -l < "$dir/launches" 2>/dev/null || echo 0)
    echo launched >> "$dir/launches"
    echo '{"type":"startup","state":"starting"}'
    if [ "$count" -ge 1 ]; then
      echo '{"type":"startup","state":"ready"}'
      cat > /dev/null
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
  version) cat "$dir/build" ;;
  supervise)
    echo launched >> "$dir/launches"
    echo '{"type":"startup","state":"starting"}'
    ;;
esac
"#;

/// The build check takes a second, as a stalled disk would make it.
const SLOW_BUILD_CHECK: &str = r#"#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  version) sleep 1; cat "$dir/build" ;;
  supervise) echo launched >> "$dir/launches" ;;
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
    ("slow", SLOW_BUILD_CHECK),
];

fn scenario(name: &str) -> PathBuf {
    static DIR: OnceLock<PathBuf> = OnceLock::new();
    let root = DIR.get_or_init(|| {
        let root = std::env::temp_dir().join(format!("agent-queue-manager-{}", std::process::id()));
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
    let first = run.until("the first start", status("Starting…"));
    run.until("the unexpected exit", status(STOPPED_UNEXPECTEDLY));
    let second = run.until("the relaunch", status("Starting…"));
    // Measured from the first start; a relaunch scheduled at once would come within milliseconds.
    assert!(
        second - first >= throttle - Duration::from_millis(150),
        "relaunched after {:?}",
        second - first
    );
    run.until("the relaunch reaching ready", quiet);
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
    let run = manager("slow", 0, "0\n", Duration::from_secs(600));
    // The first attempt is inside its one-second build check; Quit arrives there.
    assert_eq!(
        run.finish(),
        0,
        "a launch must not follow the check that Quit interrupted"
    );
}
