// Test-only: the stand-in backend of a `--fixture` run. Reads come from the fixture file and
// canned data, changes are only recorded, and nothing starts a process or leaves the app.
import Foundation

/// A login item that only records: the store calls it off the main actor, so a lock guards it.
final class LoginItemFixture: @unchecked Sendable {
    private let lock = NSLock()
    private var state: QueueServiceManagement.Status
    init(_ state: QueueServiceManagement.Status = .enabled) { self.state = state }
    private var recorded: [Bool] = []
    var status: QueueServiceManagement.Status { lock.withLock { state } }
    var changes: [Bool] { lock.withLock { recorded } }
    var adapter: QueueServiceManagement.Adapter {
        QueueServiceManagement.Adapter(status: { self.status },
            register: { self.lock.withLock { self.recorded.append(true); self.state = .enabled } },
            unregister: { self.lock.withLock { self.recorded.append(false); self.state = .notRegistered } })
    }
}

struct RecordedQueueAction: Codable, Equatable {
    let action: String
    let jobID: Int
}

@MainActor
final class QueueFixture {
    /// The fixture and coordinator of this launch; nil unless the app was launched with `--fixture`.
    private(set) static var launched: (fixture: QueueFixture, coordinator: WindowCoordinator)?

    /// What the status read answers. Checks replace it to move the queue under the store.
    var snapshot: QueueSnapshot?
    private(set) var loadError: String?
    private(set) var reads: [QueueClient.Command] = []
    private(set) var changes: [QueueClient.Command] = []
    private(set) var logPaths: [String] = []
    private(set) var desktopRequests: [QueueDesktopRequest] = []
    /// The login item as Settings > General sees it; changes only flip this value.
    let loginItem: LoginItemFixture
    /// `--snapshot-learning-empty` answers every Learning list with nothing learned.
    private let learningEmpty: Bool
    /// What `settings get` answers; `settings set` changes it.
    private(set) var resourceSettings = ResourceSettings(memory: 10, cpu: 10)
    private let remoteStopFailure: Bool
    private var readWaiters: [(QueueClient.Command, CheckedContinuation<Void, Never>)] = []

    /// Job actions among the changes, as the operator named them.
    var actions: [RecordedQueueAction] {
        changes.compactMap { command in
            guard command.arguments.count == 2, let id = Int(command.arguments[1]),
                  command == .jobAction(command.arguments[0], id: id), command.arguments[0] != "limit" else { return nil }
            return RecordedQueueAction(action: command.arguments[0], jobID: id)
        }
    }

    init(arguments: [String]) {
        remoteStopFailure = arguments.contains("--snapshot-remote-stop-failure")
            || arguments.contains("--verify-remote-stop-state")
        loginItem = LoginItemFixture(arguments.contains("--snapshot-login-pending") ? .requiresApproval : .enabled)
        learningEmpty = arguments.contains("--snapshot-learning-empty")
        do {
            guard let index = arguments.firstIndex(of: "--fixture"), arguments.indices.contains(index + 1) else {
                throw ClientError.message("--fixture requires a JSONFILE argument.")
            }
            snapshot = try JSONDecoder().decode(QueueSnapshot.self,
                from: Data(contentsOf: URL(fileURLWithPath: arguments[index + 1])))
        } catch { loadError = "Fixture could not be loaded: \(error.localizedDescription)" }
    }

    /// A launch naming a fixture in any form gets this backend, even when the file cannot be loaded.
    static func launch(arguments: [String]) -> WindowCoordinator? {
        guard arguments.contains(where: { $0.hasPrefix("--fixture") }) else { return nil }
        let fixture = QueueFixture(arguments: arguments)
        let coordinator = fixture.coordinator()
        launched = (fixture, coordinator)
        return coordinator
    }

    /// A home that never exists, so no setup or drain marker of the real user is ever read or removed.
    let home = FileManager.default.temporaryDirectory.appendingPathComponent("agent-queue-fixture-\(UUID().uuidString)")

    var backend: QueueBackend {
        let home = home
        let environment = QueueBootstrapEnvironment(app: home.appendingPathComponent("Agent Queue.app"),
            resources: home.appendingPathComponent("Resources"), home: home)
        return QueueBackend(command: { try await self.respond($0) }, logTail: { await self.logTail($0) },
            desktop: { self.desktopRequests.append($0) },
            runningVersion: { RunningQueueVersion(version: "1.0.0", bundleBuild: "100", publishedBuild: 100) },
            environment: { environment }, assist: { _ in throw ClientError.message("The fixture runs no harness.") },
            loginItem: loginItem.adapter)
    }

    /// Each store loads once and never polls on a timer, so nothing changes under a check.
    func coordinator() -> WindowCoordinator {
        let coordinator = WindowCoordinator(backend: backend, pollSleep: { _ in throw CancellationError() })
        // The queue is on screen from the first frame, before any read completes.
        coordinator.store.snapshot = snapshot
        coordinator.store.lastRefreshed = snapshot == nil ? nil : Date()
        coordinator.store.error = loadError
        return coordinator
    }

    /// Returns once this read has been asked for, so a check never has to time a view's loader.
    func waitForRead(_ command: QueueClient.Command) async {
        if reads.contains(command) { return }
        await withCheckedContinuation { readWaiters.append((command, $0)) }
    }

    private func logTail(_ path: String) -> String {
        logPaths.append(path)
        return "Sample output. A fixture run reads no log file."
    }

    /// Answers one controller command. Anything unknown fails: nothing is ever passed on.
    func respond(_ command: QueueClient.Command) throws -> Data {
        let arguments = command.arguments
        switch (command.controller, arguments.first) {
        case (.remote, "status") where command == .remoteStatus:
            return try read(command, remoteStatus)
        case (.remote, "enable"), (.remote, "disable"), (.remote, "configure"):
            return try change(command, remoteStatus)
        case (.heavy, "status") where command == .status:
            guard let snapshot else { throw ClientError.message(loadError ?? "The fixture has no queue snapshot.") }
            return try read(command, snapshot)
        case (.heavy, "version") where command == .version:
            return try read(command, installed)
        case (.heavy, "next"), (.heavy, "last"), (.heavy, "start"), (.heavy, "cancel"),
             (.heavy, "resume"), (.heavy, "limit"), (.heavy, "scheduling"):
            return try change(command, [String: String]())
        case (.heavy, "settings") where command == .settingsGet:
            return try read(command, resourceSettings)
        case (.heavy, "settings") where arguments.count == 4 && arguments[1] == "set":
            guard let percent = Int(arguments[3]), ResourceSettings.headroomRange.contains(percent) else {
                throw ClientError.message("\(arguments[2]) must be a whole percent from 5 to 50")
            }
            if arguments[2] == ResourceSettings.Key.memory.rawValue { resourceSettings.memory = percent }
            else if arguments[2] == ResourceSettings.Key.cpu.rawValue { resourceSettings.cpu = percent }
            else { throw ClientError.message("Unknown setting \(arguments[2])") }
            return try change(command, [String: String]())
        case (.heavy, "advice") where command == .advice:
            return try read(command, Self.previewAdvice)
        case (.heavy, "agents") where command == .agentsStatus:
            return try read(command, integration)
        case (.heavy, "agents") where arguments.count == 5 && ["install", "remove"].contains(arguments[1]):
            return try change(command, integration)
        case (.heavy, "profiles") where arguments.count >= 4:
            return try profiles(command)
        default: break
        }
        throw ClientError.message("The fixture has no answer for \(command.controller.rawValue) \(arguments.joined(separator: " ")).")
    }

    private func read(_ command: QueueClient.Command, _ answer: some Encodable) throws -> Data {
        reads.append(command)
        for waiter in readWaiters where waiter.0 == command { waiter.1.resume() }
        readWaiters.removeAll { $0.0 == command }
        return try JSONEncoder().encode(answer)
    }

    private func change(_ command: QueueClient.Command, _ answer: some Encodable) throws -> Data {
        changes.append(command)
        return try JSONEncoder().encode(answer)
    }

    private var remoteStatus: RemoteStatus {
        RemoteStatus(enabled: false, configured: remoteStopFailure, running: false,
            url: "https://192.0.2.10:8743/", port: 8743, username: "agent", certificatePath: "",
            error: remoteStopFailure ? "Remote stop incomplete" : nil)
    }

    private var installed: InstalledQueueVersion {
        InstalledQueueVersion(version: "1.0.0", build: 100, bundleBuild: "100", commit: nil,
            tracked: true, displayVersion: "1.0.0 (build 100)")
    }

    private var integration: AgentIntegrationSnapshot {
        AgentIntegrationSnapshot(runners: [
            AgentRunnerConfiguration(id: "codex", name: "Codex", path: "~/.codex/AGENTS.md", configured: false, error: nil),
            AgentRunnerConfiguration(id: "claude", name: "Claude Code", path: "~/.claude/CLAUDE.md", configured: false, error: nil)
        ], instruction: "Run heavy builds and broad tests through agent-heavy -- <command>.\nKeep lightweight checks outside the queue.")
    }

    private func profiles(_ command: QueueClient.Command) throws -> Data {
        let arguments = command.arguments
        let sample = Self.previewDetail()
        func value(_ option: String) -> String? {
            guard let index = arguments.firstIndex(of: option), arguments.indices.contains(index + 1) else { return nil }
            return arguments[index + 1]
        }
        switch arguments[1] {
        case "list" where arguments.contains("--hierarchy"):
            return try read(command, Self.previewHierarchy())
        case "list":
            let offset = value("--offset").flatMap(Int.init) ?? 0
            let query = value("--query") ?? ""
            let matches = (learningEmpty ? [] : Self.previewCatalog()).filter { profile in
                (query.isEmpty || profile.label.localizedCaseInsensitiveContains(query))
                    && value("--project").map { $0 == profile.project } ?? true
                    && value("--tool").map { $0 == profile.tool } ?? true
                    && value("--confidence").map { $0 == profile.confidence } ?? true
                    && (!arguments.contains("--significant") || profile.significantFeatures?.isEmpty == false)
            }
            return try read(command, LearningCatalog(revision: sample.revision, profiles: Array(matches.dropFirst(offset).prefix(50)),
                total: matches.count, offset: offset, limit: 50,
                controllerAppliedRevision: sample.revision, controllerStatus: "applied"))
        case "show":
            if let query = value("--members-query"), let offset = value("--members-offset").flatMap(Int.init) {
                let matches = sample.members.filter { query.isEmpty || $0.label.localizedCaseInsensitiveContains(query) }
                var page = detail(members: Array(matches.dropFirst(offset)))
                page.memberPage = LearningMemberPage(total: matches.count, offset: offset, limit: 50, query: query)
                return try read(command, page)
            }
            if arguments[2] != sample.profile.id, let profile = Self.previewCatalog().first(where: { $0.id == arguments[2] }) {
                return try read(command, Self.previewGroup(profile))
            }
            return try read(command, sample)
        case "edit", "reset", "combine", "significance":
            return try change(command, detail(id: arguments[2]))
        case "split":
            return try change(command, detail(id: String(repeating: "f", count: 64)))
        default:
            throw ClientError.message("The fixture has no answer for profiles \(arguments[1]).")
        }
    }

    /// The sample group, narrowed to some members or answering under another group's identity.
    private func detail(id: String? = nil, members: [LearningMember]? = nil) -> LearningDetail {
        let sample = Self.previewDetail()
        let old = sample.profile
        let profile = LearningProfile(id: id ?? old.id, label: old.label, memberCount: old.memberCount,
            variantCount: old.variantCount, successCount: old.successCount, incompleteCount: old.incompleteCount,
            peakMemoryBytes: old.peakMemoryBytes, peakCpuCores: old.peakCpuCores, lastRunAt: old.lastRunAt,
            memoryFloorBytes: old.memoryFloorBytes, cpuFloorCores: old.cpuFloorCores, project: old.project,
            operation: old.operation, tool: old.tool, confidence: old.confidence, significantFeatures: old.significantFeatures)
        return LearningDetail(revision: sample.revision, profile: profile, members: members ?? sample.members,
            variants: sample.variants, runs: sample.runs,
            prediction: sample.prediction, predictionMachine: sample.predictionMachine, truncated: sample.truncated,
            controllerAppliedRevision: sample.controllerAppliedRevision, controllerStatus: sample.controllerStatus,
            significance: sample.significance)
    }

    /// The list Learning shows: the sample group first, then groups that exercise every tag, confidence and filter.
    nonisolated static func previewCatalog() -> [LearningProfile] {
        func group(_ digit: String, _ label: String, project: String, operation: String, tool: String, confidence: String,
                   runs: Int, memory: Int64, cpu: Double, significant: [String] = []) -> LearningProfile {
            LearningProfile(id: String(repeating: digit, count: 64), label: label, memberCount: 2, variantCount: 3,
                successCount: runs, incompleteCount: 1, peakMemoryBytes: memory, peakCpuCores: cpu, lastRunAt: 1_790_000_000,
                memoryFloorBytes: nil, cpuFloorCores: nil, project: project, operation: operation, tool: tool,
                confidence: confidence, significantFeatures: significant)
        }
        return [previewDetail().profile,
            group("1", "Go race tests", project: "Sample service", operation: "race-tests", tool: "go", confidence: "medium",
                  runs: 22, memory: 6_442_450_944, cpu: 6.5, significant: ["flag:-race"]),
            group("2", "Swift package build", project: "Sample app", operation: "build", tool: "swift", confidence: "high",
                  runs: 41, memory: 3_221_225_472, cpu: 7.2),
            group("3", "Lint", project: "Sample project", operation: "lint", tool: "javascript", confidence: "high",
                  runs: 64, memory: 805_306_368, cpu: 2.1),
            group("4", "Cargo tests", project: "Sample service", operation: "tests", tool: "cargo", confidence: "unknown",
                  runs: 3, memory: 2_147_483_648, cpu: 3.0)]
    }

    /// Any other listed group: two workloads, so it can be split, and a pinned parameter.
    nonisolated static func previewGroup(_ profile: LearningProfile) -> LearningDetail {
        let sample = previewDetail()
        let families = [String(repeating: "7", count: 64), String(repeating: "8", count: 64)]
        func member(_ index: Int, _ label: String, _ features: [String], runs: Int, memory: Int64) -> LearningMember {
            LearningMember(family: families[index], label: label, project: profile.project ?? "", executable: profile.tool ?? "",
                measurements: LearningMeasurements(variantCount: 1, successCount: runs, incompleteCount: 0,
                    peakMemoryBytes: memory, peakCpuCores: profile.peakCpuCores, lastRunAt: profile.lastRunAt),
                features: features, operation: profile.operation, tool: profile.tool)
        }
        let runs = sample.runs.enumerated().map { index, run in
            LearningRun(id: run.id, family: families[index % 2], variant: run.variant, machine: run.machine, sampledAt: run.sampledAt,
                        memoryBytes: run.memoryBytes, cpuCores: run.cpuCores, cpuSeconds: run.cpuSeconds,
                        durationSeconds: run.durationSeconds, success: run.success)
        }
        return LearningDetail(revision: sample.revision, profile: profile,
            members: [member(0, "\(profile.label) with -race", ["flag:-race", "scope:all"], runs: 12, memory: profile.peakMemoryBytes),
                      member(1, "\(profile.label), one package", ["scope:subset"], runs: 10, memory: profile.peakMemoryBytes / 4)],
            variants: sample.variants, runs: runs, prediction: sample.prediction, predictionMachine: sample.predictionMachine,
            truncated: sample.truncated, controllerAppliedRevision: sample.controllerAppliedRevision, controllerStatus: sample.controllerStatus,
            significance: [
                LearningSignificance(feature: "flag:-race", significant: true, oneWorkload: true, pinned: .significant, differences: [
                    LearningDifference(metric: "memory", ratio: 4, runs: 12, median: 6_442_450_944, otherRuns: 10, otherMedian: 1_610_612_736)]),
                LearningSignificance(feature: "scope:subset", significant: false, oneWorkload: true, pinned: nil, differences: [])])
    }

    nonisolated static let previewAdvice = QueueAdvice(action: .lower, limit: 2, otherAppsPressure: false,
        reason: "Lower the limit to 1: queue jobs put memory under pressure for 20% of the time at the limit.",
        signals: .init(finishedJobs: 40, fullShare: 0.15, kills: 0, minutesAtLimit: 160, otherPressureShare: 0,
                       queueKills: 0, queuePressureShare: 0.2, waitSeconds: 300))

    nonisolated static func previewHierarchy() -> LearningHierarchy {
        func operations(_ rows: [(String, Int, Int, Int)]) -> [LearningOperationRow] {
            rows.map { LearningOperationRow(operation: $0.0, workloadCount: $0.1, groupCount: $0.2, runCount: $0.3) }
        }
        return LearningHierarchy(revision: 4, projects: [
            LearningProjectRow(project: "Sample project", collapsed: false, workloadCount: 9, groupCount: 3, runCount: 44,
                operations: operations([("tests", 1, 1, 20), ("build", 6, 1, 16), ("lint", 2, 1, 8)])),
            LearningProjectRow(project: "Sample service", collapsed: false, workloadCount: 5, groupCount: 2, runCount: 30,
                operations: operations([("tests", 4, 1, 22), ("race-tests", 1, 1, 8)])),
            LearningProjectRow(project: "Other projects", collapsed: true, projectCount: 3, workloadCount: 3, groupCount: 3, runCount: 9,
                operations: operations([("build", 2, 2, 6), ("other", 1, 1, 3)])),
        ], total: 2, limit: 100, controllerAppliedRevision: 4, controllerStatus: "applied")
    }

    nonisolated static func previewDetail() -> LearningDetail {
        let family = String(repeating: "b", count: 64)
        let variant = String(repeating: "c", count: 64)
        let profile = LearningProfile(id: String(repeating: "a", count: 64), label: "Web test suite", memberCount: 1,
            variantCount: 3, successCount: 18, incompleteCount: 2, peakMemoryBytes: 1_342_177_280,
            peakCpuCores: 1.6, lastRunAt: 1_790_000_000, memoryFloorBytes: 2_147_483_648, cpuFloorCores: nil,
            project: "Sample project", operation: "tests", tool: "javascript", confidence: "low", significantFeatures: ["scope:all"])
        return LearningDetail(revision: 4, profile: profile,
            members: [LearningMember(family: family, label: "Web tests", project: "Sample project", executable: "npm",
                measurements: LearningMeasurements(variantCount: 3, successCount: 18, incompleteCount: 2,
                    peakMemoryBytes: 1_342_177_280, peakCpuCores: 1.6, lastRunAt: 1_790_000_000),
                features: ["scope:all", "script:test"], operation: "tests", tool: "javascript")],
            variants: [LearningVariant(id: variant, family: family, successCount: 18, incompleteCount: 2,
                lastRunAt: 1_790_000_000, peakMemoryBytes: 1_342_177_280, peakCpuCores: 1.6)],
            runs: [LearningRun(id: String(repeating: "d", count: 64), family: family, variant: variant, machine: "preview-machine", sampledAt: 1_790_000_000,
                memoryBytes: 1_342_177_280, cpuCores: 1.6, cpuSeconds: 42, durationSeconds: 30, success: true),
                LearningRun(id: String(repeating: "e", count: 64), family: family, variant: variant, machine: "preview-machine", sampledAt: 1_789_999_000,
                    memoryBytes: 1_073_741_824, cpuCores: 1.2, cpuSeconds: 20, durationSeconds: 24, success: false)],
            prediction: ResourcePrediction(memoryBytes: 2_147_483_648, cpuCores: 2.4, durationSeconds: 45,
                samples: 0, confidence: "low", source: "family", familySamples: 16), predictionMachine: "preview-machine",
            truncated: LearningTruncation(members: false, variants: false, runs: false),
            controllerAppliedRevision: 4, controllerStatus: "applied",
            significance: [
                LearningSignificance(feature: "scope:all", significant: true, oneWorkload: false, pinned: nil,
                    differences: [LearningDifference(metric: "memory", ratio: 2.5, runs: 9, median: 1_342_177_280,
                                                     otherRuns: 11, otherMedian: 536_870_912)]),
                LearningSignificance(feature: "flag:--watch", significant: false, oneWorkload: true, pinned: .ignored, differences: [])])
    }
}
