//! Learning (WP10): Go's answers read strictly against the recorded fixtures (`native/tests/fixtures/learning-*.json`, which Go's
//! `TestLearningContractGolden` pins to the real output), the commands the page sends, and the Mac's words for what it shows.
//! A field Go adds or drops, or a word outside its vocabulary, must break these tests and never render half a page.

use agent_queue::client::Command;
use agent_queue::learning::{
    self, Backend, Filter, Metric, Pin, copy, parse_catalog, parse_detail,
};
use agent_queue::learning_change::{self as change, Draft, Item, Selection, Unit};
use agent_queue::model::{Confidence, PredictionSource, Tone};
use agent_queue::words::{self, Style};
use serde_json::{Value, json};
use std::path::Path;

fn bytes(name: &str) -> Vec<u8> {
    let path = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../native/tests/fixtures")
        .join(name);
    std::fs::read(&path).unwrap_or_else(|e| panic!("{}: {e}", path.display()))
}

fn fixture(name: &str) -> Value {
    serde_json::from_slice(&bytes(name)).expect("fixture is JSON")
}

fn shared() -> Value {
    fixture("ui-copy.json")
}

const DETAILS: [&str; 6] = [
    "learning-detail.json",
    "learning-family.json",
    "learning-members.json",
    "learning-pending.json",
    "learning-confident.json",
    "learning-significance.json",
];

#[test]
fn the_recorded_catalogs_parse_with_go_words_unchanged() {
    let catalog = parse_catalog(&bytes("learning-catalog.json")).expect("learning-catalog.json");
    assert_eq!(
        (
            catalog.total,
            catalog.offset,
            catalog.limit,
            catalog.revision
        ),
        (7, 0, 100, 3)
    );
    assert_eq!(catalog.projects, ["big", "legacy", "small"]);
    assert_eq!(catalog.profiles.len(), 7);
    let first = &catalog.profiles[0];
    assert_eq!(first.label, "Edited tests");
    // Go words the confidence and tones it; the shell shows both as they are.
    assert_eq!(
        (
            first.confidence,
            first.confidence_text.as_str(),
            first.confidence_tone
        ),
        (Confidence::Unknown, "Unknown confidence", Tone::Neutral)
    );
    assert_eq!(first.cpu_floor_cores, Some(3.5));
    assert_eq!(first.memory_floor_bytes, Some(4_294_967_296));
    assert!(catalog.rules.max_selection > 0 && !catalog.rules.search_invalid.is_empty());
    assert_eq!(catalog.controller_applied_revision, Some(3));

    let empty = parse_catalog(&bytes("learning-empty-catalog.json")).expect("empty catalog");
    assert!(empty.profiles.is_empty() && empty.projects.is_empty());
    assert_eq!(empty.controller_applied_revision, None);
}

#[test]
fn the_recorded_groups_parse_with_go_words_unchanged() {
    for name in DETAILS {
        let detail = parse_detail(&bytes(name)).unwrap_or_else(|e| panic!("{name}: {e}"));
        assert!(detail.revision >= 3, "{name}");
        assert!(!detail.controller_text.is_empty(), "{name}");
    }
    let detail = parse_detail(&bytes("learning-detail.json")).unwrap();
    let prediction = detail.prediction.as_ref().expect("an estimate");
    assert_eq!(
        (
            prediction.confidence,
            prediction.source,
            prediction.family_samples
        ),
        (Confidence::Unknown, PredictionSource::Prior, 0)
    );
    assert_eq!(prediction.duration_seconds, None);
    assert_eq!(detail.members.len(), 2);
    assert_eq!(detail.member_page.total, 2);

    // A group's parameters: a pin, and the metric each difference is about.
    let found = parse_detail(&bytes("learning-significance.json")).unwrap();
    assert_eq!(found.significance[0].pinned, Some(Pin::Significant));
    assert_eq!(found.significance[1].pinned, None);
    assert_eq!(found.significance[1].differences[0].metric, Metric::Memory);
    assert_eq!(found.member_page.limit, 1);

    // The inspected workload and a page of members are Go's own.
    assert!(
        parse_detail(&bytes("learning-family.json"))
            .unwrap()
            .inspected_family
            .is_some()
    );
    assert_eq!(
        parse_detail(&bytes("learning-members.json"))
            .unwrap()
            .member_page
            .offset,
        1
    );
}

/// What the parser says to a reading changed by `edit`.
fn refused(name: &str, edit: impl FnOnce(&mut Value)) -> String {
    let mut value = fixture(name);
    edit(&mut value);
    let bytes = value.to_string().into_bytes();
    let result = if name.contains("catalog") {
        parse_catalog(&bytes).map(|_| ())
    } else {
        parse_detail(&bytes).map(|_| ())
    };
    result
        .expect_err(&format!("{name} was accepted"))
        .to_string()
}

#[test]
fn a_catalog_with_a_field_added_dropped_or_changed_is_refused() {
    let name = "learning-catalog.json";
    refused(name, |v| v["extra"] = json!(1));
    refused(name, |v| v["profiles"][0]["extra"] = json!(1));
    refused(name, |v| v["rules"]["extra"] = json!(1));
    for field in [
        "revision",
        "rules",
        "projects",
        "controllerText",
        "total",
        "limit",
    ] {
        refused(name, |v| {
            v.as_object_mut().unwrap().remove(field);
        });
    }
    for field in [
        "confidenceText",
        "confidenceTone",
        "significantFeatures",
        "lastRunAt",
        "tool",
    ] {
        refused(name, |v| {
            v["profiles"][0].as_object_mut().unwrap().remove(field);
        });
    }
    refused(name, |v| v["profiles"][0]["lastRunAt"] = json!("yesterday"));
    refused(name, |v| v["profiles"][0]["successCount"] = json!("four"));
    refused(name, |v| v["total"] = json!(-1));
    refused(name, |v| v["limit"] = json!(0));
}

#[test]
fn a_kind_go_does_not_publish_is_refused_not_guessed() {
    let catalog = "learning-catalog.json";
    assert!(refused(catalog, |v| v["profiles"][0]["tool"] = json!("ruby")).contains("tool"));
    assert!(
        refused(catalog, |v| v["profiles"][0]["operation"] = json!("deploy")).contains("operation")
    );
    refused(catalog, |v| {
        v["profiles"][0]["confidence"] = json!("certain")
    });
    refused(catalog, |v| {
        v["profiles"][0]["confidenceTone"] = json!("purple")
    });
    refused(catalog, |v| v["profiles"][0]["id"] = json!(""));
    let detail = "learning-significance.json";
    refused(detail, |v| {
        v["significance"][0]["pinned"] = json!("forever")
    });
    refused(detail, |v| {
        v["significance"][1]["differences"][0]["metric"] = json!("disk")
    });
    refused("learning-detail.json", |v| {
        v["prediction"]["source"] = json!("guess")
    });
    refused("learning-detail.json", |v| {
        v["prediction"]["confidence"] = json!("certain")
    });
    refused("learning-detail.json", |v| {
        v["members"][0]["tool"] = json!("ruby")
    });
    refused("learning-detail.json", |v| {
        v["truncated"]["groups"] = json!(true)
    });
}

#[test]
fn a_page_that_names_one_thing_twice_or_too_much_is_refused() {
    let catalog = "learning-catalog.json";
    let why = refused(catalog, |v| {
        let first = v["profiles"][0].clone();
        v["profiles"][1] = first;
    });
    assert!(why.contains("appears twice"), "{why}");
    let why = refused(catalog, |v| {
        v["projects"] = Value::Array((0..501).map(|i| json!(format!("project-{i}"))).collect());
    });
    assert!(why.contains("too many"), "{why}");
    for (field, list) in [("members", "family"), ("variants", "id"), ("runs", "id")] {
        let why = refused("learning-detail.json", |v| {
            let first = v[field][0].clone();
            v[field].as_array_mut().unwrap().push(first);
        });
        assert!(why.contains("twice"), "{field} ({list}): {why}");
    }
    let why = refused("learning-significance.json", |v| {
        let first = v["significance"][0].clone();
        v["significance"].as_array_mut().unwrap().push(first);
    });
    assert!(why.contains("twice"), "{why}");
}

#[test]
fn a_group_with_a_field_added_or_dropped_is_refused() {
    let name = "learning-detail.json";
    refused(name, |v| v["extra"] = json!(true));
    refused(name, |v| v["members"][0]["extra"] = json!(true));
    refused(name, |v| v["prediction"]["extra"] = json!(true));
    for field in [
        "rules",
        "profile",
        "memberPage",
        "members",
        "variants",
        "runs",
        "significance",
        "truncated",
        "prediction",
        "predictionMachine",
        "revision",
    ] {
        refused(name, |v| {
            v.as_object_mut().unwrap().remove(field);
        });
    }
    for field in ["measurements", "features", "executable"] {
        refused(name, |v| {
            v["members"][0].as_object_mut().unwrap().remove(field);
        });
    }
    refused(name, |v| {
        v["runs"][0].as_object_mut().unwrap().remove("success");
    });
}

#[test]
fn the_fields_go_sends_only_sometimes_may_be_absent_and_nothing_else() {
    // `message` is set only on the result of a change, `inspectedFamily` only when one workload was inspected.
    let mut changed = fixture("learning-detail.json");
    changed["message"] = json!("Group renamed.");
    let parsed = parse_detail(changed.to_string().as_bytes()).unwrap();
    assert_eq!(parsed.message.as_deref(), Some("Group renamed."));
    assert_eq!(
        parse_detail(&bytes("learning-detail.json"))
            .unwrap()
            .message,
        None
    );
    // No estimate until the machine is known: the null Go sends, not a missing field.
    let mut none = fixture("learning-detail.json");
    none["prediction"] = Value::Null;
    none["predictionMachine"] = Value::Null;
    assert!(
        parse_detail(none.to_string().as_bytes())
            .unwrap()
            .prediction
            .is_none()
    );
}

#[test]
fn the_page_asks_for_what_the_mac_asks_for() {
    let filter = Filter {
        project: Some("big".into()),
        tool: Some("go".into()),
        confidence: Some("low".into()),
        significant: true,
    };
    let list = Command::profiles_list(50, 50, "race tests", &filter);
    assert_eq!(
        list.arguments,
        [
            "profiles",
            "list",
            "--offset",
            "50",
            "--limit",
            "50",
            "--query",
            "race tests",
            "--project",
            "big",
            "--tool",
            "go",
            "--confidence",
            "low",
            "--significant",
            "--json"
        ]
    );
    let plain = Command::profiles_list(-3, 50, "", &Filter::default());
    assert_eq!(
        plain.arguments,
        [
            "profiles", "list", "--offset", "0", "--limit", "50", "--query", "", "--json"
        ]
    );
    let show = Command::profiles_show("abc", None);
    assert_eq!(show.arguments, ["profiles", "show", "abc", "--json"]);
    let members = Command::profiles_show("abc", Some(("go", 256)));
    assert_eq!(
        members.arguments,
        [
            "profiles",
            "show",
            "abc",
            "--members-query",
            "go",
            "--members-offset",
            "256",
            "--json"
        ]
    );
    // Reads report Go's refusal in Go's words, and never hold the window for longer than the Mac does.
    for command in [&list, &show, &members] {
        assert!(command.structured_errors && command.input.is_none());
        assert_eq!(command.timeout.as_secs(), 25);
    }
}

#[test]
fn a_recording_answers_as_go_does_and_nothing_else() {
    let backend = Backend::Recorded {
        catalog: bytes("learning-catalog.json"),
        detail: bytes("learning-detail.json"),
    };
    assert_eq!(backend.catalog(0, "", &Filter::default()).unwrap().total, 7);
    assert_eq!(
        backend.detail("anything", None).unwrap().profile.label,
        "Edited tests"
    );
    let broken = Backend::Recorded {
        catalog: b"{}".to_vec(),
        detail: b"[]".to_vec(),
    };
    assert!(broken.catalog(0, "", &Filter::default()).is_err());
    assert!(broken.detail("x", None).is_err());
}

// ---- Words -----------------------------------------------------------------------------------------------------------

#[test]
fn the_learning_labels_are_the_shared_copy_in_this_platforms_words() {
    let copy_json = shared();
    let labels: Vec<String> = copy_json["learning"]
        .as_array()
        .unwrap()
        .iter()
        .map(|v| v.as_str().unwrap().to_string())
        .collect();
    let ours: Vec<String> = copy::SHARED.iter().map(|s| words::platform(s)).collect();
    for label in &labels {
        let want = words::platform(label);
        assert!(
            ours.contains(&want),
            "the Mac's label {label:?} is not on the Linux page"
        );
    }
    for ours in copy::SHARED {
        let wanted = labels
            .iter()
            .any(|l| words::platform(l) == words::platform(ours));
        assert!(wanted || ours == "cores", "{ours:?} is not the Mac's label");
    }
    // Names the machine only as this platform does.
    for text in &ours {
        assert!(!text.contains("Mac"), "{text}");
    }
    assert_eq!(words::platform(copy::ESTIMATE), "Estimate on this computer");
    assert_eq!(
        words::platform(copy::NO_ESTIMATE),
        "No estimate until this computer is identified. Nothing is invented meanwhile."
    );
}

#[test]
fn the_page_words_are_the_shared_page_copy() {
    let page = &shared()["learningPage"];
    let text = |key: &str| {
        page[key]
            .as_str()
            .unwrap_or_else(|| panic!("learningPage.{key}"))
    };
    assert_eq!(copy::SEARCH_HELP, text("searchHelp"));
    assert_eq!(copy::SIGNIFICANT_HELP, text("significantHelp"));
    assert_eq!(copy::SIGNIFICANT_NAME, text("significantName"));
    assert_eq!(copy::SHOW_GROUP, text("showGroup"));
    assert_eq!(copy::CLOSE, text("close"));
    assert_eq!(copy::SIGNIFICANT_PARAMETER, text("significantParameter"));
    assert_eq!(copy::SIGNIFICANT_TAG_HELP, text("significantTagHelp"));
    assert_eq!(copy::MINIMUMS, text("minimums"));
    assert_eq!(copy::AUTOMATIC, text("automatic"));
    assert_eq!(copy::PARAMETERS_HELP, text("parametersHelp"));
    assert_eq!(copy::TRUNCATED, text("truncated"));
    assert_eq!(copy::WORKLOAD_UNNAMED, text("workloadUnnamed"));
    assert_eq!(copy::LOAD_FAILED, text("loadFailed"));
    assert_eq!(copy::GROUP_FAILED, text("groupFailed"));
    assert_eq!(copy::MEMBERS_CHANGED, text("membersChanged"));
    assert_eq!(copy::MEMBERS_WRONG_PAGE, text("membersWrongPage"));
    assert_eq!(copy::MERGE_TITLE, text("mergeTitle"));
    assert_eq!(copy::MERGE_EFFECT, text("mergeEffect"));
    assert_eq!(copy::SPLIT_BODY, text("splitBody"));
    assert_eq!(copy::RESET_BODY, text("resetBody"));
    assert_eq!(copy::TO_MERGE, text("toMerge"));
    assert_eq!(copy::BACK, text("back"));
    assert_eq!(copy::CONFIRM_FAILED, text("confirmFailed"));
    assert_eq!(copy::REFRESH_FAILED, text("refreshFailed"));
    assert_eq!(copy::OTHER_WORKLOAD, text("otherWorkload"));
    let list = |key: &str| -> Vec<String> {
        page[key]
            .as_array()
            .unwrap()
            .iter()
            .map(|v| v.as_str().unwrap().to_string())
            .collect()
    };
    assert_eq!(list("itemKinds"), [copy::GROUP, copy::WORKLOAD]);
    assert_eq!(
        list("pins"),
        [copy::PIN, copy::IGNORE, copy::UNPIN, copy::STOP_IGNORING]
    );
    assert_eq!(
        list("pinHelps"),
        [copy::PIN_HELP, copy::IGNORE_HELP, copy::UNPIN_HELP]
    );
    assert_eq!(
        list("menu"),
        [
            copy::SHOW_GROUP_ITEM,
            copy::ADD_ITEM,
            copy::REMOVE_ITEM,
            copy::MERGE_INTO_ITEM,
            copy::SPLIT_ITEM
        ]
    );
    assert_eq!(list("fields")[..1], [copy::RAM_UNIT]);
    assert_eq!(
        list("fields")[1..],
        agent_queue::learning_change::Unit::ALL.map(|unit| unit.name())
    );
    let titles: Vec<&str> = page["filterTitles"]
        .as_array()
        .unwrap()
        .iter()
        .map(|t| t.as_str().unwrap())
        .collect();
    let names = [
        copy::PROJECT_FILTER,
        copy::TOOL_FILTER,
        copy::CONFIDENCE_FILTER,
    ];
    for (title, name) in titles.iter().zip(names) {
        assert_eq!(
            words::fill(text("filterName"), &[(*title).to_string()]),
            name
        );
    }
}

#[test]
fn the_estimate_line_is_the_shared_estimate_line() {
    for case in shared()["estimates"].as_array().unwrap() {
        let confidence = match case["confidence"].as_str().unwrap() {
            "low" => Confidence::Low,
            "high" => Confidence::High,
            "medium" => Confidence::Medium,
            _ => Confidence::Unknown,
        };
        let samples = case["familySamples"].as_i64();
        // The shared text is the Mac's, which says "this Mac": the platform's words are the same text with its own.
        assert_eq!(
            learning::estimate_basis(confidence, samples),
            words::platform(case["text"].as_str().unwrap())
        );
    }
}

fn significance(value: &Value) -> learning::Significance {
    serde_json::from_value(value.clone()).expect("a parameter as Go publishes it")
}

#[test]
fn a_parameters_words_are_the_shared_words() {
    for case in shared()["learningFindings"].as_array().unwrap() {
        let finding = significance(&case["significance"]);
        assert_eq!(
            learning::finding_word(&finding),
            case["word"].as_str().unwrap()
        );
        assert_eq!(learning::finding(&finding), case["text"].as_str().unwrap());
    }
    // A ratio is spelled to one decimal with ties to even, as the Mac's number style does, and "less" is the reciprocal.
    let mut finding = significance(&shared()["learningFindings"][1]["significance"]);
    for (ratio, want) in [
        (2.25, "2.2× more"),
        (1.5, "1.5× more"),
        (0.4, "2.5× less"),
        (3.04, "3× more"),
        (1000.0, "1,000× more"),
    ] {
        finding.differences[0].ratio = ratio;
        assert!(
            learning::finding(&finding).contains(want),
            "{ratio}: {}",
            learning::finding(&finding)
        );
    }
    // A ratio of nothing is no difference at all.
    finding.differences[0].ratio = 0.0;
    assert!(
        learning::finding(&finding).starts_with("Kept apart by your pin."),
        "{}",
        learning::finding(&finding)
    );
}

#[test]
fn counts_floors_and_lines_are_spelled_as_the_mac_spells_them() {
    assert_eq!(learning::plural(1, "run"), "1 run");
    assert_eq!(learning::plural(1234, "run"), "1,234 runs");
    assert_eq!(learning::plural(0, "workload"), "0 workloads");
    assert_eq!(learning::plural(2, "successful run"), "2 successful runs");
    assert_eq!(learning::memory_floor(300), "300 bytes");
    assert_eq!(learning::memory_floor(536_870_912), "512 MiB");
    assert_eq!(learning::memory_floor(1_572_864), "1.5 MiB");
    assert_eq!(learning::memory_floor(4_294_967_296), "4 GiB");
    assert_eq!(learning::memory_floor(1_048_576_000), "1,000 MiB");
    // The Mac spells a double as Swift does: "2.0", never "2".
    assert_eq!(learning::cpu_floor(2.0), "2.0 CPU cores");
    assert_eq!(learning::cpu_floor(1.0), "1.0 CPU core");
    assert_eq!(learning::cpu_floor(0.5), "0.5 CPU cores");
    assert_eq!(learning::tool_name("go"), "Go");
    assert_eq!(learning::tool_name("javascript"), "JavaScript");
    assert_eq!(learning::tool_name("gmake"), "GNU make");
    assert_eq!(learning::confidence_name("unknown"), "Unknown");

    let catalog = parse_catalog(&bytes("learning-catalog.json")).unwrap();
    let first = &catalog.profiles[0];
    assert_eq!(
        learning::group_line(first, Style::EN_US),
        "4 runs · 2 incomplete · peak 1 GiB · 1 CPU core · last run Sep 21, 2026"
    );
    assert_eq!(learning::page_label(&catalog), "1–7 of 7");
    let empty = parse_catalog(&bytes("learning-empty-catalog.json")).unwrap();
    assert_eq!(learning::page_label(&empty), "No learned workloads");
    assert_eq!(first.tags(), ["big", "Go", "tests"]);

    let detail = parse_detail(&bytes("learning-detail.json")).unwrap();
    assert_eq!(
        learning::estimate_line(detail.prediction.as_ref().unwrap()),
        "4 GiB · 3.5 CPU cores"
    );
    assert_eq!(
        learning::member_label(&detail, "0123456789abcdef"),
        "Workload 0123456789ab"
    );
    assert_eq!(
        learning::member_label(&detail, &detail.members[0].family),
        "Go tests"
    );
    assert_eq!(
        learning::variant_line(&detail, &detail.variants[0]),
        "Go tests · 2 successful · 1 incomplete · 1 GiB · 1 CPU core"
    );
}

#[test]
fn a_search_is_checked_against_gos_own_limit() {
    let catalog = parse_catalog(&bytes("learning-catalog.json")).unwrap();
    let rules = &catalog.rules;
    assert!(learning::search_is_valid("race tests", rules));
    assert!(!learning::search_is_valid("tab\there", rules));
    let long = "x".repeat(usize::try_from(rules.max_search_length).unwrap() + 1);
    assert!(!learning::search_is_valid(&long, rules));
}

// ---- Changes ---------------------------------------------------------------------------------------------------------

fn detail() -> learning::Detail {
    parse_detail(&bytes("learning-detail.json")).unwrap()
}

fn rules() -> learning::Rules {
    parse_catalog(&bytes("learning-catalog.json"))
        .unwrap()
        .rules
}

fn id(letter: char) -> String {
    letter.to_string().repeat(64)
}

fn body(change: &change::Change) -> Value {
    serde_json::from_slice(&change.payload).unwrap()
}

#[test]
fn the_selection_is_bounded_and_comes_from_one_reading() {
    let rules = rules();
    let mut selection = Selection::default();
    let (a, b) = (Item::group(&id('a'), "A", 3), Item::group(&id('b'), "B", 3));
    selection.toggle(&a, &rules).unwrap();
    selection.toggle(&b, &rules).unwrap();
    assert_eq!(selection.summary(), "To merge: 2 groups");
    // A workload of a selected group moves with it and is not counted; one of another group is.
    let inside = Item::workload("w1", "W1", &id('a'), 3);
    let outside = Item::workload("w2", "W2", &id('c'), 3);
    selection.toggle(&inside, &rules).unwrap();
    selection.toggle(&outside, &rules).unwrap();
    assert!(selection.moves_with_its_group(&inside) && !selection.moves_with_its_group(&outside));
    assert_eq!(selection.summary(), "To merge: 2 groups and 1 workload");
    // Taking an item out is the same call, and a workload alone says so in the singular.
    selection.toggle(&a, &rules).unwrap();
    selection.toggle(&b, &rules).unwrap();
    assert_eq!(selection.summary(), "To merge: 2 workloads");
    selection.toggle(&inside, &rules).unwrap();
    assert_eq!(selection.summary(), "To merge: 1 workload");
    // Go's own sentences refuse the rest: another reading, and too many.
    let stale = Item::group(&id('d'), "D", 4);
    assert_eq!(
        selection.toggle(&stale, &rules),
        Err(rules.selection_stale.clone())
    );
    let mut small = rules.clone();
    small.max_selection = 1;
    assert_eq!(
        selection.toggle(&Item::group(&id('e'), "E", 3), &small),
        Err(small.too_many.clone())
    );
    assert_eq!(selection.items().len(), 1, "a refused item is not added");
}

#[test]
fn a_merge_sends_the_other_groups_and_the_workloads_that_do_not_move_with_one() {
    let rules = rules();
    let mut selection = Selection::default();
    for item in [
        Item::group(&id('a'), "A", 3),
        Item::group(&id('b'), "B", 3),
        Item::workload("w1", "W1", &id('a'), 3),
        Item::workload("w2", "W2", &id('c'), 3),
    ] {
        selection.toggle(&item, &rules).unwrap();
    }
    let made = change::combine(&selection, &id('b'), &rules).unwrap();
    assert_eq!(
        (made.operation, made.id.as_str()),
        ("combine", id('b').as_str())
    );
    assert_eq!(
        body(&made),
        json!({"revision": 3, "profileIds": [id('a')], "families": ["w2"]})
    );
    // The answer must be the group kept; a different one is not taken for the change.
    let mut answer = detail();
    answer.profile.id = id('b');
    assert!(made.accepts(&answer));
    answer.profile.id = id('a');
    assert!(!made.accepts(&answer));
    // What Go's sentences say for each way it cannot go ahead.
    assert_eq!(
        change::combine(&selection, &id('c'), &rules).unwrap_err(),
        rules.need_destination
    );
    assert_eq!(
        change::combine(&selection, "not-a-group", &rules).unwrap_err(),
        rules.need_destination
    );
    assert_eq!(
        change::combine(&selection, &id('B'), &rules).unwrap_err(),
        rules.need_destination
    );
    let mut alone = Selection::default();
    alone
        .toggle(&Item::group(&id('a'), "A", 3), &rules)
        .unwrap();
    assert_eq!(
        change::combine(&alone, &id('a'), &rules).unwrap_err(),
        rules.need_other
    );
    assert_eq!(
        change::combine(&Selection::default(), &id('a'), &rules).unwrap_err(),
        rules.need_other
    );
}

#[test]
fn a_split_a_pin_and_a_reset_carry_the_revision_they_were_asked_on() {
    let detail = detail();
    let family = detail.members[0].family.clone();
    let split = change::split(&detail, &family).expect("two workloads");
    assert_eq!(body(&split), json!({"revision": 3, "family": family}));
    assert_eq!(
        (split.operation, split.id.as_str()),
        ("split", detail.profile.id.as_str()),
        "a split names the group the workload leaves"
    );
    assert!(
        !split.accepts(&detail),
        "a split answers with the new group, not the old one"
    );
    let mut other = detail.clone();
    other.profile.id = id('9');
    assert!(split.accepts(&other));
    assert!(change::split(&detail, "not-a-member").is_none());
    let mut single = detail.clone();
    single.profile.member_count = 1;
    assert!(
        change::split(&single, &family).is_none(),
        "a lone workload has nowhere to go"
    );

    let reset = change::reset(&detail);
    assert_eq!(
        (reset.operation, body(&reset)),
        ("reset", json!({"revision": 3, "confirm": true}))
    );
    assert_eq!(reset.id, detail.profile.id);
    assert!(reset.accepts(&detail));

    let found = parse_detail(&bytes("learning-significance.json")).unwrap();
    let pinned = change::pin(&found, "flag:-race", None).unwrap();
    assert_eq!(
        (pinned.operation, pinned.id.as_str()),
        ("significance", found.profile.id.as_str())
    );
    assert_eq!(
        body(&pinned),
        json!({"revision": 4, "feature": "flag:-race", "pin": null})
    );
    assert_eq!(
        body(&change::pin(&found, "scope:all", Some(Pin::Significant)).unwrap())["pin"],
        "significant"
    );
    assert_eq!(
        body(&change::pin(&found, "scope:all", Some(Pin::Ignored)).unwrap())["pin"],
        "ignored"
    );
    assert!(change::pin(&found, "flag:-unlisted", None).is_none());
}

fn draft<'a>(label: &'a str, memory: &'a str, cpu: &'a str, unit: Unit) -> Draft<'a> {
    Draft {
        label,
        memory,
        cpu,
        unit,
    }
}

#[test]
fn the_corrections_are_what_go_takes_or_go_s_own_sentence() {
    let detail = detail();
    let rules = detail.rules.clone();
    // The fields start from the group: 4 GiB and 3.5 cores are shown as such.
    let (label, memory, cpu) = change::draft_of(&detail, Unit::Gib);
    assert_eq!(
        (label.as_str(), memory.as_str(), cpu.as_str()),
        ("Edited tests", "4", "3.5")
    );
    assert_eq!(change::draft_of(&detail, Unit::Mib).1, "4096");
    // Untouched, the floors go back exactly as they were; a blank field is an explicit null (automatic).
    let same = change::edit(&detail, &draft(&label, &memory, &cpu, Unit::Gib)).unwrap();
    assert_eq!(
        (same.operation, same.id.as_str()),
        ("edit", detail.profile.id.as_str())
    );
    assert_eq!(
        body(&same),
        json!({"revision": 3, "label": "Edited tests", "memoryFloorBytes": 4_294_967_296_i64, "cpuFloorCores": 3.5})
    );
    assert!(!change::is_unsaved(
        &detail,
        &draft(&label, &memory, &cpu, Unit::Gib)
    ));
    let blank = change::edit(&detail, &draft("  Renamed ", " ", "", Unit::Gib)).unwrap();
    assert_eq!(
        body(&blank),
        json!({"revision": 3, "label": "Renamed", "memoryFloorBytes": null, "cpuFloorCores": null})
    );
    assert!(
        blank
            .payload
            .windows(21)
            .any(|w| w == b"\"memoryFloorBytes\":nu"),
        "an explicit null, not an omission"
    );
    // A number typed in a field is rounded to a byte, a comma is a point, and MiB is a unit of its own.
    let typed = change::edit(&detail, &draft("Edited tests", "1,5", "2", Unit::Gib)).unwrap();
    assert_eq!(body(&typed)["memoryFloorBytes"], 1_610_612_736_i64);
    assert_eq!(body(&typed)["cpuFloorCores"], 2.0);
    let mib = change::edit(&detail, &draft("Edited tests", "512", "3.5", Unit::Mib)).unwrap();
    assert_eq!(body(&mib)["memoryFloorBytes"], 536_870_912_i64);
    assert_eq!(
        body(&mib)["cpuFloorCores"],
        3.5,
        "an unchanged number is the stored one"
    );
    assert!(change::is_unsaved(
        &detail,
        &draft("Edited tests", "512", "3.5", Unit::Gib)
    ));
    // Go's sentences, each for its own mistake; nothing is sent.
    let long = "x".repeat(usize::try_from(rules.max_label_length).unwrap() + 1);
    for (draft, want) in [
        (draft("", "4", "3.5", Unit::Gib), &rules.label_invalid),
        (draft(&long, "4", "3.5", Unit::Gib), &rules.label_invalid),
        (draft("a\tb", "4", "3.5", Unit::Gib), &rules.label_invalid),
        (
            draft("A", "four", "3.5", Unit::Gib),
            &rules.memory_number_invalid,
        ),
        (
            draft("A", "-1", "3.5", Unit::Gib),
            &rules.memory_number_invalid,
        ),
        (
            draft("A", "0", "3.5", Unit::Gib),
            &rules.memory_number_invalid,
        ),
        (
            draft("A", "inf", "3.5", Unit::Gib),
            &rules.memory_number_invalid,
        ),
        (
            draft("A", "4", "many", Unit::Gib),
            &rules.cpu_number_invalid,
        ),
        (
            draft("A", "99999999", "1", Unit::Gib),
            &rules.memory_invalid,
        ),
        (draft("A", "4", "100000", Unit::Gib), &rules.cpu_invalid),
    ] {
        assert_eq!(
            change::edit(&detail, &draft).unwrap_err(),
            *want,
            "{draft:?}"
        );
        assert!(
            change::is_unsaved(&detail, &draft),
            "a field Go would refuse is an edit: {draft:?}"
        );
    }
    // A number is shown without grouping and with at most twelve decimals.
    for (value, want) in [
        (4.0, "4"),
        (0.5, "0.5"),
        (3.5, "3.5"),
        (1234567.0, "1234567"),
        (1e-10, "0.0000000001"),
        (1e-13, "0.0000000000001"),
        (0.1 + 0.2, "0.3"),
        // A text the page's own parser would refuse as a possible thousand gets a fourth decimal.
        (1.125, "1.1250"),
        (2.125, "2.1250"),
        (12.345, "12.3450"),
        (0.125, "0.125"),
        (1234.567, "1234.567"),
    ] {
        assert_eq!(change::number_text(value), want);
        assert!(
            matches!(change::parse_number(want), Ok(Some(_))),
            "the page reads what it shows: {want}"
        );
    }
}

/// A group with these minimums, as Go sent them.
fn floors(bytes: i64, cores: f64) -> learning::Detail {
    let mut detail = detail();
    detail.profile.memory_floor_bytes = Some(bytes);
    detail.profile.cpu_floor_cores = Some(cores);
    detail
}

#[test]
fn what_the_page_shows_it_sends_back_exactly() {
    const GIB: f64 = 1_073_741_824.0;
    const MIB: i64 = 1_048_576;
    // The stored memory in bytes, and as the memory field shows it in GiB; the cores beside it.
    let cases: [(i64, &str, f64, &str); 7] = [
        (1024 * MIB, "1", 4.0, "4"),
        (1152 * MIB, "1.1250", 2.125, "2.1250"),
        (1536 * MIB, "1.5", 1.125, "1.1250"),
        (128 * MIB, "0.125", 0.125, "0.125"),
        ((1.125 * GIB) as i64, "1.1250", 12.345, "12.3450"),
        // A whole number of bytes is a little off 1234.5678 GiB, so only its start is known.
        (
            (1234.5678 * GIB).round() as i64,
            "1234.5678~",
            1234.5678,
            "1234.5678",
        ),
        (1, "0.000000000931", 1e-10, "0.0000000001"),
    ];
    for (bytes, in_gib, cores, cpu_text) in cases {
        let detail = floors(bytes, cores);
        let (_, memory, cpu) = change::draft_of(&detail, Unit::Gib);
        match in_gib.strip_suffix('~') {
            Some(start) => assert!(memory.starts_with(start), "{memory}"),
            None => assert_eq!(memory, in_gib),
        }
        assert_eq!(cpu, cpu_text);
        assert!(
            matches!(change::parse_number(&memory), Ok(Some(_)))
                && matches!(change::parse_number(&cpu), Ok(Some(_))),
            "a text the page shows is a text it reads: {memory} {cpu}"
        );
        let exact = json!({"revision": 3, "label": "Edited tests", "memoryFloorBytes": bytes, "cpuFloorCores": cores});
        // Saved untouched, and after the name was edited: the number Go sent.
        let same = change::edit(&detail, &draft("Edited tests", &memory, &cpu, Unit::Gib)).unwrap();
        assert_eq!(body(&same), exact, "{in_gib}");
        assert!(!change::is_unsaved(
            &detail,
            &draft("Edited tests", &memory, &cpu, Unit::Gib)
        ));
        let renamed = change::edit(&detail, &draft("Renamed", &memory, &cpu, Unit::Gib)).unwrap();
        assert_eq!(body(&renamed)["memoryFloorBytes"], bytes, "{in_gib}");
        assert_eq!(body(&renamed)["cpuFloorCores"], cores, "{in_gib}");
        assert!(change::is_unsaved(
            &detail,
            &draft("Renamed", &memory, &cpu, Unit::Gib)
        ));
        // The unit switched to MiB shows the stored number in MiB, and back shows what it showed, whatever the number is.
        let in_mib = change::switch_unit(&detail, &memory, Unit::Gib, Unit::Mib).unwrap();
        assert_eq!(in_mib, change::draft_of(&detail, Unit::Mib).1, "{in_gib}");
        assert!(
            matches!(change::parse_number(&in_mib), Ok(Some(_))),
            "{in_mib}"
        );
        assert_eq!(
            change::switch_unit(&detail, &in_mib, Unit::Mib, Unit::Gib).unwrap(),
            memory
        );
        let in_mib_saved =
            change::edit(&detail, &draft("Edited tests", &in_mib, &cpu, Unit::Mib)).unwrap();
        assert_eq!(body(&in_mib_saved), exact, "untouched in MiB: {in_mib}");
        let in_mib_renamed =
            change::edit(&detail, &draft("Renamed", &in_mib, &cpu, Unit::Mib)).unwrap();
        assert_eq!(body(&in_mib_renamed)["memoryFloorBytes"], bytes);
    }
    // Go's own number is read exactly, whatever its digits: 17 significant digits are not rounded to the 15 people type.
    let mut found = fixture("learning-detail.json");
    found["profile"]["cpuFloorCores"] = json!(0.013000000000000001);
    let found = parse_detail(&serde_json::to_vec(&found).unwrap()).unwrap();
    assert_eq!(found.profile.cpu_floor_cores, Some(0.013000000000000001));
    let (label, memory, cpu) = change::draft_of(&found, Unit::Gib);
    let same = change::edit(&found, &draft(&label, &memory, &cpu, Unit::Gib)).unwrap();
    assert_eq!(body(&same)["cpuFloorCores"], 0.013000000000000001);
    // A number the person typed is converted as it is and read in the unit it is in; text the parser refuses is left alone,
    // so a later fix of it is theirs (1.125 would be 1.125 MiB, not 1152).
    let detail = floors(4_294_967_296, 3.5);
    assert_eq!(
        change::switch_unit(&detail, "1.5", Unit::Gib, Unit::Mib).unwrap(),
        "1536"
    );
    assert_eq!(
        change::switch_unit(&detail, "1,25", Unit::Gib, Unit::Mib).unwrap(),
        "1280"
    );
    for text in ["1.125", "1,024", "abc", "-1", "1e3", "0"] {
        assert_eq!(
            change::switch_unit(&detail, text, Unit::Gib, Unit::Mib),
            None,
            "{text:?}"
        );
    }
    // Four digits before the sign cannot be a grouped thousand.
    assert_eq!(change::parse_number("1234.567"), Ok(Some(1234.567)));
    assert_eq!(change::parse_number("1234,567"), Ok(Some(1234.567)));
}

#[test]
fn a_recording_changes_nothing_and_says_so() {
    let backend = Backend::Recorded {
        catalog: bytes("learning-catalog.json"),
        detail: bytes("learning-detail.json"),
    };
    let reset = change::reset(&detail());
    let why = backend
        .change(&reset)
        .expect_err("a recording cannot change learning")
        .to_string();
    assert_eq!(why, copy::RECORDED);
}

#[test]
fn a_typed_number_is_never_guessed() {
    use change::{Refusal, parse_number};
    // Fractions, in either sign; a blank field is automatic.
    for (text, want) in [
        ("", None),
        ("   ", None),
        ("4", Some(4.0)),
        ("1.5", Some(1.5)),
        ("1,5", Some(1.5)),
        ("0,125", Some(0.125)),
        ("0.125", Some(0.125)),
        ("00,125", Some(0.125)),
        (".125", Some(0.125)),
        ("1,0240", Some(1.024)),
        ("1,02", Some(1.02)),
        ("5.", Some(5.0)),
        (" 12 ", Some(12.0)),
        ("1024", Some(1024.0)),
        ("1234.567", Some(1234.567)),
    ] {
        assert_eq!(parse_number(text), Ok(want), "{text:?}");
    }
    // A separator and exactly three digits after a whole part that is not zero could be a thousand: refused, with the text.
    for text in [
        "1,024", "1.024", "12,288", "10,000", "100.000", "01,024", "999,999",
    ] {
        assert_eq!(
            parse_number(text),
            Err(Refusal::Ambiguous(text.into())),
            "{text:?}"
        );
    }
    // Not a number as Go means it: signs, exponents, spaces inside, two separators, other scripts' digits, nothing, zero.
    for text in [
        "-1",
        "+5",
        "1e3",
        "1E3",
        "1 024",
        "1.234,5",
        "1,234.5",
        "1,234,567",
        "1..5",
        ",",
        ".",
        "٣",
        "１２",
        "4 GiB",
        "inf",
        "NaN",
        "0",
        "0.0",
        "0,000",
    ] {
        assert_eq!(parse_number(text), Err(Refusal::Invalid), "{text:?}");
    }
    // The same in every field and unit: the sentence names the number, and what to write instead.
    let detail = detail();
    for unit in Unit::ALL {
        let ambiguous = change::edit(&detail, &draft("A", "1,024", "", unit)).unwrap_err();
        assert!(
            ambiguous.starts_with("‘1,024’ could mean a thousand or a fraction."),
            "{ambiguous}"
        );
        assert!(
            ambiguous.contains("as 1024,") && ambiguous.contains("as 1.0240."),
            "{ambiguous}"
        );
        let cpu = change::edit(&detail, &draft("A", "", "1.024", unit)).unwrap_err();
        assert!(
            cpu.contains("as 1024,") && cpu.contains("as 1.0240."),
            "{cpu}"
        );
        assert_eq!(
            change::edit(&detail, &draft("A", "1e3", "", unit)).unwrap_err(),
            detail.rules.memory_number_invalid
        );
        assert_eq!(
            change::edit(&detail, &draft("A", "", "-2", unit)).unwrap_err(),
            detail.rules.cpu_number_invalid
        );
        // Fractions and wholes become the bytes the unit says, whichever separator was typed.
        let half = change::edit(&detail, &draft("A", "0,5", "", unit)).unwrap();
        assert_eq!(
            body(&half)["memoryFloorBytes"],
            (0.5 * unit.bytes()).round() as i64,
            "{unit:?}"
        );
        let whole = change::edit(&detail, &draft("A", "1024", "", unit)).unwrap();
        assert_eq!(
            body(&whole)["memoryFloorBytes"],
            (1024.0 * unit.bytes()).round() as i64,
            "{unit:?}"
        );
    }
}
