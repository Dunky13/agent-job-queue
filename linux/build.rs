// A release build passes the Go build number as AGENT_QUEUE_BUILD (ADR 0014); a value that is set but
// is not a positive decimal integer would silently become an untracked build, so it stops the build.
fn main() {
    // The app's own symbolic icons, compiled into the binary (src/icons.rs).
    println!("cargo:rerun-if-changed=data");
    let out = std::env::var("OUT_DIR").expect("cargo sets OUT_DIR");
    let status = std::process::Command::new("glib-compile-resources")
        .args(["--sourcedir=data/icons", "--target"])
        .arg(format!("{out}/icons.gresource"))
        .arg("data/icons.gresource.xml")
        .status()
        .expect("glib-compile-resources is not installed (Debian and Ubuntu: libglib2.0-dev-bin; Fedora: glib2-devel; Arch: glib2-devel, or glib2 on older images)");
    assert!(status.success(), "glib-compile-resources failed");
    println!("cargo:rerun-if-env-changed=AGENT_QUEUE_BUILD");
    println!("cargo:rerun-if-env-changed=AGENT_QUEUE_VERSION");
    if let Ok(value) = std::env::var("AGENT_QUEUE_BUILD") {
        let valid =
            value.bytes().all(|b| b.is_ascii_digit()) && value.parse::<u32>().is_ok_and(|n| n > 0);
        assert!(
            valid,
            "AGENT_QUEUE_BUILD must be a positive decimal integer, not {value:?}"
        );
    }
    // A crash entry with another version is dropped unread (`src/report.rs`).
    if let Ok(value) = std::env::var("AGENT_QUEUE_VERSION") {
        let valid = value.len() <= 32
            && value
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b".+-".contains(&b));
        assert!(
            valid,
            "AGENT_QUEUE_VERSION must be at most 32 of [0-9A-Za-z.+-], not {value:?}"
        );
    }
}
