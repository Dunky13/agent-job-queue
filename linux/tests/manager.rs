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
use std::time::{Duration, Instant};

/// Every stand-in is written once, before any test spawns anything: a script written while another
/// thread forks leaks its open file into that child, and Linux then refuses to run it.
/// The first `supervise` exits at once; every later one stays until its input closes.
const SCRIPT: &str = r#"#!/bin/sh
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
const SCENARIOS: &[&str] = &["restart", "pin", "retry", "quit"];

fn scenario(name: &str) -> PathBuf {
    static DIR: OnceLock<PathBuf> = OnceLock::new();
    let root = DIR.get_or_init(|| {
        let root = std::env::temp_dir().join(format!("agent-queue-manager-{}", std::process::id()));
        for name in SCENARIOS {
            let dir = root.join(name);
            std::fs::create_dir_all(&dir).unwrap();
            let path = dir.join("agent-heavy");
            std::fs::write(&path, SCRIPT).unwrap();
            std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o755)).unwrap();
        }
        root
    });
    root.join(name)
}

fn launches(dir: &Path) -> usize {
    std::fs::read_to_string(dir.join("launches")).map_or(0, |text| text.lines().count())
}

fn manager(
    name: &str,
    own_build: u32,
    build_on_disk: &str,
    throttle: Duration,
) -> (PathBuf, Handle, Receiver<Update>) {
    let dir = scenario(name);
    // Written before the manager starts, which reads it at once.
    std::fs::write(dir.join("build"), build_on_disk).unwrap();
    let (sender, receiver) = async_channel::unbounded();
    let settings = Settings {
        client: Client::new(dir.join("agent-heavy")),
        env: Vec::new(),
        throttle,
        own_build,
    };
    (dir, supervisor::start(settings, sender), receiver)
}

/// The next update matching `want`; every other one on the way is returned for the failure message.
fn until(updates: &Receiver<Update>, what: &str, want: impl Fn(&Update) -> bool) {
    let deadline = Instant::now() + Duration::from_secs(60);
    let mut seen = Vec::new();
    loop {
        let next = futures_lite::future::block_on(futures_lite::future::or(
            async { updates.recv().await.ok() },
            async {
                async_io::Timer::at(deadline).await;
                None
            },
        ));
        match next {
            Some(update) if want(&update) => return,
            Some(update) => seen.push(update),
            None => panic!("gave up waiting for {what}; updates seen: {seen:#?}"),
        }
    }
}

fn status(text: &str) -> impl Fn(&Update) -> bool + '_ {
    move |update| matches!(update, Update::View(View { status: Some(s), .. }) if s == text)
}

/// A launch that reached ready: its "Starting…" line, then no status at all. (The view published at the
/// moment of launch is also quiet, which is why that alone does not prove the script ran.)
fn ready(updates: &Receiver<Update>, what: &str) {
    until(updates, what, status("Starting…"));
    until(updates, what, quiet);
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
fn an_unexpected_exit_is_told_and_supervise_is_relaunched_on_the_throttle() {
    let (dir, handle, updates) = manager("restart", 0, "0\n", Duration::from_millis(50));
    until(
        &updates,
        "the unexpected exit",
        status(STOPPED_UNEXPECTEDLY),
    );
    ready(&updates, "the relaunch reaching ready");
    assert_eq!(launches(&dir), 2);
    handle.quit();
    until(&updates, "quit", |u| *u == Update::Stopped);
}

#[test]
fn the_build_is_pinned_before_every_relaunch_and_retry_tries_again() {
    let (dir, handle, updates) = manager("pin", 7, "7\n", Duration::from_millis(300));
    until(
        &updates,
        "the unexpected exit",
        status(STOPPED_UNEXPECTEDLY),
    );
    // An update replaced the files while the app ran: the relaunch must not start the new build.
    std::fs::write(dir.join("build"), "8\n").unwrap();
    until(&updates, "the refusal", status(&changed_build(8, 7)));
    assert_eq!(launches(&dir), 1, "a changed build is never launched");
    std::fs::write(dir.join("build"), "7\n").unwrap();
    handle.retry();
    ready(&updates, "the launch after Retry");
    assert_eq!(launches(&dir), 2);
    handle.quit();
    until(&updates, "quit", |u| *u == Update::Stopped);
}

#[test]
fn an_unreadable_build_offers_retry_and_a_retry_launches() {
    let (dir, handle, updates) = manager("retry", 7, "not a number\n", Duration::from_secs(600));
    until(
        &updates,
        "the unreadable build",
        |u| matches!(u, Update::View(View { status: Some(s), can_retry: true, .. }) if s == UNREADABLE_BUILD),
    );
    assert_eq!(launches(&dir), 0);
    std::fs::write(dir.join("build"), "7\n").unwrap();
    handle.retry();
    // The first launch of this stand-in exits at once; what matters is that Retry launched it.
    until(
        &updates,
        "the launch after Retry",
        status(STOPPED_UNEXPECTEDLY),
    );
    assert_eq!(launches(&dir), 1);
    handle.quit();
    until(&updates, "quit", |u| *u == Update::Stopped);
}

#[test]
fn nothing_launches_after_quit() {
    let (dir, handle, updates) = manager("quit", 0, "0\n", Duration::from_millis(50));
    until(
        &updates,
        "the unexpected exit",
        status(STOPPED_UNEXPECTEDLY),
    );
    ready(&updates, "the relaunch reaching ready");
    handle.quit();
    until(&updates, "quit", |u| *u == Update::Stopped);
    let at_quit = launches(&dir);
    handle.retry();
    assert_eq!(
        launches(&dir),
        at_quit,
        "Retry after Quit must not launch anything"
    );
}
