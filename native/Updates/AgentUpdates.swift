import AppKit
import Combine
import Foundation
// Sparkle's delegate protocols are not annotated for Sendable, and it calls them on the main thread, where this code runs.
@preconcurrency import Sparkle
import SwiftUI
@preconcurrency import UserNotifications

struct InstalledQueueVersion: Codable, Equatable, Sendable {
    let version: String?
    let build: Int?
    let bundleBuild: String?
    let commit: String?
    let tracked: Bool
    let displayVersion: String
}

struct RunningQueueVersion: Equatable, Sendable {
    let version: String?
    let bundleBuild: String?
    var publishedBuild: Int? = nil
    var metadataError: String? = nil
    var build: Int? { bundleBuild.flatMap(Int.init).flatMap { $0 > 0 ? $0 : nil } }
    var displayVersion: String {
        let label = version.flatMap { $0.isEmpty ? nil : $0 } ?? "Unknown version"
        guard let bundleBuild, !bundleBuild.isEmpty else { return "\(label) · untracked build" }
        return "\(label) · build \(bundleBuild)\(publishedBuild == nil ? " (untracked)" : "")"
    }
    static func current(bundle: Bundle = .main) -> RunningQueueVersion {
        var result = RunningQueueVersion(version: bundle.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String,
            bundleBuild: bundle.object(forInfoDictionaryKey: "CFBundleVersion") as? String)
        guard let metadataURL = bundle.url(forResource: "build-info", withExtension: "json") else { return result }
        do {
            let input = try FileHandle(forReadingFrom: metadataURL)
            defer { try? input.close() }
            let data = try input.read(upToCount: 16_385) ?? Data()
            guard data.count <= 16_384 else { throw ClientError.message("Running app build metadata is too large.") }
            let metadata = try StrictJSON.decode(RunningBuildMetadata.self, from: data, allowedKeys: RunningBuildMetadata.keys)
            guard metadata.schemaVersion == 1, metadata.repository == "Dunky13/agent-job-queue",
                  metadata.version == result.version,
                  String(metadata.build ?? 0) == result.bundleBuild,
                  metadata.commit == nil || metadata.commit?.range(of: "^[0-9a-f]{40}$", options: .regularExpression) != nil,
                  metadata.build == nil || ((1...999_999_999).contains(metadata.build ?? 0) && metadata.commit != nil) else {
                throw ClientError.message("Running app build metadata does not match its bundle.")
            }
            result.publishedBuild = metadata.build
        } catch { result.metadataError = "Could not verify the running app's build history. \(error.localizedDescription)" }
        return result
    }
}

private struct RunningBuildMetadata: Decodable {
    static let keys: Set<String> = ["schemaVersion", "repository", "version", "commit", "build"]
    let schemaVersion: Int
    let repository: String
    let version: String
    let commit: String?
    let build: Int?
}

/// Decides when Sparkle may act, apart from Sparkle itself.
enum QueueUpdatePolicy {
    static let releasesPage = URL(string: "https://github.com/Dunky13/agent-job-queue/releases")!

    /// nil means this running app may check for and install updates. Only published
    /// builds update: a local, pull-request or test-hook build never does.
    static func unavailableReason(running: RunningQueueVersion, testHooks: Bool) -> String? {
        if testHooks { return "This is a test build, which never checks for updates." }
        if let error = running.metadataError { return error }
        if running.publishedBuild == nil { return "This is an untracked build. Only published builds check for updates." }
        return nil
    }

    /// An incomplete installation must finish setup before any update starts.
    static func requireCompleteInstallation(incomplete: Bool) throws {
        if incomplete {
            throw NSError(domain: "io.went.agent-queue.updates", code: 1, userInfo: [NSLocalizedDescriptionKey:
                "Agent Queue is finishing an incomplete installation. Updates resume once setup completes."])
        }
    }

    static var isTestHookBuild: Bool {
        #if AGENT_QUEUE_TEST_HOOKS
        true
        #else
        false
        #endif
    }
}

/// Decodes JSON that may hold only the listed top-level keys, each once. Codable and
/// JSONSerialization both drop a repeated key silently, so the keys are read from the text.
enum StrictJSON {
    static func decode<T: Decodable>(_ type: T.Type, from data: Data, allowedKeys: Set<String>) throws -> T {
        guard let keys = topLevelKeys(data), Set(keys).count == keys.count, Set(keys).isSubset(of: allowedKeys) else {
            throw ClientError.message("JSON has unknown or duplicate keys.")
        }
        return try JSONDecoder().decode(type, from: data)
    }

    private static func topLevelKeys(_ data: Data) -> [String]? {
        let bytes = [UInt8](data)
        var keys: [String] = [], depth = 0, index = 0
        while index < bytes.count {
            switch bytes[index] {
            case UInt8(ascii: "{"), UInt8(ascii: "["): depth += 1
            case UInt8(ascii: "}"), UInt8(ascii: "]"): depth -= 1
            case UInt8(ascii: "\""):
                var end = index + 1
                while end < bytes.count, bytes[end] != UInt8(ascii: "\"") { end += bytes[end] == UInt8(ascii: "\\") ? 2 : 1 }
                guard end < bytes.count else { return nil }
                var after = end + 1
                while after < bytes.count, [0x20, 0x09, 0x0a, 0x0d].contains(bytes[after]) { after += 1 }
                if depth == 1, after < bytes.count, bytes[after] == UInt8(ascii: ":") {
                    guard let key = try? JSONDecoder().decode(String.self, from: Data(bytes[index...end])) else { return nil }
                    keys.append(key)
                }
                index = end
            default: break
            }
            index += 1
        }
        return depth == 0 ? keys : nil
    }
}

@MainActor
final class QueueUpdaterDelegate: NSObject, SPUUpdaterDelegate {
    private let gate: QueueUpdateGateClient
    private let installationIncomplete: @MainActor () -> Bool

    init(gate: QueueUpdateGateClient, installationIncomplete: @escaping @MainActor () -> Bool) {
        self.gate = gate
        self.installationIncomplete = installationIncomplete
    }

    func updater(_ updater: SPUUpdater, mayPerform updateCheck: SPUUpdateCheck) throws {
        try QueueUpdatePolicy.requireCompleteInstallation(incomplete: installationIncomplete())
    }

    /// Holds Sparkle's relaunch while the gate waits for an empty queue. The block is the gate's to call, at most once.
    func updater(_ updater: SPUUpdater, shouldPostponeRelaunchForUpdate item: SUAppcastItem,
                 untilInvokingBlock installHandler: @escaping () -> Void) -> Bool {
        gate.postpone(installHandler)
        return true
    }

    /// Sparkle runs one session at a time, so a cycle that ends while the gate holds a block ended that session.
    func updater(_ updater: SPUUpdater, didFinishUpdateCycleFor updateCheck: SPUUpdateCheck, error: (any Error)?) {
        gate.sessionEnded(failed: error != nil)
    }

    /// Declining leaves Sparkle to install on a real quit. The block would restart the app mid-session, so it is never called.
    func updater(_ updater: SPUUpdater, willInstallUpdateOnQuit item: SUAppcastItem,
                 immediateInstallationBlock immediateInstallHandler: @escaping () -> Void) -> Bool {
        false
    }
}

/// What the menu shows while the gate has not yet been able to prepare the daemon.
enum QueueUpdateWait: Equatable, Sendable {
    case refused
    /// The gate stopped without saying it was ready, so it is started again.
    case failed

    var menuTitle: String {
        switch self {
        case .refused: "Update ready: waiting for starting jobs before it restarts"
        case .failed: "Update ready: could not check the queue before it restarts. Trying again"
        }
    }
}

/// One run of `update-gate run --json`: its progress lines, and `ended`, which returns once the process is gone.
struct QueueUpdateGateRun: Sendable {
    let lines: AsyncStream<QueueUpdateGateLine>
    let ended: @Sendable () async -> Void
    /// SIGKILL for a run that does not end when asked to.
    var kill: @Sendable () -> Void = {}
}

/// One line of the update gate's progress channel, `agent-heavy update-gate run --json` (ADR 0014, decision 7).
struct QueueUpdateGateLine: Decodable, Equatable, Sendable {
    /// draining, waiting, ready or cancelled.
    let phase: String
    var message: String?
    var adoptable: Bool?
}

/// Restarts the app for an update without waiting for the queue: Go's gate drains intake, asks the daemon to prepare
/// a restart (running jobs are re-adopted by the new daemon), retries a refusal every minute and keeps a lapsed drain
/// closed, and this releases Sparkle's relaunch when it reports ready. Every rule is the gate's; this holds only the
/// session: the install block runs at most once, and only after the gate reported ready.
@MainActor
final class QueueUpdateGateClient {
    /// One run of `update-gate run --json`: its progress lines, ending when the process does. Cancelling the
    /// consuming task ends the process, which leaves the drain for `cancel` to release.
    /// The session names the update flow it belongs to, so a cancel for an earlier one never touches a newer one's drain.
    typealias Runner = @Sendable (_ session: String) -> QueueUpdateGateRun

    private let run: Runner
    private let retryAfter: Duration
    private let sleep: @Sendable (Duration) async throws -> Void
    private let endGrace: Duration
    private var current: QueueUpdateGateRun?
    private var session = ""
    private let command: @Sendable (QueueClient.Command) async throws -> Data
    private var install: (() -> Void)?
    private var installed = false
    private var generation = 0
    private(set) var task: Task<Void, Never>?
    /// Set while a refused prepare waits for its retry; the menu shows it.
    private(set) var wait: QueueUpdateWait? { didSet { if wait != oldValue { changed(wait) } } }
    var changed: @MainActor (QueueUpdateWait?) -> Void = { _ in }

    init(run: @escaping Runner, command: @escaping @Sendable (QueueClient.Command) async throws -> Data,
         retryAfter: Duration = .seconds(60), endGrace: Duration = .seconds(5), sleep: @escaping @Sendable (Duration) async throws -> Void = { try await Task.sleep(for: $0) }) {
        self.run = run
        self.command = command
        self.retryAfter = retryAfter
        self.endGrace = endGrace
        self.sleep = sleep
    }

    /// Sparkle asks once per session and runs one session at a time, so a new block means any earlier session is
    /// gone and its block is dead: the newest block replaces it and the gate starts over.
    func postpone(_ install: @escaping () -> Void) {
        stop()
        self.install = install
        session = UUID().uuidString
        start()
    }

    /// The held session ended without a relaunch: drop its dead block, resume the daemon's dispatch and release a drain
    /// this flow began. A session that ends cleanly after the install is the app quitting to relaunch, and the relaunched
    /// app releases the drain.
    func sessionEnded(failed: Bool) {
        guard install != nil || (installed && failed) else { return }
        // The cancel waits for the run to be gone: a run still alive could drain again behind the cancel's release. The
        // wait is bounded: the run is asked to end (stop), then killed, and the cancel is sent either way.
        let run = current
        let session = session
        stop()
        let command = command, grace = endGrace
        Task {
            if let run, !(await Self.ends(run.ended, within: grace)) {
                run.kill()
                _ = await Self.ends(run.ended, within: grace)
            }
            do { _ = try await command(.updateGateCancel(session: session)) } catch {
                NSLog("Agent Queue could not cancel the update restart; dispatch resumes on its own after ten minutes: %@", error.localizedDescription)
            }
        }
    }

    /// True when `ended` returned within `limit`.
    private static func ends(_ ended: @escaping @Sendable () async -> Void, within limit: Duration) async -> Bool {
        await withTaskGroup(of: Bool.self) { group in
            group.addTask { await ended(); return true }
            group.addTask { try? await Task.sleep(for: limit); return false }
            let first = await group.next() ?? false
            group.cancelAll()
            return first
        }
    }

    private func stop() {
        task?.cancel()
        task = nil
        install = nil
        installed = false
        wait = nil
    }

    private func start() {
        generation += 1
        let mine = generation
        // The first run starts now, not when the task is first scheduled, so a newer session always finds it started.
        var first: QueueUpdateGateRun? = run(session)
        current = first
        task = Task { [weak self] in
            // A run that ends without being ready is shown and started again, never left holding Sparkle's block.
            while let self, !Task.isCancelled {
                let attempt = first ?? run(session)
                first = nil
                current = attempt
                for await line in attempt.lines {
                    guard !Task.isCancelled else { return }
                    switch line.phase {
                    case "waiting": wait = .refused
                    case "ready":
                        wait = nil
                        _ = finish()
                        return
                    default: break
                    }
                }
                guard !Task.isCancelled else { return }
                wait = .failed
                try? await sleep(retryAfter)
            }
            // A cancelled run that ends late must not clear a newer session's task.
            if let self, generation == mine { task = nil }
        }
    }

    private func finish() -> Bool {
        guard !installed, let install else { return false }
        installed = true
        self.install = nil
        install()
        return true
    }

    /// The real gate: `update-gate run --json` of the bundled `agent-heavy`, a child of the app on its own lifeline.
    nonisolated static func process(app: URL, environment: [String: String]) -> Runner {
        { session in
            let (lines, continuation) = AsyncStream<QueueUpdateGateLine>.makeStream()
            let (exits, exited) = AsyncStream<Void>.makeStream()
            var run = QueueUpdateGateRun(lines: lines, ended: { for await _ in exits {} })
            guard let lifeline = QueueHelper.Lifeline.make(), let descriptor = lifeline.readEnd, let output = QueueHelper.pipePair() else {
                continuation.finish()
                exited.finish()
                return run
            }
            let scrubbed = QueueHelper.childEnvironment(from: environment)
                .merging([QueueHelper.lifelineVariable: String(QueueHelper.lifelineDescriptor)]) { _, new in new }
            var launch = QueueHelper.Launch(executable: app.appendingPathComponent("Contents/MacOS/agent-heavy"),
                                            arguments: ["update-gate", "run", "--json", "--session", session], environment: scrubbed, log: nil, lifeline: descriptor)
            launch.output = output.write
            let child: QueueHelper.Child
            do {
                // The stream ends at end of file, not at exit: the last lines are still in the pipe when the process is gone.
                child = try QueueHelper.spawn(launch) { _ in
                    lifeline.release()
                    exited.finish()
                }
            } catch {
                close(output.read)
                close(output.write)
                lifeline.release()
                continuation.finish()
                exited.finish()
                return run
            }
            close(output.write)
            run.kill = { child.signal(SIGKILL) }
            let handle = FileHandle(fileDescriptor: output.read, closeOnDealloc: true)
            let buffer = LineBuffer()
            handle.readabilityHandler = { handle in
                let data = handle.availableData
                if data.isEmpty {
                    handle.readabilityHandler = nil
                    continuation.finish()
                    return
                }
                for line in buffer.lines(adding: data) {
                    if let decoded = try? JSONDecoder().decode(QueueUpdateGateLine.self, from: line) { continuation.yield(decoded) }
                }
            }
            continuation.onTermination = { _ in
                // A session that ended, or a cancelled one: the gate stops retrying and leaves its drain for `cancel`.
                handle.readabilityHandler = nil // also keeps the handle, and so the pipe, open until here
                child.signal(SIGTERM)
                lifeline.release()
            }
            return run
        }
    }

    /// Splits a byte stream into lines; one reader owns it, so a lock is all it needs.
    private final class LineBuffer: @unchecked Sendable {
        private let lock = NSLock()
        private var pending = Data()

        func lines(adding data: Data) -> [Data] {
            lock.lock()
            defer { lock.unlock() }
            pending.append(data)
            var result: [Data] = []
            while let end = pending.firstIndex(of: UInt8(ascii: "\n")) {
                let line = pending[pending.startIndex..<end]
                if !line.isEmpty { result.append(Data(line)) }
                pending.removeSubrange(pending.startIndex...end)
            }
            if pending.count > 65_536 { pending.removeAll() }
            return result
        }
    }
}

/// Agent Queue is a menu-bar app, so Sparkle would open a scheduled update's window where it can sit unseen behind
/// other apps. Sparkle shows its window itself only in immediate focus (the app launched recently or the Mac was idle);
/// otherwise this reports the waiting version, and nil once the user has seen it or the update session ends.
@MainActor
final class QueueUpdateAnnouncer: NSObject, @preconcurrency SPUStandardUserDriverDelegate {
    var changed: @MainActor (String?) -> Void = { _ in }

    var supportsGentleScheduledUpdateReminders: Bool { true }

    func standardUserDriverShouldHandleShowingScheduledUpdate(_ update: SUAppcastItem, andInImmediateFocus immediateFocus: Bool) -> Bool {
        immediateFocus
    }

    func standardUserDriverWillHandleShowingUpdate(_ handleShowingUpdate: Bool, forUpdate update: SUAppcastItem, state: SPUUserUpdateState) {
        if !handleShowingUpdate { changed(update.displayVersionString) }
    }

    func standardUserDriverDidReceiveUserAttention(forUpdate update: SUAppcastItem) { changed(nil) }

    func standardUserDriverWillFinishUpdateSession() { changed(nil) }
}

/// Posts the one update notification. Clicking it opens Sparkle's update window.
@MainActor
final class QueueUpdateNotifier: NSObject, @preconcurrency UNUserNotificationCenterDelegate {
    nonisolated static let identifier = "agent-queue-update"
    private let open: @MainActor () -> Void
    private var posted = false

    init(open: @escaping @MainActor () -> Void) { self.open = open }

    /// Called at launch of a build that updates, so a click on a notification left from an earlier run still opens
    /// Sparkle, and a notification for an update that may be gone is removed.
    func adopt() {
        let center = UNUserNotificationCenter.current()
        center.delegate = self
        center.removeDeliveredNotifications(withIdentifiers: [Self.identifier])
    }

    func post(version: String) {
        UNUserNotificationCenter.current().delegate = self
        posted = true
        Task {
            let granted = (try? await UNUserNotificationCenter.current().requestAuthorization(options: [.alert])) ?? false
            if granted { deliver(version: version) }
        }
    }

    // The permission prompt can still be open when the update is withdrawn; post only if it is still wanted.
    private func deliver(version: String) {
        guard posted else { return }
        let center = UNUserNotificationCenter.current()
        let content = UNMutableNotificationContent()
        content.title = "Agent Queue \(version) is available"
        content.body = "Click to install it, or choose Install Update in the menu bar."
        center.add(UNNotificationRequest(identifier: Self.identifier, content: content, trigger: nil))
    }

    func withdraw() {
        guard posted else { return }
        posted = false
        let center = UNUserNotificationCenter.current()
        center.removePendingNotificationRequests(withIdentifiers: [Self.identifier])
        center.removeDeliveredNotifications(withIdentifiers: [Self.identifier])
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse) async {
        guard response.notification.request.identifier == Self.identifier else { return }
        open()
    }
}

@MainActor
final class QueueUpdateStore: ObservableObject {
    @Published private(set) var installed: InstalledQueueVersion?
    @Published private(set) var isReadingVersion = false
    @Published private(set) var error: String?
    @Published private(set) var canCheckForUpdates = false
    /// A version a scheduled check found while Agent Queue was not in front, until the user turns to it.
    @Published private(set) var availableUpdate: String?
    let running: RunningQueueVersion
    /// Why this build never updates, or nil when it does.
    let unavailableReason: String?
    private let command: @Sendable (QueueClient.Command) async throws -> Data
    /// Set while the gate waits to retry a refused prepare.
    @Published private(set) var waitingToInstall: QueueUpdateWait?
    private let marker: URL
    private let gate: QueueUpdateGateClient?
    private let controller: SPUStandardUpdaterController?
    private let updaterDelegate: QueueUpdaterDelegate?
    private let announcer: QueueUpdateAnnouncer?
    private lazy var notifier = QueueUpdateNotifier { [weak self] in self?.checkForUpdates() }

    init(running: RunningQueueVersion,
         testHooks: Bool = QueueUpdatePolicy.isTestHookBuild,
         environment: @escaping @Sendable () -> QueueBootstrapEnvironment,
         command: @escaping @Sendable (QueueClient.Command) async throws -> Data) {
        self.running = running
        self.command = command
        marker = environment().updateDrainMarker
        unavailableReason = QueueUpdatePolicy.unavailableReason(running: running, testHooks: testHooks)
        if unavailableReason == nil {
            let current = environment()
            let gate = QueueUpdateGateClient(run: QueueUpdateGateClient.process(app: current.app, environment: ProcessInfo.processInfo.environment),
                                             command: command)
            self.gate = gate
            let delegate = QueueUpdaterDelegate(gate: gate, installationIncomplete: { environment().installIncomplete })
            let announcer = QueueUpdateAnnouncer()
            let controller = SPUStandardUpdaterController(startingUpdater: false, updaterDelegate: delegate, userDriverDelegate: announcer)
            updaterDelegate = delegate
            self.announcer = announcer
            self.controller = controller
        } else {
            gate = nil
            updaterDelegate = nil
            announcer = nil
            controller = nil
        }
        announcer?.changed = { [weak self] version in self?.announce(version) }
        gate?.changed = { [weak self] wait in
            self?.waitingToInstall = wait
            // Sparkle's Ready to Install window cannot be closed and its button is spent; the menu shows the wait instead.
            if wait != nil { self?.controller?.userDriver.dismissUpdateInstallation() }
        }
        controller?.updater.publisher(for: \.canCheckForUpdates).receive(on: DispatchQueue.main).assign(to: &$canCheckForUpdates)
    }

    /// Sparkle asks for consent to check automatically on its first scheduled run, then checks on its own.
    var updaterCreated: Bool { controller != nil }

    func start() {
        guard let controller else { return }
        notifier.adopt()
        controller.startUpdater()
    }

    /// Also resumes an update announced in the background: Sparkle shows it in front.
    func checkForUpdates() {
        guard let controller else { return }
        NSApp.activate()
        controller.checkForUpdates(nil)
    }

    /// The Install Update item opens Sparkle's dialog; its relaunch always goes through the gate.
    func installUpdate() { checkForUpdates() }

    func announce(_ version: String?) {
        availableUpdate = version
        // Only a build that updates announces anything; others never touch the notification centre.
        guard controller != nil else { return }
        if let version { notifier.post(version: version) } else { notifier.withdraw() }
    }

    /// Called once the relaunched queue is up. The gate releases only a drain the update flow started, and removes a
    /// marker that can no longer be released.
    func releaseDrainAfterRelaunch() async {
        do { _ = try await command(.updateGateRelease) } catch {
            NSLog("Agent Queue could not release its update drain; it expires on its own: %@", error.localizedDescription)
        }
    }

    /// A marker the update flow left. Launches without helpers and a queue that never comes up leave it in place on
    /// purpose: the next launch releases it, or it lapses with the drain.
    var hasPendingDrain: Bool {
        var value = stat()
        return lstat(marker.path, &value) == 0
    }

    // This runs locally when the window opens. It never contacts the network.
    func refreshInstalled() async {
        guard !isReadingVersion else { return }
        isReadingVersion = true
        defer { isReadingVersion = false }
        do {
            installed = try JSONDecoder().decode(InstalledQueueVersion.self, from: try await command(.version))
            error = nil
        } catch { self.error = "Could not read the installed controller version. \(error.localizedDescription)" }
    }
}

/// Shown in the queue panel while an update found in the background waits for the user.
struct QueueUpdateButton: View {
    @ObservedObject var store: QueueUpdateStore
    let install: @MainActor () -> Void

    var body: some View {
        if let version = store.availableUpdate {
            Button("Install Update \(version)…", systemImage: "arrow.down.circle", action: install)
                .buttonStyle(.borderless).foregroundStyle(Color.accentColor)
                .accessibilityIdentifier("agent-queue-install-update")
        }
    }
}

struct QueueUpdatesSettings: View {
    @ObservedObject var store: QueueUpdateStore
    let desktop: QueueDesktop

    var body: some View {
        PageScroll {
            Card(title: "About") {
                // One version when the app and its controller agree, both when an update left them apart.
                // The two display strings are formatted differently, so compare the values.
                ForEach(Self.versionRows(running: store.running, installed: store.installed), id: \.0) { versionRow($0.0, value: $0.1) }
                if let installed = store.installed, !installed.tracked {
                    Text("This installation has no published build number.")
                        .font(.caption).foregroundStyle(Theme.secondary)
                }
            }
            Card(title: "Updates") {
                if let reason = store.unavailableReason {
                    Label(reason, systemImage: "info.circle").font(.callout)
                    Link("Open the releases page", destination: QueueUpdatePolicy.releasesPage).foregroundStyle(Theme.link)
                        .environment(\.openURL, OpenURLAction { desktop(.open($0)); return .handled })
                } else {
                    Text("Agent Queue checks for updates automatically once you allow it. An update is verified, installed in place and the app relaunches. Running jobs keep running through the restart: the queue closes to new jobs for a few seconds and the restarted queue picks them up again.")
                        .font(.caption).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
                }
                Button("Check for Updates…") { store.checkForUpdates() }
                    .primaryAction(enabled: store.canCheckForUpdates)
            }
            if let error = store.error { NoticeLine(text: error) }
        }
    }

    nonisolated static func versionRows(running: RunningQueueVersion, installed: InstalledQueueVersion?) -> [(String, String)] {
        guard let installed, installed.version != running.version || installed.build != running.build else {
            return [("Version", running.displayVersion)]
        }
        return [("Running app", running.displayVersion), ("Installed controller", installed.displayVersion)]
    }

    private func versionRow(_ title: String, value: String) -> some View {
        LabeledContent(title) { Text(value).textSelection(.enabled) }
    }
}
