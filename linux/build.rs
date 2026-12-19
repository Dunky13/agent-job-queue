// A release build passes the Go build number as AGENT_QUEUE_BUILD (ADR 0014); a value that is set but
// is not a positive decimal integer would silently become an untracked build, so it stops the build.
fn main() {
    println!("cargo:rerun-if-env-changed=AGENT_QUEUE_BUILD");
    if let Ok(value) = std::env::var("AGENT_QUEUE_BUILD") {
        let valid =
            value.bytes().all(|b| b.is_ascii_digit()) && value.parse::<u32>().is_ok_and(|n| n > 0);
        assert!(
            valid,
            "AGENT_QUEUE_BUILD must be a positive decimal integer, not {value:?}"
        );
    }
}
