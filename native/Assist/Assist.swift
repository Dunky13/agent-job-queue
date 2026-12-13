import AppKit
import Foundation
import SwiftUI

// Ask agent (spec section 8): the app shows the exact redacted report and command,
// starts the harness itself only after Send, and applies each suggestion by its own click.
// `agent-heavy assist prepare` builds the report and `assist parse` validates the answer.

struct AssistRunner: Codable, Equatable, Sendable {
    let id: String
    let name: String
}

struct AssistTarget: Codable, Equatable, Sendable {
    let id: String
    let label: String
    let project: String
    let memoryFloorBytes: Int64?
    let cpuFloorCores: Double?
}

struct AssistWorkItem: Codable, Equatable, Sendable {
    let family: String
    let group: String
    let label: String
}

/// The settings Apply would change, as the report saw them.
struct AssistMachine: Codable, Equatable, Sendable {
    let limit: Int?
    let headroomMemoryPercent: Int
    let headroomCpuPercent: Int
}

/// What one Ask agent sends and how its short ids map back. The mapping never leaves the Mac.
struct AssistPrepared: Codable, Equatable, Sendable {
    let command: [String]
    /// The real script and flag features behind the report's pseudonyms.
    let features: [String: String]
    let groups: [String: AssistTarget]
    let machine: AssistMachine
    let preset: Bool
    let prompt: String
    let revision: Int
    let runner: String
    let runners: [AssistRunner]
    let workloads: [String: AssistWorkItem]
}

struct AssistSuggestion: Codable, Equatable, Sendable {
    let kind: String
    let title: String
    let rationale: String
    var groups: [String]?
    var workload: String?
    var label: String?
    var limit: Int?
    var memoryPercent: Int?
    var cpuPercent: Int?
    var feature: String?
    var pin: String?
}

struct AssistResult: Codable, Equatable, Sendable {
    let version: Int
    let summary: String
    let suggestions: [AssistSuggestion]
}

/// One harness run: its argv and the exact bytes for its stdin.
struct AssistRun: Sendable {
    let command: [String]
    let prompt: Data
}

private struct AssistMerge: Encodable { let revision: Int; let targetId: String }
private struct AssistSplit: Encodable { let revision: Int; let family: String }
private struct AssistRevision: Decodable { let revision: Int }

extension QueueClient.Command {
    static func assistPrepare(runner: String?, names: Bool) -> Self {
        .init(arguments: ["assist", "prepare"] + (runner.map { ["--runner", $0] } ?? []) + (names ? ["--names"] : []) + ["--json"],
              cancellation: .discard)
    }
    static func assistParse(_ path: String) -> Self { .init(arguments: ["assist", "parse", path, "--json"], cancellation: .discard) }
}

enum AssistApply {
    /// The existing operations one suggestion maps to. A note, or a short id the report
    /// did not hold, maps to none and throws.
    private static func group(_ suggestion: AssistSuggestion, _ index: Int, _ prepared: AssistPrepared) throws -> AssistTarget {
        guard let ids = suggestion.groups, ids.indices.contains(index), let target = prepared.groups[ids[index]] else {
            throw ClientError.message("This suggestion names a group the report did not include.")
        }
        return target
    }

    private static func workload(_ suggestion: AssistSuggestion, _ prepared: AssistPrepared) throws -> AssistWorkItem {
        guard let short = suggestion.workload, let item = prepared.workloads[short], item.group == suggestion.groups?.first else {
            throw ClientError.message("This suggestion names a workload that is not in that group.")
        }
        return item
    }

    private static func pin(_ suggestion: AssistSuggestion, _ prepared: AssistPrepared) throws -> (feature: String, verdict: LearningSignificance.Pin) {
        guard let feature = suggestion.feature, let verdict = suggestion.pin.flatMap(LearningSignificance.Pin.init(rawValue:)) else {
            throw ClientError.message("This suggestion has no parameter to pin.")
        }
        return (prepared.features[feature] ?? feature, verdict)
    }

    private static func name(_ target: AssistTarget) -> String {
        target.project.isEmpty ? "‘\(target.label)’" : "‘\(target.label)’ (\(target.project))"
    }

    /// What Apply changes, in real names and values from the report, never the harness's own words.
    static func effect(_ suggestion: AssistSuggestion, prepared: AssistPrepared) throws -> String {
        switch suggestion.kind {
        case "merge":
            return "Merge \(name(try group(suggestion, 0, prepared))) into \(name(try group(suggestion, 1, prepared)))"
        case "split":
            let target = try group(suggestion, 0, prepared)
            return "Split ‘\(try workload(suggestion, prepared).label)’ out of \(name(target))"
        case "label":
            let target = try group(suggestion, 0, prepared)
            guard let label = suggestion.label else { throw ClientError.message("This suggestion has no name.") }
            return "Rename \(name(target)) to ‘\(label)’"
        case "pin":
            let target = try group(suggestion, 0, prepared)
            let change = try pin(suggestion, prepared)
            return "Pin \(change.feature) as \(change.verdict.rawValue) for \(name(target))"
        case "limit":
            guard let limit = suggestion.limit else { throw ClientError.message("This suggestion has no limit.") }
            return "Limit \(prepared.machine.limit.map(String.init) ?? "none") → \(limit)"
        case "headroom":
            let parts = [suggestion.memoryPercent.map { "memory \(prepared.machine.headroomMemoryPercent)% → \($0)%" },
                         suggestion.cpuPercent.map { "CPU \(prepared.machine.headroomCpuPercent)% → \($0)%" }].compactMap { $0 }
            guard !parts.isEmpty else { throw ClientError.message("This suggestion has no headroom.") }
            return "Headroom " + parts.joined(separator: ", ")
        default:
            throw ClientError.message("A note is for reading; there is nothing to apply.")
        }
    }

    /// The confirmation Learning asks for the same change; nil for kinds Learning applies directly.
    static func confirmation(_ suggestion: AssistSuggestion, prepared: AssistPrepared) -> (title: String, message: String, action: String)? {
        switch suggestion.kind {
        case "merge":
            guard let from = try? group(suggestion, 0, prepared), let into = try? group(suggestion, 1, prepared) else { return nil }
            return ("Share learning?", "Move ‘\(from.label)’'s job families into ‘\(into.label)’. Their future predictions will share conservative learning. Commands and exact-variant success counts stay independent.", "Share learning")
        case "split":
            guard let item = try? workload(suggestion, prepared) else { return nil }
            return ("Ungroup this workload?", "Move ‘\(item.label)’ to its own group with all of its variants and measurements. It will stay excluded from automatic grouping. Active jobs continue.", "Ungroup workload")
        default:
            return nil
        }
    }

    static func commands(_ suggestion: AssistSuggestion, prepared: AssistPrepared, revision: Int) throws -> [QueueClient.Command] {
        func group(_ index: Int) throws -> AssistTarget { try Self.group(suggestion, index, prepared) }
        switch suggestion.kind {
        case "merge":
            let (from, into) = (try group(0), try group(1))
            return [.profilesChange("merge", from.id, payload: try JSONEncoder().encode(AssistMerge(revision: revision, targetId: into.id)))]
        case "split":
            let target = try group(0)
            let item = try workload(suggestion, prepared)
            return [.profilesChange("split", target.id, payload: try JSONEncoder().encode(AssistSplit(revision: revision, family: item.family)))]
        case "label":
            let target = try group(0)
            guard let label = suggestion.label else { throw ClientError.message("This suggestion has no name.") }
            // Edit replaces the floors too, so it keeps the ones the report saw.
            let edit = LearningEdit(revision: revision, label: label, memoryFloorBytes: target.memoryFloorBytes, cpuFloorCores: target.cpuFloorCores)
            return [.profilesChange("edit", target.id, payload: try JSONEncoder().encode(edit))]
        case "pin":
            let target = try group(0)
            let change = try pin(suggestion, prepared)
            return [.profilesChange("significance", target.id, payload: try JSONEncoder().encode(LearningPin(revision: revision, feature: change.feature, pin: change.verdict)))]
        case "limit":
            guard let limit = suggestion.limit else { throw ClientError.message("This suggestion has no limit.") }
            return [.limit(limit)]
        case "headroom":
            let commands = [suggestion.memoryPercent.map { QueueClient.Command.setting(.memory, percent: $0) },
                            suggestion.cpuPercent.map { QueueClient.Command.setting(.cpu, percent: $0) }].compactMap { $0 }
            guard !commands.isEmpty else { throw ClientError.message("This suggestion has no headroom.") }
            return commands
        default:
            throw ClientError.message("A note is for reading; there is nothing to apply.")
        }
    }
}

/// Runs a harness the way spec 8.3 describes: argv without a shell, the prompt on stdin, an empty
/// private working directory, the supervisor's environment allowlist, a timeout and an output cap.
enum AssistHarness {
    static let timeout: TimeInterval = 300
    static let outputLimit = 1 << 20
    static let errorLimit = 2_048

    private final class State: @unchecked Sendable {
        let lock = NSLock()
        var output = Data()
        var errors = Data()
        var overflow = false
        var pid: pid_t = 0
        var cancelled = false
        func kill() { lock.withLock { if pid > 0 { _ = Darwin.kill(-pid, SIGKILL) } } }
    }

    /// The command as one line a shell would read back to the same argv.
    static func display(_ command: [String]) -> String {
        command.map { argument in
            let plain = !argument.isEmpty && argument.unicodeScalars.allSatisfy { $0.isASCII && (CharacterSet.alphanumerics.contains($0) || "-_./:=@%+,".unicodeScalars.contains($0)) }
            return plain ? argument : "'" + argument.replacingOccurrences(of: "'", with: "'\\''") + "'"
        }.joined(separator: " ")
    }

    /// A new directory only this user can open, under the user's private temporary directory.
    static func privateDirectory() throws -> URL {
        var template = Array((NSTemporaryDirectory() + "agent-assist.XXXXXX").utf8CString)
        guard let path = mkdtemp(&template) else { throw ClientError.message("Could not create a private directory for the harness.") }
        return URL(fileURLWithPath: String(cString: path), isDirectory: true)
    }

    static func run(_ run: AssistRun, timeout: TimeInterval = timeout,
                    environment: [String: String] = ProcessInfo.processInfo.environment) async throws -> Data {
        let state = State()
        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { continuation in
                DispatchQueue.global(qos: .utility).async {
                    do { continuation.resume(returning: try runBlocking(run, timeout: timeout, environment: environment, state: state)) }
                    catch { continuation.resume(throwing: error) }
                }
            }
        } onCancel: {
            state.lock.withLock { state.cancelled = true }
            state.kill()
        }
    }

    private static func runBlocking(_ run: AssistRun, timeout: TimeInterval, environment: [String: String], state: State) throws -> Data {
        guard let executable = run.command.first, executable.hasPrefix("/") else { throw ClientError.message("The assist command must start with an absolute path.") }
        let directory = try privateDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let process = Process()
        process.executableURL = URL(fileURLWithPath: executable)
        process.arguments = Array(run.command.dropFirst())
        process.currentDirectoryURL = directory
        var childEnvironment = QueueHelper.childEnvironment(from: environment)
        // The harness's own directory first, so a script harness finds its interpreter beside it.
        childEnvironment["PATH"] = (executable as NSString).deletingLastPathComponent + ":" + QueueHelper.path
        process.environment = childEnvironment
        let input = Pipe(), output = Pipe(), errors = Pipe()
        guard fcntl(input.fileHandleForWriting.fileDescriptor, F_SETNOSIGPIPE, 1) != -1 else {
            throw ClientError.message("Could not prepare the harness input pipe.")
        }
        process.standardInput = input.fileHandleForReading
        process.standardOutput = output.fileHandleForWriting
        process.standardError = errors.fileHandleForWriting
        try state.lock.withLock {
            if state.cancelled { throw CancellationError() }
            try process.run()
            // Process gives the child its own process group, so one signal also reaches its children.
            state.pid = process.processIdentifier
        }
        try? input.fileHandleForReading.close()
        try? output.fileHandleForWriting.close()
        try? errors.fileHandleForWriting.close()
        let group = DispatchGroup()
        DispatchQueue.global(qos: .utility).async(group: group) {
            let handle = input.fileHandleForWriting
            try? handle.write(contentsOf: run.prompt)
            try? handle.close()
        }
        DispatchQueue.global(qos: .utility).async(group: group) {
            while let chunk = try? output.fileHandleForReading.read(upToCount: 65_536), !chunk.isEmpty {
                let over = state.lock.withLock {
                    state.output.append(chunk)
                    state.overflow = state.output.count > outputLimit
                    return state.overflow
                }
                if over { state.kill(); break }
            }
        }
        DispatchQueue.global(qos: .utility).async(group: group) {
            while let chunk = try? errors.fileHandleForReading.read(upToCount: 65_536), !chunk.isEmpty {
                state.lock.withLock { state.errors = Data((state.errors + chunk).suffix(errorLimit)) }
            }
        }
        func exited(by deadline: DispatchTime) -> Bool {
            while process.isRunning {
                if DispatchTime.now() >= deadline { return false }
                Thread.sleep(forTimeInterval: 0.01)
            }
            return true
        }
        // One deadline for the pipes and the process: a harness can close its output and keep running.
        let deadline = DispatchTime.now() + timeout
        let timedOut = group.wait(timeout: deadline) == .timedOut || !exited(by: deadline)
        if timedOut { state.kill() }
        // shortcut: a grandchild that left the process group can hold a pipe open; stop waiting after 5 s.
        _ = group.wait(timeout: .now() + 5)
        guard exited(by: .now() + 5) else { throw ClientError.message("The harness could not be stopped.") }
        return try state.lock.withLock {
            if state.cancelled { throw CancellationError() }
            if timedOut { throw ClientError.message("The harness did not answer within \(Int(timeout / 60)) minutes and was stopped.") }
            if state.overflow { throw ClientError.message("The harness answer exceeds the 1 MiB limit and was stopped.") }
            guard process.terminationStatus == 0, process.terminationReason == .exit else {
                let detail = String(decoding: state.errors, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
                throw ClientError.message("The harness failed (status \(process.terminationStatus))." + (detail.isEmpty ? "" : "\n" + detail))
            }
            return state.output
        }
    }
}

@MainActor
final class AssistStore: ObservableObject {
    enum Phase { case idle, preparing, running, applying }

    @Published var isPresented = false
    @Published private(set) var phase = Phase.idle
    @Published private(set) var prepared: AssistPrepared?
    @Published private(set) var includeNames = false
    @Published private(set) var result: AssistResult?
    @Published private(set) var error: String?
    /// The start of an answer that failed validation, shown as plain text.
    @Published private(set) var rawOutput: String?
    /// What each suggestion's Apply did, by index.
    @Published private(set) var outcomes: [Int: String] = [:]
    /// The learning revision Apply sends: the report's, advanced only by this sheet's own changes.
    private var revision = 0
    private var task: Task<Void, Never>?
    private let command: @Sendable (QueueClient.Command) async throws -> Data
    private let harness: @Sendable (AssistRun) async throws -> Data

    init(command: @escaping @Sendable (QueueClient.Command) async throws -> Data,
         harness: @escaping @Sendable (AssistRun) async throws -> Data) {
        self.command = command
        self.harness = harness
    }

    var runnerName: String { prepared.flatMap { p in p.runners.first { $0.id == p.runner }?.name } ?? "the harness" }

    func open() {
        isPresented = true
        prepare(runner: prepared?.runner)
    }

    /// Stops a running harness; its process group is killed.
    func stop() { task?.cancel() }

    func close() {
        task?.cancel()
        isPresented = false
    }

    func setIncludeNames(_ value: Bool) {
        includeNames = value
        prepare(runner: prepared?.runner)
    }

    func prepare(runner: String?) {
        task?.cancel()
        phase = .preparing
        error = nil
        let names = includeNames
        task = Task {
            do {
                let data = try await command(.assistPrepare(runner: runner, names: names))
                guard !Task.isCancelled else { return }
                let value = try JSONDecoder().decode(AssistPrepared.self, from: data)
                prepared = value
                clearResult()
                phase = .idle
            } catch is CancellationError {
            } catch {
                prepared = nil
                self.error = error.localizedDescription
                phase = .idle
            }
        }
    }

    /// Runs the harness with exactly the shown text and command. Nothing is sent before this.
    func send() {
        guard phase == .idle, let prepared else { return }
        clearResult()
        phase = .running
        task = Task {
            defer { phase = .idle }
            let output: Data
            do { output = try await harness(AssistRun(command: prepared.command, prompt: Data(prepared.prompt.utf8))) }
            catch is CancellationError { return }
            catch { self.error = error.localizedDescription; return }
            do {
                let directory = try AssistHarness.privateDirectory()
                defer { try? FileManager.default.removeItem(at: directory) }
                let answer = directory.appendingPathComponent("answer.txt")
                try output.write(to: answer, options: .withoutOverwriting)
                let parsed = try await command(.assistParse(answer.path))
                result = try JSONDecoder().decode(AssistResult.self, from: parsed)
                revision = prepared.revision
            } catch is CancellationError {
            } catch {
                self.error = "The answer is not valid suggestions, so nothing can be applied. \(error.localizedDescription)"
                rawOutput = String(decoding: output.prefix(2_048), as: UTF8.self)
            }
        }
    }

    func apply(_ index: Int) {
        guard phase == .idle, let prepared, let suggestion = result?.suggestions[safe: index], !applied(index) else { return }
        phase = .applying
        task = Task {
            defer { phase = .idle }
            do {
                for change in try AssistApply.commands(suggestion, prepared: prepared, revision: revision) {
                    let response = try await command(change)
                    // Each learning change adds one revision. Any other step means learning changed
                    // elsewhere, so later suggestions keep the old revision and are refused as stale.
                    if change.arguments.first == "profiles", let next = try? JSONDecoder().decode(AssistRevision.self, from: response),
                       next.revision == revision + 1 {
                        revision = next.revision
                    }
                }
                outcomes[index] = Self.appliedOutcome
            } catch {
                outcomes[index] = error.localizedDescription
            }
        }
    }

    func applied(_ index: Int) -> Bool { outcomes[index] == Self.appliedOutcome }
    static let appliedOutcome = "Applied."

    private func clearResult() {
        result = nil
        rawOutput = nil
        outcomes = [:]
        error = nil
    }
}

private extension Array {
    subscript(safe index: Int) -> Element? { indices.contains(index) ? self[index] : nil }
}

/// Opens Ask agent. Only the System section hosts it.
struct AssistButton: View {
    @EnvironmentObject private var store: AssistStore

    var body: some View {
        Button { store.open() } label: { Label("Ask agent", systemImage: "sparkles") }
            .help("Send a redacted report to your agent harness and review its suggestions")
            .sheet(isPresented: $store.isPresented) { AssistSheet(store: store) }
    }
}

struct AssistSheet: View {
    @ObservedObject var store: AssistStore
    @State private var confirming: Int?

    private func confirmOrApply(_ index: Int, _ suggestion: AssistSuggestion) {
        guard let prepared = store.prepared, AssistApply.confirmation(suggestion, prepared: prepared) != nil else { return store.apply(index) }
        confirming = index
    }

    private var confirmation: (title: String, message: String, action: String)? {
        guard let confirming, let prepared = store.prepared, let suggestion = store.result?.suggestions[safe: confirming] else { return nil }
        return AssistApply.confirmation(suggestion, prepared: prepared)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: Theme.space3) {
            Text("Ask agent").font(.title3.weight(.semibold)).accessibilityAddTraits(.isHeader)
            Text("Your harness reads this report and suggests changes. Nothing changes until you apply a suggestion.")
                .font(.callout).foregroundStyle(Theme.secondary)
            ScrollView {
                VStack(alignment: .leading, spacing: Theme.space3) {
                    // Answers first, so they are in view when they arrive.
                    if let error = store.error { Text(verbatim: error).font(.callout).foregroundStyle(Theme.red).textSelection(.enabled) }
                    if let raw = store.rawOutput { block(raw, height: 120) }
                    if let result = store.result { results(result) }
                    if let prepared = store.prepared { consent(prepared) }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
            HStack {
                if store.phase == .preparing || store.phase == .running {
                    ProgressView().controlSize(.small)
                    Text(store.phase == .running ? "Waiting for \(store.runnerName)…" : "Building the report…").font(.callout).foregroundStyle(Theme.secondary)
                }
                Spacer()
                if store.phase == .running { Button("Stop") { store.stop() } }
                Button("Close") { store.close() }.keyboardShortcut(.cancelAction)
                // Once answers show, Return must not ask again.
                let canSend = store.phase == .idle && store.prepared != nil
                if store.result == nil {
                    // The main action until answers arrive: prominent, or legible while it cannot run yet.
                    Button("Send") { store.send() }.keyboardShortcut(.defaultAction).primaryAction(enabled: canSend)
                } else {
                    Button("Send") { store.send() }.disabled(!canSend)
                }
            }
        }
        .padding(Theme.space5)
        .frame(width: 680, height: 640)
        .alert(confirmation?.title ?? "Confirm change", isPresented: Binding(get: { confirming != nil }, set: { if !$0 { confirming = nil } })) {
            if let confirmation, let index = confirming {
                Button(confirmation.action) { store.apply(index) }
            }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text(verbatim: confirmation?.message ?? "")
        }
    }

    @ViewBuilder private func consent(_ prepared: AssistPrepared) -> some View {
        if prepared.runners.count > 1 {
            Picker("Harness", selection: Binding(get: { prepared.runner }, set: { store.prepare(runner: $0) })) {
                ForEach(prepared.runners, id: \.id) { Text(verbatim: $0.name).tag($0.id) }
            }
            .disabled(store.phase != .idle)
        }
        Text("Command").font(.headline)
        Text(verbatim: AssistHarness.display(prepared.command))
            .font(.caption.monospaced()).textSelection(.enabled).frame(maxWidth: .infinity, alignment: .leading)
            .padding(Theme.space2).background(RoundedRectangle(cornerRadius: Theme.radiusS).fill(.quaternary.opacity(0.6)))
        if !prepared.preset {
            Label("This is a custom command. It runs with your account's permissions and could change files.", systemImage: "exclamationmark.triangle")
                .font(.callout).foregroundStyle(Theme.orange)
        }
        Toggle("Include names", isOn: Binding(get: { store.includeNames }, set: { store.setIncludeNames($0) }))
            .disabled(store.phase != .idle)
        Text(store.includeNames ? "Project names, group labels and workload titles are sent as they are."
             : "Projects, groups and workloads are sent as project-1, group-3 and workload-7. Arguments, paths and environment are never sent.")
            .font(.caption).foregroundStyle(Theme.secondary)
        Text("Exact text to send (\(ByteCountFormatter.string(fromByteCount: Int64(prepared.prompt.utf8.count), countStyle: .file)))").font(.headline)
        block(prepared.prompt, height: 200)
    }

    @ViewBuilder private func results(_ result: AssistResult) -> some View {
        Text("Suggestions").font(.headline)
        if !result.summary.isEmpty { Text(verbatim: result.summary).font(.callout).textSelection(.enabled) }
        if result.suggestions.isEmpty { Text("No suggestions.").font(.callout).foregroundStyle(Theme.secondary) }
        ForEach(Array(result.suggestions.enumerated()), id: \.offset) { index, suggestion in
            let effect = suggestion.kind == "note" || store.prepared == nil ? nil
                : Result { try AssistApply.effect(suggestion, prepared: store.prepared!) }
            VStack(alignment: .leading, spacing: Theme.space1) {
                HStack(alignment: .firstTextBaseline) {
                    TagChip(text: suggestion.kind)
                    // The change itself, from the report's names; the harness's title only says why.
                    switch effect {
                    case .success(let text): Text(verbatim: text).font(.callout.weight(.medium))
                    case .failure(let error): Text(verbatim: error.localizedDescription).font(.callout.weight(.medium)).foregroundStyle(Theme.red)
                    case nil: Text(verbatim: suggestion.title).font(.callout.weight(.medium))
                    }
                    Spacer()
                    if case .success(let text) = effect {
                        Button { confirmOrApply(index, suggestion) } label: { Label("Apply", systemImage: "checkmark.circle") }
                            .disabled(store.phase != .idle || store.applied(index))
                            .help(text)
                            .accessibilityLabel("Apply suggestion \(index + 1): \(text)")
                    }
                }
                if effect != nil { Text(verbatim: suggestion.title).font(.caption.weight(.medium)) }
                Text(verbatim: suggestion.rationale).font(.caption).foregroundStyle(Theme.secondary).textSelection(.enabled)
                Text(verbatim: "Source: \(store.runnerName)").font(.caption2).foregroundStyle(Theme.secondary)
                if let outcome = store.outcomes[index] {
                    Text(verbatim: outcome).font(.caption).foregroundStyle(store.applied(index) ? Theme.green : Theme.red)
                }
            }
            .padding(Theme.space2)
            .background(RoundedRectangle(cornerRadius: Theme.radiusS).fill(.quaternary.opacity(0.5)))
        }
    }

    private func block(_ text: String, height: CGFloat) -> some View {
        ScrollView {
            Text(verbatim: text).font(.caption.monospaced()).textSelection(.enabled).frame(maxWidth: .infinity, alignment: .leading)
        }
        .frame(height: height)
        .padding(Theme.space2)
        .background(RoundedRectangle(cornerRadius: Theme.radiusS).fill(.quaternary.opacity(0.6)))
    }
}
