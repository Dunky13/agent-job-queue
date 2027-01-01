//! Number words the Mac formats in Swift (`durationText`, `resourceBytes`, `resourceCores`, the fold line, the job
//! row's detail line). They are presentation, not rules: Go decides which words, tones and actions a job has, and
//! these only spell out the numbers it sends. The strings agree with `native/tests/fixtures/ui-copy.json`, which
//! `tests/words.rs` reads, as the Windows `Words` do. Numbers use a plain decimal point: the Mac formats with the
//! user's locale, which GTK's `printf` does not follow, so a locale with a decimal comma is a known difference.

use crate::model::{
    Confidence, Hog, Host, Job, List, Observation, OverHeadroomValues, Prediction,
    PredictionSource, Tone,
};
use crate::system::copy::controls::DRAIN_BANNER;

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

/// How dates and times are spelled. The copy around them is English ("finished", "at"), and the Mac's output is English
/// month names in the locale's order ("20 Dec 2026 at 1:23:14 PM"), so the month names are always English; the platform's
/// locale decides whether the day or the month comes first (a year-first numeric locale reads day, month, year) and the
/// 12- or 24-hour clock, read from its own date and time patterns (`D_FMT` and `T_FMT`). `AGENT_QUEUE_LOCALE=en-US` pins American English for the fixture screenshots and the
/// tests, so captures compare across machines.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Style {
    order: Order,
    twelve_hour: bool,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum Order {
    Mdy,
    Dmy,
}

const MONTHS: [&str; 12] = [
    "Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec",
];

impl Style {
    pub const EN_US: Style = Style {
        order: Order::Mdy,
        twelve_hour: true,
    };

    /// The style of a locale's date and time patterns, as `nl_langinfo` gives them: the order is that of the day, the
    /// month and the year in `d_fmt`, and the clock is 12-hour when `t_fmt` names an AM/PM marker or a 12-hour field.
    pub fn from_patterns(d_fmt: &str, t_fmt: &str) -> Style {
        // Month-first only when the locale's numeric short date puts the month before both the day and the year (en_US,
        // `%m/%d/%Y`). Any other order, day-first (en_GB, nl_NL, de_DE) or year-first (sv_SE and en_CA `%Y-%m-%d`, ISO
        // `%F`: the month is before the day there, but after the year), is written day, month, year with an abbreviated
        // month: "20 Dec 2026".
        let at = |letters: &[char]| d_fmt.find(|c| letters.contains(&c));
        let year = at(&['Y', 'y']);
        let order = match (at(&['d', 'e']), at(&['m', 'b', 'B'])) {
            (Some(day), Some(month)) if month < day && year.is_none_or(|year| month < year) => {
                Order::Mdy
            }
            _ => Order::Dmy,
        };
        let twelve_hour = ["%p", "%P", "%r", "%I", "%l"]
            .iter()
            .any(|field| t_fmt.contains(field));
        Style { order, twelve_hour }
    }

    /// The pin when `AGENT_QUEUE_LOCALE` is `en-US`, else the locale GTK took from the environment.
    pub fn platform() -> Style {
        if std::env::var("AGENT_QUEUE_LOCALE").is_ok_and(|v| v == "en-US") {
            return Style::EN_US;
        }
        let pattern = |item| {
            // SAFETY: nl_langinfo returns a pointer to a static string of the current locale.
            unsafe {
                let raw = libc::nl_langinfo(item);
                if raw.is_null() {
                    String::new()
                } else {
                    std::ffi::CStr::from_ptr(raw).to_string_lossy().into_owned()
                }
            }
        };
        Style::from_patterns(&pattern(libc::D_FMT), &pattern(libc::T_FMT))
    }

    /// The abbreviated date: "Dec 20, 2026" or "20 Dec 2026", by the locale's order of day and month.
    pub fn date(self, time: &gtk::glib::DateTime) -> String {
        let month = MONTHS[usize::try_from(time.month() - 1).unwrap_or(0).min(11)];
        let (day, year) = (time.day_of_month(), time.year());
        match self.order {
            Order::Mdy => format!("{month} {day}, {year}"),
            Order::Dmy => format!("{day} {month} {year}"),
        }
    }

    /// The hour on a 12-hour clock, and its marker.
    fn twelve(time: &gtk::glib::DateTime) -> (i32, &'static str) {
        let hour = time.hour();
        ((hour + 11) % 12 + 1, if hour < 12 { "AM" } else { "PM" })
    }

    /// The short time: "4:33 PM", or "16:33" on a 24-hour clock.
    pub fn short_time(self, time: &gtk::glib::DateTime) -> String {
        if self.twelve_hour {
            let (hour, marker) = Self::twelve(time);
            format!("{hour}:{:02} {marker}", time.minute())
        } else {
            format!("{:02}:{:02}", time.hour(), time.minute())
        }
    }

    /// The time with seconds: "4:33:20 PM", or "16:33:20" on a 24-hour clock.
    pub fn full_time(self, time: &gtk::glib::DateTime) -> String {
        if self.twelve_hour {
            let (hour, marker) = Self::twelve(time);
            format!("{hour}:{:02}:{:02} {marker}", time.minute(), time.second())
        } else {
            format!(
                "{:02}:{:02}:{:02}",
                time.hour(),
                time.minute(),
                time.second()
            )
        }
    }
}

/// "<abbreviated date> at <time with seconds>", the job detail's timestamps, in the platform's style.
pub fn detail_time(value: &str, style: Style) -> String {
    gtk::glib::DateTime::from_iso8601(value, None)
        .ok()
        .and_then(|time| time.to_local().ok())
        .map_or_else(
            || value.to_string(),
            |time| format!("{} at {}", style.date(&time), style.full_time(&time)),
        )
}

/// "finished 4:33 PM" for a finish today, "finished Dec 18, 2026 at 4:33 PM" for another day, in the platform's style.
pub fn finished_text(seconds: f64) -> String {
    let now = gtk::glib::real_time() as f64 / 1_000_000.0;
    finished_text_at(seconds, now, Style::platform())
}

/// `finished_text` with the time it is and the style named, which the tests fix.
pub fn finished_text_at(seconds: f64, now: f64, style: Style) -> String {
    use gtk::glib::DateTime;
    let (Ok(local), Ok(today)) = (
        DateTime::from_unix_local(seconds as i64),
        DateTime::from_unix_local(now as i64),
    ) else {
        return String::new();
    };
    finished(
        local.year() == today.year() && local.day_of_year() == today.day_of_year(),
        &style.short_time(&local),
        &style.date(&local),
    )
}

/// The drain banner: Go's problem with the drain file, or "Draining until <end>. <effect>", the end as a time today, "tomorrow
/// <time>", or the date and time, as the Mac's `drainBanner`.
pub fn drain_banner(
    until: Option<&str>,
    problem: Option<&str>,
    effect: &str,
    now: f64,
    style: Style,
) -> String {
    use gtk::glib::DateTime;
    if let Some(problem) = problem {
        return problem.to_string();
    }
    let same_day =
        |a: &DateTime, b: &DateTime| a.year() == b.year() && a.day_of_year() == b.day_of_year();
    let end = until.and_then(parse_time).and_then(|seconds| {
        let (end, today) = (
            DateTime::from_unix_local(seconds as i64).ok()?,
            DateTime::from_unix_local(now as i64).ok()?,
        );
        let time = style.short_time(&end);
        Some(if same_day(&end, &today) {
            time
        } else if same_day(&end, &today.add_days(1).ok()?) {
            fill(DRAIN_BANNER[2], &[time])
        } else {
            // The Mac has the system format a date with a time; its "at" is not a literal of the Mac's source, so it is not shared copy.
            format!("{} at {time}", style.date(&end))
        })
    });
    fill(
        DRAIN_BANNER[0],
        &[
            end.unwrap_or_else(|| until.unwrap_or(DRAIN_BANNER[1]).to_string()),
            effect.to_string(),
        ],
    )
}

/// A piece of a job row's detail line. `tone` colors it; `None` is the line's own secondary color.
#[derive(Debug, Clone, PartialEq)]
pub struct Segment {
    pub text: String,
    pub tone: Option<Tone>,
    /// The elapsed time: it changes every second, so a screen reader's name for the row leaves it out.
    pub live: bool,
    /// What the pointer over it is told.
    pub help: Option<String>,
}

fn plain(text: impl Into<String>) -> Segment {
    Segment {
        text: text.into(),
        tone: None,
        live: false,
        help: None,
    }
}

fn toned(text: impl Into<String>, tone: Tone) -> Segment {
    Segment {
        text: text.into(),
        tone: Some(tone),
        live: false,
        help: None,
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
                if let Some(expected) = expected.filter(|_| job.elapsed_tone != Tone::Neutral) {
                    segment.help = Some(format!(
                        "Running longer than its ~{} estimate",
                        duration(expected)
                    ));
                }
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

/// "9%": a share from 0 to 1 in whole percents, halves away from zero, as the Mac's `percent`.
pub fn percent(share: f64) -> String {
    format!("{}%", (share * 100.0).round())
}

/// "1 kill", "3 kills": the Mac's `learningPlural`; `plural` is the word for more than one.
pub fn plural(count: i64, word: &str, plural: &str) -> String {
    format!("{count} {}", if count == 1 { word } else { plural })
}

/// Fills a shared-copy template: each `{}` in turn takes the next argument, as the Mac's `\(...)` interpolations do.
pub fn fill(template: &str, arguments: &[String]) -> String {
    let mut parts = template.split("{}");
    let mut out = parts.next().unwrap_or_default().to_string();
    for (part, argument) in parts.zip(arguments) {
        out.push_str(argument);
        out.push_str(part);
    }
    out
}

/// The Mac's words for the machine and what every other platform says (`platformWords` in the shared copy; Go words its own
/// sentences the same way).
pub const PLATFORM_WORDS: [(&str, &str); 4] = [
    ("This Mac", "This computer"),
    ("this Mac", "this computer"),
    ("The Mac", "The computer"),
    ("the Mac", "the computer"),
];

/// The Mac's static copy in this platform's words.
pub fn platform(text: &str) -> String {
    PLATFORM_WORDS
        .iter()
        .fold(text.to_string(), |text, (mac, other)| {
            text.replace(mac, other)
        })
}

/// The over-headroom notice with its numbers spelled as the job rows spell theirs. A template without its numbers is shown as
/// it is.
pub fn over_headroom_notice(template: &str, values: Option<&OverHeadroomValues>) -> String {
    let Some(values) = values else {
        return template.to_string();
    };
    template
        .replace("{memoryFree}", &gibibytes(values.memory_free_bytes))
        .replace("{memoryFreeShare}", &percent(values.memory_free_share))
        .replace("{cpuIdleShare}", &percent(values.cpu_idle_share))
}

/// The app using the most, as the meters' caption names it.
pub fn top_app(hog: &Hog) -> String {
    format!(
        "Using the most: {} {}",
        hog.name,
        gibibytes(hog.memory_bytes)
    )
}

/// The meters in words for a screen reader; `pressure` is Go's memory pressure word.
pub fn host_summary(host: &Host, pressure: Option<&str>) -> String {
    format!(
        "{} · {} available · CPU {}{}",
        pressure.unwrap_or("Pressure unknown"),
        gibibytes(host.available_memory_bytes),
        cpu_load(host.cpu_busy_cores, host.cpu_cores as i64),
        if host.complete == Some(false) {
            " · Collecting rates"
        } else {
            ""
        }
    )
}

/// A job's name: its title, or the executable when it has none.
pub fn name(job: &Job) -> &str {
    if job.title.is_empty() {
        &job.executable
    } else {
        &job.title
    }
}

/// A question's body, naming the job as the Mac's panel does: its name, its project and branch, its number and state,
/// then Go's sentence.
pub fn question_body(job: &Job, body: &str) -> String {
    let context = context(job);
    let context = if context.is_empty() {
        String::new()
    } else {
        format!("{context}\n")
    };
    format!(
        "{}\n{context}{}\n\n{body}",
        name(job),
        number_and_state(job)
    )
}

/// "Job #12 · Running".
pub fn number_and_state(job: &Job) -> String {
    format!("Job #{} · {}", job.id, job.status_word)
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

#[cfg(test)]
mod tests {
    use super::*;

    fn time() -> gtk::glib::DateTime {
        gtk::glib::DateTime::from_utc(2026, 12, 20, 13, 23, 14.0).unwrap()
    }

    /// The order and the clock come from a locale's own patterns, the month names are English whatever the locale, and
    /// the words around them are the copy's: en_US, en_GB, nl_NL, sv_SE and en_CA as glibc defines them.
    #[test]
    fn dates_and_times_follow_the_locales_patterns_in_english_words() {
        let check = |locale: &str, d_fmt, t_fmt, date: &str, short: &str, full: &str| {
            let style = Style::from_patterns(d_fmt, t_fmt);
            assert_eq!(style.date(&time()), date, "{locale} date");
            assert_eq!(style.short_time(&time()), short, "{locale} short time");
            assert_eq!(style.full_time(&time()), full, "{locale} time with seconds");
        };
        // Month first only for en_US; every other order, year-first included, is day, month, year.
        check(
            "en_US",
            "%m/%d/%Y",
            "%r",
            "Dec 20, 2026",
            "1:23 PM",
            "1:23:14 PM",
        );
        check(
            "en_GB",
            "%d/%m/%y",
            "%T",
            "20 Dec 2026",
            "13:23",
            "13:23:14",
        );
        check(
            "nl_NL",
            "%d-%m-%y",
            "%T",
            "20 Dec 2026",
            "13:23",
            "13:23:14",
        );
        check(
            "de_DE",
            "%d.%m.%Y",
            "%T",
            "20 Dec 2026",
            "13:23",
            "13:23:14",
        );
        check(
            "sv_SE",
            "%Y-%m-%d",
            "%H:%M:%S",
            "20 Dec 2026",
            "13:23",
            "13:23:14",
        );
        check(
            "en_CA",
            "%Y-%m-%d",
            "%r",
            "20 Dec 2026",
            "1:23 PM",
            "1:23:14 PM",
        );
        check("ISO", "%F", "%T", "20 Dec 2026", "13:23", "13:23:14");
        assert_eq!(Style::EN_US.date(&time()), "Dec 20, 2026");
    }

    /// Month names are the copy's English whatever the locale: every month of the year reads as its English abbreviation.
    #[test]
    fn every_month_is_spelled_in_english() {
        let style = Style::from_patterns("%d.%m.%Y", "%T");
        for (month, name) in (1..=12).zip(MONTHS) {
            let time = gtk::glib::DateTime::from_utc(2026, month, 5, 9, 0, 0.0).unwrap();
            assert_eq!(style.date(&time), format!("5 {name} 2026"));
            assert_eq!(Style::EN_US.date(&time), format!("{name} 5, 2026"));
        }
    }
}
