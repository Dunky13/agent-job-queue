//! Learning (WP10): Go's answers read strictly against the recorded fixtures (`native/tests/fixtures/learning-*.json`, which Go's
//! `TestLearningContractGolden` pins to the real output), the commands the page sends, and the Mac's words for what it shows.
//! A field Go adds or drops, or a word outside its vocabulary, must break these tests and never render half a page.

use agent_queue::client::Command;
use agent_queue::learning::{
    self, Backend, Filter, Metric, Pin, copy, parse_catalog, parse_detail,
};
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
    // The labels of the changes (merge, split, reset, corrections) come with the page that makes them.
    let changes = [
        "Clear",
        "Merge…",
        "Merge",
        "Keep",
        "Add to merge selection",
        "Remove from merge selection",
        " (kept)",
        " (moves with its group)",
        "Split into its own group",
        "Split this workload out?",
        "Split",
        "Corrections",
        "Name",
        "Minimum RAM",
        "Minimum CPU",
        "Minimums only raise the learned reservation. Leave a field blank for automatic.",
        "Save Corrections",
        "Reset Measurements…",
        "Reset measured runs?",
        "Reset",
        "Significant",
    ];
    for label in &labels {
        let want = words::platform(label);
        assert!(
            ours.contains(&want) || changes.contains(&label.as_str()),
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
