@testable import AgentQueueCore
import AppKit
import Foundation

private let sourceID = String(repeating: "a", count: 64)
private let targetID = String(repeating: "f", count: 64)
private let splitID = String(repeating: "1", count: 64)
private let familyID = String(repeating: "b", count: 64)

private struct LearningCall: Sendable {
    let arguments: [String]
    let input: Data?
}

private struct EditInput: Decodable {
    let revision: Int
    let label: String
    let memoryFloorBytes: Int64?
    let cpuFloorCores: Double?
    let explicitMemoryNull: Bool
    let explicitCPUNull: Bool
    enum CodingKeys: String, CodingKey { case revision, label, memoryFloorBytes, cpuFloorCores }
    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        revision = try values.decode(Int.self, forKey: .revision)
        label = try values.decode(String.self, forKey: .label)
        memoryFloorBytes = try values.decodeIfPresent(Int64.self, forKey: .memoryFloorBytes)
        cpuFloorCores = try values.decodeIfPresent(Double.self, forKey: .cpuFloorCores)
        explicitMemoryNull = try values.contains(.memoryFloorBytes) && values.decodeNil(forKey: .memoryFloorBytes)
        explicitCPUNull = try values.contains(.cpuFloorCores) && values.decodeNil(forKey: .cpuFloorCores)
    }
}
private struct CombineInput: Decodable { let revision: Int; let profileIds: [String]; let families: [String] }
private struct PinInput: Decodable {
    let revision: Int
    let feature: String
    let pin: String?
    let explicitNull: Bool
    enum CodingKeys: String, CodingKey { case revision, feature, pin }
    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        revision = try values.decode(Int.self, forKey: .revision)
        feature = try values.decode(String.self, forKey: .feature)
        pin = try values.decodeIfPresent(String.self, forKey: .pin)
        explicitNull = try values.contains(.pin) && values.decodeNil(forKey: .pin)
    }
}
private struct SplitInput: Decodable { let revision: Int; let family: String }
private struct ResetInput: Decodable { let revision: Int; let confirm: Bool }

private func testDetail(id: String = sourceID, revision: Int = 7, label: String = "Web tests",
                        memory: Int64? = 2_147_483_648, cpu: Double? = nil,
                        prediction: ResourcePrediction? = QueueFixture.previewDetail().prediction) -> LearningDetail {
    let preview = QueueFixture.previewDetail()
    let members = [LearningMember(family: familyID, label: "Web tests", project: "Demo", executable: "npm"),
        LearningMember(family: String(repeating: "2", count: 64), label: "Related tests", project: "Demo", executable: "npm")]
    return LearningDetail(revision: revision,
        profile: LearningProfile(id: id, label: label, memberCount: 2, variantCount: 3, successCount: 18,
            incompleteCount: 2, peakMemoryBytes: 1_342_177_280, peakCpuCores: 1.6, lastRunAt: 1_790_000_000,
            memoryFloorBytes: memory, cpuFloorCores: cpu),
        members: members, variants: preview.variants, runs: preview.runs, prediction: prediction,
        predictionMachine: prediction == nil ? nil : "fixture-machine", truncated: preview.truncated,
        controllerAppliedRevision: revision - 1, controllerStatus: "pending",
        controllerText: "Controller: pending. Corrections take effect on its next fresh pass. Active jobs continue.", rules: QueueFixture.previewRules,
        significance: [LearningSignificance(feature: "flag:-race", significant: true, oneWorkload: false, pinned: nil, differences: [])])
}

/// A change's result carries the controller's sentence; this fake controller's is its own.
private func answered(_ detail: LearningDetail, _ operation: String) -> LearningDetail {
    var result = detail
    result.message = "The test controller applied \(operation)."
    return result
}

/// Lists the groups with no filter, which selects the first.
@MainActor private func openGroups(_ store: LearningStore) async {
    await store.loadPage()?.value
}

private actor LearningFixture {
    private(set) var calls: [LearningCall] = []
    var revision = 7
    var shouldFail = false
    var shouldFailRead = false
    var catalogTotal = 104
    private var shouldHold = false
    private var held: CheckedContinuation<Void, Never>?
    private var waiter: CheckedContinuation<Void, Never>?

    func holdNextCall() { shouldHold = true }
    func failNextMutation(_ value: Bool) { shouldFail = value }
    func failRead(_ value: Bool) { shouldFailRead = value }
    /// Group selection follows every list read with a detail read; this finds the list read itself.
    func lastList() -> [String]? { calls.last(where: { $0.arguments.count > 1 && $0.arguments[1] == "list" })?.arguments }
    func setCatalogTotal(_ value: Int) { catalogTotal = value }
    func waitUntilHeld() async {
        if held != nil { return }
        await withCheckedContinuation { waiter = $0 }
    }
    func release() { held?.resume(); held = nil }
    func load(_ arguments: [String], _ input: Data?) async throws -> Data {
        calls.append(LearningCall(arguments: arguments, input: input))
        if shouldHold {
            shouldHold = false
            await withCheckedContinuation {
                held = $0
                waiter?.resume()
                waiter = nil
            }
        }
        guard arguments.first == "profiles", arguments.count >= 3 else { throw ClientError.message("Unexpected command") }
        let encoder = JSONEncoder()
        let operation = arguments[1]
        if operation == "list" {
            let offset = arguments.firstIndex(of: "--offset").flatMap { Int(arguments[$0 + 1]) } ?? 0
            let page = offset < catalogTotal ? [testDetail(revision: revision).profile, testDetail(id: targetID, revision: revision, label: "Build tests").profile] : []
            return try encoder.encode(LearningCatalog(revision: revision,
                profiles: page,
                total: catalogTotal, offset: offset, limit: 50, projects: ["Sample app"], controllerAppliedRevision: revision - 1, controllerStatus: "pending",
                controllerText: "Controller: pending. Corrections take effect on its next fresh pass. Active jobs continue.", rules: QueueFixture.previewRules))
        }
        if operation == "show" {
            if shouldFailRead { throw ClientError.message("Profile no longer available") }
            let detail = testDetail(id: arguments[2], revision: revision,
                label: arguments[2] == sourceID ? "Web tests" : "Build tests")
            if let index = arguments.firstIndex(of: "--members-query") {
                let query = arguments[index + 1]
                let offset = arguments.firstIndex(of: "--members-offset").flatMap { Int(arguments[$0 + 1]) } ?? 0
                return try encoder.encode(LearningDetail(revision: revision, profile: detail.profile,
                    members: detail.members.filter { query.isEmpty || $0.label.localizedCaseInsensitiveContains(query) },
                    variants: detail.variants, runs: detail.runs, prediction: detail.prediction,
                    predictionMachine: detail.predictionMachine, truncated: detail.truncated,
                    controllerText: detail.controllerText, rules: detail.rules,
                    memberPage: LearningMemberPage(total: 1, offset: offset, limit: 256, query: query)))
            }
            return try encoder.encode(detail)
        }
        guard let input else { throw ClientError.message("Missing private mutation input") }
        if shouldFail { throw ClientError.message("This workload changed. Reload and review the latest revision.") }
        revision += 1
        switch operation {
        case "edit":
            let edit = try JSONDecoder().decode(EditInput.self, from: input)
            return try encoder.encode(answered(testDetail(revision: revision, label: edit.label, memory: edit.memoryFloorBytes, cpu: edit.cpuFloorCores), operation))
        case "combine": return try encoder.encode(answered(testDetail(id: arguments[2], revision: revision, label: "Combined destination"), operation))
        case "significance": return try encoder.encode(answered(testDetail(revision: revision), operation))
        case "split": return try encoder.encode(answered(testDetail(id: splitID, revision: revision, label: "Separated web tests"), operation))
        case "reset": return try encoder.encode(answered(testDetail(revision: revision), operation))
        default: throw ClientError.message("Unexpected mutation")
        }
    }
}

/// Every key path of a JSON value. Swift omits a nil optional when it encodes, so keyPaths skips a
/// null; keyPaths(nulls: true) lists them, and checkLearningFixtures requires each to be non-null in some fixture.
private func keyPaths(_ value: Any, _ prefix: String = "", nulls: Bool = false) -> Set<String> {
    if let object = value as? [String: Any] {
        return object.reduce(into: Set<String>()) { paths, entry in
            let path = prefix.isEmpty ? entry.key : "\(prefix).\(entry.key)"
            if entry.value is NSNull {
                if nulls { paths.insert(path) }
                return
            }
            if !nulls { paths.insert(path) }
            paths.formUnion(keyPaths(entry.value, path, nulls: nulls))
        }
    }
    if let array = value as? [Any] { return array.reduce(into: Set<String>()) { $0.formUnion(keyPaths($1, prefix, nulls: nulls)) } }
    return []
}

// The words the phone dashboard shares with the app; its tests read the same file, so neither side
// can change one alone.
private struct SharedCopy: Decodable {
    enum Example: Decodable {
        case number(Double), text(String)
        init(from decoder: Decoder) throws {
            let value = try decoder.singleValueContainer()
            self = if let number = try? value.decode(Double.self) { .number(number) } else { .text(try value.decode(String.self)) }
        }
    }
    struct Estimate: Decodable { let confidence: String; let familySamples: Int?; let text: String }
    /// A parameter as Go publishes it, with the words the page shows for it.
    struct Finding: Decodable { let significance: LearningSignificance; let word: String; let text: String }
    struct TopApp: Decodable { let name: String; let memoryBytes: Int64; let text: String }
    let cpuLoads: [[Example]]
    let moreWaiting: [[Example]]
    let topApp: [TopApp]
    let queue: [String]
    let estimates: [Estimate]
    let learningFindings: [Finding]
    let durations: [[Example]]
    let cores: [[Example]]
    let learning: [String]
    let system: [String]
}

private func checkSharedCopy(_ check: (Bool, String) throws -> Void) throws {
    let tests = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
    let copy = try JSONDecoder().decode(SharedCopy.self, from: Data(contentsOf: tests.appendingPathComponent("fixtures/ui-copy.json")))
    // The app follows the Mac's decimal separator; the examples are written with a point.
    // Only between digits, so a sentence's own commas stay.
    func pointed(_ text: String) -> String {
        text.replacingOccurrences(of: "(\\d)\\\(Locale.current.decimalSeparator ?? ".")(\\d)", with: "$1.$2", options: .regularExpression)
    }
    for example in copy.cpuLoads {
        guard example.count == 3, case .number(let busy) = example[0], case .number(let total) = example[1], case .text(let text) = example[2] else {
            throw ClientError.message("Malformed shared CPU example")
        }
        try check(pointed(cpuLoad(busy, of: Int(total))) == text, "Shared CPU load of \(busy): \(cpuLoad(busy, of: Int(total))) is \(text)")
    }
    for example in copy.moreWaiting {
        guard example.count == 2, case .number(let hidden) = example[0], case .text(let text) = example[1] else { throw ClientError.message("Malformed fold example") }
        try check(moreWaitingText(Int(hidden)) == text, "Shared fold label: \(moreWaitingText(Int(hidden))) is \(text)")
    }
    for example in copy.topApp {
        let shown = pointed(topAppText(ResourceHog(category: "other", cpuCores: 0, memoryBytes: example.memoryBytes, name: example.name, processes: 1)))
        try check(shown == example.text, "Shared top app caption: \(shown) is \(example.text)")
    }
    // The controller words the notice and publishes its numbers raw; the app formats them with the locale it formats job rows with.
    let template = "Over headroom: 2 queue jobs are running and {memoryFree} of memory is free ({memoryFreeShare}), and {cpuIdleShare} of the CPU is idle."
    let over = QueueScheduler(mode: .adaptive, available: true, reason: "", updatedAt: nil, host: nil, overHeadroomText: template,
        overHeadroomValues: OverHeadroomValues(cpuIdleShare: 0.25, memoryFreeBytes: 1_610_612_736, memoryFreeShare: 0.09375))
    try check(over.overHeadroomNotice(locale: Locale(identifier: "en_US")) == "Over headroom: 2 queue jobs are running and 1.5 GiB of memory is free (9%), and 25% of the CPU is idle."
        && over.overHeadroomNotice(locale: Locale(identifier: "nl_NL")) == "Over headroom: 2 queue jobs are running and 1,5 GiB of memory is free (9%), and 25% of the CPU is idle.",
        "The over-headroom notice formats its numbers in the viewer's locale")
    // The template and its numbers come from one fixture; filling it leaves no placeholder behind.
    let generated = try JSONDecoder().decode(QueueSnapshot.self, from: Golden.data("queue"))
    guard let notice = generated.scheduler?.overHeadroomNotice(locale: Locale(identifier: "nl_NL")) else { throw ClientError.message("The fixture has no over-headroom notice.") }
    try check(!notice.contains("{") && !notice.contains("}"), "The generated over-headroom notice fills completely: \(notice)")
    let loose = try JSONSerialization.jsonObject(with: Golden.data("queue")) as? [String: Any] ?? [:]
    var broken = loose
    var scheduler = broken["scheduler"] as? [String: Any] ?? [:]
    scheduler["overHeadroomValues"] = nil
    broken["scheduler"] = scheduler
    try check((try? JSONDecoder().decode(QueueSnapshot.self, from: JSONSerialization.data(withJSONObject: broken))) == nil,
              "A template without its numbers is refused")
    // The hint is the controller's; the app shows it only while it is about the limit the queue has now.
    func advised(_ hint: String, limit: Int?) -> QueueAdvice {
        QueueAdvice(action: .raise, limit: limit, otherAppsPressure: false, reason: "",
            signals: .init(finishedJobs: 0, fullShare: 0, kills: 0, minutesAtLimit: 0, otherPressureShare: 0, queueKills: 0, queuePressureShare: 0, waitSeconds: 0),
            tone: .caution, word: "Raise", hint: hint)
    }
    try check(advised("Advice: raise to 3", limit: 2).hint(for: 2) == "Advice: raise to 3" && advised("Advice: raise to 3", limit: 2).hint(for: 3) == nil
        && advised("", limit: 2).hint(for: 2) == nil && advised("Advice: raise to 3", limit: nil).hint(for: nil) == nil, "The advice hint follows the current limit")
    for (examples, format) in [(copy.durations, durationText as (Double) -> String), (copy.cores, resourceCores)] {
        for example in examples {
            guard example.count == 2, case .number(let value) = example[0], case .text(let text) = example[1] else { throw ClientError.message("Malformed shared example") }
            let shown = pointed(format(value))
            try check(shown == text, "Shared format of \(value): \(shown) is \(text)")
        }
    }
    for example in copy.estimates {
        let prediction = ResourcePrediction(memoryBytes: 1, cpuCores: 1, durationSeconds: nil, samples: 0,
            confidence: example.confidence, source: "family", familySamples: example.familySamples)
        try check(learningEstimateBasis(prediction) == example.text, "Shared estimate line: \(learningEstimateBasis(prediction))")
    }
    for example in copy.learningFindings {
        try check(learningFindingWord(example.significance) == example.word, "Shared parameter word: \(learningFindingWord(example.significance))")
        try check(learningFinding(example.significance) == example.text, "Shared parameter sentence: \(learningFinding(example.significance))")
    }
    // Most labels sit inline in views, so the check is that each still appears as a literal in its area.
    let native = tests.deletingLastPathComponent()
    for (area, directories, labels) in [("Learning", ["Learning"], copy.learning), ("System and Settings", ["System", "Settings"], copy.system),
                                        ("Queue", ["Queue", "MenuBar"], copy.queue)] {
        let sources = try directories.flatMap { try FileManager.default.contentsOfDirectory(at: native.appendingPathComponent($0), includingPropertiesForKeys: nil) }
            .map { try String(contentsOf: $0, encoding: .utf8) }.joined()
        for label in labels {
            // A disclosure title carries its count, so it opens a literal without closing it.
            try check(sources.contains("\"\(label)\"") || sources.contains("\"\(label) ("), "Shared \(area) label \(label)")
        }
    }
}

// The words, tones and action states are the controller's: the Swift types must keep every one of the
// status fixtures' policy fields (TestStatusContractGolden), so a surface can render them as they are.
private func checkStatusFixtures(_ check: (Bool, String) throws -> Void) throws {
    let directory = URL(fileURLWithPath: #filePath).deletingLastPathComponent().appendingPathComponent("fixtures")
    let policy = ["statusWord", "tone", "mark", "activeText", "pausedText", "recentFailures", "actions", "icon", "list", "notes", "overHeadroomText", "summary"]
    func policyPaths(_ data: Data) throws -> Set<String> {
        let snapshot = try JSONSerialization.jsonObject(with: data) as? [String: Any] ?? [:]
        return keyPaths(snapshot).filter { path in
            let parts = path.split(separator: ".")
            return parts.count > 1 && ["queue", "jobs", "scheduler"].contains(String(parts[0])) && policy.contains(String(parts[1]))
        }
    }
    var snapshots = [try Data(contentsOf: directory.appendingPathComponent("queue.json"))]
    let variants = try JSONSerialization.jsonObject(with: Data(contentsOf: directory.appendingPathComponent("status-variants.json"))) as? [String: Any] ?? [:]
    snapshots += try variants.values.map { try JSONSerialization.data(withJSONObject: $0) }
    for data in snapshots {
        let decoded = try JSONDecoder().decode(QueueSnapshot.self, from: data)
        let kept = try policyPaths(JSONEncoder().encode(decoded))
        let expected = try policyPaths(data)
        try check(expected.isSubset(of: kept), "The status policy fields survive the Swift types (missing: \(expected.subtracting(kept).sorted()))")
        for job in decoded.jobs {
            try check(!job.statusWord.isEmpty && (!job.actions.cancel.enabled || job.actions.cancel.confirm != nil),
                "Job \(job.id) carries its word and its confirmation")
        }
    }
}

// The fixtures are generated by the Go producer (TestLearningContractGolden). Decoding validates their
// shape; re-encoding must keep every key, so a field the Swift type lacks fails here.
private func checkLearningFixtures(_ check: (Bool, String) throws -> Void) throws {
    let directory = URL(fileURLWithPath: #filePath).deletingLastPathComponent().appendingPathComponent("fixtures")
    var present = Set<String>(), nullable = Set<String>()
    func verify<T: Codable>(_ name: String, as type: T.Type) throws {
        let data = try Data(contentsOf: directory.appendingPathComponent("learning-\(name).json"))
        let reencoded = try JSONEncoder().encode(JSONDecoder().decode(type, from: data))
        let object = try JSONSerialization.jsonObject(with: data)
        let expected = keyPaths(object)
        // Prefix with the Swift type so catalog and detail paths do not mix.
        present.formUnion(expected.map { "\(T.self).\($0)" })
        nullable.formUnion(keyPaths(object, nulls: true).map { "\(T.self).\($0)" })
        let actual = keyPaths(try JSONSerialization.jsonObject(with: reencoded))
        try check(!expected.isEmpty && expected == actual,
            "learning-\(name).json keeps its keys through the Swift type (differing: \(expected.symmetricDifference(actual).sorted()))")
    }
    try verify("catalog", as: LearningCatalog.self)
    try verify("detail", as: LearningDetail.self)
    try verify("members", as: LearningDetail.self)
    try verify("regroup", as: LearningRegroup.self)
    let crowded = LearningCatalog(revision: 1, profiles: [], total: 0, offset: 0, limit: 50,
        projects: Array(repeating: "Sample app", count: LearningCatalog.maxProjects + 1),
        controllerText: "", rules: QueueFixture.previewRules)
    try check((try? JSONDecoder().decode(LearningCatalog.self, from: JSONEncoder().encode(crowded))) == nil,
        "A catalog past the project bound is refused")
    try verify("family", as: LearningDetail.self)
    try verify("confident", as: LearningDetail.self)
    try verify("pending", as: LearningDetail.self)
    try verify("significance", as: LearningDetail.self)
    try verify("advice", as: QueueAdvice.self)
    try verify("advice-empty", as: QueueAdvice.self)
    let unknownAction = try String(contentsOf: directory.appendingPathComponent("learning-advice.json"), encoding: .utf8)
        .replacingOccurrences(of: "\"lower\"", with: "\"grow\"")
    try check((try? JSONDecoder().decode(QueueAdvice.self, from: Data(unknownAction.utf8))) == nil, "an unknown advice action is rejected")
    try verify("empty-catalog", as: LearningCatalog.self)
    try check(nullable.isSubset(of: present), "every nullable key is non-null in some fixture (null only: \(nullable.subtracting(present).sorted()))")
}

/// The corrections fields' numbers, with the same tables as Linux (`a_typed_number_is_never_guessed`) and Windows (`LearningChangeTests`): a number is read from what was
/// typed and never from the region, so "1.024" is never a thousand on a Dutch Mac and "1,024" never one on an English Mac.
@MainActor
private func checkLearningNumbers(_ check: (Bool, String) throws -> Void) throws {
    typealias Result = LearningNumbers.Result
    let english = LearningDecimalSign(Locale(identifier: "en_US")), dutch = LearningDecimalSign(Locale(identifier: "nl_NL"))
    try check(english == .point && dutch == .comma, "A region's decimal sign is a point, or a comma where it uses one")
    let values: [(String, Result)] = [
        ("", .blank), ("   ", .blank), ("2", .value(2)), ("1.5", .value(1.5)), ("1,5", .value(1.5)), ("0.125", .value(0.125)), ("0,125", .value(0.125)),
        ("00,125", .value(0.125)), (".125", .value(0.125)), ("5.", .value(5)), (" 12 ", .value(12)), ("1024", .value(1024)), ("1.1250", .value(1.125)),
        ("1,1250", .value(1.125)), ("1,02", .value(1.02)), ("12.34", .value(12.34)), ("1234.567", .value(1234.567)),
        ("1.024", .ambiguous), ("1,024", .ambiguous), ("12.288", .ambiguous), ("12,288", .ambiguous), ("123,456", .ambiguous), ("1.125", .ambiguous),
        ("10,000", .ambiguous), ("100.000", .ambiguous), ("01,024", .ambiguous), ("999,999", .ambiguous),
        ("1,234.567", .invalid), ("1.234,5", .invalid), ("1,234,567", .invalid), ("1..5", .invalid), ("0", .invalid), ("0.0", .invalid), ("0,000", .invalid),
        ("-1", .invalid), ("+1", .invalid), ("1e3", .invalid), ("1E3", .invalid), ("1 000", .invalid), ("1 024", .invalid), ("abc", .invalid), (".", .invalid),
        (",", .invalid), ("٣", .invalid), ("１２", .invalid), ("4 GiB", .invalid), ("inf", .invalid), ("NaN", .invalid),
    ]
    for (text, want) in values {
        // The same in every region: a separator is a decimal sign wherever the person lives.
        for sign in [english, dutch] {
            let got = LearningNumbers.parse(text, sign: sign)
            try check(got == want, "\"\(text)\" reads \(got) with \(sign.shown) as the sign, want \(want)")
        }
    }
    let arabic = LearningDecimalSign(Locale(identifier: "ar_EG"))
    try check(arabic.shown == "." && arabic.also == "٫" && LearningNumbers.parse("1٫5", sign: arabic) == .value(1.5) && LearningNumbers.parse("1٫024", sign: arabic) == .ambiguous,
        "A region's own other sign is read as a decimal point, and shown as a point")
    let shownCases: [(Double, LearningDecimalSign, String)] = [(1.125, english, "1.1250"), (1.125, dutch, "1,1250"), (2.0, english, "2"), (3.5, dutch, "3,5"), (0.125, english, "0.125"), (0.125, dutch, "0,125"),
                                 (1024.0, english, "1024"), (12.288, english, "12.2880"), (1234.567, english, "1234.567"), (1e-12, english, "0.000000000001"),
                                 (1e-13, english, "0.0000000000001"), (1e-20, english, "0.00000000000000000001"), (1.0000000000004, english, "1")]
    for (value, sign, shown) in shownCases {
        try check(LearningNumbers.text(value, sign: sign) == shown, "\(value) is shown \(LearningNumbers.text(value, sign: sign)) with \(sign.shown), want \(shown)")
    }
    // Nothing shown is a text the parser refuses, in either sign.
    let eighths: [Double] = (1...3000).map { Double($0) / 8 }
    let wholes: [Double] = (1...400).map { Double($0) }
    let sweep: [Double] = eighths + wholes + [0.1, 0.2, 0.3, 1.0 / 3, 2.0 / 3, 1e-9, 7.77777, 1099.511627776]
    for value in sweep {
        for sign in [english, dutch] {
            let shown = LearningNumbers.text(value, sign: sign)
            let tolerance: Double = max(1e-12, value * 1e-12)
            guard case .value(let read) = LearningNumbers.parse(shown, sign: sign), abs(read - value) <= tolerance else {
                throw ClientError.message("\(value) is shown \(shown), which is read as \(LearningNumbers.parse(shown, sign: sign))")
            }
        }
    }
    try check(LearningNumbers.hint("1,024", sign: dutch) == "‘1,024’ could mean a thousand or a fraction. Write a thousand as 1024, and the fraction with another digit, as 1,0240."
        && LearningNumbers.hint("1.024", sign: dutch) == "‘1.024’ could mean a thousand or a fraction. Write a thousand as 1024, and the fraction with another digit, as 1,0240."
        && LearningNumbers.hint(" 12.288 ", sign: english) == "‘12.288’ could mean a thousand or a fraction. Write a thousand as 12288, and the fraction with another digit, as 12.2880.",
        "A number that could be a thousand says how to write each, in the person's decimal sign")
    // An untouched field is the stored number in the new unit, exactly; a typed number is converted as typed; anything else is left alone.
    let stored: Int64 = 1_207_959_552 // 1.125 GiB
    try check(LearningNumbers.switchUnit(storedBytes: stored, text: "1.1250", from: LearningMemoryUnit.gib.bytes, to: LearningMemoryUnit.mib.bytes, sign: english) == "1152"
        && LearningNumbers.switchUnit(storedBytes: stored, text: "1152", from: LearningMemoryUnit.mib.bytes, to: LearningMemoryUnit.gib.bytes, sign: english) == "1.1250"
        && LearningNumbers.switchUnit(storedBytes: stored, text: "1,1250", from: LearningMemoryUnit.gib.bytes, to: LearningMemoryUnit.mib.bytes, sign: dutch) == "1152"
        && LearningNumbers.switchUnit(storedBytes: stored, text: "2", from: LearningMemoryUnit.gib.bytes, to: LearningMemoryUnit.mib.bytes, sign: english) == "2048"
        && LearningNumbers.switchUnit(storedBytes: stored, text: "512", from: LearningMemoryUnit.mib.bytes, to: LearningMemoryUnit.gib.bytes, sign: dutch) == "0,5"
        && LearningNumbers.switchUnit(storedBytes: stored, text: "abc", from: LearningMemoryUnit.gib.bytes, to: LearningMemoryUnit.mib.bytes, sign: english) == nil
        && LearningNumbers.switchUnit(storedBytes: stored, text: "1.024", from: LearningMemoryUnit.gib.bytes, to: LearningMemoryUnit.mib.bytes, sign: dutch) == nil
        && LearningNumbers.switchUnit(storedBytes: nil, text: "", from: LearningMemoryUnit.gib.bytes, to: LearningMemoryUnit.mib.bytes, sign: english) == nil,
        "A unit switch converts the exact stored number when untouched, and a typed number as typed")
}

@main
struct LearningTests {
    @MainActor static func main() async throws {
        try checkLearningFixtures(check)
        try checkSharedCopy(check)
        try checkLearningNumbers(check)
        try checkStatusFixtures(check)
        guard let transparent = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: 2, pixelsHigh: 2,
            bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB,
            bytesPerRow: 0, bitsPerPixel: 0) else { throw ClientError.message("Could not create transparent capture fixture") }
        for x in 0..<2 { for y in 0..<2 { transparent.setColor(NSColor(deviceRed: 0, green: 0, blue: 0, alpha: 0), atX: x, y: y) } }
        let captured = try NativeSnapshotRenderer.png(from: transparent, background: NSColor.green.cgColor)
        guard let opaque = NSBitmapImageRep(data: captured), let background = opaque.colorAt(x: 0, y: 0)?.usingColorSpace(.sRGB) else {
            throw ClientError.message("Could not read rendered capture fixture")
        }
        try check(!opaque.hasAlpha && background.alphaComponent == 1 && background.greenComponent > 0.9,
            "Native snapshot rendering includes the window background and emits an opaque PNG")
        try check(QueueFixture.previewDetail().prediction?.source == "family" &&
            QueueFixture.previewDetail().prediction?.confidence == "low" && QueueFixture.previewDetail().prediction?.samples == 0,
            "Learning preview uses a conservative group envelope without invented exact-variant confidence")
        let unusual = testDetail(memory: 1_125_899_906_842_623, cpu: 0.123456789012345)
        let unusualData = try JSONEncoder().encode(unusual)
        let precise = LearningStore(command: { _ in unusualData })
        await precise.select(sourceID)?.value
        let unchanged = try precise.editPayload()
        try check(unchanged.memoryFloorBytes == unusual.profile.memoryFloorBytes && unchanged.cpuFloorCores == unusual.profile.cpuFloorCores,
            "Renaming preserves unchanged byte and high-precision CPU floors exactly")
        precise.changeMemoryUnit(.mib)
        let converted = try precise.editPayload()
        try check(converted.memoryFloorBytes == unusual.profile.memoryFloorBytes,
            "Changing RAM display units preserves an odd byte count below the maximum floor")
        let groupEstimate = ResourcePrediction(memoryBytes: 1, cpuCores: 1, durationSeconds: nil, samples: 0, confidence: "low",
                                               source: "family", familySamples: 16)
        try check(learningEstimateBasis(groupEstimate) == "Low confidence, from 16 successful runs on this Mac in the last 30 days. A workload new to the group borrows this estimate."
                  && !learningEstimateBasis(groupEstimate).contains("exact"),
                  "The group estimate names the runs it rests on, never the empty exact-command count")
        try check(learningEstimateBasis(ResourcePrediction(memoryBytes: 1, cpuCores: 1, durationSeconds: nil, samples: 0,
                                                           confidence: "unknown", source: "prior")) == "Unknown confidence. A workload new to the group borrows this estimate.",
                  "A daemon without the group count names no number")
        try check(learningCPUFloor(1e-20) == "1e-20 CPU cores" && learningCPUFloor(0.125) == "0.125 CPU cores",
            "Explicit CPU floor labels retain positive values and clear units without rounding to zero")
        try check(learningMemoryFloor(1).hasSuffix(" bytes") && learningMemoryFloor(1_048_576).hasSuffix(" MiB") &&
            learningMemoryFloor(1_073_741_824).hasSuffix(" GiB"),
            "Explicit RAM floor labels use byte or MiB units for values below one GiB")
        // With Dutch settings, the region that reads "1.024" as a thousand: the store refuses it with the hint and shows and keeps numbers in its own sign.
        let dutchData = try JSONEncoder().encode(testDetail(memory: 1_207_959_552, cpu: 2.125))
        let dutchStore = LearningStore(command: { _ in dutchData })
        dutchStore.locale = Locale(identifier: "nl_NL")
        await dutchStore.select(sourceID)?.value
        try check(dutchStore.draftMemory == "1,1250" && dutchStore.draftCPU == "2,1250",
            "Untouched minimums are shown in the region's decimal sign, with a fourth decimal where three would read as a thousand")
        let dutchUntouched = try dutchStore.editPayload()
        try check(dutchUntouched.memoryFloorBytes == 1_207_959_552 && dutchUntouched.cpuFloorCores == 2.125,
            "Untouched minimums are sent back exactly, whatever the region")
        dutchStore.changeMemoryUnit(.mib)
        try check(dutchStore.draftMemory == "1152", "An untouched memory field switches unit from the exact stored number")
        dutchStore.changeMemoryUnit(.gib)
        try check(dutchStore.draftMemory == "1,1250", "An untouched memory field switches back to the same text")
        for typed in ["1.024", "1,024"] {
            dutchStore.draftMemory = typed
            try check((try? dutchStore.editPayload()) == nil, "\(typed) is refused, not read as a thousand or as 1.024")
            do { _ = try dutchStore.editPayload() } catch {
                try check(error.localizedDescription == "‘\(typed)’ could mean a thousand or a fraction. Write a thousand as 1024, and the fraction with another digit, as 1,0240.",
                    "The refusal is the hint, with the fraction written in the region's sign")
            }
            dutchStore.changeMemoryUnit(.mib)
            try check(dutchStore.draftMemory == typed, "A number that cannot be read is left as typed by a unit switch")
            dutchStore.changeMemoryUnit(.gib)
        }
        dutchStore.draftMemory = "1.5"
        dutchStore.draftCPU = "2,5"
        let dutchTyped = try dutchStore.editPayload()
        try check(dutchTyped.memoryFloorBytes == 1_610_612_736 && dutchTyped.cpuFloorCores == 2.5, "A point or a comma is a decimal sign in any region")
        // A stored minimum of one byte shows in MiB as a text that reads back as a little less than a byte: untouched, it is never read, so a rename still saves.
        let oneByte = LearningStore(command: { _ in try JSONEncoder().encode(testDetail(memory: 1, cpu: 1e-20)) })
        await oneByte.select(sourceID)?.value
        oneByte.changeMemoryUnit(.mib)
        oneByte.draftLabel = "Renamed with a one byte minimum"
        let renamed = try oneByte.editPayload()
        try check(renamed.memoryFloorBytes == 1 && renamed.cpuFloorCores == 1e-20 && renamed.label == "Renamed with a one byte minimum",
            "An untouched minimum is sent back exactly and never blocks another correction")
        oneByte.draftMemory = "0.0000001"
        try check((try? oneByte.editPayload()) == nil, "A minimum the person edits is still read and range checked")
        let tiny = testDetail(memory: 1, cpu: 1e-20)
        let tinyData = try JSONEncoder().encode(tiny)
        let tinyStore = LearningStore(command: { _ in tinyData })
        await tinyStore.select(sourceID)?.value
        let tinyEdit = try tinyStore.editPayload()
        try check(tinyEdit.memoryFloorBytes == 1 && tinyEdit.cpuFloorCores == 1e-20,
            "Small positive floors remain visible and editable without rounding to zero")

        let linkingFixture = LearningFixture()
        let linkingStore = LearningStore(command: { try await linkingFixture.load($0.arguments, $0.input) })
        await openGroups(linkingStore)
        await linkingFixture.holdNextCall()
        let catalogLoad = linkingStore.loadPage()
        await linkingFixture.waitUntilHeld()
        await linkingStore.select(targetID)?.value
        await linkingFixture.release()
        await catalogLoad?.value
        try check(linkingStore.selectedID == targetID && linkingStore.detail?.profile.id == targetID,
            "Initial catalog I/O cannot overwrite a profile selected through a job link")

        // First open from a job link: the window's own load is still reading the list when the link selects its group.
        let firstOpenFixture = LearningFixture()
        let firstOpen = LearningStore(command: { try await firstOpenFixture.load($0.arguments, $0.input) })
        await firstOpenFixture.holdNextCall()
        let windowLoad = firstOpen.loadPage()
        await firstOpenFixture.waitUntilHeld()
        await firstOpen.loadPage(preserveSelection: true)?.value
        await firstOpen.select(targetID)?.value
        await firstOpenFixture.release()
        await windowLoad?.value
        try check(firstOpen.selectedID == targetID && firstOpen.detail?.profile.id == targetID,
            "A group opened from a job link while the first list read is in flight stays open")

        let fixture = LearningFixture()
        let store = LearningStore(command: { try await fixture.load($0.arguments, $0.input) })
        let openingCalls = await fixture.calls
        try check(openingCalls.isEmpty && store.catalog == nil, "Constructing learning state performs no implicit I/O")
        await openGroups(store)
        let initialCalls = await fixture.calls
        try check(initialCalls.contains { $0.arguments == ["profiles", "list", "--offset", "0", "--limit", "50", "--query", "", "--json"] } &&
            initialCalls.allSatisfy { $0.input == nil }, "Catalog reads use bounded pagination without mutation input")
        try check(store.detail?.profile.id == sourceID && store.detail?.profile.successCount == 18 &&
            store.detail?.profile.incompleteCount == 2 && store.hasNext && !store.hasPrevious,
            "Catalog selection shows successful and incomplete measured history with next page")
        try check(store.controllerMessage?.contains("pending") == true && store.controllerMessage?.contains("next fresh pass") == true,
            "Pending controller revision is visible without claiming corrections are active")
        try check(store.draftMemory == "2" && store.draftCPU.isEmpty && store.draftLabel == "Web tests",
            "Operator minimums populate distinct editable fields and automatic remains blank")

        let inspectingFixture = LearningFixture()
        let inspecting = LearningStore(command: { try await inspectingFixture.load($0.arguments, $0.input) })
        await inspecting.select(sourceID)?.value
        inspecting.draftLabel = "Unsaved group name"
        inspecting.memberQuery = "Related"
        await inspecting.loadMembers()?.value
        try check(inspecting.detail?.members.count == 1 && inspecting.detail?.members.first?.label == "Related tests" &&
            inspecting.draftLabel == "Unsaved group name",
            "Searching all group members preserves unsaved corrections")
        inspecting.memberQuery = ""
        await inspecting.loadMembers()?.value
        await inspectingFixture.holdNextCall()
        let obsoletePage = inspecting.loadMembers()
        await inspectingFixture.waitUntilHeld()
        await inspecting.select(targetID)?.value
        await inspectingFixture.release()
        await obsoletePage?.value
        try check(inspecting.detail?.profile.id == targetID && !inspecting.isMemberPageLoading,
            "A cancelled member page cannot overwrite a newly selected group")
        let inspectionCalls = await inspectingFixture.calls
        try check(inspectionCalls.allSatisfy { $0.input == nil && $0.arguments[1] == "show" },
            "Member search sends only read commands with bounded explicit options")

        let bulkFixture = LearningFixture()
        let bulk = LearningStore(command: { try await bulkFixture.load($0.arguments, $0.input) })
        await bulk.select(sourceID)?.value
        let selectedGroup = LearningMergeItem(identity: sourceID, label: "Web group", isGroup: true, sourceGroup: sourceID, revision: 7)
        let selectedTarget = LearningMergeItem(identity: targetID, label: "Build group", isGroup: true, sourceGroup: targetID, revision: 7)
        let selectedWorkload = LearningMergeItem(identity: familyID, label: "Selected run workload", isGroup: false, sourceGroup: sourceID, revision: 7)
        bulk.toggleMergeItem(selectedGroup)
        bulk.toggleMergeItem(selectedTarget)
        bulk.toggleMergeItem(selectedWorkload)
        await bulk.select(targetID)?.value
        try check(bulk.movesWithItsGroup(selectedWorkload) && !bulk.movesWithItsGroup(selectedGroup),
            "A workload whose own group is selected moves with it instead of counting on its own")
        try check(bulk.mergeSelection.count == 3 && bulk.canMergeSelection,
            "Mixed group and run-workload selections persist when changing the visible group")
        let reviewed = bulk.mergeSelection
        bulk.toggleMergeItem(selectedWorkload)
        try check(bulk.combine(into: targetID, reviewed: reviewed) == nil && bulk.error?.contains("selection changed") == true,
            "A changed selection cannot execute an obsolete merge confirmation")
        bulk.toggleMergeItem(selectedWorkload)
        bulk.draftLabel = "Unsaved destination draft"
        try check(bulk.combine(into: targetID) == nil && bulk.mergeSelection.count == 3,
            "Bulk merge preserves and blocks on unsaved correction drafts")
        await bulk.reloadSelection()?.value
        await bulkFixture.failNextMutation(true)
        await bulk.combine(into: targetID)?.value
        try check(bulk.mergeSelection.count == 3 && bulk.error != nil,
            "A rejected bulk merge retains the reviewed items for recovery")
        await bulkFixture.failNextMutation(false)
        await bulk.combine(into: targetID)?.value
        let bulkCalls = await bulkFixture.calls
        guard let combineCall = bulkCalls.last(where: { $0.arguments[1] == "combine" }), let combineData = combineCall.input else {
            throw ClientError.message("Missing bulk merge input")
        }
        let combined = try JSONDecoder().decode(CombineInput.self, from: combineData)
        try check(combineCall.arguments == ["profiles", "combine", targetID, "--json"] && combined.revision == 7 &&
            combined.profileIds == [sourceID] && combined.families.isEmpty && bulk.mergeSelection.isEmpty &&
            bulk.detail?.profile.id == targetID && bulk.detail?.profile.label == "Combined destination",
            "One private mutation merges the groups, sends a workload once when its own group moves too, excludes the destination and follows its identity")
        bulk.toggleMergeItem(selectedGroup)
        bulk.toggleMergeItem(LearningMergeItem(identity: splitID, label: "Newer group", isGroup: true, sourceGroup: splitID, revision: 8))
        try check(bulk.mergeSelection.count == 1 && bulk.error?.contains("Learning changed") == true,
            "Selections from different learning revisions cannot be silently combined")
        bulk.clearMergeSelection()
        try check(bulk.mergeSelection.isEmpty, "Clearing the bulk selection removes stale items")
        bulk.toggleMergeItem(LearningMergeItem(identity: sourceID, label: "Web group", isGroup: true, sourceGroup: sourceID, revision: 9))
        let callsBeforeMissingTarget = await bulkFixture.calls.count
        try check(bulk.combine(into: targetID) == nil && bulk.error?.contains("group to keep") == true,
            "A merge sheet whose destination is not selected sends nothing")
        try check(await bulkFixture.calls.count == callsBeforeMissingTarget, "The refused merge reached no command")
        try check(!bulk.prepareMerge([], into: LearningMergeItem(identity: targetID, label: "Build group", isGroup: true, sourceGroup: targetID, revision: 7))
            && !bulk.mergeTargets.contains { $0.identity == targetID },
            "The context menu cannot open a merge into a group that could not join the selection")
        bulk.clearMergeSelection()

        let browseFixture = LearningFixture()
        let browse = LearningStore(command: { try await browseFixture.load($0.arguments, $0.input) })
        await browse.loadPage()?.value
        let unfiltered = ["profiles", "list", "--offset", "0", "--limit", "50", "--query", "", "--json"]
        try check(await browseFixture.lastList() == unfiltered && browse.selectedID == sourceID && !browse.isFiltered &&
            browse.projects == ["Sample app"],
            "Learning lists every group at once, selects the first and offers every project as a filter")
        await browse.apply(LearningFilter(project: "Sample app", tool: "go", confidence: "low", significant: true))?.value
        try check(await browseFixture.lastList() == ["profiles", "list", "--offset", "0", "--limit", "50", "--query", "",
            "--project", "Sample app", "--tool", "go", "--confidence", "low", "--significant", "--json"] && browse.isFiltered &&
            browse.selectedID == sourceID,
            "Each filter maps to its catalog option and keeps the open group")
        try check(browse.apply(browse.filter) == nil, "Choosing the same filters again reads nothing")
        browse.query = "web"
        await browse.loadPage()?.value
        try check(await browseFixture.lastList() == ["profiles", "list", "--offset", "0", "--limit", "50", "--query", "web",
            "--project", "Sample app", "--tool", "go", "--confidence", "low", "--significant", "--json"] && browse.submittedQuery == "web",
            "Search combines with the filters")
        await browse.apply(LearningFilter())?.value
        try check(await browseFixture.lastList() == ["profiles", "list", "--offset", "0", "--limit", "50", "--query", "web", "--json"],
            "Clearing the filters keeps the submitted search")
        browse.query = ""
        await browse.loadPage()?.value
        await browseFixture.setCatalogTotal(0)
        await browse.reloadPage()?.value
        try check(browse.catalog?.profiles.isEmpty == true && browse.error == nil && !browse.hasPrevious && !browse.hasNext &&
            browse.pageLabel == "No learned workloads", "An empty list offers neither paging nor a range")
        await browseFixture.setCatalogTotal(104)

        // Refresh and paging answer the submitted search, not text typed in the box.
        browse.query = "go"
        await browse.loadPage()?.value
        await browse.reloadPage(offset: 50)?.value
        browse.query = ""
        await browse.reloadPage(preserveSelection: true)?.value
        try check(await browseFixture.lastList() == ["profiles", "list", "--offset", "50", "--limit", "50", "--query", "go", "--json"] &&
            browse.submittedQuery == "go",
            "Refresh keeps the submitted search and its page instead of mixing in the unsubmitted box")
        browse.query = "lint"
        await browse.apply(LearningFilter(tool: "go"))?.value
        try check(await browseFixture.lastList() == ["profiles", "list", "--offset", "0", "--limit", "50", "--query", "go", "--tool", "go", "--json"],
            "Changing a filter ignores text typed in the search box and not yet submitted, and starts at the first page")
        await browse.apply(LearningFilter())?.value

        // After a merge a page past the end shows the last page.
        browse.query = ""
        await browse.loadPage()?.value
        await browseFixture.setCatalogTotal(101)
        await browse.reloadPage(offset: 100)?.value
        await browseFixture.setCatalogTotal(100)
        await browse.reloadPage(offset: 100)?.value
        try check(browse.catalog?.offset == 50 && browse.catalog?.total == 100 && browse.pageLabel == "51–52 of 100",
            "A page past the end after a merge loads the last page that exists")
        await browseFixture.setCatalogTotal(104)

        // Drag and drop is a thin layer: a drop joins both items to the selection, and the merge is the same combine.
        let dropFixture = LearningFixture()
        let drop = LearningStore(command: { try await dropFixture.load($0.arguments, $0.input) })
        await drop.loadPage()?.value
        let dragged = LearningMergeItem(identity: familyID, label: "Web tests", isGroup: false, sourceGroup: sourceID, revision: 7)
        let destination = LearningMergeItem(identity: targetID, label: "Build tests", isGroup: true, sourceGroup: targetID, revision: 7)
        try check(drop.prepareMerge([dragged], into: destination) && drop.mergeSelection == [dragged, destination] &&
            drop.mergeTargets == [destination],
            "Dropping a workload on a group selects both, and the group is the merge destination")
        try check(drop.prepareMerge([dragged], into: destination) && drop.mergeSelection.count == 2,
            "Dropping again does not toggle an item out of the selection")
        await drop.combine(into: targetID, reviewed: drop.mergeSelection)?.value
        let dropCalls = await dropFixture.calls
        let dropCombine = try JSONDecoder().decode(CombineInput.self, from: dropCalls.last(where: { $0.arguments[1] == "combine" })?.input ?? Data())
        try check(dropCombine.families == [familyID] && dropCombine.profileIds.isEmpty && drop.mergeSelection.isEmpty &&
            drop.detail?.profile.id == targetID,
            "A drop's merge sends the same combine as the Merge button and opens the destination")
        let stale = LearningMergeItem(identity: splitID, label: "Newer group", isGroup: true, sourceGroup: splitID, revision: 9)
        drop.toggleMergeItem(destination)
        try check(!drop.prepareMerge([stale], into: destination) && drop.error?.contains("Learning changed") == true,
            "A drop from another learning revision is refused, as the button path refuses it")
        drop.clearMergeSelection()

        // Pin and ignore send the reviewed revision and an explicit null to clear.
        await drop.select(sourceID)?.value
        await drop.pin(feature: "flag:-race", as: .ignored)?.value
        await drop.pin(feature: "flag:-race", as: nil)?.value
        let pinCalls = await dropFixture.calls.filter { $0.arguments[1] == "significance" }
        let pins = try pinCalls.map { try JSONDecoder().decode(PinInput.self, from: $0.input ?? Data()) }
        try check(pinCalls.map(\.arguments) == [["profiles", "significance", sourceID, "--json"], ["profiles", "significance", sourceID, "--json"]] &&
            pins.map(\.pin) == ["ignored", nil] && pins.last?.explicitNull == true && pins.first?.feature == "flag:-race",
            "Pin and ignore reach the significance command, and clearing sends an explicit null")
        try check(drop.pin(feature: "flag:-other", as: .significant) == nil, "A parameter the group does not report cannot be pinned")

        store.query = "tests"
        await store.loadPage(offset: 50)?.value
        let pagedCalls = await fixture.calls
        try check(pagedCalls.contains { $0.arguments == ["profiles", "list", "--offset", "50", "--limit", "50", "--query", "tests", "--json"] } &&
            store.hasPrevious, "Search and previous/next request explicit bounded offsets")
        store.draftLabel = "Renamed tests"
        store.draftMemory = "3"
        store.draftCPU = "2.5"
        await fixture.holdNextCall()
        let saving = store.save()
        try check(saving != nil && store.isMutating && store.save() == nil && store.reset() == nil && store.loadPage() == nil,
            "Mutation reserves synchronously and blocks duplicate writes or list reloads")
        await fixture.waitUntilHeld()
        await fixture.release()
        await saving?.value
        let savedCalls = await fixture.calls
        guard let editCall = savedCalls.last(where: { $0.arguments[1] == "edit" }), let editData = editCall.input else {
            throw ClientError.message("Missing edit call")
        }
        let edit = try JSONDecoder().decode(EditInput.self, from: editData)
        try check(editCall.arguments == ["profiles", "edit", sourceID, "--json"] && edit.revision == 7 &&
            edit.label == "Renamed tests" && edit.memoryFloorBytes == 3_221_225_472 && edit.cpuFloorCores == 2.5,
            "Rename and numeric floors use reviewed revision and private JSON rather than argv")
        try check(store.detail?.revision == 8 && store.notice == "The test controller applied edit." && !store.isMutating,
            "Successful correction refreshes detail and revision before reporting success")

        store.draftMemory = ""
        store.draftCPU = ""
        await store.save()?.value
        let clearedCalls = await fixture.calls
        let clearedData = clearedCalls.last(where: { $0.arguments[1] == "edit" })?.input ?? Data()
        let cleared = try JSONDecoder().decode(EditInput.self, from: clearedData)
        try check(cleared.explicitMemoryNull && cleared.explicitCPUNull && store.detail?.profile.memoryFloorBytes == nil,
            "Clearing fields sends explicit null minimums to restore automatic prediction")

        store.draftMemory = "NaN"
        try check(store.save() == nil && store.error?.contains("positive number") == true,
            "Nonfinite floors are rejected before I/O")
        store.draftMemory = "-1"
        try check(store.save() == nil, "Negative minimum reservations cannot be submitted")
        store.draftMemory = "0.000000000001"
        try check(store.save() == nil, "Sub-byte memory floors cannot silently round down to zero")
        store.draftMemory = "1048577"
        try check(store.save() == nil && store.error?.contains("1 PiB") == true, "Oversized RAM floor is rejected")
        store.draftMemory = ""
        store.draftCPU = "1025"
        try check(store.save() == nil && store.error?.contains("1024") == true, "Oversized CPU floor is rejected")
        store.draftCPU = ""
        store.draftLabel = "bad\nname"
        try check(store.save() == nil && store.error?.contains("printable") == true, "Multiline labels are rejected")
        store.draftLabel = String(repeating: "a", count: 121)
        try check(store.save() == nil, "Labels are bounded before private input encoding")
        store.draftLabel = "Unsaved correction"
        store.draftMemory = "4"
        await fixture.failNextMutation(true)
        await store.save()?.value
        try check(store.error?.contains("changed") == true && store.notice == nil && store.draftLabel == "Unsaved correction" &&
            store.draftMemory == "4" && store.detail?.revision == 9,
            "Stale or failed correction preserves unsaved drafts and never reports success")
        await fixture.failNextMutation(false)
        await store.reloadSelection()?.value
        try check(store.draftLabel == "Web tests" && store.error == nil,
            "Explicit reload obtains the reviewed current version and replaces stale drafts")

        await store.select(targetID)?.value
        await store.split(family: familyID)?.value
        let splitCalls = await fixture.calls
        let splitData = splitCalls.last(where: { $0.arguments[1] == "split" })?.input ?? Data()
        let split = try JSONDecoder().decode(SplitInput.self, from: splitData)
        try check(split.family == familyID && split.revision == 9 && store.selectedID == splitID &&
            store.detail?.profile.id == splitID && store.ungroupedFrom?.id == targetID, "Separating a member sends its family identity and follows the newly returned profile")
        try check(store.split(family: String(repeating: "9", count: 64)) == nil,
            "A family outside the selected profile cannot be split")
        await store.select(sourceID)?.value
        await store.reset()?.value
        let resetCalls = await fixture.calls
        let resetData = resetCalls.last(where: { $0.arguments[1] == "reset" })?.input ?? Data()
        let reset = try JSONDecoder().decode(ResetInput.self, from: resetData)
        try check(reset.confirm && reset.revision == 10 && store.notice == "The test controller applied reset.",
            "Confirmed reset carries the reviewed revision and preserves correction meaning")

        await fixture.holdNextCall()
        store.draftLabel = "Finishing earlier selection"
        let olderSave = store.save()
        await fixture.waitUntilHeld()
        await store.select(targetID)?.value
        store.draftLabel = "Draft for new selection"
        await fixture.release()
        await olderSave?.value
        try check(store.selectedID == targetID && store.detail?.profile.id == targetID && store.draftLabel == "Draft for new selection" &&
            store.notice == nil, "Changing selection during a mutation cannot overwrite another workload's detail or draft")

        var confirmedAction = false
        store.confirm(sourceID: sourceID, revision: 7) { confirmedAction = true }
        try check(!confirmedAction && store.error?.contains("selected workload changed") == true,
            "A confirmation from another selection or revision cannot mutate the current workload")
        await fixture.failRead(true)
        await store.select(sourceID)?.value
        try check(!store.isDetailLoading && store.detail == nil && store.error?.contains("no longer available") == true,
            "Failed detail loading stops progress and exposes an actionable reload error")
        await fixture.failRead(false)
        await store.reloadSelection()?.value
        try check(store.detail?.profile.id == sourceID && store.error == nil,
            "Reload recovers a failed detail read without inventing a cached profile")

        let recorder = QueueFixture(arguments: [])
        let preview = recorder.coordinator().learningStore
        let sample = QueueFixture.previewDetail()
        await preview.loadPage()?.value
        try check(preview.selectedID == sample.profile.id && preview.detail?.profile.label == "Web test suite" && preview.error == nil
            && preview.catalog?.profiles.count == QueueFixture.previewCatalog().count,
            "The fixture lists its sample groups and opens the first")
        await preview.apply(LearningFilter(tool: "go", significant: true))?.value
        try check(preview.catalog?.profiles.map(\.label) == ["Go race tests"], "Fixture filters answer like the catalog")
        await preview.apply(LearningFilter())?.value
        await preview.loadMembers()?.value
        try check(preview.detail?.memberPage?.offset == 0 && preview.memberError == nil,
            "Fixture member paging satisfies the live response checks")
        let readsBeforeReload = recorder.reads.count
        await preview.reloadSelection()?.value
        let reloaded = preview.selectedID.map { QueueClient.Command.profilesShow($0) }
        try check(reloaded != nil && recorder.reads.count > readsBeforeReload && recorder.reads.last == reloaded
            && preview.error == nil, "Fixture reload reads the selected profile from the fixture")
        preview.draftLabel = "Attempted fixture edit"
        await preview.save()?.value
        try check(preview.error == nil && preview.notice != nil, "Fixture save completes")
        await preview.reset()?.value
        try check(preview.error == nil && preview.notice != nil, "Fixture reset completes")
        try check(preview.split(family: sample.members[0].family) == nil, "A single-member sample group cannot be split")
        await preview.pin(feature: "scope:all", as: .significant)?.value
        try check(preview.error == nil && preview.notice != nil, "Fixture pin completes")
        preview.toggleMergeItem(LearningMergeItem(identity: sample.profile.id, label: "Web test suite", isGroup: true,
            sourceGroup: sample.profile.id, revision: sample.revision))
        preview.toggleMergeItem(LearningMergeItem(identity: targetID, label: "Destination", isGroup: true,
            sourceGroup: targetID, revision: sample.revision))
        await preview.combine(into: targetID)?.value
        try check(preview.error == nil && preview.mergeSelection.isEmpty && preview.selectedID == targetID, "Fixture combine completes")
        try check(recorder.changes.map { Array($0.arguments.prefix(3)) } == [["profiles", "edit", sample.profile.id],
            ["profiles", "reset", sample.profile.id], ["profiles", "significance", sample.profile.id], ["profiles", "combine", targetID]],
            "Fixture controls run every mutation path and end at the recorder")
        try check(preview.controllerMessage?.contains("has applied") == true,
            "Snapshot uses artificial profiles and never invokes the installed queue")
        let unavailable = testDetail(prediction: nil)
        let decoded = try JSONDecoder().decode(LearningDetail.self, from: JSONEncoder().encode(unavailable))
        try check(decoded.prediction == nil && decoded.predictionMachine == nil && decoded.runs.first?.id.count == 64,
            "Unavailable prediction and opaque run identities decode without fabricating telemetry")
        let learning = JobLearningReference(id: sourceID, label: "Web tests", reason: "Member job family shares this profile")
        guard let prediction = QueueFixture.previewDetail().prediction else { throw ClientError.message("Missing artificial prediction") }
        let jobResources = JobResources(prediction: prediction, observed: nil, decision: nil, learning: learning)
        let decodedResources = try JSONDecoder().decode(JobResources.self, from: JSONEncoder().encode(jobResources))
        try check(decodedResources.learning == learning, "Job resources retain the profile lookup reason for native detail links")
    }
}
