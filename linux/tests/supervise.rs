//! Acceptance tests with the real Go `supervise`: the app side of the lifeline, the status channel
//! and the command channel. The controller is Go's own test binary (`backend.test`), which runs the
//! same `Main` as `agent-heavy` and, as only a test binary may, takes a private HOME and state
//! directory from the environment; a release `agent-heavy` reads setup's paths record from the
//! passwd home, which a test must not write. `AGENT_QUEUE_TEST_BIN` names the directory holding it
//! (scripts/test-linux-app.sh builds it). A missing variable fails the test; nothing is skipped quietly.

use agent_queue::client::Client;
use agent_queue::supervisor::{
    Control, HelperName, Line, Phase, StartupState, State, Supervise, decode_line, read_line,
};
use async_channel::Receiver;
use std::io::BufReader;
use std::path::{Path, PathBuf};
use std::time::{Duration, Instant};

const WAIT: Duration = Duration::from_secs(60);

fn heavy() -> PathBuf {
    let dir = std::env::var("AGENT_QUEUE_TEST_BIN")
        .expect("AGENT_QUEUE_TEST_BIN must name the directory with the built backend.test");
    Path::new(&dir).join("backend.test")
}

/// A private home and queue state, so the test never touches an installed queue.
struct World {
    home: PathBuf,
    env: Vec<(String, String)>,
}

impl World {
    fn new(name: &str) -> Self {
        // A short path outside TMPDIR: unix socket paths are limited to about 100 bytes, and a bind-mounted TMPDIR may refuse chmod on a socket.
        let home = PathBuf::from("/tmp").join(format!(
            "aqs-{}-{}-{name}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .map_or(0, |d| d.as_nanos())
        ));
        std::fs::create_dir_all(&home).unwrap();
        let state = home.join("state");
        let env = vec![
            ("HOME".to_string(), home.display().to_string()),
            ("AGENT_HEAVY_STATE".to_string(), state.display().to_string()),
        ];
        Self { home, env }
    }
}

impl Drop for World {
    fn drop(&mut self) {
        if std::thread::panicking() {
            for name in ["daemon.log", "resources.log"] {
                let text =
                    std::fs::read_to_string(self.home.join("state").join(name)).unwrap_or_default();
                eprintln!("--- {name}: {:.3000}", text);
            }
        }
        let _ = std::fs::remove_dir_all(&self.home);
    }
}

/// Starts the real `supervise` and decodes its status channel on a thread, as the manager does.
fn start(world: &World) -> (Supervise, Receiver<Result<Line, String>>) {
    let (supervise, stdout) =
        Supervise::spawn(&Client::new(heavy()), &world.env).expect("supervise starts");
    let (sender, receiver) = async_channel::unbounded();
    std::thread::spawn(move || {
        let mut reader = BufReader::new(stdout);
        while let Ok(Some(text)) = read_line(&mut reader) {
            if sender
                .send_blocking(text.and_then(|text| decode_line(&text)))
                .is_err()
            {
                return;
            }
        }
    });
    (supervise, receiver)
}

/// The next status line, or None once `deadline` passes or the channel ends. Lines keep arriving
/// while a daemon cannot start (every retry reports again), so a wait needs a total deadline.
fn next(lines: &Receiver<Result<Line, String>>, deadline: Instant) -> Option<Result<Line, String>> {
    futures_lite::future::block_on(futures_lite::future::or(
        async { lines.recv().await.ok() },
        async {
            async_io::Timer::at(deadline).await;
            None
        },
    ))
}

/// Reads lines into `state` until `done` holds; every line must decode, and a missed deadline
/// shows every line that arrived.
fn until(
    lines: &Receiver<Result<Line, String>>,
    state: &mut State,
    what: &str,
    done: impl Fn(&State) -> bool,
) -> Vec<Line> {
    let deadline = Instant::now() + WAIT;
    let mut seen = Vec::new();
    while !done(state) {
        match next(lines, deadline) {
            Some(Ok(line)) => {
                state.apply(&line);
                seen.push(line);
            }
            Some(Err(text)) => panic!("status line did not decode: {text}"),
            None => panic!("gave up waiting for {what}; status lines: {seen:#?}"),
        }
    }
    seen
}

fn alive(pid: u32) -> bool {
    // SAFETY: signal 0 only checks that the process exists.
    unsafe { libc::kill(pid as i32, 0) == 0 }
}

fn gone(pids: &[u32], what: &str) {
    let deadline = Instant::now() + WAIT;
    // The helpers end on their own clock; there is no event to wait on for a process that is not our child.
    while pids.iter().any(|pid| alive(*pid)) {
        assert!(Instant::now() < deadline, "{what}: {pids:?} still running");
        std::thread::sleep(Duration::from_millis(50));
    }
}

fn helper_pid(lines: &[Line], name: HelperName) -> u32 {
    lines
        .iter()
        .rev()
        .find_map(|line| match line {
            Line::Helper {
                helper,
                phase: Phase::Running,
                pid: Some(pid),
                ..
            } if *helper == name => Some(*pid),
            _ => None,
        })
        .unwrap_or_else(|| panic!("no running {name:?} pid in {lines:?}"))
}

#[test]
fn supervise_starts_the_helpers_reports_ready_and_stops_on_quit() {
    let world = World::new("quit");
    let (supervise, lines) = start(&world);
    let mut state = State::default();
    let mut seen = Vec::new();
    let deadline = Instant::now() + WAIT;
    while !(matches!(state.startup, Some((StartupState::Ready, _)))
        && state.helpers.get(&HelperName::Resources) == Some(&Phase::Running))
    {
        match next(&lines, deadline) {
            Some(Ok(line)) => {
                state.apply(&line);
                seen.push(line);
            }
            other => panic!("while starting: {other:?}; status lines: {seen:#?}"),
        }
    }
    assert_eq!(
        state.status_line(),
        None,
        "a ready queue shows no startup line"
    );
    let helpers = [
        helper_pid(&seen, HelperName::Queue),
        helper_pid(&seen, HelperName::Resources),
    ];
    let supervise_pid = supervise.pid();
    supervise.stop();
    gone(
        &[supervise_pid, helpers[0], helpers[1]],
        "quit stops supervise and its helpers",
    );
}

#[test]
fn closing_the_lifeline_without_a_word_ends_supervise_and_every_helper() {
    let world = World::new("life");
    let (mut supervise, lines) = start(&world);
    let mut state = State::default();
    let mut seen = Vec::new();
    let deadline = Instant::now() + WAIT;
    while state.helpers.get(&HelperName::Queue) != Some(&Phase::Running)
        || state.helpers.get(&HelperName::Resources) != Some(&Phase::Running)
    {
        match next(&lines, deadline) {
            Some(Ok(line)) => {
                state.apply(&line);
                seen.push(line);
            }
            other => panic!("while starting: {other:?}; status lines: {seen:#?}"),
        }
    }
    let pids = [
        supervise.pid(),
        helper_pid(&seen, HelperName::Queue),
        helper_pid(&seen, HelperName::Resources),
    ];
    // What a crash or a SIGKILL of the app does to the descriptor. The command channel stays open and
    // no stop command is sent, so the lifeline alone can be what ends supervise and its helpers.
    supervise.close_lifeline();
    // Waiting reaps supervise: a process that exited but was never waited for still answers signal 0.
    assert!(
        supervise.wait_exit(WAIT),
        "the closed lifeline ends supervise"
    );
    gone(&pids[1..], "the closed lifeline ends supervise's helpers");
    drop(supervise);
}

#[test]
fn commands_reach_supervise_and_a_bad_one_is_an_error_line() {
    let world = World::new("cmd");
    let (mut supervise, lines) = start(&world);
    let mut state = State::default();
    let _ = until(&lines, &mut state, "ready", |s| {
        matches!(s.startup, Some((StartupState::Ready, _)))
    });
    supervise.send(Control::Retry).expect("retry is accepted");
    supervise
        .send(Control::StopWaiting)
        .expect("the command is delivered");
    until(
        &lines,
        &mut state,
        "the refusal of stop-waiting while nothing is stopping",
        |s| s.last_error.is_some(),
    );
    assert_eq!(
        state.last_error.as_deref(),
        Some("stop-waiting only applies while helpers are stopping")
    );
    supervise.stop();
}
