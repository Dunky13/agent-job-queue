@testable import AgentQueueCore
import Foundation
import Sparkle

/// Records controller calls and answers the commands the update flow still sends the controller.
actor DrainFixture {
    var calls: [[String]] = []

    func reset() { calls = [] }
    func load(_ arguments: [String]) throws -> Data {
        calls.append(arguments)
        switch arguments {
        case ["update-gate", "cancel"], ["update-gate", "release"]:
            return Data()
        case ["version", "--json"]:
            return try JSONEncoder().encode(InstalledQueueVersion(version: "1.0.0", build: 100, bundleBuild: "100",
                commit: nil, tracked: true, displayVersion: "1.0.0 (build 100)"))
        default:
            throw ClientError.message("Unexpected update command")
        }
    }
}

@main
struct UpdateTests {
    @MainActor static func main() async throws {
        /// A wait that fails the test instead of hanging it.
        func until(_ name: String, _ predicate: () async -> Bool) async throws {
            let end = ContinuousClock.now + .seconds(20)
            while !(await predicate()) {
                if ContinuousClock.now > end { throw ClientError.message("Timed out waiting for \(name)") }
                try await Task.sleep(for: .milliseconds(2))
            }
        }
        let bundleURL = FileManager.default.temporaryDirectory.appendingPathComponent("queue-version-\(UUID().uuidString).bundle")
        try FileManager.default.createDirectory(at: bundleURL.appendingPathComponent("Contents"), withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: bundleURL) }
        let info = ["CFBundleShortVersionString": "2.0.0", "CFBundleVersion": "205", "CFBundleIdentifier": "io.went.queue.test"]
        let infoData = try PropertyListEncoder().encode(info)
        try infoData.write(to: bundleURL.appendingPathComponent("Contents/Info.plist"))
        guard let bundle = Bundle(url: bundleURL) else { throw ClientError.message("Could not create version bundle fixture") }
        try check(RunningQueueVersion.current(bundle: bundle) == RunningQueueVersion(version: "2.0.0", bundleBuild: "205"),
            "Running version reads the app bundle rather than installed controller state")
        try check(RunningQueueVersion.current(bundle: bundle).publishedBuild == nil,
            "A numeric bundle build alone is not proof of published release ordering")
        let publishedBundleURL = FileManager.default.temporaryDirectory.appendingPathComponent("queue-published-\(UUID().uuidString).bundle")
        try FileManager.default.createDirectory(at: publishedBundleURL.appendingPathComponent("Contents/Resources"), withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: publishedBundleURL) }
        try infoData.write(to: publishedBundleURL.appendingPathComponent("Contents/Info.plist"))
        let metadata = """
        {"schemaVersion":1,"repository":"Dunky13/agent-job-queue","version":"2.0.0","commit":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","build":205}
        """
        try Data(metadata.utf8).write(to: publishedBundleURL.appendingPathComponent("Contents/Resources/build-info.json"))
        guard let publishedBundle = Bundle(url: publishedBundleURL) else { throw ClientError.message("Could not create published bundle fixture") }
        let publishedRunning = RunningQueueVersion.current(bundle: publishedBundle)
        try check(publishedRunning.publishedBuild == 205 && publishedRunning.metadataError == nil,
            "Matching release metadata establishes the running app's published build")
        try Data(metadata.replacingOccurrences(of: "\"build\":205", with: "\"build\":206").utf8)
            .write(to: publishedBundleURL.appendingPathComponent("Contents/Resources/build-info.json"))
        try check(RunningQueueVersion.current(bundle: publishedBundle).metadataError != nil,
            "Mismatched running metadata is reported instead of silently treated as legacy")

        // The store decides once, from the build, whether an updater exists.
        let tracked = RunningQueueVersion(version: "1.0.0", bundleBuild: "100", publishedBuild: 100)
        let untracked = RunningQueueVersion(version: "1.0.0", bundleBuild: "0")
        let broken = RunningQueueVersion(version: "1.0.0", bundleBuild: "100", metadataError: "Running metadata is invalid")
        try check(QueueUpdatePolicy.unavailableReason(running: tracked, testHooks: false) == nil,
            "A tracked, non-test build may update")
        try check(QueueUpdatePolicy.unavailableReason(running: untracked, testHooks: false) != nil,
            "An untracked build never updates")
        try check(QueueUpdatePolicy.unavailableReason(running: broken, testHooks: false) == "Running metadata is invalid",
            "Unverifiable build metadata never updates and says why")
        try check(QueueUpdatePolicy.unavailableReason(running: tracked, testHooks: true) != nil,
            "A test-hook build never updates")
        try check(QueueUpdatePolicy.isTestHookBuild, "The test library carries the test-hook flag that disables updates")
        let scratch = FileManager.default.temporaryDirectory.appendingPathComponent("queue-update-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: scratch, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: scratch) }
        let environment = QueueBootstrapEnvironment(app: scratch.appendingPathComponent("Agent Queue.app"),
            resources: scratch.appendingPathComponent("Resources"), home: scratch)
        let drainFixture = DrainFixture()
        let command: @Sendable (QueueClient.Command) async throws -> Data = { try await drainFixture.load($0.arguments) }
        for (name, running, hooks) in [("untracked", untracked, false), ("test-hook", tracked, true)] {
            let store = QueueUpdateStore(running: running, testHooks: hooks,
                environment: { environment }, command: command)
            store.start()
            store.checkForUpdates()
            try check(!store.updaterCreated && !store.canCheckForUpdates && store.unavailableReason != nil,
                "The \(name) build creates no updater and cannot check")
        }
        let released = QueueUpdateStore(running: tracked, testHooks: false, environment: { environment }, command: command)
        try check(released.updaterCreated && released.unavailableReason == nil, "A tracked build creates the updater")

        // Setup's incomplete-installation marker refuses checks and installs.
        let root = scratch.appendingPathComponent(".local/share/agent-heavy")
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
        try check(!environment.installIncomplete, "A complete installation has no incomplete marker")
        try Data("{}".utf8).write(to: root.appendingPathComponent("install-in-progress.json"))
        try check(environment.installIncomplete, "Setup's install-in-progress marker is detected")
        var refused = false
        do { try QueueUpdatePolicy.requireCompleteInstallation(incomplete: environment.installIncomplete) } catch { refused = true }
        try check(refused, "Updates are refused while the incomplete-installation marker exists")
        try QueueUpdatePolicy.requireCompleteInstallation(incomplete: false)
        let sparkleHost = SPUStandardUpdaterController(startingUpdater: false, updaterDelegate: nil, userDriverDelegate: nil)
        let (idleLines, idle) = AsyncStream<QueueUpdateGateLine>.makeStream()
        let gate = QueueUpdateGateClient(run: { _ in QueueUpdateGateRun(lines: idleLines, ended: {}) }, command: command)
        let delegate = QueueUpdaterDelegate(gate: gate, installationIncomplete: { environment.installIncomplete })
        var delegateRefused = false
        do { try delegate.updater(sparkleHost.updater, mayPerform: .updates) } catch { delegateRefused = true }
        try check(delegateRefused, "The updater delegate refuses a check while the marker exists")
        try FileManager.default.removeItem(at: root.appendingPathComponent("install-in-progress.json"))
        try delegate.updater(sparkleHost.updater, mayPerform: .updates)
        try check(!environment.installIncomplete, "The updater delegate allows a check once setup completes")

        // A menu-bar app announces a scheduled update found in the background instead of a window behind other apps.
        let announcer = QueueUpdateAnnouncer()
        nonisolated(unsafe) var announced: [String?] = []
        announcer.changed = { announced.append($0) }
        try check(announcer.supportsGentleScheduledUpdateReminders
            && !announcer.standardUserDriverShouldHandleShowingScheduledUpdate(.empty(), andInImmediateFocus: false)
            && announcer.standardUserDriverShouldHandleShowingScheduledUpdate(.empty(), andInImmediateFocus: true),
            "Sparkle shows a scheduled update's window only while Agent Queue is in front")
        announcer.standardUserDriverDidReceiveUserAttention(forUpdate: .empty())
        announcer.standardUserDriverWillFinishUpdateSession()
        try check(announced == [nil, nil], "Attention or the end of the session clears the announcement")
        let announcing = QueueUpdateStore(running: tracked, environment: { environment }, command: command)
        announcing.announce("2.0.0")
        try check(announcing.availableUpdate == "2.0.0", "An announced update is offered in the menu and panel")
        announcing.announce(nil)
        try check(announcing.availableUpdate == nil, "A cleared announcement removes the offer")

        // The gate's rules (drain, prepare, retry, keep closed, release) are Go's and tested there. The client holds the
        // session: it starts the gate when Sparkle postpones the relaunch, shows its wait and installs once it is ready.
        final class Journal: @unchecked Sendable {
            private let lock = NSLock()
            private var entries: [String] = []
            func add(_ entry: String) { lock.lock(); entries.append(entry); lock.unlock() }
            var all: [String] { lock.lock(); defer { lock.unlock() }; return entries }
            func count(_ entry: String) -> Int { all.filter { $0 == entry }.count }
        }
        final class WaitLog: @unchecked Sendable {
            private let lock = NSLock()
            private var values: [QueueUpdateWait?] = []
            func add(_ value: QueueUpdateWait?) { lock.lock(); values.append(value); lock.unlock() }
            var all: [QueueUpdateWait?] { lock.lock(); defer { lock.unlock() }; return values }
        }
        /// A gate the test drives: each run is a stream whose lines the test says, which it can finish, and whose end
        /// (the process being gone) it releases by hand, noting it in the journal.
        final class Runs: @unchecked Sendable {
            private let lock = NSLock()
            private let journal: Journal
            private var continuations: [AsyncStream<QueueUpdateGateLine>.Continuation] = []
            private var ends: [AsyncStream<Void>.Continuation] = []
            private var terminated = 0
            private var killed = 0
            private(set) var sessions: [String] = []
            /// A run that ignores the request to end: only its kill ends it.
            var stubborn = false
            init(_ journal: Journal) { self.journal = journal }
            var started: Int { lock.withLock { continuations.count } }
            var cancelled: Int { lock.withLock { terminated } }
            var kills: Int { lock.withLock { killed } }
            var runner: QueueUpdateGateClient.Runner {
                { session in
                    let (lines, continuation) = AsyncStream<QueueUpdateGateLine>.makeStream()
                    let (ending, end) = AsyncStream<Void>.makeStream()
                    self.lock.withLock { self.continuations.append(continuation); self.ends.append(end); self.sessions.append(session) }
                    continuation.onTermination = { _ in self.lock.withLock { self.terminated += 1 } }
                    return QueueUpdateGateRun(lines: lines, ended: { for await _ in ending {} }, kill: {
                        self.lock.withLock { self.killed += 1 }
                        self.journal.add("killed")
                        end.finish()
                    })
                }
            }
            func say(_ phase: String, run: Int? = nil) {
                let continuation = lock.withLock { run.map { continuations[$0] } ?? continuations.last }
                continuation?.yield(QueueUpdateGateLine(phase: phase))
            }
            func finish(run: Int? = nil) {
                let continuation = lock.withLock { run.map { continuations[$0] } ?? continuations.last }
                continuation?.finish()
            }
            /// The process of a run is gone.
            func end(run: Int? = nil) {
                journal.add("ended")
                lock.withLock { run.map { ends[$0] } ?? ends.last }?.finish()
            }
        }
        func makeGate(grace: Duration = .seconds(5)) -> (gate: QueueUpdateGateClient, runs: Runs, journal: Journal, waits: WaitLog) {
            let journal = Journal(), waits = WaitLog()
            let runs = Runs(journal)
            let journaled: @Sendable (QueueClient.Command) async throws -> Data = { journal.add($0.arguments.joined(separator: " ")); return Data() }
            let gate = QueueUpdateGateClient(run: runs.runner, command: journaled, retryAfter: .zero, endGrace: grace, sleep: { _ in })
            gate.changed = { waits.add($0) }
            return (gate, runs, journal, waits)
        }
        func cancelLine(_ runs: Runs) -> String { "update-gate cancel --session \(runs.sessions.last ?? "")" }
        nonisolated(unsafe) var installs = 0

        var run = makeGate()
        installs = 0
        run.gate.postpone { installs += 100 }
        run.gate.postpone { installs += 1 }
        try await until("the newest session's gate") { run.runs.started == 2 }
        try await until("the earlier session's gate to end") { run.runs.cancelled == 1 }
        try check(run.runs.cancelled == 1, "A newer postponed relaunch ends the earlier session's gate")
        run.runs.say("draining")
        run.runs.say("ready")
        await run.gate.task?.value
        try check(installs == 1 && run.gate.wait == nil && run.waits.all.isEmpty,
            "The newest postponed relaunch installs once, when the gate is ready, and the earlier block never runs")
        run.runs.say("ready")
        run.gate.sessionEnded(failed: false)
        try check(installs == 1 && run.journal.count(cancelLine(run.runs)) == 0,
            "A second ready line cannot install twice, and the app quitting for the install does not cancel the restart")

        // A refused prepare shows the wait until the gate is ready.
        run = makeGate()
        installs = 0
        run.gate.postpone { installs += 1 }
        try await until("the gate") { run.runs.started == 1 }
        run.runs.say("draining")
        run.runs.say("waiting")
        try await until("the wait") { run.gate.wait == .refused }
        try check(installs == 0 && QueueUpdateWait.refused.menuTitle == "Update ready: waiting for starting jobs before it restarts",
            "A refused prepare shows its wait and installs nothing")
        run.runs.say("waiting")
        run.runs.say("ready")
        await run.gate.task?.value
        try check(installs == 1 && run.gate.wait == nil && run.waits.all == [.refused, nil], "The wait clears when the gate is ready")

        // A session that ends while the gate holds the block cancels the restart, but only once the run is gone: a
        // run still alive could drain again behind the cancel's release. Go releases the flow's drain.
        run = makeGate()
        installs = 0
        run.gate.postpone { installs += 1 }
        try await until("the gate") { run.runs.started == 1 }
        run.runs.say("waiting")
        try await until("the wait") { run.gate.wait == .refused }
        run.gate.sessionEnded(failed: true)
        try await until("the gate to be stopped") { run.runs.cancelled == 1 }
        run.runs.end()
        try await until("the cancel") { run.journal.count(cancelLine(run.runs)) == 1 }
        try check(run.journal.all == ["ended", cancelLine(run.runs)] && run.runs.kills == 0 && run.gate.wait == nil && run.gate.task == nil && installs == 0,
            "A failed session stops the gate, cancels only after the run is gone, clears the wait and installs nothing")

        // A failed install after the block ran takes the same way back.
        run = makeGate()
        installs = 0
        run.gate.postpone { installs += 1 }
        try await until("the gate") { run.runs.started == 1 }
        run.runs.say("ready")
        try await until("the install") { installs == 1 }
        run.runs.end()
        run.gate.sessionEnded(failed: true)
        try await until("the cancel") { run.journal.count(cancelLine(run.runs)) == 1 }
        try check(installs == 1, "A session that fails after the install block ran cancels the restart too")

        // A run that does not end when asked is killed after a bounded wait, and the cancel is sent either way, for
        // the session it belongs to, so a wedged gate can never leave the drain in place.
        run = makeGate(grace: .milliseconds(50))
        installs = 0
        run.gate.postpone { installs += 1 }
        try await until("the gate") { run.runs.started == 1 }
        let firstSession = run.runs.sessions[0]
        run.gate.sessionEnded(failed: true)
        try await until("the kill") { run.runs.kills == 1 }
        try await until("the cancel") { run.journal.count("update-gate cancel --session \(firstSession)") == 1 }
        try check(run.journal.all == ["killed", "update-gate cancel --session \(firstSession)"] && !firstSession.isEmpty,
            "A run that will not end is killed after the grace, and the cancel then names the session the run was started for")
        // Overlapping sessions: each run, and each cancel, carries its own session.
        run = makeGate(grace: .milliseconds(50))
        run.gate.postpone {}
        try await until("the first gate") { run.runs.started == 1 }
        run.gate.sessionEnded(failed: true)
        run.gate.postpone {}
        try await until("the second gate") { run.runs.started == 2 }
        try check(run.runs.sessions[0] != run.runs.sessions[1], "Overlapping sessions get different session names")
        try await until("the first cancel") { run.journal.count("update-gate cancel --session \(run.runs.sessions[0])") == 1 }
        try check(run.journal.count("update-gate cancel --session \(run.runs.sessions[1])") == 0, "The cancel of an earlier session names the earlier session")

        // A run that ends without being ready is shown and started again; it never leaves Sparkle's block held.
        run = makeGate()
        installs = 0
        run.gate.postpone { installs += 1 }
        try await until("the gate") { run.runs.started == 1 }
        run.runs.say("cancelled")
        run.runs.finish()
        try await until("the second run") { run.runs.started == 2 }
        try check(run.waits.all.first == .failed && installs == 0
                  && QueueUpdateWait.failed.menuTitle == "Update ready: could not check the queue before it restarts. Trying again",
            "A gate that stopped without being ready is shown and run again, and installs nothing")
        run.runs.say("ready", run: 1)
        await run.gate.task?.value
        try check(installs == 1 && run.gate.wait == nil, "The restarted gate installs once it is ready")

        // Installing on quit never restarts the app mid-session and never starts the gate.
        await drainFixture.reset()
        nonisolated(unsafe) var quitBlockRan = false
        let quitHandled = delegate.updater(sparkleHost.updater, willInstallUpdateOnQuit: .empty(), immediateInstallationBlock: { quitBlockRan = true })
        let quitCalls = await drainFixture.calls
        try check(!quitHandled && !quitBlockRan && quitCalls.isEmpty,
            "The install-on-quit path returns false, never runs the immediate block and never touches the queue")
        idle.finish()

        // The progress lines are the ones Go prints.
        let decoded = try ["{\"phase\":\"draining\"}", "{\"phase\":\"waiting\",\"message\":\"Update ready: waiting for starting jobs before it restarts\"}",
                           "{\"phase\":\"ready\",\"adoptable\":true}", "{\"phase\":\"ready\",\"message\":\"No queue daemon is running.\",\"adoptable\":false}"]
            .map { try JSONDecoder().decode(QueueUpdateGateLine.self, from: Data($0.utf8)) }
        try check(decoded.map(\.phase) == ["draining", "waiting", "ready", "ready"] && decoded[2].adoptable == true && decoded[3].adoptable == false,
            "The gate's progress lines decode")

        // The real gate process: a stand-in `agent-heavy update-gate run --json` whose lines reach the client in order,
        // and which is ended with its session.
        let gateApp = scratch.appendingPathComponent("Gate.app/Contents/MacOS", isDirectory: true)
        try FileManager.default.createDirectory(at: gateApp, withIntermediateDirectories: true)
        let stand = gateApp.appendingPathComponent("agent-heavy")
        try """
        #!/bin/sh
        [ "$1 $2 $3" = "update-gate run --json" ] || exit 64
        trap 'echo terminated > "$(dirname "$0")/gate.end"; exit 143' TERM
        if ( : <&3 ) 2>/dev/null; then echo open > "$(dirname "$0")/lifeline"; fi
        echo "$*" > "$(dirname "$0")/args"
        echo '{"phase":"draining"}'
        echo '{"phase":"waiting","message":"Update ready: waiting for starting jobs before it restarts"}'
        echo $$ > "$(dirname "$0")/gate.pid"
        if [ -e "$(dirname "$0")/finish" ]; then echo '{"phase":"ready","adoptable":true}'; exit 0; fi
        while :; do /bin/sleep 0.05; done
        """.write(to: stand, atomically: true, encoding: .utf8)
        chmod(stand.path, 0o755)
        let runner = QueueUpdateGateClient.process(app: scratch.appendingPathComponent("Gate.app"), environment: ["HOME": scratch.path, "FOO": "bar"])
        var seen: [String] = []
        let waitingRun = Task {
            for await line in runner("sess-1").lines {
                seen.append(line.phase)
                if seen.count == 2 { return }
            }
        }
        await waitingRun.value
        try check(seen == ["draining", "waiting"] && (try? String(contentsOf: gateApp.appendingPathComponent("lifeline"), encoding: .utf8)) == "open\n",
            "The real gate's lines arrive in order, and it runs on a lifeline of the app's")
        try await until("the first gate to be terminated") { FileManager.default.fileExists(atPath: gateApp.appendingPathComponent("gate.end").path) }
        try FileManager.default.removeItem(at: gateApp.appendingPathComponent("gate.end"))
        let terminatedRun = Task { for await _ in runner("sess-2").lines { break } }
        await terminatedRun.value
        try await until("the abandoned gate to be terminated") { FileManager.default.fileExists(atPath: gateApp.appendingPathComponent("gate.end").path) }
        try check((try? String(contentsOf: gateApp.appendingPathComponent("args"), encoding: .utf8)) == "update-gate run --json --session sess-2\n",
            "Ending the session ends the gate process, which was started for its session")
        try "".write(to: gateApp.appendingPathComponent("finish"), atomically: true, encoding: .utf8)
        var finished: [String] = []
        let finishedRun = runner("sess-3")
        for await line in finishedRun.lines { finished.append(line.phase) }
        await finishedRun.ended()
        try check(finished == ["draining", "waiting", "ready"], "A gate that finishes ends its stream after ready")

        try Data(metadata.replacingOccurrences(of: "\"build\":205", with: "\"extra\":1,\"build\":205").utf8)
            .write(to: publishedBundleURL.appendingPathComponent("Contents/Resources/build-info.json"))
        try check(RunningQueueVersion.current(bundle: publishedBundle).metadataError != nil,
            "Running build metadata with an unknown key is rejected")
        try Data(metadata.replacingOccurrences(of: "\"build\":205", with: "\"build\":205,\"build\":205").utf8)
            .write(to: publishedBundleURL.appendingPathComponent("Contents/Resources/build-info.json"))
        try check(RunningQueueVersion.current(bundle: publishedBundle).metadataError != nil,
            "Running build metadata with a duplicate key is rejected")

        // The window model reads the installed version locally and never starts an update by itself.
        await drainFixture.reset()
        let model = QueueUpdateStore(running: tracked, testHooks: true, environment: { environment }, command: command)
        try check(await drainFixture.calls.isEmpty && model.installed == nil, "Opening the update model performs no controller I/O")
        await model.refreshInstalled()
        try check(await drainFixture.calls == [["version", "--json"]] && model.installed?.build == 100,
            "Refreshing reads only the installed version")
        // A fixture launch builds its update store from the fixture: test hooks rule out Sparkle, and reads end there.
        let recorder = QueueFixture(arguments: [])
        let fixtureUpdates = recorder.coordinator().updateStore
        await fixtureUpdates.refreshInstalled()
        try check(!fixtureUpdates.updaterCreated && fixtureUpdates.unavailableReason != nil
            && recorder.reads == [.version] && recorder.changes.isEmpty && fixtureUpdates.installed != nil,
            "A fixture update store creates no updater and reads only from the fixture")
        let fixtureHome = recorder.home
        try check(!fixtureUpdates.hasPendingDrain && recorder.reads == [.version] && recorder.changes.isEmpty
            && fixtureHome != FileManager.default.homeDirectoryForCurrentUser
            && !FileManager.default.fileExists(atPath: fixtureHome.path),
            "A fixture update store finds no drain marker, outside the user's home")
        // The store looks for the gate's marker at the one place Go writes it, and releases through the gate.
        let storeHome = scratch.appendingPathComponent("store", isDirectory: true)
        let storeEnvironment = QueueBootstrapEnvironment(app: storeHome.appendingPathComponent("Agent Queue.app"),
            resources: storeHome.appendingPathComponent("Resources"), home: storeHome)
        let releasing = QueueUpdateStore(running: tracked, testHooks: true, environment: { storeEnvironment }, command: command)
        try check(!releasing.hasPendingDrain, "Without a marker no drain is pending")
        try FileManager.default.createDirectory(at: storeEnvironment.updateDrainMarker.deletingLastPathComponent(), withIntermediateDirectories: true)
        try Data("{}".utf8).write(to: storeEnvironment.updateDrainMarker)
        try check(releasing.hasPendingDrain && storeEnvironment.updateDrainMarker.lastPathComponent == "update-drain.json",
            "The gate's marker means a drain is pending")
        await drainFixture.reset()
        await releasing.releaseDrainAfterRelaunch()
        try check(await drainFixture.calls == [["update-gate", "release"]], "The relaunched app releases through the gate and never judges the marker itself")
        for service in QueueServiceManagement.Service.allCases {
            try check(QueueClient.Command.serviceStatus(service).timeout == 5,
                "Exact native status for \(service.rawValue) has a five-second read budget")
        }
        try check([["--service-management", "register", "queue"], ["--service-management", "status", "queue", "extra"],
                   ["--service-management", "status", "unknown"]].allSatisfy {
                let command = QueueClient.Command.setup($0)
                return command.timeout == 330 && command.cancellation == .retain
            }, "Native mutation and malformed arguments cannot inherit discardable read budgets")
        try check(QueueClient.Command.status.timeout == 8 && QueueClient.Command.updateGateCancel(session: "s-1").arguments == ["update-gate", "cancel", "--session", "s-1"] &&
            QueueClient.Command.updateGateRelease.arguments == ["update-gate", "release"] &&
            QueueClient.Command.jobAction("cancel", id: 1).timeout == 25 &&
            QueueClient.Command.remoteStatus.timeout == 8 &&
            QueueClient.Command.remoteConfigure(Data()).timeout == 125 &&
            QueueClient.Command.version.timeout == 25,
            "The update gate commands leave normal queue and remote deadlines unchanged")
    }
}
