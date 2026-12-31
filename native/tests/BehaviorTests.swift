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
        try checkPolicyDecoding(check)
        try checkRowRulesAreGos(check)
        try checkFlowLayout(check)
        let fixture = QueueFixture(arguments: CommandLine.arguments)
        let coordinator = fixture.coordinator()
        // Switching the real Dock icon on and off in a test process often left a stale Dock tile behind after it exited.
        var requestedPolicy = NSApplication.ActivationPolicy.accessory
        coordinator.setActivationPolicy = { requestedPolicy = $0 }
        let store = coordinator.store
        guard fixture.loadError == nil, let queued = store.waiting.first, let original = store.snapshot else {
            throw ClientError.message("Native behavior tests require --fixture JSONFILE with a waiting job.")
        }
        try await checkFinishedRowsRedraw(coordinator.routes, original, check)
        try checkMainWindowActivation(coordinator, { requestedPolicy }, check)
        try await checkPageTitles(coordinator, check)
        // Its own fixture, so its recorded changes stay out of the queue checks below.
        let settingsFixture = QueueFixture(arguments: CommandLine.arguments)
        try await checkSettingsRoundTrip(settingsFixture, settingsFixture.coordinator(), check)
        let navigation = QueueNavigation()
        let paused = QueueSnapshot(updatedAt: original.updatedAt,
            queue: try Golden.queue("pausedByRestart", limit: original.queue.limit, running: 0, waiting: original.queue.waiting), jobs: original.jobs)
        fixture.snapshot = paused
        store.snapshot = paused
        await store.dispatch(.resume)?.value
        try check(fixture.changes == [.resume] && store.notice == QueueFixture.message(for: .resume) && store.error == nil && !store.isMutating,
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
        measured.actions = JobActions(cancel: queued.actions.cancel, last: queued.actions.last, next: queued.actions.next, openLog: queued.actions.openLog, pause: queued.actions.pause, resume: queued.actions.resume, start: .fixture(false, confirm: JobActions.fixtureConfirm))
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
        try check(!decoded.actions.start.enabled && !QueueAction.start(decoded).isAllowed(in: nil),
                  "Native decoding preserves explicit start denial")
        store.snapshot = QueueSnapshot(updatedAt: original.updatedAt, queue: original.queue, jobs: [measured])
        navigation.request(.start, job: queued)
        try check(navigation.unavailability(in: store) != nil && navigation.confirm(in: store) == nil,
                  "Start confirmation rechecks explicit permission")
        store.snapshot = original
        navigation.decline()
        // The controller decides what is allowed and what is shown; the app asks each job's and the queue's action states.
        guard let movable = original.jobs.first(where: { $0.actions.next.enabled && $0.actions.cancel.enabled }),
              let running = original.jobs.first(where: { $0.state == "running" }) else {
            throw ClientError.message("The fixture needs a movable waiting job and a running job.")
        }
        for job in original.jobs {
            try check(QueueAction.next(job).isAllowed(in: original) == job.actions.next.enabled
                && QueueAction.last(job).isAllowed(in: original) == job.actions.last.enabled
                && QueueAction.start(job).isAllowed(in: original) == job.actions.start.enabled
                && QueueAction.cancel(job).isAllowed(in: original) == job.actions.cancel.enabled,
                "Job \(job.id) actions follow the controller's states")
            try check(!job.actions.next.visible || job.actions.next.enabled, "A control the controller shows is one it allows")
            if job.actions.start.enabled { try check(job.actions.start.confirm != nil, "A start the controller allows carries its confirmation") }
        }
        try check(!QueueAction.next(running).isAllowed(in: nil) && QueueAction.cancel(running).isAllowed(in: nil), "A running job offers Cancel only")
        func snapshot(_ variant: String) throws -> QueueSnapshot {
            QueueSnapshot(updatedAt: original.updatedAt, queue: try Golden.queue(variant), jobs: [movable])
        }
        let pausedQueue = try snapshot("pausedByRestart")
        let drainingQueue = try snapshot("draining")
        let untrustedQueue = try snapshot("invalidDrainFile")
        var activeQueue = original
        activeQueue.scheduler = QueueScheduler(mode: .fixed, available: true, reason: "", updatedAt: nil, host: nil)
        try check(QueueAction.resume.isAllowed(in: pausedQueue), "Resume is allowed on a paused queue")
        try check(!QueueAction.resume.isAllowed(in: activeQueue), "Resume is refused on a running queue")
        try check(!QueueAction.resume.isAllowed(in: nil), "Resume is refused without a snapshot")
        for choice in original.queue.actions.limit.choices {
            try check(QueueAction.limit(choice.value).isAllowed(in: original) == choice.enabled, "Limit \(choice.value) follows the controller's choices")
        }
        try check(!QueueAction.limit(0).isAllowed(in: original) && !QueueAction.limit(9).isAllowed(in: original), "A limit the controller does not list is refused")
        try check(!QueueAction.limit(3).isAllowed(in: nil), "Limit is refused without a snapshot")
        for choice in original.queue.actions.scheduling.choices {
            try check(QueueAction.scheduling(choice.value).isAllowed(in: original) == choice.enabled, "Scheduling \(choice.value) follows the controller's choices")
        }
        for choice in original.queue.actions.drain.choices {
            try check(QueueAction.drain(minutes: choice.value).isAllowed(in: activeQueue), "Drain for \(choice.label) is offered")
        }
        try check(QueueAction.drain(minutes: 60).isAllowed(in: drainingQueue), "A new drain replaces the end time of an active one")
        try check(!QueueAction.drain(minutes: 45).isAllowed(in: activeQueue), "Drain refuses a duration outside the controller's list")
        try check(!QueueAction.drain(minutes: 60).isAllowed(in: nil), "Drain is refused without a snapshot")
        try check(QueueAction.undrain.isAllowed(in: drainingQueue), "Stop draining is allowed while draining")
        try check(QueueAction.undrain.isAllowed(in: untrustedQueue), "Undrain removes a drain file the daemon cannot trust")
        try check(!QueueAction.undrain.isAllowed(in: activeQueue) && !QueueAction.undrain.isAllowed(in: nil), "Undrain is refused without a drain")
        func drained(until: String? = nil, error: String? = nil) throws -> QueueSnapshot {
            var queue = try Golden.queue("draining")
            queue.drainUntil = until
            queue.drainError = error
            return QueueSnapshot(updatedAt: original.updatedAt, queue: queue, jobs: [movable])
        }
        let effect = original.queue.actions.drain.effect
        // One in the morning, so an hour later is the same day and 23 hours later is the next.
        let morning = Calendar.current.startOfDay(for: Date(timeIntervalSince1970: 1_800_000_000)).addingTimeInterval(3600)
        for hours in [1.0, 23.0, 72.0] {
            let until = morning.addingTimeInterval(hours * 3600)
            let time = until.formatted(date: .omitted, time: .shortened)
            let end = [1.0: time, 23.0: "tomorrow \(time)"][hours] ?? until.formatted(date: .abbreviated, time: .shortened)
            try check(drainBanner(try drained(until: ISO8601DateFormatter().string(from: until)).queue, now: morning) == "Draining until \(end). \(effect)",
                      "The drain banner shows when intake reopens, \(hours) hours ahead")
        }
        try check(drainBanner(try drained(error: "Invalid drain file").queue) == "Invalid drain file", "An untrusted drain file shows its problem")
        try check(drainBanner(try drained(until: "soon").queue) == "Draining until soon. \(effect)", "An unreadable end time is shown as reported")
        let sent: [(QueueAction, [String], Bool)] = [
            (.next(movable), ["next", "\(movable.id)", "--json"], false),
            (.last(movable), ["last", "\(movable.id)", "--json"], false),
            (.move([movable, running], toFront: true), ["next", "\(movable.id)", "\(running.id)", "--json"], false),
            (.move([movable], toFront: false), ["last", "\(movable.id)", "--json"], false),
            (.start(movable), ["start", "\(movable.id)", "--json"], true),
            (.cancel(movable), ["cancel", "\(movable.id)", "--json"], true),
            (.resume, ["resume", "--json"], false),
            (.drain(minutes: 30), ["drain", "--for", "30m", "--json"], false),
            (.drain(minutes: 120), ["drain", "--for", "120m", "--json"], false),
            (.undrain, ["undrain", "--keep-paused", "--json"], false),
            (.limit(3), ["limit", "3", "--json"], false),
            (.scheduling(.fixed), ["scheduling", "fixed", "--json"], false)]
        for (action, arguments, confirms) in sent {
            try check(action.command.arguments == arguments, "\(action.name) sends its controller arguments")
            try check((action.confirmation != nil) == confirms, "\(action.name) confirmation need")
        }
        for kind in [QueueConfirmationKind.start, .cancel] {
            try check(kind.action(for: movable).confirmation == kind && kind.action(for: movable).name == kind.rawValue,
                      "\(kind.rawValue) confirmation builds the matching action")
        }
        for toFront in [true, false] {
            try check(QueueAction.move([movable], toFront: toFront).isAllowed(in: original)
                      && !QueueAction.move([movable, running], toFront: toFront).isAllowed(in: original)
                      && !QueueAction.move([], toFront: toFront).isAllowed(in: original),
                      "Moving several jobs needs at least one, all of them movable")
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
        let summary = try Golden.queue("daemonWithoutLanes", limit: 1, running: 2, waiting: 3)
        let snapshot = QueueSnapshot(updatedAt: "fixture", queue: summary, jobs: [])
        let presentation = QueueStatusPresentation(snapshot: snapshot, error: nil)
        try check(presentation.title == "2 · 3" && presentation.accessibilityLabel == "Agent Queue, 2 running, 3 waiting",
                  "Status item preserves running and waiting counts and accessibility")
        func mark(_ variant: String, running: Int = 2, error: String? = nil) throws -> QueueStatusPresentation {
            QueueStatusPresentation(snapshot: QueueSnapshot(updatedAt: "fixture", queue: try Golden.queue(variant, limit: 1, running: running, waiting: 3), jobs: []), error: error)
        }
        try check(presentation.mark == .running && (try mark("empty", running: 0)).mark == .idle
            && (try mark("draining")).mark == .draining && (try mark("pausedByRestart")).mark == .paused
            && (try mark("pausedByRestart", error: "Fixture error")).mark == .attention,
                  "Status mark follows the controller's state, and unavailable when the read failed")
        try check((try mark("pausedByRestart")).title == "2 · 3"
            && (try mark("pausedByRestart")).accessibilityLabel == "Agent Queue, paused, 2 running, 3 waiting"
            && (try mark("draining")).accessibilityLabel == "Agent Queue, draining, 2 running, 3 waiting",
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
    try check(variants["pausedByRestart"]?.queue.pausedText?.isEmpty == false && variants["pausedWithPublishedLanes"]?.queue.pausedText?.isEmpty == false
        && variants["pausedByRestart"]?.queue.pausedText != variants["pausedWithPublishedLanes"]?.queue.pausedText && variants["draining"]?.queue.pausedText == nil,
              "The paused banner is the controller's, and tells a restart pause from an operator pause")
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
        try check(learned.tags.map(\.text).prefix(3) == ["Browser tests", "flag:--headed", "scope:subset"] && learned.tags.first?.accent == true,
                  "A row shows the controller's tags, the learned group first and accented: \(learned.tags)")
        try check(snapshot.queue.activeText.hasPrefix("1 running · 1 lease"), "The pill shows the controller's count line: \(snapshot.queue.activeText)")
    }
    var older = snapshot
    older.lanes = nil
    older.plugins = nil
    let reencoded = try JSONDecoder().decode(QueueSnapshot.self, from: JSONEncoder().encode(older))
    try check(reencoded.lanes == nil && !reencoded.hasSameContent(as: snapshot), "Lane changes are visible to refresh comparison")
}

/// A job as the controller reports it, with the word and tone the test says it gave.
private func stateJob(_ id: Int, _ state: String, exitCode: Int? = nil, word: String = "Word", tone: QueueTone = .neutral,
                      icon: JobIcon = .stopped, list: JobList = .finished) -> QueueJob {
    QueueJob(id: id, state: state, title: "Job \(id)", project: "Fixture", branch: "main", directory: "/fixture",
        executable: "test", priority: 0, queuePosition: nil, submittedAt: nil, startedAt: nil, finishedAt: nil,
        exitCode: exitCode, logPath: "", phase: state.capitalized, statusWord: word, tone: tone, icon: icon, list: list, actions: .fixture())
}

func checkJobStates(_ check: (Bool, String) throws -> Void) throws {
    // The glyph is the controller's icon; the app maps it to a symbol and decides nothing else.
    let symbols = JobIcon.allCases.map { stateJob(1, "x", icon: $0).symbol }
    try check(symbols == ["play.fill", "pause.fill", "clock", "exclamationmark.circle", "checkmark.circle", "xmark.circle"],
              "Each controller icon has one symbol: \(symbols)")
    try check(stateJob(1, "stashed", icon: .waiting, list: .waiting).isWaiting && stateJob(1, "held", icon: .running, list: .running).isRunning
              && !stateJob(1, "done").isWaiting && !stateJob(1, "done").isRunning, "A job is in the list the controller names")
    let running = RunningQueueVersion(version: "1.2.0", bundleBuild: "120")
    func installed(_ version: String, _ build: Int) -> InstalledQueueVersion {
        InstalledQueueVersion(version: version, build: build, bundleBuild: String(build), commit: nil, tracked: true, displayVersion: "\(version) (\(build))")
    }
    try check(QueueUpdatesSettings.versionRows(running: running, installed: installed("1.2.0", 120)).map(\.0) == ["Version"]
              && QueueUpdatesSettings.versionRows(running: running, installed: nil).map(\.0) == ["Version"]
              && QueueUpdatesSettings.versionRows(running: running, installed: installed("1.3.0", 130)).map(\.0) == ["Running app", "Installed controller"]
              && QueueUpdatesSettings.versionRows(running: running, installed: installed("1.2.0", 121)).count == 2,
              "About shows one version when app and controller agree and both when they differ")
}

// The policy switch alone neither activates the app nor shows the window; the coordinator does all three.
@MainActor func checkMainWindowActivation(_ coordinator: WindowCoordinator, _ requestedPolicy: () -> NSApplication.ActivationPolicy,
                                          _ check: (Bool, String) throws -> Void) throws {
    coordinator.show(.system)
    let window = coordinator.mainWindow
    try check(requestedPolicy() == .regular && window?.isVisible == true && coordinator.shell.destination == .system,
              "Opening the main window adds the Dock icon and shows the requested section")
    window?.close()
    try check(requestedPolicy() == .accessory && window?.isVisible == false,
              "Closing the main window removes the Dock icon")
    guard let job = coordinator.store.snapshot?.jobs.first else { throw ClientError.message("Activation check needs a fixture job") }
    coordinator.showJob(job)
    try check(coordinator.mainWindow === window && window?.isVisible == true && coordinator.shell.destination == .queue
              && coordinator.navigation.selected?.id == job.id && requestedPolicy() == .regular,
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
    try check(settings.settings == QueueFixture.previewSettings && settings.advice?.action == .lower && settings.error == nil,
              "System and Scheduling read the headroom and the advice through the backend")
    // A slow headroom save never holds the login switch.
    let saving = settings.setHeadroom(.memory, percent: 10)
    let loginDuringSave = settings.setLoginItem(true)
    try check(saving != nil && loginDuringSave != nil, "The login switch works while a headroom change is in flight")
    await saving?.value
    await loginDuringSave?.value
    let before = fixture.changes.count
    try check(settings.setHeadroom(.cpu, percent: 51) == nil && settings.setHeadroom(.memory, percent: 4) == nil
              && fixture.changes.count == before && settings.error == QueueFixture.previewSettings.range.memoryError,
              "Headroom outside 5 to 50 percent is refused before the backend")
    await settings.setHeadroom(.memory, percent: 25)?.value
    await settings.setHeadroom(.cpu, percent: 5)?.value
    try check(fixture.changes.dropFirst(before).map(\.arguments) == [["settings", "set", "headroom.memory", "25", "--json"], ["settings", "set", "headroom.cpu", "5", "--json"]]
              && settings.settings == ResourceSettings(memory: 25, cpu: 5, range: QueueFixture.previewSettings.range) && settings.error == nil && settings.notice != nil,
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
        QueueSnapshot(updatedAt: state, queue: original.queue, jobs: (1...4).map { stateJob($0, state, word: state == "running" ? "Running" : "Succeeded", tone: state == "running" ? .positive : .neutral,
            icon: state == "running" ? .running : .succeeded, list: state == "running" ? .running : .finished) })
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

/// What the app refuses to understand from the controller, and what a confirmation keeps when the job moves on.
func checkPolicyDecoding(_ check: (Bool, String) throws -> Void) throws {
    let snapshot = try JSONDecoder().decode(QueueSnapshot.self, from: Golden.data("queue"))
    guard let running = snapshot.jobs.first(where: { $0.state == "running" }), let waiting = snapshot.jobs.first(where: { $0.actions.start.enabled }) else {
        throw ClientError.message("The fixture needs a running and a waiting job.")
    }
    // A confirmation opened on a waiting job keeps its words after the job started: the panel still has a title, a body and buttons.
    for kind in [QueueConfirmationKind.start, .cancel] {
        let confirm = kind.confirm(for: running)
        try check(!confirm.title.isEmpty && !confirm.body.isEmpty && !confirm.action.isEmpty && !confirm.decline.isEmpty,
                  "\(kind.rawValue): a job that moved on still carries the confirmation's words")
    }
    try check(QueueConfirmationKind.start.reason(for: running).isEmpty == false && !QueueConfirmationKind.start.action(for: running).isAllowed(in: snapshot)
              && QueueConfirmationKind.start.confirm(for: waiting) == waiting.actions.start.confirm,
              "A confirmation that can no longer proceed says why, in the controller's words")
    func mutated(_ edit: (inout [String: Any]) -> Void) throws -> Data {
        var object = try JSONSerialization.jsonObject(with: Golden.data("queue")) as? [String: Any] ?? [:]
        edit(&object)
        return try JSONSerialization.data(withJSONObject: object)
    }
    func refused(_ edit: @escaping (inout [String: Any]) -> Void) throws -> Bool {
        (try? JSONDecoder().decode(QueueSnapshot.self, from: mutated(edit))) == nil
    }
    func editJobs(_ edit: @escaping (inout [String: Any]) -> Void) -> (inout [String: Any]) -> Void {
        { object in
            var jobs = object["jobs"] as? [[String: Any]] ?? []
            var first = jobs.removeFirst()
            edit(&first)
            object["jobs"] = [first] + jobs
        }
    }
    try check(try refused(editJobs { job in
        var actions = job["actions"] as? [String: Any] ?? [:]
        var start = actions["start"] as? [String: Any] ?? [:]
        start["confirm"] = nil
        actions["start"] = start
        job["actions"] = actions
    }), "A job without its start confirmation is refused")
    try check(try refused(editJobs { job in
        var actions = job["actions"] as? [String: Any] ?? [:]
        var next = actions["next"] as? [String: Any] ?? [:]
        next["enabled"] = false
        next["reason"] = nil
        actions["next"] = next
        job["actions"] = actions
    }), "A refused action without its reason is refused")
    try check(try refused { object in
        var queue = object["queue"] as? [String: Any] ?? [:]
        var actions = queue["actions"] as? [String: Any] ?? [:]
        var scheduling = actions["scheduling"] as? [String: Any] ?? [:]
        scheduling["choices"] = [["enabled": true, "label": "Turbo", "value": "turbo"]]
        actions["scheduling"] = scheduling
        queue["actions"] = actions
        object["queue"] = queue
    }, "A scheduling mode the app does not know is refused, not dropped")
    try check(try refused { object in
        var scheduler = object["scheduler"] as? [String: Any] ?? [:]
        scheduler["pressure"] = nil
        object["scheduler"] = scheduler
    }, "A measured host without its pressure word is refused")
    if let scheduler = snapshot.scheduler, let host = scheduler.host {
        try check(host.summary(pressure: scheduler.pressure?.word).hasPrefix(scheduler.pressure?.word ?? "?"),
                  "VoiceOver reads the controller's pressure word")
    }
    let range = #"{"cpuError":"c","max":5,"memoryError":"m","min":50,"text":"t"}"#
    try check((try? JSONDecoder().decode(ResourceSettings.Range.self, from: Data(range.utf8))) == nil, "A headroom range that runs backwards is refused")
}

// The row follows Go's rules instead of working them out: Open log from `actions.openLog`, the "over ~" segment from
// `elapsedTone` and the status word in the detail line from `statusInLine`.
func checkRowRulesAreGos(_ check: (Bool, String) throws -> Void) throws {
    let snapshot = try JSONDecoder().decode(QueueSnapshot.self, from: Golden.data("queue"))
    guard let plain = snapshot.jobs.first(where: { $0.state == "running" }), let lease = snapshot.jobs.first(where: \.isLease),
          let finished = snapshot.jobs.first(where: { $0.list == .finished }) else {
        throw ClientError.message("The fixture needs a running job, a lease and a finished job.")
    }
    try check(plain.detailLineStatusWord == nil && lease.detailLineStatusWord == lease.statusWord && finished.detailLineStatusWord == finished.statusWord,
              "The detail line names the status exactly when Go's statusInLine says so")
    try check(plain.runsOverEstimate == (plain.elapsedTone != .neutral) && finished.runsOverEstimate == (finished.elapsedTone != .neutral),
              "The over-estimate segment follows Go's elapsed tone")
    var edited = plain
    edited.elapsedTone = .neutral
    var late = plain
    late.elapsedTone = .caution
    try check(!edited.runsOverEstimate && late.runsOverEstimate, "A caution tone reads over the estimate, a neutral one does not")
    try check(finished.showsOpenLogButton == finished.actions.openLog.visible && !plain.showsOpenLogButton,
              "Open log shows exactly when Go shows the action, and a running job has none")
    var withLog = finished
    withLog.actions = JobActions(cancel: finished.actions.cancel, last: finished.actions.last, next: finished.actions.next,
                                 openLog: .fixture(true), pause: finished.actions.pause, resume: finished.actions.resume, start: finished.actions.start)
    try check(withLog.showsOpenLogButton, "An allowed Open log shows the button")
    // Pause and Resume follow Go the same way: a running job shows Pause, a paused one Resume, and the action sends Go's command.
    var paused = plain
    paused.actions = JobActions(cancel: plain.actions.cancel, last: plain.actions.last, next: plain.actions.next, openLog: plain.actions.openLog,
                                pause: .fixture(false), resume: .fixture(true), start: plain.actions.start)
    try check(plain.showsPauseButton == plain.actions.pause.visible && plain.showsPauseButton && !plain.showsResumeButton,
              "A running job shows Pause, as Go says, and not Resume")
    try check(paused.showsResumeButton && !paused.showsPauseButton, "A paused job shows Resume and not Pause")
    try check(!finished.showsPauseButton && !finished.showsResumeButton && !lease.showsPauseButton && !lease.showsResumeButton,
              "A finished job and a lease offer neither")
    try check(QueueAction.pauseJob(plain).isAllowed(in: snapshot) == plain.actions.pause.enabled
              && QueueAction.resumeJob(paused).isAllowed(in: snapshot) && !QueueAction.resumeJob(plain).isAllowed(in: snapshot),
              "Pause and Resume are allowed exactly when Go's action is enabled")
    try check(QueueAction.pauseJob(plain).command == .jobAction("pause-job", id: plain.id)
              && QueueAction.resumeJob(paused).command == .jobAction("resume-job", id: paused.id),
              "Pause and Resume send the controller's pause-job and resume-job")
    try check(QueueAction.pauseJob(plain).confirmation == nil && QueueAction.resumeJob(paused).confirmation == nil, "Neither asks for confirmation")
}
