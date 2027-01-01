//! Changes to what Go has learned (the Mac's `LearningStore` mutations): the selection a merge works on, and the payload of each
//! change. Go decides (ADR 0014): it words every refusal (`rules`), checks every revision and answers with the group after the
//! change, so this file sends nothing that Go would not take and never overwrites what changed elsewhere: each change carries the
//! revision of the page it was made on, and a change made elsewhere since is refused by Go and shown, not retried. No display is
//! needed to test it; `learning_page.rs` draws it.

use crate::learning::{Detail, Pin, Rules};
use serde_json::{Value, json};

/// A group or a workload picked for a merge.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Item {
    pub identity: String,
    pub label: String,
    pub is_group: bool,
    /// The group the item sits in (a group sits in itself).
    pub source_group: String,
    /// The revision of the answer it was picked from.
    pub revision: i64,
}

impl Item {
    pub fn group(id: &str, label: &str, revision: i64) -> Self {
        Self {
            identity: id.into(),
            label: label.into(),
            is_group: true,
            source_group: id.into(),
            revision,
        }
    }

    pub fn workload(family: &str, label: &str, group: &str, revision: i64) -> Self {
        Self {
            identity: family.into(),
            label: label.into(),
            is_group: false,
            source_group: group.into(),
            revision,
        }
    }

    pub fn id(&self) -> String {
        format!(
            "{}:{}",
            if self.is_group { "group" } else { "workload" },
            self.identity
        )
    }
}

/// What a merge will take, across pages, filters and groups.
#[derive(Debug, Default, Clone, PartialEq, Eq)]
pub struct Selection(Vec<Item>);

impl Selection {
    pub fn items(&self) -> &[Item] {
        &self.0
    }

    pub fn is_empty(&self) -> bool {
        self.0.is_empty()
    }

    pub fn clear(&mut self) {
        self.0.clear();
    }

    pub fn contains(&self, item: &Item) -> bool {
        self.0.iter().any(|picked| picked.id() == item.id())
    }

    /// Adds the item, or takes it out when it is there. The selection is bounded, and every item is from one reading of the
    /// learning: Go's own sentences say which refusal this is.
    pub fn toggle(&mut self, item: &Item, rules: &Rules) -> Result<(), String> {
        if let Some(index) = self.0.iter().position(|picked| picked.id() == item.id()) {
            self.0.remove(index);
            return Ok(());
        }
        if i64::try_from(self.0.len()).is_ok_and(|n| n >= rules.max_selection) {
            return Err(rules.too_many.clone());
        }
        if self
            .0
            .first()
            .is_some_and(|first| first.revision != item.revision)
        {
            return Err(rules.selection_stale.clone());
        }
        self.0.push(item.clone());
        Ok(())
    }

    /// The selected groups, which are the possible destinations of a merge.
    pub fn targets(&self) -> Vec<&Item> {
        self.0.iter().filter(|item| item.is_group).collect()
    }

    /// A selected workload whose own group is selected too moves with that group: it is neither sent nor counted on its own.
    pub fn moves_with_its_group(&self, item: &Item) -> bool {
        !item.is_group
            && self
                .0
                .iter()
                .any(|picked| picked.is_group && picked.identity == item.source_group)
    }

    /// "To merge: 2 groups and 1 workload".
    pub fn summary(&self) -> String {
        let groups = i64::try_from(self.0.iter().filter(|i| i.is_group).count()).unwrap_or(0);
        let workloads = i64::try_from(
            self.0
                .iter()
                .filter(|i| !i.is_group && !self.moves_with_its_group(i))
                .count(),
        )
        .unwrap_or(0);
        let parts: Vec<String> = [(groups, "group"), (workloads, "workload")]
            .into_iter()
            .filter(|(count, _)| *count > 0)
            .map(|(count, word)| crate::learning::plural(count, word))
            .collect();
        format!("{}{}", crate::learning::copy::TO_MERGE, parts.join(" and "))
    }
}

/// A change ready to send: the operation, the group it names, the body Go reads, and what the answer must be.
#[derive(Debug, Clone, PartialEq)]
pub struct Change {
    pub operation: &'static str,
    pub id: String,
    pub payload: Vec<u8>,
    /// The answer is another group than the one named (a merge keeps its target, a split makes a new group).
    pub moves_selection: bool,
    /// The group the answer must be, when the operation says which.
    pub expect: Option<String>,
}

impl Change {
    fn new(operation: &'static str, id: &str, body: &Value) -> Self {
        Self {
            operation,
            id: id.into(),
            payload: body.to_string().into_bytes(),
            moves_selection: false,
            expect: None,
        }
    }

    /// Whether Go's answer is the group this change was about, as the Mac checks it before it shows the result.
    pub fn accepts(&self, answer: &Detail) -> bool {
        (self.moves_selection || answer.profile.id == self.id)
            && self.expect.as_ref().is_none_or(|e| *e == answer.profile.id)
            && (self.operation != "split" || answer.profile.id != self.id)
    }
}

/// Merges the selection into `target`: the other groups and the workloads that do not move with a group.
pub fn combine(selection: &Selection, target: &str, rules: &Rules) -> Result<Change, String> {
    let revision = selection
        .items()
        .first()
        .map(|first| first.revision)
        .ok_or_else(|| rules.need_other.clone())?;
    if target.len() != 64
        || !target
            .bytes()
            .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
    {
        return Err(rules.need_destination.clone());
    }
    if !selection
        .targets()
        .iter()
        .any(|item| item.identity == target)
    {
        return Err(rules.need_destination.clone());
    }
    let groups: Vec<&str> = selection
        .items()
        .iter()
        .filter(|item| item.is_group && item.identity != target)
        .map(|item| item.identity.as_str())
        .collect();
    let families: Vec<&str> = selection
        .items()
        .iter()
        .filter(|item| !item.is_group && !selection.moves_with_its_group(item))
        .map(|item| item.identity.as_str())
        .collect();
    if groups.is_empty() && families.is_empty() {
        return Err(rules.need_other.clone());
    }
    let mut change = Change::new(
        "combine",
        target,
        &json!({"revision": revision, "profileIds": groups, "families": families}),
    );
    change.moves_selection = true;
    change.expect = Some(target.into());
    Ok(change)
}

/// Moves one workload of a group into a group of its own.
pub fn split(detail: &Detail, family: &str) -> Option<Change> {
    if detail.profile.member_count <= 1 || !detail.members.iter().any(|m| m.family == family) {
        return None;
    }
    let mut change = Change::new(
        "split",
        &detail.profile.id,
        &json!({"revision": detail.revision, "family": family}),
    );
    change.moves_selection = true;
    Some(change)
}

/// Pins a parameter as significant or ignored, or clears the pin. Only a parameter the group lists can be pinned.
pub fn pin(detail: &Detail, feature: &str, pin: Option<Pin>) -> Option<Change> {
    if !detail.significance.iter().any(|s| s.feature == feature) {
        return None;
    }
    let word = pin.map(|p| match p {
        Pin::Significant => "significant",
        Pin::Ignored => "ignored",
    });
    Some(Change::new(
        "significance",
        &detail.profile.id,
        &json!({"revision": detail.revision, "feature": feature, "pin": word}),
    ))
}

/// Removes the group's measured runs, once confirmed.
pub fn reset(detail: &Detail) -> Change {
    Change::new(
        "reset",
        &detail.profile.id,
        &json!({"revision": detail.revision, "confirm": true}),
    )
}

/// The unit of the memory minimum.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Unit {
    Gib,
    Mib,
}

impl Unit {
    pub const ALL: [Unit; 2] = [Unit::Gib, Unit::Mib];

    pub fn name(self) -> &'static str {
        match self {
            Unit::Gib => "GiB",
            Unit::Mib => "MiB",
        }
    }

    pub fn bytes(self) -> f64 {
        match self {
            Unit::Gib => 1_073_741_824.0,
            Unit::Mib => 1_048_576.0,
        }
    }
}

/// What the corrections fields hold.
#[derive(Debug, Clone, Copy)]
pub struct Draft<'a> {
    pub label: &'a str,
    pub memory: &'a str,
    pub cpu: &'a str,
    pub unit: Unit,
}

/// A number as a field holds it: no grouping, no exponent, at most twelve decimals (the same rules as the Mac's `LearningNumbers`), and never a text
/// that `parse_number` would refuse: a fraction of exactly three digits after a whole part that is not zero gets a fourth
/// ("1.125" is shown "1.1250"), so the page can always read back what it shows.
pub fn number_text(value: f64) -> String {
    let trim = |text: String| -> String {
        if text.contains('.') {
            text.trim_end_matches('0').trim_end_matches('.').to_string()
        } else {
            text
        }
    };
    let mut text = trim(format!("{value:.12}"));
    // Smaller than twelve decimals can say: Rust's own text of the number never uses an exponent.
    if text == "0" && value > 0.0 {
        text = format!("{value}");
    }
    if could_be_a_thousand(&text) {
        text.push('0');
    }
    text
}

/// The unit's new text for the memory field: an untouched field is the stored number in the new unit, a number the person
/// typed is converted as it is; text that is not a number is left as it is (`None`).
pub fn switch_unit(detail: &Detail, text: &str, from: Unit, to: Unit) -> Option<String> {
    let shown = |unit: Unit| {
        detail
            .profile
            .memory_floor_bytes
            .map(|bytes| number_text(bytes as f64 / unit.bytes()))
    };
    if shown(from).is_some_and(|untouched| text.trim() == untouched) {
        return shown(to);
    }
    match parse_number(text) {
        Ok(Some(value)) => Some(number_text(value * from.bytes() / to.bytes())),
        _ => None,
    }
}

/// The fields a group's corrections start from.
pub fn draft_of(detail: &Detail, unit: Unit) -> (String, String, String) {
    let profile = &detail.profile;
    (
        profile.label.clone(),
        profile
            .memory_floor_bytes
            .map_or_else(String::new, |bytes| {
                number_text(bytes as f64 / unit.bytes())
            }),
        profile
            .cpu_floor_cores
            .map_or_else(String::new, number_text),
    )
}

/// Why a number typed in a field was not taken.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Refusal {
    /// Not a positive number: Go's own sentence for the field says so.
    Invalid,
    /// "1,024" or "1.024" could be a thousand or a fraction: nothing is guessed, and the text says how to write each.
    Ambiguous(String),
}

/// "1,024" or "12.288": one to three digits, a separator and exactly three digits could be a grouped thousand as well as a
/// fraction (a whole part of four digits or more, or none but zeros, cannot).
fn could_be_a_thousand(text: &str) -> bool {
    text.split_once(['.', ','])
        .is_some_and(|(whole, fraction)| {
            let whole = whole.trim_start_matches('0');
            fraction.len() == 3 && (1..=3).contains(&whole.len())
        })
}

/// A number typed in a field: blank is automatic. Only digits and one decimal sign, a point or a comma, are taken (no sign,
/// exponent, space or other script's digits). A separator followed by exactly three digits after a whole part of one to three
/// digits that is not zero can mean a thousand as well as a fraction, so it is refused rather than guessed ("0,125" and "1,5"
/// are fractions).
pub fn parse_number(text: &str) -> Result<Option<f64>, Refusal> {
    let trimmed = text.trim();
    if trimmed.is_empty() {
        return Ok(None);
    }
    if !trimmed
        .chars()
        .all(|c| c.is_ascii_digit() || c == '.' || c == ',')
        || trimmed.chars().filter(|c| matches!(c, '.' | ',')).count() > 1
        || !trimmed.chars().any(|c| c.is_ascii_digit())
    {
        return Err(Refusal::Invalid);
    }
    if could_be_a_thousand(trimmed) {
        return Err(Refusal::Ambiguous(trimmed.to_string()));
    }
    match trimmed.replace(',', ".").parse::<f64>() {
        Ok(value) if value.is_finite() && value > 0.0 => Ok(Some(value)),
        _ => Err(Refusal::Invalid),
    }
}

/// What a refused number says: Go's sentence for the field, or the words for a number that could be read two ways.
fn refused(why: Refusal, invalid: &str) -> String {
    match why {
        Refusal::Invalid => invalid.to_string(),
        Refusal::Ambiguous(text) => {
            let thousand: String = text.chars().filter(char::is_ascii_digit).collect();
            let fraction = format!("{}0", text.replace(',', "."));
            crate::learning::copy::AMBIGUOUS_NUMBER
                .replacen("{}", &text, 1)
                .replacen("{}", &thousand, 1)
                .replacen("{}", &fraction, 1)
        }
    }
}

/// The corrections as Go takes them, or Go's own sentence for what is wrong with a field. An untouched floor is sent back as it
/// was, exactly, so a number shown rounded never changes the stored one; a blank field is an explicit null (automatic).
pub fn edit(detail: &Detail, draft: &Draft) -> Result<Change, String> {
    let rules = &detail.rules;
    let label = draft.label.trim();
    if label.is_empty()
        || i64::try_from(label.chars().count()).is_ok_and(|n| n > rules.max_label_length)
        || label.chars().any(char::is_control)
    {
        return Err(rules.label_invalid.clone());
    }
    let profile = &detail.profile;
    // A field the person has not touched sends the number Go sent, exactly, whatever the text looks like; only a field that
    // was edited is read.
    let memory_unchanged = profile
        .memory_floor_bytes
        .is_some_and(|bytes| draft.memory.trim() == number_text(bytes as f64 / draft.unit.bytes()));
    let cpu_unchanged = profile
        .cpu_floor_cores
        .is_some_and(|cores| draft.cpu.trim() == number_text(cores));
    let memory_floor = if memory_unchanged {
        profile.memory_floor_bytes
    } else {
        let memory =
            parse_number(draft.memory).map_err(|why| refused(why, &rules.memory_number_invalid))?;
        let bytes = memory.map(|value| value * draft.unit.bytes());
        if let Some(bytes) = bytes
            && (bytes < 1.0 || bytes > rules.max_memory_bytes as f64)
        {
            return Err(rules.memory_invalid.clone());
        }
        bytes.map(|bytes| bytes.round() as i64)
    };
    let cpu_floor = if cpu_unchanged {
        profile.cpu_floor_cores
    } else {
        let cpu = parse_number(draft.cpu).map_err(|why| refused(why, &rules.cpu_number_invalid))?;
        if cpu.is_some_and(|cores| cores > rules.max_cpu_cores as f64) {
            return Err(rules.cpu_invalid.clone());
        }
        cpu
    };
    Ok(Change::new(
        "edit",
        &profile.id,
        &json!({
            "revision": detail.revision,
            "label": label,
            "memoryFloorBytes": memory_floor,
            "cpuFloorCores": cpu_floor,
        }),
    ))
}

/// Whether the fields hold something the group does not: a field Go would refuse counts as an edit.
pub fn is_unsaved(detail: &Detail, draft: &Draft) -> bool {
    let Ok(change) = edit(detail, draft) else {
        return true;
    };
    let body: Value = serde_json::from_slice(&change.payload).unwrap_or(Value::Null);
    let profile = &detail.profile;
    body["label"] != json!(profile.label)
        || body["memoryFloorBytes"] != json!(profile.memory_floor_bytes)
        || body["cpuFloorCores"] != json!(profile.cpu_floor_cores)
}
