//! The build number this binary carries in its own image, the Rust side of
//! `internal/buildinfo` (ADR 0014, decision 9). The linker cannot set a Rust constant, so the
//! release build passes the same number the Go binaries are linked with in `AGENT_QUEUE_BUILD`,
//! and the compiler embeds it. An untracked build, as `cargo build` makes, has no number.

/// This app's build, or 0 for an untracked build.
pub fn embedded() -> u32 {
    option_env!("AGENT_QUEUE_BUILD")
        .and_then(parse)
        .unwrap_or(0)
}

/// A positive decimal integer, as in Go's `parse`; anything else is no build.
pub fn parse(value: &str) -> Option<u32> {
    value
        .parse::<u32>()
        .ok()
        .filter(|n| *n > 0 && value.bytes().all(|b| b.is_ascii_digit()))
}

#[derive(Debug, PartialEq, Eq)]
pub enum Pinned {
    /// The files on disk are this app's build.
    Same,
    /// A package upgrade replaced the files under the running app: offer **Restart to finish the update**.
    Changed,
    /// An untracked app never compares, so a development build never refuses.
    Untracked,
}

pub fn compare(embedded: u32, on_disk: u32) -> Pinned {
    match (embedded, on_disk) {
        (0, _) => Pinned::Untracked,
        (a, b) if a == b => Pinned::Same,
        _ => Pinned::Changed,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parse_accepts_only_positive_decimal_builds() {
        for (value, want) in [
            ("", None),
            ("0", None),
            ("-3", None),
            ("x", None),
            ("1.5", None),
            ("+4", None),
            ("412", Some(412)),
        ] {
            assert_eq!(parse(value), want, "{value:?}");
        }
        assert_eq!(embedded(), 0, "an unlinked test binary is untracked");
    }

    #[test]
    fn a_changed_build_is_reported_and_an_untracked_one_never_is() {
        assert_eq!(compare(7, 7), Pinned::Same);
        assert_eq!(compare(7, 8), Pinned::Changed);
        assert_eq!(compare(0, 8), Pinned::Untracked);
    }
}
