//! Where the app finds `agent-heavy`: next to itself, never on PATH (ADR 0016). This test owns the
//! process environment, which is why it is its own test binary.

use agent_queue::client::Client;
use std::os::unix::fs::PermissionsExt;

#[test]
fn only_the_file_beside_the_app_or_the_debug_override_is_found() {
    let dir = std::env::temp_dir().join(format!(
        "agent-queue-locate-{}-{}",
        std::process::id(),
        std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map_or(0, |d| d.as_nanos())
    ));
    std::fs::create_dir_all(&dir).unwrap();
    let controller = dir.join("agent-heavy");
    std::fs::write(&controller, "#!/bin/sh\n").unwrap();
    std::fs::set_permissions(&controller, std::fs::Permissions::from_mode(0o755)).unwrap();

    // SAFETY: this test binary has one test and starts no threads before it changes the environment.
    unsafe {
        std::env::set_var("PATH", &dir);
        std::env::remove_var("AGENT_QUEUE_HEAVY");
    }
    assert!(
        Client::locate().is_err(),
        "an agent-heavy on PATH is not ours"
    );

    // SAFETY: as above.
    unsafe { std::env::set_var("AGENT_QUEUE_HEAVY", &controller) };
    assert_eq!(
        Client::locate()
            .expect("the debug override is honored")
            .executable(),
        controller
    );
    let _ = std::fs::remove_dir_all(&dir);
}
