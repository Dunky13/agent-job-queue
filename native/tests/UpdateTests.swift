@testable import AgentQueueCore
import Foundation
import Sparkle

/// Records controller calls and answers the status, drain and undrain commands.
actor DrainFixture {
    var calls: [[String]] = []
    var drainUntil: String?
    var paused = false
    var failDrain = false
    var failUndrain = false
    var status: String?
    /// Answers to `idle --json`: "idle", "busy" or "fail". The last one repeats.
    var idleScript = ["idle"]

    func reset() { calls = []; drainUntil = nil; paused = false; failDrain = false; failUndrain = false; status = nil; idleScript = ["idle"] }
    func setIdle(_ script: [String]) { idleScript = script }
    /// The drain lapsed or was removed behind the flow's back.
    func clearDrain() { drainUntil = nil }
    var liveDrain: String? { drainUntil }
    func setStatus(_ value: String) { status = value }
    func setOperatorDrain(_ until: String = "2099-01-01T00:00:00Z") { drainUntil = until }
    func setPaused() { paused = true }
    func setFailures(drain: Bool = false, undrain: Bool = false) { failDrain = drain; failUndrain = undrain }
    func load(_ arguments: [String]) throws -> Data {
        calls.append(arguments)
        switch arguments {
        case ["status", "--json"]:
            let until = drainUntil.map { "\"\($0)\"" } ?? "null"
            return Data("{\"queue\":{\"drainUntil\":\(until),\"status\":\"\(status ?? (paused ? "paused" : "running"))\"}}".utf8)
        case ["drain", "--for", "4h"]:
            if failDrain { throw ClientError.message("Queue daemon is not running") }
            drainUntil = ISO8601DateFormatter().string(from: Date().addingTimeInterval(4 * 3600))
            return Data()
        case ["undrain"]:
            if failUndrain { throw ClientError.message("Queue daemon is not running") }
            drainUntil = nil
            paused = false
            return Data()
        case ["undrain", "--keep-paused"]:
            if failUndrain { throw ClientError.message("Queue daemon is not running") }
            drainUntil = nil
            return Data()
        case ["idle", "--json"]:
            let answer = idleScript.count > 1 ? idleScript.removeFirst() : idleScript[0]
            if answer == "fail" { throw ClientError.message("Queue daemon is not running") }
            return Data("{\"idle\":\(answer == "idle"),\"unfinished\":\(answer == "idle" ? 0 : 2),\"cleanupPending\":0}".utf8)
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
        func check(_ value: Bool, _ name: String) throws {
            FileHandle.standardOutput.write(Data("\(value ? "PASS" : "FAIL") \(name)\n".utf8))
            if !value { throw ClientError.message(name) }
        }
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
        let drain = QueueUpdateDrain(marker: environment.updateDrainMarker, command: command)
        let delegate = QueueUpdaterDelegate(gate: QueueUpdateGate(drain: drain, command: command, decide: { _ in .later }),
            installationIncomplete: { environment.installIncomplete })
        var delegateRefused = false
        do { try delegate.updater(sparkleHost.updater, mayPerform: .updates) } catch { delegateRefused = true }
        try check(delegateRefused, "The updater delegate refuses a check while the marker exists")
        try FileManager.default.removeItem(at: root.appendingPathComponent("install-in-progress.json"))
        try delegate.updater(sparkleHost.updater, mayPerform: .updates)
        try check(true, "The updater delegate allows a check once setup completes")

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

        // An idle queue installs at once, after the drain; the delegate still returns true synchronously.
        try? FileManager.default.removeItem(at: environment.updateDrainMarker)
        await drainFixture.reset()
        nonisolated(unsafe) var installed = false
        let postponed = delegate.updater(sparkleHost.updater, shouldPostponeRelaunchForUpdate: .empty(), untilInvokingBlock: { installed = true })
        try check(postponed, "The relaunch path holds Sparkle's install block")
        // The delegate's own gate answers Later to a busy queue, so only the idle path can install here.
        try await until("the delegate's install") { installed }
        try check(await drainFixture.calls == [["idle", "--json"], ["status", "--json"], ["drain", "--for", "4h"], ["status", "--json"], ["idle", "--json"]]
            && drain.hasMarker,
            "An idle queue is drained, rechecked and then installed, and the flow records its drain")

        // The gate: install only when the queue is idle.
        func fresh() async { try? FileManager.default.removeItem(at: environment.updateDrainMarker); await drainFixture.reset() }
        final class Journal: @unchecked Sendable {
            private let lock = NSLock()
            private var entries: [String] = []
            func add(_ entry: String) { lock.lock(); entries.append(entry); lock.unlock() }
            var all: [String] { lock.lock(); defer { lock.unlock() }; return entries }
            func count(_ entry: String) -> Int { all.filter { $0 == entry }.count }
        }
        func journaled(_ journal: Journal) -> @Sendable (QueueClient.Command) async throws -> Data {
            { command in
                journal.add(command.arguments.first == "status" ? "status" : command.arguments.joined(separator: " "))
                return try await drainFixture.load(command.arguments)
            }
        }
        struct Run {
            let gate: QueueUpdateGate
            let drain: QueueUpdateDrain
            let journal: Journal
            let waits: WaitLog
        }
        final class WaitLog: @unchecked Sendable {
            private let lock = NSLock()
            private var values: [QueueUpdateWait?] = []
            func add(_ value: QueueUpdateWait?) { lock.lock(); values.append(value); lock.unlock() }
            var all: [QueueUpdateWait?] { lock.lock(); defer { lock.unlock() }; return values }
        }
        nonisolated(unsafe) var decisions: [QueueIdleReport?] = []
        func makeGate(_ script: [String], choice: QueueUpdateChoice) async -> Run {
            await fresh()
            await drainFixture.setIdle(script)
            decisions = []
            let journal = Journal(), waits = WaitLog()
            let commandWithJournal = journaled(journal)
            let drain = QueueUpdateDrain(marker: environment.updateDrainMarker, command: commandWithJournal)
            let gate = QueueUpdateGate(drain: drain, command: commandWithJournal,
                sleep: { _ in journal.add("sleep"); try await Task.sleep(for: .milliseconds(1)) },
                decide: { decisions.append($0); return choice })
            gate.changed = { waits.add($0) }
            return Run(gate: gate, drain: drain, journal: journal, waits: waits)
        }
        func untilSleeps(_ run: Run, _ count: Int) async throws {
            try await until("\(count) polls") { run.journal.count("sleep") >= count }
        }
        func finished(_ run: Run) async throws { try await until("the gate to settle") { run.gate.task == nil } }
        nonisolated(unsafe) var installs = 0
        let idleCheck = "idle --json", drainCall = "drain --for 4h"
        func postponeGate(_ run: Run) {
            let journal = run.journal
            run.gate.postpone { journal.add("install"); installs += 1 }
        }

        var run = await makeGate(["idle"], choice: .later)
        installs = 0
        run.gate.postpone { installs += 100 }
        postponeGate(run)
        try await finished(run)
        try check(run.journal.all == [idleCheck, "status", drainCall, "status", idleCheck, "install"] && installs == 1 && decisions.isEmpty
            && run.gate.wait == nil,
            "The newest postponed relaunch replaces an earlier one, and an idle queue installs it once after the drain and a second idle check")

        run = await makeGate(["busy"], choice: .later)
        installs = 0
        postponeGate(run)
        try await finished(run)
        try check(installs == 0 && run.journal.all == [idleCheck] && decisions.count == 1 && decisions[0]?.unfinished == 2
            && run.gate.wait == .deferred && run.gate.isDeferred,
            "Later never installs or drains, and keeps the block held in a deferred state")
        // A new Sparkle session after Later starts the gate over with its own block.
        postponeGate(run)
        try await finished(run)
        try check(installs == 0 && decisions.count == 2 && run.gate.wait == .deferred,
            "A new session while deferred replaces the dead block and asks again")
        run.gate.reconsider()
        try await finished(run)
        try check(installs == 0 && decisions.count == 3 && run.gate.wait == .deferred && run.journal.count(drainCall) == 0,
            "Install Update after Later asks again while the queue is busy")
        await drainFixture.setIdle(["idle"])
        run.gate.reconsider()
        try await finished(run)
        try check(installs == 1 && run.journal.all.suffix(6) == [idleCheck, "status", drainCall, "status", idleCheck, "install"],
            "Install Update after Later installs through the gate once the queue is idle")

        run = await makeGate(["busy", "busy", "idle", "idle"], choice: .updateWhenIdle)
        installs = 0
        postponeGate(run)
        try await finished(run)
        try check(run.journal.all == [idleCheck, "sleep", idleCheck, "sleep", idleCheck, "status", drainCall, "status", idleCheck, "install"]
            && installs == 1 && run.waits.all == [.undrained, nil],
            "Update When Idle does not drain while busy, and drains before it installs once the queue is idle")

        run = await makeGate(["busy", "busy", "idle", "idle"], choice: .drainAndUpdate)
        installs = 0
        postponeGate(run)
        try await finished(run)
        try check(run.journal.all == [idleCheck, "status", drainCall, "status", "sleep", "status", idleCheck, "sleep", "status", idleCheck, "status", idleCheck, "install"]
            && installs == 1 && run.waits.all == [.drained, nil],
            "Drain and Update drains up front, keeps the drain while waiting and installs once")

        run = await makeGate(["idle", "busy", "busy", "idle", "idle"], choice: .later)
        installs = 0
        postponeGate(run)
        try await finished(run)
        try check(run.journal.count(drainCall) == 1 && run.journal.count("install") == 1 && installs == 1
            && run.journal.all.firstIndex(of: "install") == run.journal.all.count - 1 && run.waits.all == [.drained, nil] && decisions.isEmpty,
            "A queue that is busy again after the drain keeps waiting, drained, and installs only when idle")

        run = await makeGate(["busy", "fail", "fail", "idle", "idle"], choice: .updateWhenIdle)
        installs = 0
        postponeGate(run)
        try await finished(run)
        try check(installs == 1 && run.journal.count("sleep") == 3 && run.journal.count(drainCall) == 1,
            "A failed idle check counts as not idle and polling continues")

        run = await makeGate(["busy"], choice: .updateWhenIdle)
        installs = 0
        run.gate.postpone { installs += 100 }
        try await untilSleeps(run, 1)
        postponeGate(run)
        try await until("the new session to ask") { decisions.count == 2 }
        let restarted = run.journal.count("sleep")
        try await untilSleeps(run, restarted + 2)
        try check(installs == 0 && run.gate.wait == .undrained && run.journal.count(drainCall) == 0,
            "A new session while waiting restarts the wait, and a busy queue never installs")
        await run.gate.installNow()
        await run.gate.installNow()
        try await finished(run)
        let installNowJournal = run.journal.all
        try check(installs == 1 && installNowJournal.suffix(2) == ["status", "install"] && installNowJournal.contains(drainCall)
            && run.gate.wait == nil,
            "Install Now drains and installs once without asking whether the queue is idle")
        try await Task.sleep(for: .milliseconds(50))
        try check(run.journal.count("install") == 1 && installs == 1, "The install block never runs twice")

        // Install Now during an in-flight begin waits for it: one drain, and a marker that matches it.
        final class Hold: @unchecked Sendable {
            private let lock = NSLock()
            private var statuses = 0, held = true
            func arrive() -> Bool { lock.lock(); defer { lock.unlock() }; statuses += 1; return statuses == 2 }
            var isHeld: Bool { lock.lock(); defer { lock.unlock() }; return held }
            var reached: Bool { lock.lock(); defer { lock.unlock() }; return statuses >= 2 }
            func release() { lock.lock(); held = false; lock.unlock() }
        }
        await fresh()
        let hold = Hold(), raceJournal = Journal()
        let racing: @Sendable (QueueClient.Command) async throws -> Data = { command in
            raceJournal.add(command.arguments.first == "status" ? "status" : command.arguments.joined(separator: " "))
            if command.arguments.first == "status", hold.arrive() { while hold.isHeld { try await Task.sleep(for: .milliseconds(2)) } }
            return try await drainFixture.load(command.arguments)
        }
        let racingDrain = QueueUpdateDrain(marker: environment.updateDrainMarker, command: racing)
        let racingGate = QueueUpdateGate(drain: racingDrain, command: racing, sleep: { _ in try await Task.sleep(for: .milliseconds(1)) },
            decide: { _ in .later })
        installs = 0
        racingGate.postpone { raceJournal.add("install"); installs += 1 }
        try await until("the drain to be in flight") { raceJournal.count(drainCall) == 1 && hold.reached }
        let pressed = Task { await racingGate.installNow() }
        try await Task.sleep(for: .milliseconds(30))
        try check(installs == 0, "Install Now waits for the begin that is already in flight")
        hold.release()
        await pressed.value
        let raceLive = await drainFixture.liveDrain
        try check(installs == 1 && raceJournal.count(drainCall) == 1 && raceLive != nil && racingDrain.record?.drainUntil == raceLive,
            "Install Now during an in-flight begin leaves exactly one drain and a marker that matches it")
        try await until("the cancelled gate task to end") { racingGate.task == nil }

        // Drain and Update closes a lapsed drain again while it waits.
        run = await makeGate(["busy"], choice: .drainAndUpdate)
        installs = 0
        postponeGate(run)
        try await untilSleeps(run, 1)
        try? FileManager.default.removeItem(at: environment.updateDrainMarker)
        await drainFixture.clearDrain()
        try await until("the lapsed drain to close again") { run.journal.count(drainCall) == 2 }
        let reclosed = await drainFixture.liveDrain
        try check(installs == 0 && reclosed != nil && run.drain.record?.drainUntil == reclosed,
            "A lapsed drain is closed again while waiting, with a matching marker")
        await drainFixture.setIdle(["idle"])
        try await finished(run)
        try check(installs == 1, "The drained wait installs once the queue is idle")

        // A drain lifted before its expiry was undrained on purpose: it stays open while the wait goes on.
        run = await makeGate(["busy"], choice: .drainAndUpdate)
        installs = 0
        postponeGate(run)
        try await untilSleeps(run, 1)
        await drainFixture.clearDrain()
        try await until("the wait to go on undrained") { run.gate.wait == .undrained }
        try await untilSleeps(run, run.journal.count("sleep") + 2)
        let lifted = await drainFixture.liveDrain
        try check(installs == 0 && run.journal.count(drainCall) == 1 && lifted == nil && !run.drain.hasMarker,
            "An undrain while waiting is honoured: no new drain and no marker")
        await drainFixture.setIdle(["idle"])
        try await finished(run)
        try check(installs == 1 && run.journal.count(drainCall) == 2, "The undrained wait still drains just before it installs")

        // A Sparkle session that ends while held drops its dead block and releases the flow's drain.
        run = await makeGate(["busy"], choice: .drainAndUpdate)
        installs = 0
        postponeGate(run)
        try await untilSleeps(run, 1)
        try check(run.drain.hasMarker, "Drain and Update records its drain")
        run.gate.sessionEnded(failed: true)
        try await until("the drain release") { run.journal.all.contains { $0.hasPrefix("undrain") } }
        let endedDrain = await drainFixture.liveDrain
        try check(run.gate.wait == nil && run.gate.task == nil && endedDrain == nil && !run.drain.hasMarker,
            "An ended session stops waiting and releases its drain")
        await run.gate.installNow()
        try check(installs == 0, "A dead block is never called")

        // An operator's drain is kept and never marked.
        run = await makeGate(["busy"], choice: .drainAndUpdate)
        installs = 0
        await drainFixture.setOperatorDrain()
        postponeGate(run)
        try await untilSleeps(run, 2)
        try check(run.journal.count(drainCall) == 0 && !run.drain.hasMarker && installs == 0,
            "An operator's drain is kept while waiting and no marker is written")
        await drainFixture.setIdle(["idle"])
        try await finished(run)
        try check(installs == 1 && run.journal.count(drainCall) == 0 && !run.drain.hasMarker, "An operator's drain is still never marked at install")

        // A failed drain under Drain and Update keeps waiting and never installs a busy queue.
        run = await makeGate(["busy"], choice: .drainAndUpdate)
        installs = 0
        await drainFixture.setFailures(drain: true)
        postponeGate(run)
        try await untilSleeps(run, 2)
        try check(installs == 0 && run.journal.count(drainCall) >= 2 && run.gate.wait == .drained,
            "A failed drain keeps waiting, retries and does not install while busy")
        await drainFixture.setFailures(drain: false)
        await drainFixture.setIdle(["idle"])
        try await finished(run)
        try check(installs == 1, "The wait installs once the drain works and the queue is idle")

        // Installing on quit never restarts the app mid-session and never drains.
        await drainFixture.reset()
        nonisolated(unsafe) var quitBlockRan = false
        let quitHandled = delegate.updater(sparkleHost.updater, willInstallUpdateOnQuit: .empty(), immediateInstallationBlock: { quitBlockRan = true })
        try await Task.sleep(for: .milliseconds(100))
        let quitCalls = await drainFixture.calls
        try check(!quitHandled && !quitBlockRan && quitCalls.isEmpty,
            "The install-on-quit path returns false, never runs the immediate block and never drains")

        // Only a drain this flow started is ever released.
        await fresh()
        await drain.release()
        try check(await drainFixture.calls.isEmpty, "Undrain does not run without the flow's marker")
        await drainFixture.setOperatorDrain()
        await drain.begin()
        try check(await drainFixture.calls == [["status", "--json"]] && !drain.hasMarker,
            "An operator's drain is left alone and never marked")
        await drain.release()
        try check(await drainFixture.calls == [["status", "--json"]], "An operator's drain is never undrained")

        await fresh()
        await drain.begin()
        let recorded = drain.record
        try check(recorded != nil && recorded?.wasPaused == false, "The flow's own drain is marked with its exact expiry")
        var stat1 = stat()
        var dirStat = stat()
        try check(lstat(environment.updateDrainMarker.path, &stat1) == 0 && stat1.st_mode & 0o777 == 0o600 &&
            lstat(environment.updateDrainMarker.deletingLastPathComponent().path, &dirStat) == 0 && dirStat.st_mode & 0o777 == 0o700,
            "The marker is private: 0600 in a 0700 directory")
        await drain.begin()
        try check(drain.record == recorded, "A repeated call keeps the flow's marker and drains no second time")
        await drain.release()
        let tail = await drainFixture.calls.suffix(2)
        try check(Array(tail) == [["status", "--json"], ["undrain"]] && !drain.hasMarker,
            "Normal release undrains once and consumes the marker")
        await drainFixture.reset()
        await drain.release()
        try check(await drainFixture.calls.isEmpty, "A consumed marker never undrains again")

        // The operator paused before the update: the drain goes, the pause stays.
        await fresh()
        await drainFixture.setPaused()
        await drain.begin()
        try check(drain.record?.wasPaused == true, "A queue paused before the flow is recorded as paused")
        await fresh()
        await drainFixture.setStatus("unknown")
        await drain.begin()
        try check(drain.record?.wasPaused == true, "An unknown queue status is kept paused on release, never resumed")
        await fresh()
        await drainFixture.setPaused()
        await drain.begin()
        await drain.release()
        let stillPaused = await drainFixture.paused
        let lastCall = await drainFixture.calls.last
        try check(lastCall == ["undrain", "--keep-paused"] && stillPaused,
            "Release ends only the drain and never resumes an operator's pause")

        // The operator extended our drain, or replaced it after ours lapsed: not ours any more.
        await fresh()
        await drain.begin()
        await drainFixture.setOperatorDrain("2099-01-01T00:00:00Z")
        await drain.release()
        let extendedLast = await drainFixture.calls.last
        try check(extendedLast == ["status", "--json"] && !drain.hasMarker,
            "An operator who extended the drain keeps it, and the marker is dropped")
        await fresh()
        await drain.begin()
        let lapsed = QueueUpdateDrain(marker: environment.updateDrainMarker, command: command,
            now: { Date().addingTimeInterval(5 * 3600) })
        try check(!lapsed.hasMarker, "A marker whose drain lapsed is ignored")
        drain.discardIfStale()
        try check(drain.hasMarker, "A live marker survives the stale-marker sweep")
        lapsed.discardIfStale()
        try check(!FileManager.default.fileExists(atPath: environment.updateDrainMarker.path),
            "A lapsed marker is removed at launch even though nothing is released")
        await drainFixture.setOperatorDrain()
        let calls = await drainFixture.calls.count
        await lapsed.release()
        let afterLapsed = await drainFixture.calls.count
        try check(afterLapsed == calls && !FileManager.default.fileExists(atPath: environment.updateDrainMarker.path),
            "A lapsed marker is removed without undraining an operator's later drain")
        await fresh()
        await drain.begin()
        await drainFixture.setOperatorDrain()
        await drain.begin()
        try check(!drain.hasMarker, "A mismatched marker is dropped when an operator drain is live")
        await fresh()
        await drain.begin()
        await drainFixture.setOperatorDrain("2000-01-01T00:00:00Z")
        let staleBegin = QueueUpdateDrain(marker: environment.updateDrainMarker, command: command,
            now: { Date().addingTimeInterval(5 * 3600) })
        await drainFixture.reset()
        await staleBegin.begin()
        try check(await drainFixture.calls.contains(["drain", "--for", "4h"]), "A stale marker does not stop the flow from draining")

        // Failures and hostile markers.
        await fresh()
        await drainFixture.setFailures(drain: true)
        await drain.begin()
        try check(!drain.hasMarker, "A failed drain is logged, leaves no marker and does not stop the update")
        await fresh()
        await drain.begin()
        await drainFixture.setFailures(undrain: true)
        await drain.release()
        try check(!drain.hasMarker, "A failed undrain still consumes the marker so a later launch cannot release an operator's drain")
        await fresh()
        await drain.begin()
        let good = try Data(contentsOf: environment.updateDrainMarker)
        let until = drain.record?.drainUntil ?? ""
        for (name, text) in [("an unknown key", "{\"drainUntil\":\"\(until)\",\"wasPaused\":false,\"extra\":1}"),
                             ("a duplicate key", "{\"drainUntil\":\"\(until)\",\"wasPaused\":false,\"wasPaused\":true}"),
                             ("garbage", "not json")] {
            try Data(text.utf8).write(to: environment.updateDrainMarker)
            chmod(environment.updateDrainMarker.path, 0o600)
            try check(!drain.hasMarker, "A marker with \(name) is rejected")
        }
        try good.write(to: environment.updateDrainMarker)
        chmod(environment.updateDrainMarker.path, 0o644)
        try check(!drain.hasMarker, "A marker readable by others is rejected")
        chmod(environment.updateDrainMarker.path, 0o600)
        try check(drain.hasMarker, "The same marker with private permissions is accepted")
        let markerDirectory = environment.updateDrainMarker.deletingLastPathComponent().path
        chmod(markerDirectory, 0o755)
        try check(!drain.hasMarker, "A marker in a directory others can read is rejected")
        chmod(markerDirectory, 0o700)
        let target = scratch.appendingPathComponent("elsewhere.json")
        try good.write(to: target)
        try FileManager.default.removeItem(at: environment.updateDrainMarker)
        try FileManager.default.createSymbolicLink(at: environment.updateDrainMarker, withDestinationURL: target)
        try check(!drain.hasMarker, "A marker that is a symbolic link is never followed")
        await fresh()
        await drain.begin()
        var linkStat = stat()
        try check(drain.hasMarker && lstat(environment.updateDrainMarker.path, &linkStat) == 0 && linkStat.st_mode & S_IFMT == S_IFREG,
            "Writing replaces a planted link instead of following it")
        try? FileManager.default.removeItem(at: environment.updateDrainMarker)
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
        await fixtureUpdates.releaseDrainAfterRelaunch()
        fixtureUpdates.discardStaleDrainMarker()
        try check(!fixtureUpdates.hasPendingDrain && recorder.reads == [.version] && recorder.changes.isEmpty
            && fixtureHome != FileManager.default.homeDirectoryForCurrentUser
            && !FileManager.default.fileExists(atPath: fixtureHome.path),
            "A fixture update store finds no drain and sends no drain command, outside the user's home")
        for service in QueueServiceManagement.Service.allCases {
            try check(QueueClient.Command.serviceStatus(service).timeout == 5,
                "Exact native status for \(service.rawValue) has a five-second read budget")
        }
        try check([["--service-management", "register", "queue"], ["--service-management", "status", "queue", "extra"],
                   ["--service-management", "status", "unknown"]].allSatisfy {
                let command = QueueClient.Command.setup($0)
                return command.timeout == 330 && command.cancellation == .retain
            }, "Native mutation and malformed arguments cannot inherit discardable read budgets")
        try check(QueueClient.Command.status.timeout == 8 && QueueClient.Command.idle.arguments == ["idle", "--json"] &&
            QueueClient.Command.idle.timeout == 8 && QueueClient.Command.idle.cancellation == .discard &&
            QueueClient.Command.jobAction("cancel", id: 1).timeout == 25 &&
            QueueClient.Command.remoteStatus.timeout == 8 &&
            QueueClient.Command.remoteConfigure(Data()).timeout == 125 &&
            QueueClient.Command.drain.arguments == ["drain", "--for", "4h"] && QueueClient.Command.undrain.arguments == ["undrain"] &&
            QueueClient.Command.version.timeout == 25,
            "The update drain commands leave normal queue and remote deadlines unchanged")
    }
}
