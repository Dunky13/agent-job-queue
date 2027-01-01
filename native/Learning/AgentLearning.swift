import AppKit
import Foundation
import SwiftUI

struct LearningProfile: Codable, Identifiable, Equatable, Sendable {
    let id: String
    let label: String
    let memberCount: Int
    let variantCount: Int
    let successCount: Int
    let incompleteCount: Int
    let peakMemoryBytes: Int64
    let peakCpuCores: Double
    let lastRunAt: Double?
    let memoryFloorBytes: Int64?
    let cpuFloorCores: Double?
    /// Absent from daemons that predate project grouping.
    var project: String? = nil
    var operation: String? = nil
    var tool: String? = nil
    var confidence: String? = nil
    /// The confidence as a word in its tone, as the controller words it.
    var confidenceText: String? = nil
    var confidenceTone: QueueTone? = nil
    var significantFeatures: [String]? = nil
}

/// The limits and refusals the learning screens apply before they send a change, as the controller words them.
struct LearningRules: Codable, Sendable, Equatable {
    let cpuInvalid: String
    let cpuNumberInvalid: String
    let draftUnsaved: String
    let labelInvalid: String
    let maxCpuCores: Int
    let maxLabelLength: Int
    let maxMemoryBytes: Int64
    let maxSearchLength: Int
    let maxSelection: Int
    let memoryInvalid: String
    let memoryNumberInvalid: String
    let needDestination: String
    let needOther: String
    let searchInvalid: String
    let selectionChanged: String
    let selectionStale: String
    let tooMany: String
    let workloadChanged: String
}

struct LearningCatalog: Codable, Sendable {
    let revision: Int
    let profiles: [LearningProfile]
    let total: Int
    let offset: Int
    let limit: Int
    /// Every project, whatever the page or filters.
    let projects: [String]
    var controllerAppliedRevision: Int? = nil
    var controllerStatus: String? = nil
    /// Whether the controller has applied the learning, in the controller's words.
    let controllerText: String
    let rules: LearningRules
}

extension LearningCatalog {
    /// The server's bound on `projects`.
    static let maxProjects = 500

    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        revision = try values.decode(Int.self, forKey: .revision)
        profiles = try values.decode([LearningProfile].self, forKey: .profiles)
        total = try values.decode(Int.self, forKey: .total)
        offset = try values.decode(Int.self, forKey: .offset)
        limit = try values.decode(Int.self, forKey: .limit)
        projects = try values.decode([String].self, forKey: .projects)
        guard projects.count <= Self.maxProjects else {
            throw DecodingError.dataCorruptedError(forKey: .projects, in: values, debugDescription: "Too many project names")
        }
        controllerAppliedRevision = try values.decodeIfPresent(Int.self, forKey: .controllerAppliedRevision)
        controllerStatus = try values.decodeIfPresent(String.self, forKey: .controllerStatus)
        controllerText = try values.decode(String.self, forKey: .controllerText)
        rules = try values.decode(LearningRules.self, forKey: .rules)
    }
}

/// What `agent-heavy advice --json` prints. It only suggests a parallel limit.
struct QueueAdvice: Codable, Equatable, Sendable {
    struct Signals: Codable, Equatable, Sendable {
        let finishedJobs: Int
        let fullShare: Double
        let kills: Int
        let minutesAtLimit: Int
        let otherPressureShare: Double
        let queueKills: Int
        let queuePressureShare: Double
        let waitSeconds: Double
    }
    enum Action: String, Codable, Sendable { case raise, lower, keep }
    let action: Action
    /// Nil before the queue has any history.
    let limit: Int?
    /// Pressure or kills came from outside the queue.
    let otherAppsPressure: Bool
    let reason: String
    let signals: Signals
    /// The word and color the controller gives the action.
    let tone: QueueTone
    let word: String
    /// A few words beside the Parallel menu while the advice says to change the limit; empty otherwise.
    let hint: String

    /// The hint, while it is about the limit the queue has now.
    func hint(for current: Int?) -> String? { limit != nil && limit == current && !hint.isEmpty ? hint : nil }
}

/// The preview or result of regrouping workloads. The CLI prints it; no window shows it yet.
struct LearningRegroup: Codable, Equatable, Sendable {
    struct Group: Codable, Equatable, Sendable {
        let id: String
        let label: String
        let memberCount: Int
        let successCount: Int
        let incompleteCount: Int
    }
    let revision: Int
    let profilesBefore: Int
    let profilesAfter: Int
    let familiesGrouped: Int
    let groups: [Group]
    let applied: Bool
}


/// The Learning list's filters. Each maps to a `profiles list` option; nil or false means any.
struct LearningFilter: Equatable, Sendable {
    var project: String?
    var tool: String?
    var confidence: String?
    var significant = false
    /// The values the backend accepts, in the order the menus list them.
    static let tools = ["go", "javascript", "python", "swift", "cargo", "make", "gmake", "just", "docker", "gradle", "maven", "xcode", "shell", "other"]
    static let confidences = ["high", "medium", "low", "unknown"]
}

/// A Learning change that waits for confirmation. Split and reset name the group and revision they were asked on.
enum LearningConfirmation: Identifiable, Equatable {
    /// Merges the selection; `target` preselects a destination, as a drop does.
    case merge(target: String?)
    case split(family: String, label: String, sourceID: String, revision: Int)
    case reset(sourceID: String, revision: Int)
    var id: String {
        switch self {
        case .merge: "merge"
        case .split(let family, _, _, _): "split-\(family)"
        case .reset: "reset"
        }
    }
}

/// "Go", "JavaScript": a tool tag as the filter menu and chips show it.
func learningToolName(_ tool: String) -> String {
    ["javascript": "JavaScript", "gmake": "GNU make"][tool] ?? tool.prefix(1).uppercased() + tool.dropFirst()
}

struct LearningMember: Codable, Identifiable, Sendable {
    let family: String
    let label: String
    let project: String
    let executable: String
    var measurements: LearningMeasurements? = nil
    var features: [String]? = nil
    var operation: String? = nil
    var tool: String? = nil
    var id: String { family }
}

struct LearningMeasurements: Codable, Sendable {
    let variantCount: Int
    let successCount: Int
    let incompleteCount: Int
    let peakMemoryBytes: Int64
    let peakCpuCores: Double
    let lastRunAt: Double?
}

struct LearningMemberPage: Codable, Sendable {
    let total: Int
    let offset: Int
    let limit: Int
    let query: String
}

struct LearningGroupReference: Sendable {
    let id: String
    let label: String
}

struct LearningMergeItem: Identifiable, Equatable, Sendable {
    let identity: String
    let label: String
    let isGroup: Bool
    let sourceGroup: String
    let revision: Int
    var id: String { "\(isGroup ? "group" : "workload"):\(identity)" }
}

private struct LearningCombine: Encodable {
    let revision: Int
    let profileIds: [String]
    let families: [String]
}

struct LearningVariant: Codable, Identifiable, Sendable {
    let id: String
    let family: String
    let successCount: Int
    let incompleteCount: Int
    let lastRunAt: Double?
    let peakMemoryBytes: Int64
    let peakCpuCores: Double
}

struct LearningRun: Codable, Identifiable, Sendable {
    let id: String
    let family: String
    let variant: String
    let machine: String
    let sampledAt: Double
    let memoryBytes: Int64
    let cpuCores: Double
    let cpuSeconds: Double
    let durationSeconds: Double
    let success: Bool
    var features: [String]? = nil
}

struct LearningDifference: Codable, Sendable {
    let metric: String
    let ratio: Double
    let runs: Int
    let median: Double
    let otherRuns: Int
    let otherMedian: Double
}

struct LearningSignificance: Codable, Sendable {
    enum Pin: String, Codable, Sendable { case significant, ignored }
    let feature: String
    let significant: Bool
    let oneWorkload: Bool
    let pinned: Pin?
    let differences: [LearningDifference]
}

struct LearningTruncation: Codable, Sendable {
    let members: Bool
    let variants: Bool
    let runs: Bool
}

struct LearningDetail: Codable, Sendable {
    let revision: Int
    let profile: LearningProfile
    let members: [LearningMember]
    let variants: [LearningVariant]
    let runs: [LearningRun]
    let prediction: ResourcePrediction?
    let predictionMachine: String?
    let truncated: LearningTruncation
    var controllerAppliedRevision: Int? = nil
    var controllerStatus: String? = nil
    let controllerText: String
    let rules: LearningRules
    /// Set only on the result of a change: the sentence to show once it applied.
    var message: String? = nil
    var memberPage: LearningMemberPage? = nil
    var inspectedFamily: String? = nil
    var significance: [LearningSignificance]? = nil
}

struct JobLearningReference: Codable, Equatable, Sendable {
    let id: String
    let label: String
    let reason: String
    /// The job's own learned operation and parameters; absent from controllers that predate them.
    var operation: String? = nil
    var features: [String]? = nil
}

struct LearningEdit: Encodable, Sendable {
    let revision: Int
    let label: String
    let memoryFloorBytes: Int64?
    let cpuFloorCores: Double?
    // Null explicitly clears a floor; synthesised Optional encoding omits it.
    func encode(to encoder: Encoder) throws {
        var values = encoder.container(keyedBy: CodingKeys.self)
        try values.encode(revision, forKey: .revision)
        try values.encode(label, forKey: .label)
        try values.encode(memoryFloorBytes, forKey: .memoryFloorBytes)
        try values.encode(cpuFloorCores, forKey: .cpuFloorCores)
    }
    enum CodingKeys: String, CodingKey { case revision, label, memoryFloorBytes, cpuFloorCores }
}

private struct LearningSplit: Encodable { let revision: Int; let family: String }
private struct LearningReset: Encodable { let revision: Int; let confirm: Bool }
/// Clearing a pin sends an explicit null.
struct LearningPin: Encodable {
    let revision: Int
    let feature: String
    let pin: LearningSignificance.Pin?
    enum CodingKeys: String, CodingKey { case revision, feature, pin }
    func encode(to encoder: Encoder) throws {
        var values = encoder.container(keyedBy: CodingKeys.self)
        try values.encode(revision, forKey: .revision)
        try values.encode(feature, forKey: .feature)
        try values.encode(pin, forKey: .pin)
    }
}

enum LearningMemoryUnit: String, CaseIterable {
    case gib = "GiB", mib = "MiB"
    var bytes: Double { self == .gib ? 1_073_741_824 : 1_048_576 }
}


@MainActor
final class LearningStore: ObservableObject {
    @Published private(set) var catalog: LearningCatalog?
    /// The filters the visible list answers. Change them through `apply(_:)`.
    @Published private(set) var filter = LearningFilter()
    /// The search the visible list answers. The box can hold something newer that was never submitted.
    @Published private(set) var submittedQuery = ""
    @Published private(set) var detail: LearningDetail?
    @Published private(set) var selectedID: String?
    @Published private(set) var isLoading = false
    @Published private(set) var isDetailLoading = false
    @Published private(set) var isMutating = false
    @Published private(set) var error: String?
    @Published private(set) var notice: String?
    @Published private(set) var memberError: String?
    @Published private(set) var isMemberPageLoading = false
    @Published private(set) var ungroupedFrom: LearningGroupReference?
    /// Groups and workloads picked for a merge, across pages, filters and groups.
    @Published private(set) var mergeSelection: [LearningMergeItem] = []
    @Published var memberQuery = ""
    @Published var query = ""
    @Published var draftLabel = ""
    @Published var draftMemory = ""
    @Published var draftCPU = ""
    @Published var memoryUnit = LearningMemoryUnit.gib
    /// The merge, split or reset waiting for the operator's confirmation.
    @Published var confirmation: LearningConfirmation?
    /// Whether the inspector's recent runs are open; kept here so it survives switching groups.
    @Published var showsRecentRuns = false
    let pageSize = 50
    /// The region whose decimal sign the corrections fields are shown with; either sign is read in them (see `LearningNumbers`).
    var locale = Locale.current
    private var sign: LearningDecimalSign { LearningDecimalSign(locale) }
    private var selectionGeneration = 0
    private var selectionTask: Task<Void, Never>?
    private var memberGeneration = 0
    private var memberTask: Task<Void, Never>?
    private let command: @Sendable (QueueClient.Command) async throws -> Data

    init(command: @escaping @Sendable (QueueClient.Command) async throws -> Data) {
        self.command = command
    }

    /// True while a search or filter narrows the list.
    var isFiltered: Bool { !submittedQuery.isEmpty || filter != LearningFilter() }
    /// The project filter's choices.
    var projects: [String] { catalog?.projects ?? [] }

    var canSave: Bool { !isLoading && !isMutating && !isMemberPageLoading && detail != nil }
    var hasPrevious: Bool { (catalog?.offset ?? 0) > 0 && (catalog?.total ?? 0) > 0 }
    var hasNext: Bool {
        guard let catalog else { return false }
        return catalog.offset + catalog.profiles.count < catalog.total
    }

    var pageLabel: String {
        guard let catalog, catalog.total > 0, !catalog.profiles.isEmpty else { return "No learned workloads" }
        return "\(catalog.offset + 1)–\(catalog.offset + catalog.profiles.count) of \(catalog.total)"
    }
    var controllerMessage: String? { detail?.controllerText ?? catalog?.controllerText }
    /// The controller's limits and refusals; nil until the first page or group is read.
    var rules: LearningRules? { catalog?.rules ?? detail?.rules }

    /// Submits the search box and reads the list from `offset` with the current filters.
    @discardableResult
    func loadPage(offset: Int = 0, preserveSelection: Bool = false) -> Task<Void, Never>? {
        load(query: query.trimmingCharacters(in: .whitespacesAndNewlines), filter: filter, offset: offset, preserveSelection: preserveSelection)
    }

    /// Re-reads or pages the list on screen: its submitted search, never text typed in the box and not yet submitted.
    @discardableResult
    func reloadPage(offset: Int? = nil, preserveSelection: Bool = false) -> Task<Void, Never>? {
        load(query: submittedQuery, filter: filter, offset: offset ?? catalog?.offset ?? 0, preserveSelection: preserveSelection)
    }

    /// Changes the filters and lists their first page. The submitted search stays.
    @discardableResult
    func apply(_ next: LearningFilter) -> Task<Void, Never>? {
        guard next != filter else { return nil }
        return load(query: submittedQuery, filter: next, offset: 0, preserveSelection: true)
    }

    private func load(query requestedQuery: String, filter requestedFilter: LearningFilter, offset: Int, preserveSelection: Bool) -> Task<Void, Never>? {
        guard !isLoading, !isMutating else { return nil }
        isLoading = true
        error = nil
        let requestedGeneration = selectionGeneration
        return Task {
            defer { isLoading = false }
            do {
                let result = try await readCatalog(offset: max(0, offset), query: requestedQuery, filter: requestedFilter)
                catalog = result
                submittedQuery = requestedQuery
                filter = requestedFilter
                // A group opened from a job link while this read ran stays open.
                if (!preserveSelection || selectedID == nil) && selectionGeneration == requestedGeneration {
                    if let id = result.profiles.first?.id { await select(id)?.value }
                    else { clearSelection() }
                }
            } catch {
                self.error = "Could not load learned workloads. \(error.localizedDescription)"
            }
        }
    }

    private func clearSelection() {
        selectionTask?.cancel()
        selectionGeneration += 1
        selectedID = nil
        detail = nil
        isDetailLoading = false
        clearDraft()
    }

    /// Closes the inspector.
    func deselect() {
        guard !isMutating else { return }
        cancelMemberRead()
        ungroupedFrom = nil
        clearSelection()
    }

    @discardableResult
    func select(_ id: String) -> Task<Void, Never>? {
        cancelMemberRead()
        ungroupedFrom = nil
        memberQuery = ""
        let previous = selectionTask
        previous?.cancel()
        selectionGeneration += 1
        let generation = selectionGeneration
        selectedID = id
        isDetailLoading = true
        detail = nil
        clearDraft()
        error = nil
        notice = nil
        let task = Task {
            defer { if selectionGeneration == generation { isDetailLoading = false } }
            do {
                // Wait for the obsolete private read to be reaped before starting
                // another. Rapid selections keep at most one live detail child.
                await previous?.value
                try Task.checkCancellation()
                let next = try await readDetail(id)
                if !Task.isCancelled && selectedID == id && selectionGeneration == generation { apply(next) }
            } catch is CancellationError {
                // Superseding a selection is not a workload-loading error.
            } catch {
                if selectedID == id && selectionGeneration == generation {
                    self.error = "Could not load this workload. \(error.localizedDescription)"
                }
            }
        }
        selectionTask = task
        return task
    }

    @discardableResult
    func reloadSelection() -> Task<Void, Never>? {
        guard !isMutating else { return nil }
        if let selectedID { return select(selectedID) }
        return reloadPage()
    }

    private func cancelMemberRead() {
        memberTask?.cancel()
        memberGeneration += 1
        memberError = nil
        isMemberPageLoading = false
    }

    @discardableResult
    func loadMembers(offset: Int = 0) -> Task<Void, Never>? {
        guard !isMutating, !isLoading, !isDetailLoading, !isMemberPageLoading, let detail else { return nil }
        let query = memberQuery.trimmingCharacters(in: .whitespacesAndNewlines)
        guard query.count <= detail.rules.maxSearchLength, !query.unicodeScalars.contains(where: { CharacterSet.controlCharacters.contains($0) }) else {
            memberError = detail.rules.searchInvalid
            return nil
        }
        let previous = memberTask
        cancelMemberRead()
        let generation = memberGeneration, sourceID = detail.profile.id, revision = detail.revision
        isMemberPageLoading = true
        let task = Task {
            defer { if memberGeneration == generation { isMemberPageLoading = false } }
            do {
                await previous?.value
                try Task.checkCancellation()
                let next = try JSONDecoder().decode(LearningDetail.self, from: try await command(
                    .profilesShow(sourceID, membersQuery: query, membersOffset: max(0, offset))))
                try Task.checkCancellation()
                guard next.profile.id == sourceID, next.revision == revision else {
                    throw ClientError.message("This group changed. Reload it to review the latest members; your draft is preserved.")
                }
                guard next.memberPage?.offset == max(0, offset), next.memberPage?.query == query else {
                    throw ClientError.message("The backend did not return the requested member page. Update the app and reload the group.")
                }
                if memberGeneration == generation && selectedID == sourceID {
                    self.detail = next // Preserve unsaved name and reservation fields.
                    memberQuery = query
                }
            } catch is CancellationError {
            } catch {
                if memberGeneration == generation && selectedID == sourceID { memberError = error.localizedDescription }
            }
        }
        memberTask = task
        return task
    }

    var canMergeSelection: Bool {
        !isLoading && !isDetailLoading && !isMutating && !isMemberPageLoading && !mergeSelection.isEmpty
    }
    /// The selected groups, which are the possible destinations of a merge.
    var mergeTargets: [LearningMergeItem] { mergeSelection.filter(\.isGroup) }
    func isSelected(_ item: LearningMergeItem) -> Bool { mergeSelection.contains { $0.id == item.id } }
    /// A selected workload whose own group is selected too moves with that group: it is neither sent nor counted on its own.
    func movesWithItsGroup(_ item: LearningMergeItem) -> Bool {
        !item.isGroup && mergeTargets.contains { $0.identity == item.sourceGroup }
    }
    var hasUnsavedCorrections: Bool {
        guard let detail else { return false }
        guard let edit = try? editPayload() else { return true }
        return edit.label != detail.profile.label || edit.memoryFloorBytes != detail.profile.memoryFloorBytes || edit.cpuFloorCores != detail.profile.cpuFloorCores
    }
    func toggleMergeItem(_ item: LearningMergeItem) {
        guard !isLoading, !isMutating else { return }
        if let index = mergeSelection.firstIndex(where: { $0.id == item.id }) { mergeSelection.remove(at: index); return }
        guard let rules else { return }
        guard mergeSelection.count < rules.maxSelection else { error = rules.tooMany; return }
        guard mergeSelection.first?.revision == nil || mergeSelection.first?.revision == item.revision else {
            error = rules.selectionStale; return
        }
        mergeSelection.append(item)
    }
    /// The way into a merge kept by `target`, for a drop or the context menu: the items join the selection,
    /// and the caller confirms with the reviewed selection. False when any could not join.
    func prepareMerge(_ items: [LearningMergeItem], into target: LearningMergeItem) -> Bool {
        for item in items + [target] where !isSelected(item) { toggleMergeItem(item) }
        return (items + [target]).allSatisfy(isSelected)
    }
    func clearMergeSelection() { mergeSelection = [] }
    @discardableResult
    func combine(into targetID: String, reviewed: [LearningMergeItem]? = nil) -> Task<Void, Never>? {
        guard canMergeSelection, let revision = mergeSelection.first?.revision, let rules else { return nil }
        guard !hasUnsavedCorrections else { error = rules.draftUnsaved; return nil }
        guard reviewed == nil || reviewed == mergeSelection else { error = rules.selectionChanged; return nil }
        guard targetID.range(of: "^[0-9a-f]{64}$", options: .regularExpression) != nil else { return nil }
        guard mergeTargets.contains(where: { $0.identity == targetID }) else {
            error = rules.needDestination; return nil
        }
        let profiles = mergeSelection.filter { $0.isGroup && $0.identity != targetID }.map(\.identity)
        let families = mergeSelection.filter { !$0.isGroup && !movesWithItsGroup($0) }.map(\.identity)
        guard !profiles.isEmpty || !families.isEmpty else { error = rules.needOther; return nil }
        do {
            return mutate("combine", payload: try JSONEncoder().encode(LearningCombine(revision: revision, profileIds: profiles, families: families)),
                changesSelection: true, expectedTarget: targetID, requestID: targetID)
        } catch { self.error = error.localizedDescription; return nil }
    }

    func changeMemoryUnit(_ unit: LearningMemoryUnit) {
        guard unit != memoryUnit else { return }
        let next = LearningNumbers.switchUnit(storedBytes: detail?.profile.memoryFloorBytes, text: draftMemory, from: memoryUnit.bytes, to: unit.bytes, sign: sign)
        memoryUnit = unit
        if let next { draftMemory = next }
    }

    func editPayload() throws -> LearningEdit {
        guard let detail else { throw ClientError.message("Choose a workload first.") }
        let rules = detail.rules
        let label = draftLabel.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !label.isEmpty, label.count <= rules.maxLabelLength, !label.unicodeScalars.contains(where: { CharacterSet.controlCharacters.contains($0) }) else {
            throw ClientError.message(rules.labelInvalid)
        }
        // An untouched field is not read at all: the controller's exact number goes back, so a stored minimum the text cannot spell exactly (1 byte in MiB) never blocks another correction.
        let memoryUnchanged = detail.profile.memoryFloorBytes.map {
            draftMemory.trimmingCharacters(in: .whitespacesAndNewlines) == LearningNumbers.text(Double($0) / memoryUnit.bytes, sign: sign)
        } ?? false
        let cpuUnchanged = detail.profile.cpuFloorCores.map {
            draftCPU.trimmingCharacters(in: .whitespacesAndNewlines) == LearningNumbers.text($0, sign: sign)
        } ?? false
        var memoryFloor = detail.profile.memoryFloorBytes
        if !memoryUnchanged {
            let memory = try parseNumber(draftMemory, invalid: rules.memoryNumberInvalid)
            let memoryBytes = memory.map { $0 * memoryUnit.bytes }
            if let memoryBytes, memoryBytes < 1 || memoryBytes > Double(rules.maxMemoryBytes) { throw ClientError.message(rules.memoryInvalid) }
            memoryFloor = memoryBytes.map { Int64($0.rounded()) }
        }
        var cpuFloor = detail.profile.cpuFloorCores
        if !cpuUnchanged {
            let cpu = try parseNumber(draftCPU, invalid: rules.cpuNumberInvalid)
            if let cpu, cpu > Double(rules.maxCpuCores) { throw ClientError.message(rules.cpuInvalid) }
            cpuFloor = cpu
        }
        return LearningEdit(revision: detail.revision, label: label, memoryFloorBytes: memoryFloor, cpuFloorCores: cpuFloor)
    }

    func confirm(sourceID: String, revision: Int, action: () -> Void) {
        guard selectedID == sourceID, detail?.revision == revision else {
            error = rules?.workloadChanged
            notice = nil
            return
        }
        action()
    }

    @discardableResult
    func save() -> Task<Void, Never>? {
        guard canSave else { return nil }
        do { return mutate("edit", payload: try JSONEncoder().encode(editPayload())) }
        catch { self.error = error.localizedDescription; notice = nil; return nil }
    }

    @discardableResult
    func split(family: String) -> Task<Void, Never>? {
        guard canSave, let detail, detail.profile.memberCount > 1,
              detail.members.contains(where: { $0.family == family }) else { return nil }
        do {
            return mutate("split", payload: try JSONEncoder().encode(LearningSplit(revision: detail.revision, family: family)),
                changesSelection: true,
                returnGroup: LearningGroupReference(id: detail.profile.id, label: detail.profile.label))
        } catch { self.error = error.localizedDescription; return nil }
    }

    /// Pins a parameter as significant or ignored, or clears the pin with nil.
    @discardableResult
    func pin(feature: String, as pin: LearningSignificance.Pin?) -> Task<Void, Never>? {
        guard canSave, let detail, detail.significance?.contains(where: { $0.feature == feature }) == true else { return nil }
        do {
            return mutate("significance", payload: try JSONEncoder().encode(LearningPin(revision: detail.revision, feature: feature, pin: pin)))
        } catch { self.error = error.localizedDescription; return nil }
    }

    @discardableResult
    func reset() -> Task<Void, Never>? {
        guard canSave, let detail else { return nil }
        do {
            return mutate("reset", payload: try JSONEncoder().encode(LearningReset(revision: detail.revision, confirm: true)))
        } catch { self.error = error.localizedDescription; return nil }
    }

    private func mutate(_ operation: String, payload: Data, changesSelection: Bool = false, expectedTarget: String? = nil, returnGroup: LearningGroupReference? = nil, requestID: String? = nil) -> Task<Void, Never>? {
        guard !isMutating, let sourceID = requestID ?? selectedID else { return nil }
        let originalSelection = selectedID
        let sourceGeneration = selectionGeneration
        cancelMemberRead()
        isMutating = true
        error = nil
        notice = nil
        return Task {
            defer { isMutating = false }
            do {
                let response = try await command(.profilesChange(operation, sourceID, payload: payload))
                let result = try JSONDecoder().decode(LearningDetail.self, from: response)
                guard changesSelection || result.profile.id == sourceID,
                      expectedTarget == nil || result.profile.id == expectedTarget,
                      operation != "split" || result.profile.id != sourceID else {
                    throw ClientError.message("Controller returned a different workload. Reload before trying again.")
                }
                clearMergeSelection()
                if selectedID == originalSelection && selectionGeneration == sourceGeneration {
                    if changesSelection { selectedID = result.profile.id }
                    apply(result)
                    if let returnGroup { ungroupedFrom = returnGroup }
                    else if operation == "combine" { ungroupedFrom = nil }
                    notice = result.message
                }
                do {
                    catalog = try await readCatalog(offset: catalog?.offset ?? 0, query: submittedQuery, filter: filter)
                } catch { self.error = "The correction was saved, but the list could not refresh. \(error.localizedDescription)" }
            } catch {
                self.error = "Could not confirm the correction. \(error.localizedDescription) Reload to check whether it was applied before retrying. Your edits are preserved."
            }
        }
    }

    private func readCatalog(offset: Int, query: String, filter: LearningFilter) async throws -> LearningCatalog {
        func read(_ offset: Int) async throws -> LearningCatalog {
            try JSONDecoder().decode(LearningCatalog.self, from: try await command(
                .profilesList(offset: offset, limit: pageSize, query: query, filter: filter)))
        }
        let page = try await read(offset)
        // A merge can shrink the list below this page: show the last page that exists.
        guard page.total > 0, page.offset >= page.total else { return page }
        return try await read((page.total - 1) / pageSize * pageSize)
    }
    private func readDetail(_ id: String) async throws -> LearningDetail {
        try JSONDecoder().decode(LearningDetail.self, from: try await command(.profilesShow(id)))
    }
    private func apply(_ next: LearningDetail) { cancelMemberRead(); detail = next; memberQuery = next.memberPage?.query ?? ""; restoreDraft(next) }
    private func clearDraft() { draftLabel = ""; draftMemory = ""; draftCPU = "" }
    private func restoreDraft(_ next: LearningDetail) {
        draftLabel = next.profile.label
        draftMemory = next.profile.memoryFloorBytes.map { LearningNumbers.text(Double($0) / memoryUnit.bytes, sign: sign) } ?? ""
        draftCPU = next.profile.cpuFloorCores.map { LearningNumbers.text($0, sign: sign) } ?? ""
    }
    private func parseNumber(_ text: String, invalid: String) throws -> Double? {
        switch LearningNumbers.parse(text, sign: sign) {
        case .blank: return nil
        case .value(let value): return value
        case .invalid: throw ClientError.message(invalid)
        case .ambiguous: throw ClientError.message(LearningNumbers.hint(text, sign: sign))
        }
    }

}


func learningCPUFloor(_ value: Double) -> String {
    "\(String(value)) CPU \(value == 1 ? "core" : "cores")"
}

func learningMemoryFloor(_ value: Int64) -> String {
    if value < 1_048_576 { return "\(value.formatted()) bytes" }
    if value < 1_073_741_824 {
        return "\((Double(value) / 1_048_576).formatted(.number.precision(.fractionLength(0...2)))) MiB"
    }
    return resourceBytes(value)
}

