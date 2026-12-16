@testable import AgentQueueCore
import Foundation
import AppKit
import SwiftUI

actor IntegrationFixture {
    var configured: Set<String> = []
    var calls: [[String]] = []
    var failClaude = false
    private var held: CheckedContinuation<Void, Never>?
    private var started: CheckedContinuation<Void, Never>?
    private var shouldHold = false

    func holdNextMutation() { shouldHold = true }
    func waitForMutation() async {
        if held != nil { return }
        await withCheckedContinuation { started = $0 }
    }
    func releaseMutation() { held?.resume(); held = nil }
    func failSecondRunner() { failClaude = true }
    func load(_ arguments: [String]) async throws -> Data {
        calls.append(arguments)
        if arguments[1] != "status" {
            if shouldHold {
                shouldHold = false
                await withCheckedContinuation {
                    held = $0
                    started?.resume()
                    started = nil
                }
            }
            let id = arguments[3]
            if id == "claude" && failClaude { throw ClientError.message("Instruction file is read-only") }
            if arguments[1] == "install" { configured.insert(id) } else { configured.remove(id) }
        }
        return try JSONEncoder().encode(AgentIntegrationSnapshot(runners: [
            AgentRunnerConfiguration(id: "codex", name: "Codex", path: "~/.codex/AGENTS.md", configured: configured.contains("codex"), error: nil),
            AgentRunnerConfiguration(id: "claude", name: "Claude Code", path: "~/.claude/CLAUDE.md", configured: configured.contains("claude"), error: nil),
            AgentRunnerConfiguration(id: "gemini", name: "Gemini CLI", path: "~/.gemini/GEMINI.md", configured: configured.contains("gemini"), error: nil)
        ], instruction: "Shared queue instructions"))
    }
}

actor RemoteFixture {
    var commands: [QueueClient.Command] = []
    var failure: String?
    func fail(_ message: String?) { failure = message }
    func load(_ command: QueueClient.Command) throws -> Data {
        commands.append(command)
        if let failure { throw ClientError.message(failure) }
        return try JSONEncoder().encode(RemoteStatus(enabled: command.arguments != ["disable"], configured: true, running: false,
            url: "https://192.0.2.10:8743/", port: 8743, username: "agent", certificatePath: "", error: nil))
    }
}

@main
struct BehaviorTests {
    @MainActor static func main() async throws {
        try checkMenuBarBehavior(check)
        try checkLaneStatusDecoding(check)
        try checkJobStates(check)
        try checkFlowLayout(check)
        let fixture = QueueFixture(arguments: CommandLine.arguments)
        let coordinator = fixture.coordinator()
        let store = coordinator.store
        guard fixture.loadError == nil, let queued = store.waiting.first, let original = store.snapshot else {
            throw ClientError.message("Native behavior tests require --fixture JSONFILE with a waiting job.")
        }
        try await checkFinishedRowsRedraw(coordinator.routes, original, check)
        try checkMainWindowActivation(coordinator, check)
        try await checkPageTitles(coordinator, check)
        // Its own fixture, so its recorded changes stay out of the queue checks below.
        let settingsFixture = QueueFixture(arguments: CommandLine.arguments)
        try await checkSettingsRoundTrip(settingsFixture, settingsFixture.coordinator(), check)
        let navigation = QueueNavigation()
        let paused = QueueSnapshot(updatedAt: original.updatedAt,
            queue: QueueSummary(status: "paused", limit: original.queue.limit, running: 0,
                                waiting: original.queue.waiting, legacyOccupied: false), jobs: original.jobs)
        fixture.snapshot = paused
        store.snapshot = paused
        await store.dispatch(.resume)?.value
        try check(fixture.changes == [.resume] && store.notice == "Queue resumed." && store.error == nil && !store.isMutating,
                  "Fixture Resume runs the live pipeline and ends at the recorder")
        fixture.snapshot = original
        store.snapshot = original
        navigation.show(queued)
        navigation.back()
        try check(navigation.selected == nil, "Done returns to queue navigation")
        for kind in [QueueConfirmationKind.start, .cancel] {
            let before = fixture.changes.count
            navigation.request(kind, job: queued)
            try check(fixture.changes.count == before, "Opening confirmation sends no action")
            navigation.decline()
            try check(fixture.changes.count == before && navigation.confirmation == nil, "Declining confirmation sends no action")
            navigation.request(kind, job: queued)
            let task = navigation.confirm(in: store)
            try check(task != nil && store.isMutating, "Confirm reserves action before I/O")
            try check(navigation.confirm(in: store) == nil, "Duplicate confirmation is rejected")
            await task?.value
            try check(Array(fixture.changes.dropFirst(before)) == [kind.action(for: queued).command],
                      "Confirmed action dispatches exactly once")
        }
        navigation.request(.start, job: queued)
        store.snapshot = QueueSnapshot(updatedAt: original.updatedAt, queue: original.queue, jobs: [])
        try check(navigation.unavailability(in: store) != nil && navigation.confirm(in: store) == nil, "A stale job cannot be confirmed")
        store.snapshot = original
        var measured = queued
        measured.canStart = false
        measured.resources = JobResources(prediction: ResourcePrediction(memoryBytes: 2_147_483_648,
            cpuCores: 2, durationSeconds: nil, samples: 3, confidence: "low", source: "family"),
            observed: ResourceObservation(memoryBytes: 1_073_741_824, peakMemoryBytes: 1_610_612_736,
                cpuSeconds: 20, cpuCores: 1.5, durationSeconds: 15, samples: 5, complete: false),
            decision: ResourceDecision(allowed: false, reason: "Waiting for memory headroom"))
        let decoded = try JSONDecoder().decode(QueueJob.self, from: JSONEncoder().encode(measured))
        try check(decoded.resources == measured.resources && decoded.resources?.prediction.summary.contains("low confidence") == true,
                  "Native resource predictions retain worktree family confidence")
        let expectedPeak = "peak 1\(Locale.current.decimalSeparator ?? ".")5 GiB"
        try check(decoded.resources?.observed?.summary.contains("Memory 1 GiB") == true &&
                  decoded.resources?.observed?.summary.contains(expectedPeak) == true,
                  "Native observations show current and peak memory with the current locale")
        try check(decoded.canStart == false && !QueueAction.start(decoded).isAllowed(in: nil),
                  "Native decoding preserves explicit start denial")
        store.snapshot = QueueSnapshot(updatedAt: original.updatedAt, queue: original.queue, jobs: [measured])
        navigation.request(.start, job: queued)
        try check(navigation.unavailability(in: store) != nil && navigation.confirm(in: store) == nil,
                  "Start confirmation rechecks explicit permission")
        store.snapshot = original
        navigation.decline()
        func job(_ id: Int, state: String, canReorder: Bool, canCancel: Bool, canStart: Bool? = nil) -> QueueJob {
            var job = QueueJob(id: id, state: state, title: "Action rules", project: "Fixture", branch: "", directory: "",
                executable: "", priority: 0, queuePosition: nil, submittedAt: nil, startedAt: nil, finishedAt: nil,
                exitCode: nil, logPath: "", canReorder: canReorder, canCancel: canCancel, phase: state)
            job.canStart = canStart
            return job
        }
        let movable = job(7, state: "queued", canReorder: true, canCancel: true)
        let pinned = job(8, state: "waiting", canReorder: false, canCancel: true)
        let denied = job(9, state: "waiting", canReorder: true, canCancel: true, canStart: false)
        let granted = job(12, state: "waiting", canReorder: false, canCancel: true, canStart: true)
        let running = job(10, state: "running", canReorder: true, canCancel: true)
        let finished = job(11, state: "succeeded", canReorder: false, canCancel: false)
        func allowed(_ action: QueueAction, _ expected: Bool, _ name: String) throws {
            try check(action.isAllowed(in: nil) == expected, name)
        }
        try allowed(.next(movable), true, "Run next accepts a waiting reorderable job")
        try allowed(.next(pinned), false, "Run next refuses a job that cannot be reordered")
        try allowed(.next(running), false, "Run next refuses a running job")
        try allowed(.next(finished), false, "Run next refuses a finished job")
        try allowed(.last(movable), true, "Move to end accepts a waiting reorderable job")
        try allowed(.last(running), false, "Move to end refuses a running job")
        func ranked(_ id: Int, _ priority: Int, lane: String?, state: String = "queued") -> QueueJob {
            QueueJob(id: id, state: state, title: "", project: "", branch: "", directory: "", executable: "", priority: priority,
                queuePosition: nil, submittedAt: nil, startedAt: nil, finishedAt: nil, exitCode: nil, logPath: "", canReorder: true,
                canCancel: true, phase: state, lane: lane)
        }
        let lane = [ranked(1, 0, lane: nil), ranked(2, 0, lane: "default"), ranked(3, 5, lane: nil, state: "stashed"), ranked(4, 9, lane: "qa"), ranked(5, 0, lane: nil, state: "running")]
        try check(lane[2].isAtLaneEnd(front: true, in: lane) && !lane[2].isAtLaneEnd(front: false, in: lane), "A stashed job outranking its lane is already first")
        try check(!lane[0].isAtLaneEnd(front: true, in: lane) && lane[1].isAtLaneEnd(front: false, in: lane), "Ties run in job ID order; a nil lane is the default lane")
        try check(lane[3].isAtLaneEnd(front: true, in: lane) && lane[3].isAtLaneEnd(front: false, in: lane), "A lone job in its lane is both first and last")
        try check(!lane[4].isAtLaneEnd(front: true, in: lane), "A running job is never offered the move")
        try allowed(.start(movable), true, "Start now falls back to reorderability when no start permission is reported")
        try allowed(.start(denied), false, "Start now refuses a waiting job whose start permission is false, even when reorderable")
        try allowed(.start(granted), true, "Start now accepts a waiting job whose start permission is true, even when not reorderable")
        try allowed(.start(running), false, "Start now refuses a running job")
        try allowed(.cancel(movable), true, "Cancel accepts a cancellable waiting job")
        try allowed(.cancel(running), true, "Cancel accepts a cancellable running job")
        try allowed(.cancel(finished), false, "Cancel refuses a job that cannot be cancelled")
        let pausedQueue = QueueSnapshot(updatedAt: original.updatedAt, queue: QueueSummary(status: "Paused", limit: 2,
            running: 0, waiting: 1, legacyOccupied: false), jobs: [movable])
        var activeQueue = QueueSnapshot(updatedAt: original.updatedAt, queue: QueueSummary(status: "running", limit: 2,
            running: 0, waiting: 1, legacyOccupied: false), jobs: [movable])
        activeQueue.scheduler = QueueScheduler(mode: .fixed, available: true, reason: "", updatedAt: nil, host: nil)
        try check(QueueAction.resume.isAllowed(in: pausedQueue), "Resume is allowed on a paused queue")
        try check(!QueueAction.resume.isAllowed(in: activeQueue), "Resume is refused on a running queue")
        try check(!QueueAction.resume.isAllowed(in: nil), "Resume is refused without a snapshot")
        for limit in QueueAction.limits {
            try check(QueueAction.limit(limit).isAllowed(in: nil) == true, "Limit \(limit) is in range")
        }
        try check(!QueueAction.limit(0).isAllowed(in: nil) && !QueueAction.limit(9).isAllowed(in: nil), "Limit outside one to eight is refused")
        try check(QueueAction.limit(3).isAllowed(in: activeQueue), "Limit accepts a different value")
        try check(!QueueAction.limit(2).isAllowed(in: activeQueue), "Limit refuses the current value")
        try check(QueueAction.scheduling(.adaptive).isAllowed(in: activeQueue), "Scheduling accepts a different mode")
        try check(!QueueAction.scheduling(.fixed).isAllowed(in: activeQueue), "Scheduling refuses the current mode")
        try check(!QueueAction.scheduling(.adaptive).isAllowed(in: pausedQueue), "Scheduling needs a reported scheduler")
        func drained(until: String? = nil, error: String? = nil) -> QueueSnapshot {
            QueueSnapshot(updatedAt: original.updatedAt, queue: QueueSummary(status: "running", limit: 2, running: 0, waiting: 1,
                legacyOccupied: false, drainUntil: until, drainError: error), jobs: [movable])
        }
        let drainingQueue = drained(until: "2099-01-01T00:00:00Z")
        let untrustedQueue = drained(error: "Invalid drain file")
        for minutes in QueueAction.drainMinutes {
            try check(QueueAction.drain(minutes: minutes).isAllowed(in: activeQueue), "Drain for \(minutes) minutes is offered")
        }
        try check(QueueAction.drain(minutes: 60).isAllowed(in: drainingQueue), "A new drain replaces the end time of an active one")
        try check(!QueueAction.drain(minutes: 45).isAllowed(in: activeQueue), "Drain refuses a duration outside its list")
        try check(!QueueAction.drain(minutes: 60).isAllowed(in: nil), "Drain is refused without a snapshot")
        try check(QueueAction.undrain.isAllowed(in: drainingQueue), "Stop draining is allowed while draining")
        try check(QueueAction.undrain.isAllowed(in: untrustedQueue), "Undrain removes a drain file the daemon cannot trust")
        try check(!QueueAction.undrain.isAllowed(in: activeQueue) && !QueueAction.undrain.isAllowed(in: nil), "Undrain is refused without a drain")
        try check(QueueAction.drainMinutes.map(QueueAction.drainLabel) == ["30 minutes", "1 hour", "2 hours", "4 hours"], "Drain durations read naturally")
        // One in the morning, so an hour later is the same day and 23 hours later is the next.
        let morning = Calendar.current.startOfDay(for: Date(timeIntervalSince1970: 1_800_000_000)).addingTimeInterval(3600)
        for hours in [1.0, 23.0, 72.0] {
            let until = morning.addingTimeInterval(hours * 3600)
            let time = until.formatted(date: .omitted, time: .shortened)
            let end = [1.0: time, 23.0: "tomorrow \(time)"][hours] ?? until.formatted(date: .abbreviated, time: .shortened)
            try check(drainBanner(drained(until: ISO8601DateFormatter().string(from: until)).queue, now: morning)
                      == "Draining until \(end). New jobs are not accepted; queued and running jobs are unaffected.",
                      "The drain banner shows when intake reopens, \(hours) hours ahead")
        }
        try check(drainBanner(untrustedQueue.queue) == "Invalid drain file", "An untrusted drain file shows its problem")
        try check(drainBanner(drained(until: "soon").queue) == "Draining until soon. New jobs are not accepted; queued and running jobs are unaffected.",
                  "An unreadable end time is shown as reported")
        let sent: [(QueueAction, [String], String, Bool)] = [
            (.next(movable), ["next", "7"], "Job #7 moved to the front of its lane.", false),
            (.last(movable), ["last", "7"], "Job #7 moved to the end of its lane.", false),
            (.start(movable), ["start", "7"], "Job #7 requested to start outside the parallel limit.", true),
            (.cancel(movable), ["cancel", "7"], "Cancellation requested for job #7.", true),
            (.resume, ["resume"], "Queue resumed.", false),
            (.drain(minutes: 30), ["drain", "--for", "30m"], "Draining for 30 minutes. New jobs are not accepted; queued and running jobs are unaffected.", false),
            (.drain(minutes: 120), ["drain", "--for", "120m"], "Draining for 2 hours. New jobs are not accepted; queued and running jobs are unaffected.", false),
            (.undrain, ["undrain", "--keep-paused"], "Drain removed. New jobs are accepted.", false),
            (.limit(3), ["limit", "3"], "Parallel job limit changed to 3.", false),
            (.scheduling(.fixed), ["scheduling", "fixed"], "Scheduling changed to Fixed.", false)]
        for (action, arguments, notice, confirms) in sent {
            try check(action.command.arguments == arguments, "\(action.name) sends its controller arguments")
            try check(action.notice == notice, "\(action.name) shows its notice")
            try check((action.confirmation != nil) == confirms, "\(action.name) confirmation need")
        }
        for kind in [QueueConfirmationKind.start, .cancel] {
            try check(kind.action(for: movable).confirmation == kind && kind.action(for: movable).name == kind.rawValue,
                      "\(kind.rawValue) confirmation builds the matching action")
        }
        // Any command reaching this store fails and sets its error.
        let rejecting = QueueStore(statusLoader: { Data() }, command: { _ in throw ClientError.message("A command was sent") })
        rejecting.snapshot = QueueSnapshot(updatedAt: original.updatedAt, queue: original.queue, jobs: [running])
        try check(rejecting.dispatch(.next(running)) == nil && !rejecting.isMutating, "The store rejects a disallowed action")
        await rejecting.dispatch(.cancel(running))?.value
        try check(rejecting.error?.contains("A command was sent") == true, "The rejecting store sends an allowed action")
        // Surfaces go through navigation: confirming actions only ask, the others are sent.
        let surface = QueueNavigation()
        rejecting.error = nil
        try check(surface.perform(.cancel(running), in: rejecting) == nil, "A confirming action sends nothing yet")
        try check(surface.confirmation?.kind == .cancel && !rejecting.isMutating, "A confirming action asks before sending")
        surface.decline()
        rejecting.snapshot = QueueSnapshot(updatedAt: original.updatedAt, queue: original.queue, jobs: [movable])
        let sentTask = surface.perform(.next(movable), in: rejecting)
        try check(sentTask != nil && surface.confirmation == nil && rejecting.isMutating, "A non-confirming action is sent without asking")
        await sentTask?.value
        try check(!rejecting.isMutating && rejecting.error?.contains("A command was sent") == true, "The sent action reaches the command")
        let passwords: [(String, Bool)] = [("", false), ("abc", false), ("word", true), ("2468", true),
            ("simple", true), (String(repeating: "a", count: 72), true),
            (String(repeating: "a", count: 73), false), (String(repeating: "é", count: 36), true),
            (String(repeating: "é", count: 37), false), ("word\n", false), ("word\t", false)]
        for (value, expected) in passwords {
            try check(RemoteAccessStore.acceptsPassword(value) == expected, "Remote password boundary")
        }
        let remote = coordinator.remoteStore
        await remote.refresh()
        let beforeCredentials = fixture.changes.count
        let configuring = remote.configure(password: "word", enable: false)
        for await busy in remote.$isBusy.values where !busy { break }
        try check(configuring && fixture.changes.dropFirst(beforeCredentials).map(\.controller) == [.remote]
                  && fixture.changes.last?.arguments == ["configure"],
                  "Fixture records remote credential changes instead of applying them")

        let remoteFixture = RemoteFixture()
        let liveRemote = RemoteAccessStore(command: { try await remoteFixture.load($0) })
        func settleRemote() async throws {
            let deadline = ProcessInfo.processInfo.systemUptime + 3
            while liveRemote.isBusy {
                guard ProcessInfo.processInfo.systemUptime < deadline else { throw ClientError.message("Remote store did not settle") }
                try await Task.sleep(for: .milliseconds(5))
            }
        }
        await liveRemote.refresh()
        var remoteCommands = await remoteFixture.commands
        try check(remoteCommands == [.remoteStatus] && liveRemote.status?.enabled == true, "Remote refresh names its discardable status read")
        liveRemote.setEnabled(false)
        try await settleRemote()
        liveRemote.setEnabled(true)
        try await settleRemote()
        remoteCommands = await remoteFixture.commands
        try check(remoteCommands == [.remoteStatus, .remoteEnabled(false), .remoteEnabled(true)] &&
            liveRemote.status?.enabled == true && liveRemote.notice == "Remote access enabled.",
            "Remote toggles name their long-running lifecycle commands")
        try check(liveRemote.configure(password: "word", enable: true), "Remote configuration starts through the injected command")
        try await settleRemote()
        remoteCommands = await remoteFixture.commands
        let secret = remoteCommands.dropFirst(3).first
        try check(remoteCommands.count == 5 && remoteCommands.last == .remoteEnabled(true) &&
            secret?.arguments == ["configure"] && secret?.input.map { String(decoding: $0, as: UTF8.self) } == #"{"password":"word"}"#,
            "Remote configuration sends the password only as private input, then enables")
        await remoteFixture.fail("echoed word failure")
        try check(liveRemote.configure(password: "word", enable: false), "Failed remote configuration still starts")
        try await settleRemote()
        try check(liveRemote.error == "echoed [redacted] failure", "Remote failures never reflect the configured password")

        let integrationFixture = IntegrationFixture()
        let integration = AgentIntegrationStore(command: { try await integrationFixture.load($0.arguments) })
        let initialIntegrationCalls = await integrationFixture.calls
        try check(initialIntegrationCalls.isEmpty && !integration.canSave && AppDestination.settings.contains(.agents),
            "Agent integration remains opt-in through settings and performs no implicit I/O")
        await integration.refresh()
        try check(integration.selected.isEmpty && !integration.canSave, "Integration starts with no runners selected")
        try check(integration.snapshot?.runners.map(\.id) == ["codex", "claude", "gemini"], "Integration accepts any runner list")
        integration.select("codex", enabled: true)
        await integrationFixture.holdNextMutation()
        let saving = integration.save()
        await integrationFixture.waitForMutation()
        try check(integration.isBusy && integration.save() == nil, "Duplicate saves are rejected before I/O")
        integration.select("claude", enabled: true)
        try check(!integration.selected.contains("claude"), "Selection is stable while saving")
        await integrationFixture.releaseMutation()
        await saving?.value
        let calls = await integrationFixture.calls
        try check(calls == [["agents", "status", "--json"], ["agents", "install", "--runner", "codex", "--json"]], "Only the selected runner is configured")
        try check(integration.snapshot?.runners.first?.configured == true && !integration.hasChanges && integration.notice != nil, "Saved configuration is reflected")
        integration.select("codex", enabled: false)
        await integration.save()?.value
        try check(integration.snapshot?.runners.first?.configured == false, "Deselecting a runner removes its managed section")

        integration.select("codex", enabled: true)
        integration.select("claude", enabled: true)
        await integrationFixture.failSecondRunner()
        await integration.save()?.value
        try check(integration.error != nil && integration.notice == nil && !integration.isBusy, "Partial failure is explained without a success notice")
        try check(integration.snapshot?.runners.first?.configured == true && integration.snapshot?.runners[1].configured == false, "Partial failure reconciles actual per-runner state")
        for ids in [[], ["codex", "codex"], ["Codex"], ["1x"], ["codex", "runners.json"]] {
            let payload = try JSONEncoder().encode(AgentIntegrationSnapshot(
                runners: ids.map { AgentRunnerConfiguration(id: $0, name: $0, path: nil, configured: false, error: nil) }, instruction: ""))
            let rejecting = AgentIntegrationStore(command: { _ in payload })
            await rejecting.refresh()
            try check((ids == ["codex", "runners.json"]) == (rejecting.error == nil), "Runner list \(ids) is judged by the CLI id rules")
        }
        let preview = coordinator.integrationStore
        await preview.refresh()
        preview.select("codex", enabled: true)
        let beforeInstructions = fixture.changes.count
        await preview.save()?.value
        try check(Array(fixture.changes.dropFirst(beforeInstructions)) == [.agents("install", runner: "codex")]
                  && preview.error == nil, "Preview instruction changes end at the recorder")

        // A launch that names a fixture never falls back to the live backend.
        for arguments in [["app", "--fixture", "/nonexistent/queue.json"], ["app", "--fixture"], ["app", "--fixture=queue.json"]] {
            guard let broken = QueueFixture.launch(arguments: arguments), let launched = QueueFixture.launched,
                  launched.coordinator === broken else {
                throw ClientError.message("A fixture launch must build a fixture coordinator: \(arguments)")
            }
            await broken.store.refresh()
            try check(broken.store.error?.contains("Fixture could not be loaded") == true && broken.store.actionsDisabled
                      && broken.store.dispatch(.limit(2)) == nil && launched.fixture.changes.isEmpty,
                      "An unloadable fixture stays inert and says why: \(arguments.dropFirst().joined(separator: " "))")
        }
        try check(QueueFixture.launch(arguments: ["app", "--setup"]) == nil, "A launch without a fixture gets no stand-in backend")
        do {
            _ = try fixture.respond(.setup(["install", "--payload", "/example/payload"]))
            try check(false, "The fixture refuses commands it has no answer for")
        } catch {
            try check(error.localizedDescription.contains("no answer"), "The fixture refuses commands it has no answer for")
        }
    }

    @MainActor private static func checkMenuBarBehavior(_ check: (Bool, String) throws -> Void) throws {
        func mouse(_ type: NSEvent.EventType, count: Int = 1,
                   modifiers: NSEvent.ModifierFlags = []) throws -> NSEvent {
            guard let event = NSEvent.mouseEvent(with: type, location: .zero, modifierFlags: modifiers,
                timestamp: 0, windowNumber: 0, context: nil, eventNumber: 0, clickCount: count, pressure: 0) else {
                throw ClientError.message("Could not create fixture mouse event")
            }
            return event
        }
        try check(QueueStatusActivation.from(try mouse(.leftMouseUp)) == .primaryClick,
                  "Primary mouse activation keeps the queue popover")
        try check(QueueStatusActivation.from(try mouse(.leftMouseUp, count: 2)) == .doubleClick,
                  "Primary double-click opens the queue window")
        try check(QueueStatusActivation.from(try mouse(.rightMouseUp)) == .contextMenu,
                  "Secondary click opens the context menu")
        try check(QueueStatusActivation.from(try mouse(.leftMouseUp, count: 2, modifiers: .control)) == .contextMenu,
                  "Control-click takes precedence over double-click")
        let key = NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: [], timestamp: 0,
            windowNumber: 0, context: nil, characters: " ", charactersIgnoringModifiers: " ", isARepeat: false, keyCode: 49)
        try check(key != nil && QueueStatusActivation.from(key) == .accessible && QueueStatusActivation.from(nil) == .accessible,
                  "Keyboard and accessibility activation never inspect mouse clickCount")

        try check(QueueAppAction.allCases.map(\.title) == ["Open Agent Queue", "Settings…", "Quit Agent Queue"]
            && QueueAppAction.allCases.map(\.keyEquivalent) == ["", ",", "q"],
                  "The status menu and main menu share the application actions, names and shortcuts")
        let open = AEEventID(kAEOpenApplication), login = OSType(keyAELaunchedAsLogInItem)
        try check(AppDelegate.opensWindowAtLaunch(openEvent: open, launchProperty: nil, explicit: false, updateRelaunch: false)
            && !AppDelegate.opensWindowAtLaunch(openEvent: open, launchProperty: login, explicit: false, updateRelaunch: false)
            && !AppDelegate.opensWindowAtLaunch(openEvent: nil, launchProperty: nil, explicit: false, updateRelaunch: false)
            && !AppDelegate.opensWindowAtLaunch(openEvent: open, launchProperty: nil, explicit: false, updateRelaunch: true)
            && AppDelegate.opensWindowAtLaunch(openEvent: nil, launchProperty: nil, explicit: true, updateRelaunch: true),
                  "Finder and Dock launches open the window; login, direct exec and update relaunches stay in the menu bar")
        try check(QueueAppAction.quitExplanation == "Quitting stops the queue. Running jobs continue; the queue reopens paused if any were active.",
                  "Application actions retain the quit explanation")
        try check(AppDestination.sections.map(\.title) == ["Queue", "Learning", "System"]
            && AppDestination.settings.map(\.title) == ["General", "Scheduling", "Agents", "Phone access", "About and updates", "Permissions"]
            && Set(AppDestination.sections + AppDestination.settings) == Set(AppDestination.allCases),
                  "The sidebar lists every section and settings group once")
        let summary = QueueSummary(status: "running", limit: 1, running: 2, waiting: 3, legacyOccupied: false)
        let snapshot = QueueSnapshot(updatedAt: "fixture", queue: summary, jobs: [])
        let presentation = QueueStatusPresentation(snapshot: snapshot, error: nil)
        try check(presentation.title == "2 · 3" && presentation.accessibilityLabel == "Agent Queue, 2 running, 3 waiting",
                  "Status item preserves running and waiting counts and accessibility")
        func mark(_ status: String, running: Int, drainUntil: String? = nil, error: String? = nil) -> QueueStatusPresentation {
            QueueStatusPresentation(snapshot: QueueSnapshot(updatedAt: "fixture", queue: QueueSummary(
                status: status, limit: 1, running: running, waiting: 3, legacyOccupied: false, drainUntil: drainUntil), jobs: []), error: error)
        }
        try check(presentation.mark == .running && mark("running", running: 0).mark == .idle
            && mark("running", running: 2, drainUntil: "2026-11-27T12:00:00Z").mark == .draining
            && mark("paused", running: 2, drainUntil: "2026-11-27T12:00:00Z").mark == .paused
            && mark("paused", running: 2, error: "Fixture error").mark == .attention,
                  "Status mark follows running, idle, draining, paused and unavailable, in that precedence")
        try check(mark("paused", running: 2).title == "2 · 3"
            && mark("paused", running: 2).accessibilityLabel == "Agent Queue, paused, 2 running, 3 waiting"
            && mark("running", running: 2, drainUntil: "2026-11-27T12:00:00Z").accessibilityLabel == "Agent Queue, draining, 2 running, 3 waiting",
                  "Paused and draining keep the counts and say so")
        try check(QueueStatusPresentation(snapshot: snapshot, error: "Fixture error").title == "!"
            && QueueStatusPresentation(snapshot: nil, error: nil).title.isEmpty,
                  "Status item preserves the error and idle badge states")
    }
}

// Status from a daemon with plugin lanes decodes leases, lanes and plugins;
// status from an older daemon still decodes with those fields absent. The
// fixtures are generated by the Go producer; see docs/plugins.md.
func checkLaneStatusDecoding(_ check: (Bool, String) throws -> Void) throws {
    let fixtures = URL(fileURLWithPath: #filePath).deletingLastPathComponent().appendingPathComponent("fixtures")
    let snapshot = try JSONDecoder().decode(QueueSnapshot.self, from: Data(contentsOf: fixtures.appendingPathComponent("queue.json")))
    let variants = try JSONDecoder().decode([String: QueueSnapshot].self, from: Data(contentsOf: fixtures.appendingPathComponent("status-variants.json")))
    try check(variants["empty"]?.jobs.isEmpty == true && variants["empty"]?.lanes?.map(\.name) == ["default"] &&
              variants["leaseStates"]?.jobs.contains { $0.position == 1 } == true,
              "Every generated status variant decodes")
    let marks = variants.mapValues { QueueStatusPresentation(snapshot: $0, error: nil) }
    try check(marks["draining"]?.mark == .draining && marks["invalidDrainFile"]?.mark == .attention
        && marks["invalidDrainFile"]?.accessibilityLabel == "Agent Queue, drain needs attention, 0 running, 0 waiting"
        && marks["pausedWithPublishedLanes"]?.mark == .paused && marks["empty"]?.mark == .idle,
              "The status mark reads the producer's drain and pause fields")
    try check(queuePausedBanner(variants["pausedByRestart"]?.queue) == "Paused after a restart; resume to run queued jobs."
        && queuePausedBanner(variants["pausedWithPublishedLanes"]?.queue) == "Queue paused. Waiting jobs will not start automatically.",
              "The paused banner tells a restart pause from an operator pause")
    guard let lease = snapshot.jobs.first(where: \.isLease) else {
        throw ClientError.message("Generated status has no lease")
    }
    try check(lease.isLease && lease.lane == "qa" && lease.meta?["ticket"] == "WM-123" && lease.ownerPid == 4242 && lease.ownerAlive == true,
              "Lease status fields decode")
    try check(snapshot.lanes?.map(\.name) == ["qa", "default"] && snapshot.lanes?.first?.plugin == "qa-plugin" && snapshot.lanes?.last?.plugin == nil,
              "Lanes decode in priority order")
    try check(snapshot.plugins?.first?.loaded == true && snapshot.plugins?.first?.lanes == ["qa"], "Plugins decode")
    try check(snapshot.scheduler?.hogs?.map(\.name) == ["Docker", "Music"] && snapshot.scheduler?.hogs?.first?.suggestion != nil
              && variants["shadowLearning"]?.scheduler?.hogs == nil, "Resource hogs decode, and are absent with memory free")
    if let scheduler = snapshot.scheduler {
        var other = scheduler
        other.hogs = []
        try check(other != scheduler, "A new hog sample redraws System, which lists the hogs")
        try check(scheduler.notes == [SchedulerNote(text: "Over headroom", detail: scheduler.notes.first?.detail ?? ""),
                                      SchedulerNote(text: "Swap brake", detail: "Paused extra jobs: the Mac is swapping")],
                  "The status pill says when the floor runs over the headroom and when the swap brake is engaged")
        let fixed = QueueScheduler(mode: .fixed, available: true, reason: "", updatedAt: nil, host: nil, brake: scheduler.brake, floorOverHeadroom: false)
        try check(fixed.notes.isEmpty && other != fixed, "The brake only shows in adaptive mode, and a calm floor shows nothing")
        let pressed = QueueStatusPresentation(snapshot: snapshot, error: nil)
        try check(scheduler.overHeadroom == .memory && pressed.mark == .running && pressed.icon == .attention
            && pressed.accessibilityLabel.hasSuffix(", over headroom, swap brake"),
                  "The status item shows attention and says why while the floor is over the headroom or the brake holds")
        var calm = snapshot
        calm.scheduler = fixed
        try check(QueueStatusPresentation(snapshot: calm, error: nil).icon == QueueStatusPresentation(snapshot: calm, error: nil).mark,
                  "Without pressure the status item keeps the queue's own mark")
    }
    if let learned = snapshot.jobs.first(where: { $0.resources?.learning != nil }) {
        try check(learned.tags.prefix(3) == ["Browser tests", "flag:--headed", "scope:subset"],
                  "A row shows its learned group, then its parameters; an operation its label already names is left out: \(learned.tags)")
        try check(activeText(snapshot.jobs) == "1 running · 1 lease", "The pill counts the Running list by kind: \(activeText(snapshot.jobs))")
    }
    var older = snapshot
    older.lanes = nil
    older.plugins = nil
    let reencoded = try JSONDecoder().decode(QueueSnapshot.self, from: JSONEncoder().encode(older))
    try check(reencoded.lanes == nil && !reencoded.hasSameContent(as: snapshot), "Lane changes are visible to refresh comparison")
}

private func stateJob(_ id: Int, _ state: String, exitCode: Int? = nil) -> QueueJob {
    QueueJob(id: id, state: state, title: "Job \(id)", project: "Fixture", branch: "main", directory: "/fixture",
        executable: "test", priority: 0, queuePosition: nil, submittedAt: nil, startedAt: nil, finishedAt: nil,
        exitCode: exitCode, logPath: "", canReorder: false, canCancel: false, phase: state.capitalized)
}

func checkJobStates(_ check: (Bool, String) throws -> Void) throws {
    func finished(_ id: Int, exitCode: Int, minutesAgo: Double) -> QueueJob {
        QueueJob(id: id, state: "done", title: "Job \(id)", project: "", branch: "", directory: "", executable: "test", priority: 0,
            queuePosition: nil, submittedAt: nil, startedAt: nil, finishedAt: Date().addingTimeInterval(-minutesAgo * 60).ISO8601Format(),
            exitCode: exitCode, logPath: "", canReorder: false, canCancel: false, phase: "Done")
    }
    try check(MenuBarPanelView.recentFailures([finished(1, exitCode: 137, minutesAgo: 5), finished(2, exitCode: 0, minutesAgo: 5),
                                               finished(3, exitCode: 7, minutesAgo: 90), finished(4, exitCode: 143, minutesAgo: 59),
                                               finished(5, exitCode: 1, minutesAgo: 10), finished(6, exitCode: 125, minutesAgo: 59)]) == 2,
              "The panel counts failures of the last hour, not successes, older failures or the kills and stops a Cancel leaves")
    var tagged = stateJob(1, "running")
    tagged.resources = JobResources(prediction: ResourcePrediction(memoryBytes: 1, cpuCores: 1, durationSeconds: nil, samples: 0, confidence: "low", source: "family"),
        observed: nil, decision: nil, learning: JobLearningReference(id: "a", label: "Go build", reason: "", operation: "tests", features: ["flag:--race"]))
    try check(tagged.tags == ["Go build", "tests", "flag:--race", "Fixture", "main"], "A row shows its learned operation and parameters: \(tagged.tags)")
    try check(["running", "paused", "held"].allSatisfy { stateJob(1, $0).isRunning }, "The daemon's active states are active jobs")
    let symbols = ["running", "held", "paused", "done", "released", "cancelled", "expired", "dropped"].map { stateJob(1, $0).symbol }
    try check(symbols == ["play.fill", "play.fill", "pause.fill", "checkmark.circle", "checkmark.circle", "xmark.circle", "xmark.circle", "xmark.circle"]
              && stateJob(1, "done", exitCode: 1).symbol == "exclamationmark.circle", "Only successful jobs get a check mark")
    var lease = stateJob(1, "released")
    lease.reason = "cancelled"
    var released = stateJob(1, "released")
    released.reason = "released"
    var holding = stateJob(1, "held")
    holding.kind = "lease"
    try check(holding.statusLabel == "Leased" && stateJob(1, "running").statusLabel == "Running"
              && stateJob(1, "queued").statusLabel == "Waiting", "A running lease says Leased, distinct from waiting reasons")
    let running = RunningQueueVersion(version: "1.2.0", bundleBuild: "120")
    func installed(_ version: String, _ build: Int) -> InstalledQueueVersion {
        InstalledQueueVersion(version: version, build: build, bundleBuild: String(build), commit: nil, tracked: true, displayVersion: "\(version) (\(build))")
    }
    try check(QueueUpdatesSettings.versionRows(running: running, installed: installed("1.2.0", 120)).map(\.0) == ["Version"]
              && QueueUpdatesSettings.versionRows(running: running, installed: nil).map(\.0) == ["Version"]
              && QueueUpdatesSettings.versionRows(running: running, installed: installed("1.3.0", 130)).map(\.0) == ["Running app", "Installed controller"]
              && QueueUpdatesSettings.versionRows(running: running, installed: installed("1.2.0", 121)).count == 2,
              "About shows one version when app and controller agree and both when they differ")
    try check(lease.symbol == "xmark.circle" && released.symbol == "checkmark.circle" && stateJob(1, "stashed").isWaiting, "A cancelled lease gets a cross and a stashed job waits")
}

// The policy switch alone neither activates the app nor shows the window; the coordinator does all three.
@MainActor func checkMainWindowActivation(_ coordinator: WindowCoordinator, _ check: (Bool, String) throws -> Void) throws {
    let application = NSApplication.shared
    application.setActivationPolicy(.accessory)
    coordinator.show(.system)
    let window = coordinator.mainWindow
    try check(application.activationPolicy() == .regular && window?.isVisible == true && coordinator.shell.destination == .system,
              "Opening the main window adds the Dock icon and shows the requested section")
    window?.close()
    try check(application.activationPolicy() == .accessory && window?.isVisible == false,
              "Closing the main window removes the Dock icon")
    guard let job = coordinator.store.snapshot?.jobs.first else { throw ClientError.message("Activation check needs a fixture job") }
    coordinator.showJob(job)
    try check(coordinator.mainWindow === window && window?.isVisible == true && coordinator.shell.destination == .queue
              && coordinator.navigation.selected?.id == job.id && application.activationPolicy() == .regular,
              "A panel row reopens the same window at that job's detail")
    window?.close()
    coordinator.navigation.back()
}

// Each page is titled once, by its header: the window title stays hidden across page switches.
@MainActor func checkPageTitles(_ coordinator: WindowCoordinator, _ check: (Bool, String) throws -> Void) async throws {
    coordinator.show(.system)
    for destination in AppDestination.allCases {
        coordinator.shell.destination = destination
        // The coordinator applies the title on the next main-queue turn; wait for it instead of guessing a delay.
        let deadline = ContinuousClock.now + .seconds(5)
        func settled() -> Bool {
            coordinator.mainWindow?.titleVisibility == .hidden && coordinator.mainWindow?.title == destination.title
        }
        while !settled() && ContinuousClock.now < deadline { try await Task.sleep(for: .milliseconds(10)) }
        try check(settled(), "Every page keeps the window title hidden and names the window for the Window menu "
                  + "(\(destination)): visibility \(String(describing: coordinator.mainWindow?.titleVisibility)), "
                  + "title \(coordinator.mainWindow?.title ?? "nil"), expected \(destination.title)")
    }
    coordinator.mainWindow?.close()
}

// Chips wrap to a new row instead of running past the edge.
@MainActor func checkFlowLayout(_ check: (Bool, String) throws -> Void) throws {
    let chip = CGSize(width: 40, height: 10)
    let frames = FlowLayout.frames([chip, chip, chip, CGSize(width: 500, height: 10)], width: 100, spacing: 4)
    try check(frames.map(\.origin) == [CGPoint(x: 0, y: 0), CGPoint(x: 44, y: 0), CGPoint(x: 0, y: 14), CGPoint(x: 0, y: 28)]
              && frames.last?.width == 100, "Tag chips wrap to the next row, and an over-wide chip is clamped to the row")
}

// Settings > General and Scheduling read and write through the backend, and refuse bad values before it.
@MainActor func checkSettingsRoundTrip(_ fixture: QueueFixture, _ coordinator: WindowCoordinator,
                                       _ check: (Bool, String) throws -> Void) async throws {
    let settings = coordinator.settingsStore
    await settings.refreshLogin()
    try check(settings.loginItem == .enabled && settings.settings == nil && settings.advice == nil && fixture.reads.isEmpty,
              "General reads only the login item, never the headroom or the advice")
    await settings.refresh()
    try check(settings.settings == ResourceSettings(memory: 10, cpu: 10) && settings.advice?.action == .lower && settings.error == nil,
              "System and Scheduling read the headroom and the advice through the backend")
    // A slow headroom save never holds the login switch.
    let saving = settings.setHeadroom(.memory, percent: 10)
    let loginDuringSave = settings.setLoginItem(true)
    try check(saving != nil && loginDuringSave != nil, "The login switch works while a headroom change is in flight")
    await saving?.value
    await loginDuringSave?.value
    let before = fixture.changes.count
    try check(settings.setHeadroom(.cpu, percent: 51) == nil && settings.setHeadroom(.memory, percent: 4) == nil
              && fixture.changes.count == before && settings.error?.contains("5 to 50") == true,
              "Headroom outside 5 to 50 percent is refused before the backend")
    await settings.setHeadroom(.memory, percent: 25)?.value
    await settings.setHeadroom(.cpu, percent: 5)?.value
    try check(fixture.changes.dropFirst(before).map(\.arguments) == [["settings", "set", "headroom.memory", "25"], ["settings", "set", "headroom.cpu", "5"]]
              && settings.settings == ResourceSettings(memory: 25, cpu: 5) && settings.error == nil && settings.notice != nil,
              "Headroom changes go through settings set and are read back")
    await settings.setLoginItem(false)?.value
    try check(settings.loginItem == .notRegistered && fixture.loginItem.changes == [true, false], "Turning the login item off unregisters it")
    await settings.setLoginItem(true)?.value
    try check(settings.loginItem == .enabled && fixture.loginItem.changes == [true, false, true], "Turning the login item on registers it again")

    // Failures say what failed and keep the shown state honest.
    struct Refused: Error, LocalizedError { var errorDescription: String? { "refused" } }
    let failing = QueueSettingsStore(command: { command in
        if command.arguments.starts(with: ["settings", "set"]) { throw Refused() }
        return try await fixture.respond(command)
    }, loginItem: QueueServiceManagement.Adapter(status: { .enabled }, register: { throw Refused() }, unregister: { throw Refused() }))
    await failing.refresh()
    await failing.setHeadroom(.cpu, percent: 30)?.value
    try check(failing.error?.contains("Could not save the headroom") == true && failing.settings?.cpu == 5 && failing.notice == nil,
              "A failed headroom save says so and keeps the saved value")
    await failing.refreshLogin()
    await failing.setLoginItem(false)?.value
    try check(failing.error?.contains("Could not change the login item") == true && failing.loginItem == .enabled && !failing.isChangingLogin,
              "A failed login change says so and shows the real state")
    try check(fixture.loginItem.status == .enabled && QueueServiceManagement.Status.requiresApproval.loginWords.contains("Login Items"),
              "A pending login item says where to approve it")
}

// A row that changes section must look the same as one drawn there from the start.
@MainActor func checkFinishedRowsRedraw(_ routes: QueueAppRoutes, _ original: QueueSnapshot,
                                        _ check: (Bool, String) throws -> Void) async throws {
    func snapshot(_ state: String) -> QueueSnapshot {
        QueueSnapshot(updatedAt: state, queue: original.queue, jobs: (1...4).map { stateJob($0, state) })
    }
    func draw(_ snapshots: [QueueSnapshot]) async throws -> Data {
        let store = QueueStore(statusLoader: { throw CancellationError() }, command: { _ in Data() })
        store.snapshot = snapshots[0]
        let view = NSHostingView(rootView: QueueJobList(store: store, navigation: QueueNavigation(), app: routes))
        let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 500, height: 650), styleMask: [.titled],
                              backing: .buffered, defer: false)
        window.isReleasedWhenClosed = false
        window.contentView = view
        defer { window.close() }
        for snapshot in snapshots {
            store.snapshot = snapshot
            try await Task.sleep(for: .milliseconds(400))
            view.layoutSubtreeIfNeeded()
        }
        guard let bitmap = view.bitmapImageRepForCachingDisplay(in: view.bounds) else {
            throw ClientError.message("Cannot draw the queue list")
        }
        view.cacheDisplay(in: view.bounds, to: bitmap)
        guard let image = bitmap.tiffRepresentation else { throw ClientError.message("Cannot read the queue list drawing") }
        return image
    }
    let running = try await draw([snapshot("running")])
    let done = try await draw([snapshot("done")])
    try check(running != done, "Running and finished rows are drawn differently")
    try check(try await draw([snapshot("running"), snapshot("done")]) == done, "Finished rows stop showing as running")
    try check(try await draw([snapshot("queued"), snapshot("running")]) == running, "Started rows stop showing as queued")
}
