//! Number words the Mac formats in Swift (`durationText`, `resourceBytes`, `resourceCores`, the fold line, the job
//! row's detail line). They are presentation, not rules: Go decides which words, tones and actions a job has, and
//! these only spell out the numbers it sends. The strings agree with `native/tests/fixtures/ui-copy.json`, which
//! `tests/words.rs` reads, as the Windows `Words` do. Numbers use a plain decimal point: the Mac formats with the
//! user's locale, which GTK's `printf` does not follow, so a locale with a decimal comma is a known difference.

use crate::model::{Confidence, Job, List, Observation, Prediction, PredictionSource, Tone};

/// "4m 35s": the largest unit and the one after it, at most two, the smaller rounded to nearest.
pub fn duration(seconds: f64) -> String {
    let total = seconds.round().max(0.0) as u64;
    const SIZE: [u64; 4] = [86_400, 3_600, 60, 1];
    const UNIT: [&str; 4] = ["d", "h", "m", "s"];
    let Some(first) = SIZE.iter().position(|size| total >= *size) else {
        return "0s".into();
    };
    let mut major = total / SIZE[first];
    let remainder = total % SIZE[first];
    if first == SIZE.len() - 1 {
        return format!("{major}{}", UNIT[first]);
    }
    let mut minor = (remainder as f64 / SIZE[first + 1] as f64).round() as u64;
    if minor * SIZE[first + 1] >= SIZE[first] {
        major += 1;
        minor = 0;
    }
    if minor == 0 {
        format!("{major}{}", UNIT[first])
    } else {
        format!("{major}{} {minor}{}", UNIT[first], UNIT[first + 1])
    }
}

/// Halves round away from zero, as the dashboard's `toLocaleString` does, so 1.25 reads 1.3 on both.
fn rounded(value: f64, places: i32) -> f64 {
    let scale = 10f64.powi(places);
    (value * scale).round() / scale
}

/// "1.25 GiB", up to two decimals.
pub fn gibibytes(bytes: f64) -> String {
    format!("{} GiB", rounded(bytes / 1_073_741_824.0, 2))
}

/// "1.3 CPU cores".
pub fn cores(value: f64) -> String {
    let count = rounded(value, 1).to_string();
    let noun = if count == "1" { "core" } else { "cores" };
    format!("{count} CPU {noun}")
}

/// The busy cores of the machine's total: "2.5/8 cores".
pub fn cpu_load(busy: f64, of: i64) -> String {
    format!("{:.1}/{of} cores", rounded(busy, 1))
}

/// The fold's button while it hides waiting jobs.
pub fn more_waiting(hidden: usize) -> String {
    format!("Show {hidden} more waiting")
}

pub const SHOW_FEWER: &str = "Show fewer";

/// "finished 4:33 PM" for today, "finished 18 Dec 2026 at 4:33 PM" for another day, as the Mac's abbreviated date and
/// shortened time read; the caller formats the two parts in the user's locale.
pub fn finished(today: bool, time: &str, date: &str) -> String {
    if today {
        format!("finished {time}")
    } else {
        format!("finished {date} at {time}")
    }
}

impl Confidence {
    pub fn name(self) -> &'static str {
        match self {
            Confidence::Unknown => "unknown",
            Confidence::Low => "low",
            Confidence::Medium => "medium",
            Confidence::High => "high",
        }
    }
}

impl PredictionSource {
    pub fn name(self) -> &'static str {
        match self {
            PredictionSource::Prior => "prior",
            PredictionSource::Variant => "variant",
            PredictionSource::Family => "family",
        }
    }
}

/// The job detail's Prediction line.
pub fn prediction_summary(prediction: &Prediction) -> String {
    format!(
        "Estimate {} · {} · {} confidence ({} runs, {})",
        gibibytes(prediction.memory_bytes),
        cores(prediction.cpu_cores),
        prediction.confidence.name(),
        prediction.samples,
        prediction.source.name()
    )
}

/// The job detail's Measured usage line.
pub fn observation_summary(observed: &Observation) -> String {
    let coverage = if observed.complete {
        ""
    } else if observed.samples > 0.0 {
        " · partial sample coverage"
    } else {
        " · collecting"
    };
    format!(
        "Memory {} · peak {} · {}{coverage}",
        gibibytes(observed.memory_bytes),
        gibibytes(observed.peak_memory_bytes),
        cores(observed.cpu_cores)
    )
}

/// The job detail's CPU cost line.
pub fn cpu_cost(observed: &Observation) -> String {
    format!(
        "{:.1} CPU-seconds over {} ({} samples)",
        rounded(observed.cpu_seconds, 1),
        duration(observed.duration_seconds),
        observed.samples
    )
}

/// Seconds since the epoch of a Go timestamp (RFC 3339, with or without fractional seconds and an offset).
pub fn parse_time(text: &str) -> Option<f64> {
    let time = gtk::glib::DateTime::from_iso8601(text, None).ok()?;
    Some(time.to_unix() as f64 + f64::from(time.microsecond()) / 1e6)
}

/// "finished 4:33 PM" for a finish today, "finished Dec 18, 4:33 PM" for another day, in the user's locale. A locale with
/// no AM/PM marker gets the 24-hour clock.
pub fn finished_text(seconds: f64) -> String {
    use gtk::glib::DateTime;
    let local = DateTime::from_unix_local(seconds as i64).ok();
    let now = DateTime::now_local().ok();
    let (Some(local), Some(now)) = (local, now) else {
        return String::new();
    };
    let marker = local.format("%p").map_or(String::new(), |m| m.to_string());
    let time = local
        .format(if marker.is_empty() { "%R" } else { "%-l:%M %p" })
        .map_or(String::new(), |t| t.to_string());
    let date = local
        .format("%-d %b %Y")
        .map_or(String::new(), |d| d.to_string());
    finished(
        local.year() == now.year() && local.day_of_year() == now.day_of_year(),
        &time,
        &date,
    )
}

/// A piece of a job row's detail line. `tone` colors it; `None` is the line's own secondary color.
#[derive(Debug, Clone, PartialEq)]
pub struct Segment {
    pub text: String,
    pub tone: Option<Tone>,
    /// The elapsed time: it changes every second, so a screen reader's name for the row leaves it out.
    pub live: bool,
}

fn plain(text: impl Into<String>) -> Segment {
    Segment {
        text: text.into(),
        tone: None,
        live: false,
    }
}

fn toned(text: impl Into<String>, tone: Tone) -> Segment {
    Segment {
        text: text.into(),
        tone: Some(tone),
        live: false,
    }
}

/// How the detail line sees times: the start and finish as seconds since the epoch, and the finish's words.
pub struct Clock<'a> {
    /// Seconds since the epoch.
    pub now: f64,
    /// Parses a Go timestamp to seconds since the epoch.
    pub parse: &'a dyn Fn(&str) -> Option<f64>,
    /// "finished 4:33 PM" for a finish time, as the caller's locale spells it.
    pub finished: &'a dyn Fn(f64) -> String,
}

/// How long the job ran, or has run so far.
pub fn elapsed(job: &Job, clock: &Clock) -> Option<f64> {
    let start = job.started_at.as_deref().and_then(clock.parse)?;
    let end = job
        .finished_at
        .as_deref()
        .and_then(clock.parse)
        .unwrap_or(clock.now);
    Some((end - start).max(0.0))
}

/// What a job row's detail line says: the line that matters for its section (running: elapsed time and memory
/// against the prediction; waiting: why it waits; finished: the outcome and when).
pub fn detail_line(job: &Job, clock: &Clock) -> Vec<Segment> {
    let prediction = job.resources.as_ref().map(|r| &r.prediction);
    let mut out = Vec::new();
    match job.list {
        List::Running => {
            // Go decides whether the line names the status (not for a plain running job under Running).
            let word = job.status_in_line.then_some(&job.status_word);
            if let Some(word) = word {
                out.push(toned(word.clone(), job.tone));
            }
            let started = job.started_at.as_deref().and_then(clock.parse).is_some();
            if let Some(elapsed) = elapsed(job, clock).filter(|_| started) {
                if word.is_some() {
                    out.push(plain("·"));
                }
                let expected = prediction.and_then(|p| p.duration_seconds);
                // Go's tone says whether it has run past its estimate; the words follow it.
                let mut segment = match expected {
                    Some(expected) if job.elapsed_tone != Tone::Neutral => toned(
                        format!("{}, over ~{}", duration(elapsed), duration(expected)),
                        job.elapsed_tone,
                    ),
                    Some(expected) => {
                        plain(format!("{} of ~{}", duration(elapsed), duration(expected)))
                    }
                    None => plain(duration(elapsed)),
                };
                segment.live = true;
                out.push(segment);
            }
            if let Some(observed) = job.resources.as_ref().and_then(|r| r.observed.as_ref()) {
                if word.is_some() || started {
                    out.push(plain("·"));
                }
                out.push(plain(match prediction {
                    Some(p) => format!(
                        "{} of est. {}",
                        gibibytes(observed.memory_bytes),
                        gibibytes(p.memory_bytes)
                    ),
                    None => gibibytes(observed.memory_bytes),
                }));
            }
        }
        List::Waiting => {
            out.push(toned(job.status_word.clone(), job.tone));
            out.push(plain(if job.wait_inline {
                job.wait_detail.clone()
            } else {
                format!("· {}", job.wait_detail)
            }));
            if let Some(p) = prediction {
                out.push(plain(format!("· est. {}", gibibytes(p.memory_bytes))));
            }
        }
        List::Finished => {
            out.push(toned(job.status_word.clone(), job.tone));
            if let Some(elapsed) = elapsed(job, clock) {
                out.push(plain(format!("· ran {}", duration(elapsed))));
            }
            if let Some(finish) = job.finished_at.as_deref().and_then(clock.parse) {
                out.push(plain(format!("· {}", (clock.finished)(finish))));
            }
        }
    }
    out
}

/// A job's name: its title, or the executable when it has none.
pub fn name(job: &Job) -> &str {
    if job.title.is_empty() {
        &job.executable
    } else {
        &job.title
    }
}

/// "project / branch", whichever exist.
pub fn context(job: &Job) -> String {
    [job.project.as_str(), job.branch.as_str()]
        .iter()
        .filter(|part| !part.is_empty())
        .copied()
        .collect::<Vec<_>>()
        .join(" / ")
}
