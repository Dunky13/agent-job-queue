@testable import AgentQueueCore
import AppKit
import Foundation
import SwiftUI

// A queued layout event reproduces the status item's asynchronous AppKit reflow
// without moving the system pointer or changing any production controller.
@MainActor
final class BootstrapFixtureApplication: NSApplication {
    var pendingStatusLayout: (() -> Void)?
    private(set) var statusLayoutUpdates = 0

    override func sendEvent(_ event: NSEvent) {
        if event.type == .applicationDefined, event.subtype.rawValue == 71, let update = pendingStatusLayout {
            pendingStatusLayout = nil
            update()
            statusLayoutUpdates += 1
        } else {
            super.sendEvent(event)
        }
    }
}

// Names the last step reached (a check, a snapshot or a delivered key) for the off-main deadline, which cannot read main-actor state.
final class BootstrapFixtureProgress: @unchecked Sendable {
    private let lock = NSLock()
    private var last = "launch"
    private var mainTurn = "no main-thread turn recorded"
    func record(_ name: String) { lock.withLock { last = name } }
    func recordMainTurn(_ state: String) { lock.withLock { mainTurn = state } }
    var latest: String { lock.withLock { last } }
    var latestMainTurn: String { lock.withLock { mainTurn } }
}

// A distinct process with a disposable HOME drives the real delegate and window.
// Setup is an injected closure; normal startup uses --fixture throughout.
@MainActor
final class BootstrapUIFixtureDelegate: NSObject, NSApplicationDelegate {
    private var production: AppDelegate?
    private var checks: [String: Bool] = [:]
    private var pictures: [(String, Data)] = []
    private let output: URL
    private let temporary: URL
    private let progress = BootstrapFixtureProgress()

    init(output: URL, temporary: URL) { self.output = output; self.temporary = temporary }

    // Armed once IconServices is ready, so the scenario deadlines never include that OS latency.
    private func armWatchdogs() {
        let watchdog = Timer(timeInterval: 45, target: self, selector: #selector(timedOut(_:)), userInfo: nil, repeats: false)
        RunLoop.main.add(watchdog, forMode: .common)
        // The timer above cannot fire while the main thread is blocked (a stuck render or
        // AppKit wait), so a second deadline off the main thread fails loudly instead.
        let progress = progress
        let evidence = output.path
        // Records what the main thread looked like at its last turn, for when sampling fails.
        let turns = Timer(timeInterval: 0.25, repeats: true) { [progress] _ in
            MainActor.assumeIsolated {
                progress.recordMainTurn("modalWindow=\(NSApp.modalWindow != nil) keyWindow.attachedSheet=\(NSApp.keyWindow?.attachedSheet != nil) runLoopMode=\(RunLoop.main.currentMode?.rawValue ?? "none") uptime=\(Int(ProcessInfo.processInfo.systemUptime))")
            }
        }
        RunLoop.main.add(turns, forMode: .common)
        DispatchQueue.global().asyncAfter(deadline: .now() + 50) {
            FileHandle.standardError.write(Data("Bootstrap UI fixture blocked the main thread past its deadline. Last step reached: \(progress.latest). Last main-thread turn: \(progress.latestMainTurn); now uptime=\(Int(ProcessInfo.processInfo.systemUptime))\n".utf8))
            Self.printStallSample(of: getpid(), evidence: evidence)
            _exit(EXIT_FAILURE)
        }
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        Task {
            do {
                progress.record("warming IconServices")
                _ = try await warmIconServices(fixture: "Bootstrap UI fixture")
                progress.record("IconServices ready")
                armWatchdogs()
                try await verify(notification)
                try writeReport()
                NSApp.terminate(nil)
            } catch {
                if let window = production?.setupWindow { try? snapshot(window, name: "failure") }
                try? writeReport(error: error.localizedDescription)
                FileHandle.standardError.write(Data("Bootstrap UI fixture failed: \(error.localizedDescription)\n".utf8))
                production?.applicationWillTerminate(notification)
                exit(EXIT_FAILURE)
            }
        }
    }

    // Samples this process so the blocked main thread's frames reach the log, and keeps the full
    // capture in the evidence directory. Symbolication on a cold runner takes tens of seconds, so
    // each tool gets its own wait. Nothing outside this process can end it: the fixture's 45-second
    // timer lives on the blocked main thread and the step only has the 20-minute job limit.
    // Tries sudo first (it also works when task_for_pid is restricted; -n fails fast without it).
    nonisolated private static func printStallSample(of pid: Int32, evidence: String) {
        let samplePath = evidence + "/stall-sample.txt", spindumpPath = evidence + "/stall-spindump.txt"
        let sample = [String(pid), "1", "-mayDie", "-file", samplePath]
        let attempts: [(String, [String], Int, String)] = [
            ("/usr/bin/sudo", ["-n", "/usr/bin/sample"] + sample, 60, samplePath),
            ("/usr/bin/sample", sample, 60, samplePath),
            ("/usr/bin/sudo", ["-n", "/usr/sbin/spindump", String(pid), "1", "-file", spindumpPath], 60, spindumpPath),
        ]
        for (tool, arguments, seconds, path) in attempts {
            try? FileManager.default.removeItem(atPath: path)
            let said = run(tool, arguments, seconds: seconds)
            FileHandle.standardError.write(Data("\(tool) \(arguments.prefix(3).joined(separator: " ")): \(said)\n".utf8))
            if let text = try? String(contentsOfFile: path, encoding: .utf8), !text.isEmpty {
                FileHandle.standardError.write(Data((text.split(separator: "\n", omittingEmptySubsequences: false).prefix(400).joined(separator: "\n") + "\n").utf8))
                return
            }
        }
        FileHandle.standardError.write(Data("No stack capture was written.\n".utf8))
    }

    nonisolated private static func run(_ tool: String, _ arguments: [String], seconds: Int) -> String {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: tool)
        process.arguments = arguments
        let log = Pipe()
        process.standardOutput = log
        process.standardError = log
        guard (try? process.run()) != nil else { return "could not start" }
        let deadline = Date().addingTimeInterval(TimeInterval(seconds))
        while process.isRunning && Date() < deadline { Thread.sleep(forTimeInterval: 0.05) }
        if process.isRunning {
            process.terminate()
            return "still running after \(seconds) seconds and was stopped"
        }
        let output = String(decoding: log.fileHandleForReading.availableData, as: UTF8.self)
        return "exited \(process.terminationStatus): \(output.split(separator: "\n").prefix(3).joined(separator: " | "))"
    }

    @objc private func timedOut(_ timer: Timer) {
        let reached = progress.latest
        FileHandle.standardError.write(Data("Bootstrap UI fixture exceeded its 45-second deadline. Last step reached: \(reached)\n".utf8))
        try? writeReport(error: "Bootstrap UI fixture exceeded its 45-second deadline. Last step reached: \(reached)")
        production?.applicationWillTerminate(Notification(name: NSApplication.willTerminateNotification))
        exit(EXIT_FAILURE)
    }

    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        production?.applicationShouldTerminate(sender) ?? .terminateNow
    }

    func applicationWillTerminate(_ notification: Notification) { production?.applicationWillTerminate(notification) }

    private func check(_ condition: Bool, _ name: String) throws {
        checks[name] = condition
        progress.record(name)
        print("\(condition ? "PASS" : "FAIL") \(name)")
        if !condition { throw ClientError.message(name) }
    }

    private func waitUntil(_ state: String = "the expected state", _ predicate: () async -> Bool) async throws {
        let deadline = ProcessInfo.processInfo.systemUptime + 8
        while !(await predicate()) {
            guard ProcessInfo.processInfo.systemUptime < deadline else {
                throw ClientError.message("Bootstrap UI fixture did not reach \(state). Phase: \(String(describing: production?.bootstrap?.phase)); output: \(production?.bootstrap?.output ?? "no model")")
            }
            try await Task.sleep(for: .milliseconds(10))
        }
    }

    private func verify(_ notification: Notification) async throws {
        guard CommandLine.arguments.contains("--fixture"),
              let privateHome = ProcessInfo.processInfo.environment["HOME"],
              URL(fileURLWithPath: privateHome).deletingLastPathComponent().standardizedFileURL == temporary.standardizedFileURL,
              ProcessInfo.processInfo.environment["CFFIXED_USER_HOME"] == privateHome else {
            throw ClientError.message("UI fixture requires --fixture, a temporary HOME and CFFIXED_USER_HOME from its runner.")
        }
        if CommandLine.arguments.contains("--quit-mutation") {
            try await verifyQuitMutation(notification)
            return
        }
        if CommandLine.arguments.contains("--supervised-quit") {
            try await verifySupervisedQuit(notification)
            return
        }
        if CommandLine.arguments.contains("--unknown-requirement") {
            try await verifyUnknownRequirement(notification)
            return
        }
        if CommandLine.arguments.contains("--drag-and-drop") {
            try await verifyDragAndDropLaunch(notification)
            return
        }
        if CommandLine.arguments.contains("--cancellable-wait") {
            try await verifyCancellableWait(notification)
            return
        }
        if CommandLine.arguments.contains("--silent-recovery") {
            try await verifySilentRecovery(notification)
            return
        }
        if CommandLine.arguments.contains("--approved-repair") {
            try await verifyApprovedRepair(notification)
            return
        }
        if CommandLine.arguments.contains("--preflight-summary") {
            try await verifyPreflight(notification)
            return
        }
        let fixture = try BootstrapFixture(parent: temporary)
        let executor = BootstrapExecutorFixture(fixture)
        let delegate = AppDelegate(environment: fixture.environment) { request, output in
            try await executor.execute(request, output: output)
        }
        production = delegate
        delegate.applicationDidFinishLaunching(notification)
        let startup = try checkStartup(delegate)
        let item = startup.statusItem
        try await waitUntil { await executor.isHeld && delegate.bootstrap?.output.contains("Preparing") == true }
        guard let model = delegate.bootstrap else { throw ClientError.message("Production startup did not start") }
        try check(model.phase == .installing && delegate.setupWindow == nil && delegate.coordinator == nil,
            "Fresh launch prepares behind the menu without starting an unverified queue")
        try check(!delegate.applicationShouldHandleReopen(NSApp, hasVisibleWindows: false) && delegate.setupWindow == nil,
            "Reopen during preparation stays in the menu bar")
        try await checkNeutralStartup(startup, "Fresh launch shows only Starting… behind the plain icon, with no setup wording or window")
        try snapshotStartup(startup, name: "01-preparing")
        await executor.release()
        try await waitUntil { model.phase == .failed }
        try await waitUntil { startup.menu.items.contains { $0.title == "Retry" && !$0.isHidden } }
        try check(delegate.setupWindow == nil && model.output.contains("Fixture service could not start") && delegate.coordinator == nil &&
            delegate.applicationShouldTerminate(NSApp) == .terminateNow && startup.menu.items.contains { $0.title == "Retry" && !$0.isHidden },
            "Failure stays in the menu with its diagnostic, Retry and Quit")
        try check(startup.menu.items[0].title == model.message && !startup.menu.items[1].isHidden,
            "Setup wording and the diagnostic appear in the menu only after an actual failure")
        try snapshotStartup(startup, name: "02-failure-retry")
        // Invoke the production native menu action, without a setup confirmation.
        guard let retry = startup.menu.items.first(where: { $0.title == "Retry" }) else { throw ClientError.message("Retry missing") }
        startup.menu.performActionForItem(at: startup.menu.index(of: retry))
        try await waitUntil { await executor.isHeld }
        try check(model.phase == .installing && delegate.setupWindow == nil,
            "Menu Retry starts automatic recovery without a wizard or confirmation")
        await executor.release()
        try await waitUntil { model.phase == .complete }
        let requests = await executor.requests
        try check(requests.count == 2 && requests.allSatisfy { $0.arguments == ["install", "--app-bundle", fixture.environment.app.path, "--repair-and-continue"] },
            "Ordinary retry retains the backend automatic recovery contract")
        try await checkReady(delegate, startup: startup, item: item)
    }

    /// Preparation in progress shows only the plain icon and a neutral line: no setup wording, output or recovery items.
    /// The wait for running jobs (a migration from an older version) adds one reason line and Stop waiting.
    private func checkNeutralStartup(_ startup: QueueStartupMenuBarController, _ name: String, waiting: Bool = false) async throws {
        let line = waiting ? QueueStartupMenuBarController.waitingLine : "Starting…"
        try await waitUntil("the neutral startup menu") { startup.menu.items.first?.title == line && startup.menu.items[1].isHidden }
        let stop = startup.menu.items.first { $0.title == "Stop waiting" }
        try check(startup.statusItem.button?.title == "" && startup.menu.items.dropFirst(2).filter {
            ["Retry", "Open Applications", "Download Agent Queue…"].contains($0.title)
        }.allSatisfy(\.isHidden) && NSApp.windows.allSatisfy { !$0.isVisible || $0 === startup.statusItem.button?.window }
            && (stop.map { $0.isHidden != waiting && $0.isEnabled == waiting } ?? false)
            && !line.localizedCaseInsensitiveContains("setup"), name)
    }

    private func checkStartup(_ delegate: AppDelegate) throws -> QueueStartupMenuBarController {
        guard let startup = delegate.startupMenuBarController else { throw ClientError.message("Immediate startup menu missing") }
        try check(startup.statusItem.isVisible && startup.statusItem.button != nil && startup.statusItem.menu === startup.menu &&
            delegate.coordinator == nil && delegate.setupWindow == nil,
            "Ordinary launch presents its menu bar immediately, before background preparation")
        try check(startup.menu.items.contains { $0.title == "Quit Agent Queue" } &&
            !startup.menu.items.contains { $0.title == QueueAppAction.openWindow.title },
            "Startup menu offers Quit and no unready queue mutations")
        return startup
    }

    /// The app that finished starting is the stand-in one, and nothing has asked it to change anything.
    private func runsFixture(_ coordinator: WindowCoordinator?) -> Bool {
        guard let launched = QueueFixture.launched else { return false }
        return coordinator === launched.coordinator && launched.fixture.changes.isEmpty
    }

    /// A helper start that failed shows its reason and Retry in the status item's menu, and nothing otherwise.
    private func verifyHelperItems(_ controller: QueueMenuBarController) async throws {
        let launches = HelperLaunchCounter()
        let helpers = QueueHelperSupervisor(app: URL(fileURLWithPath: "/nonexistent.app"), environment: [:], probe: { false },
            build: 1, buildOnDisk: { _, _ in 1 }, spawner: { _, _ in launches.count += 1; throw POSIXError(.ENOENT) })
        controller.helpers = helpers
        try await waitUntil("hidden helper items") { controller.helperStatus.isHidden && controller.helperRetry.isHidden }
        helpers.receive(Data((#"{"type":"startup","state":"failed","message":"Agent Queue could not start: exited with code 125"}"# + "\n").utf8))
        try await waitUntil("the failure in the menu") {
            !controller.helperStatus.isHidden && !controller.helperRetry.isHidden
                && controller.helperStatus.title == "Agent Queue could not start: exited with code 125"
        }
        try check(!controller.helperStatus.isEnabled && controller.helperRetry.title == "Retry", "A failed helper start shows its reason and Retry in the menu")
        let long = "Agent Queue could not start: " + String(repeating: "x", count: 100)
        helpers.receive(Data((#"{"type":"startup","state":"failed","message":"\#(long)"}"# + "\n").utf8))
        try await waitUntil("the long reason") { controller.helperStatus.toolTip == long }
        try check(controller.helperStatus.title.count == 60 && controller.helperStatus.title.hasSuffix("…") && long.hasPrefix(controller.helperStatus.title.dropLast()),
            "A long reason is shortened in the menu and whole in its tooltip")
        controller.menu.performActionForItem(at: controller.menu.index(of: controller.helperRetry))
        try await waitUntil("the retry") { launches.count == 1 }
        helpers.receive(Data((#"{"type":"startup","state":"ready"}"# + "\n").utf8))
        try await waitUntil("the items to hide") { controller.helperStatus.isHidden && controller.helperRetry.isHidden }
        try check(controller.helperStatus.isHidden, "The failure and Retry leave the menu once the helpers are ready")
        controller.helpers = nil
    }

    private func checkReady(_ delegate: AppDelegate, startup: QueueStartupMenuBarController, item: NSStatusItem) async throws {
        guard let coordinator = delegate.coordinator, let controller = coordinator.menuBarController else {
            throw ClientError.message("Ready menu missing")
        }
        try check(controller.statusItem === item && startup.isTornDown && delegate.startupMenuBarController == nil &&
            delegate.setupWindow == nil && coordinator.mainWindow == nil && runsFixture(coordinator) &&
            delegate.supervisor == nil && coordinator.remoteStore.supervisor == nil &&
            delegate.applicationShouldTerminate(NSApp) == .terminateNow,
            "Readiness transfers the exact status item once, keeps default launch menu-bar-only and starts no helpers for fixtures")
        try check(delegate.bootstrap?.start() == nil, "Completed startup cannot create another controller")
        try await verifyHelperItems(controller)
        // AppKit can report a visible status window while its first layout still
        // has zero height. Wait for a usable on-screen target before posting the
        // actual mouse event path, without moving the real pointer.
        try await waitUntil("usable on-screen status-button geometry") {
            guard let button = controller.statusItem.button, let window = button.window,
                  window.isVisible, !button.bounds.isEmpty, !button.visibleRect.isEmpty,
                  !window.frame.isEmpty else { return false }
            return NSScreen.screens.contains { $0.frame.intersects(window.frame) }
        }
        guard let button = controller.statusItem.button, let window = button.window, window.isVisible else {
            throw ClientError.message("Transferred status button has no visible window")
        }
        let point = button.convert(NSPoint(x: button.bounds.midX, y: button.bounds.midY), to: nil)
        let now = ProcessInfo.processInfo.systemUptime
        let originalFrame = button.frame
        defer { button.frame = originalFrame }
        if CommandLine.arguments.contains("--pending-status-layout") {
            guard let app = NSApp as? BootstrapFixtureApplication,
                  let layout = NSEvent.otherEvent(with: .applicationDefined, location: .zero, modifierFlags: [],
                    timestamp: now, windowNumber: window.windowNumber, context: nil, subtype: 71, data1: 0, data2: 0) else {
                throw ClientError.message("Cannot prepare pending status-layout fixture")
            }
            app.pendingStatusLayout = { button.frame.origin.x += button.frame.width }
            NSApp.postEvent(layout, atStart: false)
        }
        guard let down = NSEvent.mouseEvent(with: .leftMouseDown, location: point, modifierFlags: [],
                timestamp: now, windowNumber: window.windowNumber, context: nil,
                eventNumber: 0, clickCount: 1, pressure: 1),
              let up = NSEvent.mouseEvent(with: .leftMouseUp, location: point, modifierFlags: [],
                timestamp: now, windowNumber: window.windowNumber, context: nil,
                eventNumber: 1, clickCount: 1, pressure: 0) else {
            throw ClientError.message("Cannot create transferred status-button event")
        }
        // Deliver against the geometry just validated. Posting both events at
        // the tail lets pending layout move the button before mouse-down runs.
        // AppKit's native mouse tracking consumes the paired mouse-up first.
        NSApp.postEvent(up, atStart: true)
        window.sendEvent(down)
        try await waitUntil("the transferred status item's queue panel") { controller.isVisible && controller.panel.isVisible }
        if CommandLine.arguments.contains("--pending-status-layout") {
            try await waitUntil("the queued status-layout update") {
                (NSApp as? BootstrapFixtureApplication)?.statusLayoutUpdates == 1
            }
            button.frame = originalFrame
            try check(controller.isVisible, "A pending status layout cannot steal the fixture's native click")
        }
        try check(controller.panel.contentView != nil, "Retained menu item opens the normal usable queue panel")
        try snapshot(controller.panel, name: "03-ready-panel")
        controller.closePanel()
        try await waitUntil { !controller.panel.isVisible }
        delegate.applicationWillTerminate(Notification(name: NSApplication.willTerminateNotification))
        startup.tearDown()
        controller.tearDown()
        try check(delegate.coordinator === coordinator && coordinator.menuBarController == nil &&
            delegate.startupMenuBarController == nil && !controller.isVisible,
            "Repeated teardown leaves no startup or normal menu controller")
    }

    private func snapshotStartup(_ startup: QueueStartupMenuBarController, name: String) throws {
        guard let button = startup.statusItem.button else { throw ClientError.message("Startup status button missing") }
        try snapshotView(button, name: name + "-status-item")
        // NSMenu can host custom items in a separate representation. Identify
        // the newly visible window in this private fixture process instead of
        // assuming the original NSMenuItem.view is attached to that window.
        // cacheDisplay reads that owned AppKit surface, never the desktop.
        let previouslyVisible = Set(NSApp.windows.filter(\.isVisible).map(ObjectIdentifier.init))
        var captureError: Error?
        var captured = false
        let timer = Timer(timeInterval: 0.1, repeats: false) { [self] _ in
            MainActor.assumeIsolated {
                do {
                    guard let window = NSApp.windows.first(where: { $0.isVisible && !previouslyVisible.contains(ObjectIdentifier($0)) }) else {
                        throw ClientError.message("Private fixture menu window did not appear")
                    }
                    try snapshot(window, name: name + "-menu")
                    captured = true
                } catch { captureError = error }
                startup.menu.cancelTracking()
            }
        }
        RunLoop.main.add(timer, forMode: .eventTracking)
        startup.menu.popUp(positioning: nil, at: NSPoint(x: button.bounds.minX, y: button.bounds.minY), in: button)
        timer.invalidate()
        if let captureError { throw captureError }
        guard captured else { throw ClientError.message("Fixture menu capture did not run") }
    }

    private func snapshotView(_ view: NSView, name: String) throws {
        view.layoutSubtreeIfNeeded()
        guard let bitmap = view.bitmapImageRepForCachingDisplay(in: view.bounds) else { throw ClientError.message("Cannot cache fixture view") }
        view.cacheDisplay(in: view.bounds, to: bitmap)
        let png = try NativeSnapshotRenderer.png(from: bitmap, background: NSColor.windowBackgroundColor.cgColor)
        try png.write(to: output.appendingPathComponent("\(name).png"))
        pictures.append((name, png))
    }

    private func verifyPreflight(_ notification: Notification) async throws {
        let fixture = try BootstrapFixture(parent: temporary, arguments: ["--setup"])
        let waitingIssue = QueueBootstrapIssue(id: "installer-busy", title: "Another installation is running",
            detail: "Wait for the other installation to finish. Its lock and files will be preserved.",
            actions: [.init(id: "wait", title: "Wait and continue", destructive: false)])
        let stoppedIssue = QueueBootstrapIssue(id: "service-not-ready", title: "Queue service is stopped",
            detail: "Start the verified installed service before continuing. Existing jobs will not be restarted automatically.",
            actions: [.init(id: "repair-service", title: "Start verified service", destructive: false)])
        let missingIssue = QueueBootstrapIssue(id: "service-definitions-missing", title: "Restore missing background service files",
            detail: "The services are still running, but their startup files are missing. Setup can restore standard files after checking the loaded commands and installation paths. Lost custom startup settings cannot be recovered. Running services and jobs will stay active.",
            actions: [.init(id: "restore-service-definitions", title: "Restore verified service files", destructive: true)])
        let executor = BootstrapPreflightExecutorFixture(fixture,
            report: .init(schemaVersion: 1, issues: [missingIssue, waitingIssue, stoppedIssue]),
            afterRecovery: .init(schemaVersion: 1, issues: [waitingIssue, stoppedIssue]))
        let delegate = AppDelegate(environment: fixture.environment) { request, output in
            try await executor.execute(request, output: output)
        }
        production = delegate
        delegate.applicationDidFinishLaunching(notification)
        try await waitUntil { delegate.bootstrap?.phase == .reviewing }
        guard let setup = delegate.setupWindow, let model = delegate.bootstrap else {
            throw ClientError.message("Preflight did not present its production setup window")
        }
        let initialInstalls = await executor.installations
        try check(setup.isVisible && model.issues.count == 3 && initialInstalls == 0 && delegate.coordinator == nil,
            "Production preflight displays multiple independent blockers before installation")
        try check(delegate.applicationShouldTerminate(NSApp) == .terminateNow,
            "A blocked preflight permits quit without initializing the queue")
        try check(setup.title == "Set up Agent Queue" && setup.styleMask == [.titled, .miniaturizable] &&
            setup.identifier == nil && !setup.isReleasedWhenClosed, "The setup window keeps its title and style")
        try snapshot(setup, name: "01-preflight-summary")

        await model.start()?.value
        try await waitUntil { await executor.checks >= 2 && model.phase == .reviewing }
        let checkedMutations = await executor.mutations
        try check(checkedMutations == 0 && model.issues.count == 3,
            "A read-only recheck refreshes every blocker without authorizing changes")

        try check(model.perform(actionID: "restore-service-definitions", issueID: missingIssue.id) == nil,
            "Missing service files cannot be restored without confirmation")
        await model.perform(actionID: "restore-service-definitions", issueID: missingIssue.id, confirmed: true)?.value
        let restoredInstalls = await executor.installations
        try check(model.phase == .reviewing && model.issues == [waitingIssue, stoppedIssue] && restoredInstalls == 0,
            "Confirmed service file recovery preserves the setup window until other requirements are resolved")
        try snapshot(setup, name: "01-service-files-restored")
        await executor.updateAfterRecovery(.clear)

        await executor.update(.init(schemaVersion: 1, issues: [waitingIssue]))
        await model.start()?.value
        await executor.holdPreflight()
        let waiting = model.waitAndContinue()
        try await waitUntil { await executor.isHeld }
        try check(model.phase == .waiting && model.canStopWaiting,
            "Waiting shows progress and an explicit stop control while jobs continue independently")
        try snapshot(setup, name: "02-waiting")
        let stopping = model.cancelWaiting()
        await executor.update(.clear)
        await executor.releasePreflight()
        await waiting?.value
        await stopping?.value
        let cancelledInstalls = await executor.installations
        try check(model.phase == .reviewing && cancelledInstalls == 0 && delegate.applicationShouldTerminate(NSApp) == .terminateNow,
            "Stopping a pending preflight prevents its late result from installing")
        try snapshot(setup, name: "03-wait-stopped")

        await executor.update(.init(schemaVersion: 1, issues: [stoppedIssue]))
        await model.start()?.value
        await model.perform(actionID: "repair-service", issueID: stoppedIssue.id)?.value
        try await waitUntil { model.phase == .complete && delegate.coordinator?.mainWindow?.isVisible == true }
        let requests = await executor.requests
        let mutations = await executor.mutations
        try check(mutations == 2 && requests.contains(where: { $0.arguments.suffix(2) == ["--recover", "restore-service-definitions"] }) &&
            requests.contains(where: { $0.arguments.suffix(2) == ["--recover", "repair-service"] }) &&
            delegate.setupWindow == nil && runsFixture(delegate.coordinator),
            "Explicit preflight recovery refreshes requirements, verifies installation, and continues simulated queue startup")
        guard let queue = delegate.coordinator?.mainWindow else { throw ClientError.message("Preflight recovery did not open its simulated queue") }
        try snapshot(queue, name: "04-normal-fixture-startup")
    }

    private func verifyDragAndDropLaunch(_ notification: Notification) async throws {
        let fixture = try BootstrapFixture(parent: temporary)
        let executor = BootstrapInstallerProgressFixture(fixture)
        let delegate = AppDelegate(environment: fixture.environment) { request, output in
            try await executor.execute(request, output: output)
        }
        production = delegate
        delegate.applicationDidFinishLaunching(notification)
        let startup = try checkStartup(delegate)
        let item = startup.statusItem
        try await waitUntil { await executor.isHeld && delegate.bootstrap?.output.contains("Opening it at login is waiting for approval") == true }
        guard let model = delegate.bootstrap else { throw ClientError.message("Startup missing") }
        try check(delegate.setupWindow == nil && model.phase == .installing && !model.canStopWaiting && !model.output.contains("AGENT_QUEUE_SETUP_STATE") &&
            delegate.coordinator == nil && !startup.menu.items.contains { $0.title.contains("Login Items") },
            "A pending login item approval is a passive note: no Settings prompt, wait or setup window")
        try check(!delegate.applicationShouldHandleReopen(NSApp, hasVisibleWindows: false) && delegate.setupWindow == nil,
            "Reopen during setup stays in the menu")
        try await checkNeutralStartup(startup, "A pending login item approval does not surface setup wording in the startup menu")
        try snapshotStartup(startup, name: "01-login-note")
        await executor.release()
        try await waitUntil { model.phase == .complete }
        let installations = await executor.installations
        try check(installations == 1, "Setup completes without waiting for the login item and without a second installation")
        try await checkReady(delegate, startup: startup, item: item)
    }

    private func verifyApprovedRepair(_ notification: Notification) async throws {
        let fixture = try BootstrapFixture(parent: temporary, arguments: ["--setup"])
        let busy = QueueBootstrapIssue(id: "installer-busy", title: "Another installation is running",
            detail: "Setup will wait without changing its files.", actions: [.init(id: "wait", title: "Wait and continue", destructive: false)])
        let missing = QueueBootstrapIssue(id: "service-definitions-missing", title: "Restore missing background service files",
            detail: "The existing services and jobs will stay active while their verified startup files are restored.",
            actions: [.init(id: "restore-service-definitions", title: "Restore verified service files", destructive: true)])
        let stopped = QueueBootstrapIssue(id: "service-not-ready", title: "Queue service is stopped",
            detail: "Start the verified installed service before continuing. Existing jobs will not be restarted automatically.",
            actions: [.init(id: "repair-service", title: "Start verified service", destructive: false)])
        let executor = BootstrapPreflightExecutorFixture(fixture,
            report: .init(schemaVersion: 1, issues: [busy, missing, stopped]))
        await executor.holdRepairWaiting(true)
        let delegate = AppDelegate(environment: fixture.environment) { request, output in
            try await executor.execute(request, output: output)
        }
        production = delegate
        delegate.applicationDidFinishLaunching(notification)
        try await waitUntil { delegate.bootstrap?.phase == .reviewing }
        guard let setup = delegate.setupWindow, let model = delegate.bootstrap else {
            throw ClientError.message("Approved repair did not present its production setup window")
        }
        try check(model.canRepairAndContinue && model.repairAndContinue() == nil,
            "Known repairs are available but cannot begin without approval")
        // A model phase change precedes the rendered SwiftUI action. Capture
        // the ready controls before delivering their keyboard shortcut.
        try snapshot(setup, name: "00-repair-ready")
        try sendReturn(to: setup)
        try await waitUntil { self.alertButton("Repair and continue", for: setup) != nil }
        guard let alert = setup.attachedSheet ?? NSApp.modalWindow,
              let cancel = alertButton("Cancel", for: setup) else {
            throw ClientError.message("Repair approval dialog did not expose its Cancel button")
        }
        try snapshot(alert, name: "01-repair-approval")
        cancel.performClick(nil)
        try await waitUntil { setup.attachedSheet == nil && NSApp.modalWindow == nil }
        let declinedMutations = await executor.mutations
        try check(declinedMutations == 0 && model.phase == .reviewing,
            "Declining the actual approval dialog performs no repair")
        try sendReturn(to: setup)
        try await waitUntil { self.alertButton("Repair and continue", for: setup) != nil }
        guard let approve = alertButton("Repair and continue", for: setup) else {
            throw ClientError.message("Repair approval button disappeared")
        }
        approve.performClick(nil)
        try await waitUntil { model.phase == .waiting }
        let busyMutations = await executor.mutations
        try check(busyMutations == 0 && model.canStopWaiting,
            "One approval waits for the controller before changing anything")
        try snapshot(setup, name: "02-approved-waiting")
        await executor.holdRepairWaiting(false)
        try await waitUntil { model.phase == .complete && delegate.coordinator?.mainWindow?.isVisible == true }
        let requests = await executor.requests
        let installs = await executor.installations
        try check(installs == 1 && !requests.contains { $0.arguments.contains("--recover") } &&
            requests.filter { $0.arguments.suffix(1) == ["--repair-and-continue"] }.count == 1 &&
            delegate.setupWindow == nil && runsFixture(delegate.coordinator),
            "One accepted dialog runs the controller's repair once and verifies normal startup without further intervention")
        guard let queue = delegate.coordinator?.mainWindow else { throw ClientError.message("Approved repair did not start the simulated queue") }
        try snapshot(queue, name: "03-approved-startup")
    }

    private func verifyCancellableWait(_ notification: Notification) async throws {
        let fixture = try BootstrapFixture(parent: temporary)
        var terminationAcknowledged = false
        let delegate = AppDelegate(environment: fixture.environment, terminationReply: { terminationAcknowledged = true }) { request, output in
            if request.arguments.suffix(2) == ["--preflight", "--json"] {
                return try JSONEncoder().encode(QueueBootstrapReport.clear)
            }
            output(Data((QueueSetupProgress.waitingMarker + "\nWaiting for existing queue jobs. They will continue normally.").utf8))
            try await Task.sleep(for: .seconds(60))
            throw ClientError.message("Cancelled fixture setup continued")
        }
        production = delegate
        delegate.applicationDidFinishLaunching(notification)
        let startup = try checkStartup(delegate)
        try await waitUntil { delegate.bootstrap?.phase == .waiting }
        guard let model = delegate.bootstrap else { throw ClientError.message("Automatic wait did not start") }
        try check(model.canStopWaiting && delegate.setupWindow == nil && delegate.coordinator == nil,
            "Automatic drain waits stay in the menu without starting an unready runtime")
        try await checkNeutralStartup(startup, "Waiting for existing jobs names its reason neutrally and offers Stop waiting, with no window", waiting: true)
        try snapshotStartup(startup, name: "01-waiting")
        let directQuit = CommandLine.arguments.contains("--direct-quit")
        let stopping: Task<Void, Never>?
        if directQuit { stopping = nil }
        else if let item = startup.menu.items.first(where: { $0.title == "Stop waiting" }) {
            // The production menu action, as a click would invoke it.
            startup.menu.performActionForItem(at: startup.menu.index(of: item))
            stopping = model.cancelWaiting()
        } else { throw ClientError.message("Stop waiting missing from the startup menu") }
        if !directQuit {
            try check(model.phase == .stopping && model.start() == nil,
                "Stop waiting blocks retry while its controller is still stopping")
        }
        let reply = delegate.applicationShouldTerminate(NSApp)
        try check(reply == .terminateLater && !terminationAcknowledged && delegate.setupWindow == nil,
            "Quit during an automatic wait defers termination without opening a window")
        try await waitUntil { terminationAcknowledged }
        await stopping?.value
        try check(!model.isRunning && model.phase == .failed && delegate.setupWindow == nil && delegate.coordinator == nil,
            "Stopped wait preserves the independent queue and shows no setup window")
        try snapshotStartup(startup, name: "02-stopped")
    }

    private func verifyQuitMutation(_ notification: Notification) async throws {
        let fixture = try BootstrapFixture(parent: temporary)
        let executor = BootstrapQuitMutationFixture(fixture)
        var replies = 0
        let delegate = AppDelegate(environment: fixture.environment, terminationReply: { replies += 1 }) { request, output in
            try await executor.execute(request, output: output)
        }
        production = delegate
        delegate.applicationDidFinishLaunching(notification)
        let startup = try checkStartup(delegate)
        try await waitUntil { await executor.isHeld && delegate.bootstrap?.phase == .installing }
        guard let model = delegate.bootstrap else { throw ClientError.message("Automatic mutation missing") }
        try check(delegate.applicationShouldTerminate(NSApp) == .terminateLater && model.phase == .stopping &&
            model.start() == nil && replies == 0 && delegate.setupWindow == nil,
            "Quit during an accepted automatic mutation retains its operation and opens no window")
        try check(delegate.applicationShouldTerminate(NSApp) == .terminateLater && replies == 0,
            "Repeated Quit cannot create duplicate termination acknowledgements")
        try snapshotStartup(startup, name: "01-stopping-mutation")
        await executor.release()
        try await waitUntil { replies == 1 && !model.isRunning }
        let completed = await executor.completed
        try check(completed && (try fixture.environment.inspect()) == .ready && delegate.coordinator == nil &&
            delegate.setupWindow == nil && replies == 1,
            "Termination waits for the original accepted response and never drops or retries the mutation")
    }

    private func verifySupervisedQuit(_ notification: Notification) async throws {
        let fixture = try BootstrapFixture(parent: temporary, managed: true)
        try fixture.installManaged()
        let executor = BootstrapAutomaticSetupFixture(fixture)
        let fake = BootstrapFakeSpawner()
        let helpers = QueueHelperSupervisor(app: fixture.environment.app, stateDirectory: temporary.appendingPathComponent("state"),
            environment: [:], probe: { false }, build: 0, buildOnDisk: { _, _ in 0 }, spawner: fake.spawner)
        var replies = 0
        let delegate = AppDelegate(environment: fixture.environment, terminationReply: { replies += 1 }, supervisor: helpers) { request, _ in
            try await executor.execute(request)
        }
        production = delegate
        delegate.applicationDidFinishLaunching(notification)
        _ = try checkStartup(delegate)
        try await waitUntil { delegate.bootstrap?.phase == .complete }
        try await waitUntil { fake.launchCount == 1 }
        try check(delegate.supervisor === helpers && delegate.coordinator?.remoteStore.supervisor === helpers && fake.launchCount == 1
            && fake.commands.isEmpty,
            "A completed managed launch starts one `supervise` for the queue, resources and phone helpers without consulting any status")
        try check(delegate.applicationShouldTerminate(NSApp) == .terminateLater && replies == 0,
            "Quit with a supervised helper defers termination")
        try await waitUntil { fake.commands == [#"{"command":"stop"}"#] }
        try check(delegate.applicationShouldTerminate(NSApp) == .terminateLater && replies == 0 && delegate.setupWindow == nil,
            "Repeated Quit waits for the same helper and replies once")
        fake.releaseExits()
        try await waitUntil { replies == 1 }
        try check(replies == 1 && fake.launchCount == 1 && fake.commands == [#"{"command":"stop"}"#] && fake.signals.isEmpty &&
            QueueHelper.Name.allCases.allSatisfy { helpers.state($0).phase == .stopped },
            "Termination replies only after `supervise` stopped, on the graceful stop alone: no signal and no restart")
        delegate.applicationWillTerminate(Notification(name: NSApplication.willTerminateNotification))
        try check(fake.signals.isEmpty && fake.launchCount == 1
            && delegate.coordinator != nil && delegate.coordinator?.menuBarController == nil,
            "The final exit hook adds no signals once the helper is gone")
        production = nil
    }

    private func verifyUnknownRequirement(_ notification: Notification) async throws {
        let fixture = try BootstrapFixture(parent: temporary)
        let issue = QueueBootstrapIssue(id: "unknown-fixture-policy", title: "Platform policy needs attention",
            detail: "Private fixture: the required service was denied by platform policy.", actions: [])
        let executor = BootstrapPreflightExecutorFixture(fixture, report: .init(schemaVersion: 1, issues: [issue]))
        await executor.reviewRepairs()
        let delegate = AppDelegate(environment: fixture.environment) { request, output in
            try await executor.execute(request, output: output)
        }
        production = delegate
        delegate.applicationDidFinishLaunching(notification)
        let startup = try checkStartup(delegate)
        try await waitUntil { delegate.bootstrap?.phase == .reviewing && startup.menu.items.contains { $0.title == "Download Agent Queue…" && !$0.isHidden } }
        let installations = await executor.installations
        try check(installations == 0 && delegate.setupWindow == nil && delegate.coordinator == nil &&
            delegate.bootstrap?.issues == [issue] && !delegate.applicationShouldHandleReopen(NSApp, hasVisibleWindows: false) &&
            delegate.applicationShouldTerminate(NSApp) == .terminateNow,
            "Unknown platform requirements remain visible, block installation, and permit reopen and quit without a setup window")
        try snapshotStartup(startup, name: "01-policy-failure")
        delegate.applicationWillTerminate(Notification(name: NSApplication.willTerminateNotification))
        startup.tearDown()
        try check(startup.isTornDown && startup.statusItem.menu == nil && delegate.startupMenuBarController == nil,
            "Quit before readiness tears down the startup item once")
    }

    private func verifySilentRecovery(_ notification: Notification) async throws {
        let fixture = try BootstrapFixture(parent: temporary, managed: true)
        let pending = QueueBootstrapIssue(id: "pending-installation", title: "Finish the previous installation",
            detail: "Finish the exact retained build before setting up this app at its new location.",
            actions: [.init(id: "finish-pending-installation", title: "Continue setup", destructive: true)])
        let executor = BootstrapAutomaticSetupFixture(fixture, report: .init(schemaVersion: 1, issues: [pending]))
        let delegate = AppDelegate(environment: fixture.environment) { request, _ in try await executor.execute(request) }
        production = delegate
        delegate.applicationDidFinishLaunching(notification)
        let startup = try checkStartup(delegate)
        let item = startup.statusItem
        guard let model = delegate.bootstrap else { throw ClientError.message("Automatic recovery did not start") }
        try await waitUntil { model.phase == .complete }
        let requests = await executor.requests
        try check(delegate.setupWindow == nil && requests.filter({ $0.arguments.contains("--repair-and-continue") }).count == 1,
            "Retained-build upgrade recovery completes behind the menu without an extra click")
        try await checkReady(delegate, startup: startup, item: item)
    }

    private func sendReturn(to window: NSWindow) throws {
        window.makeKeyAndOrderFront(nil)
        guard let enter = NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: [],
            timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: window.windowNumber, context: nil,
            characters: "\r", charactersIgnoringModifiers: "\r", isARepeat: false, keyCode: 36) else {
            throw ClientError.message("Could not create the approval fixture event")
        }
        // Deliver on a later main-queue turn. If the alert runs modally instead of as a sheet,
        // delivery blocks until it is dismissed, and this fixture must still reach its button lookup.
        progress.record("sending Return to \(window.title)")
        Task { @MainActor in
            progress.record("delivering Return to \(window.title): modalWindow=\(NSApp.modalWindow != nil) attachedSheet=\(window.attachedSheet != nil) runLoopMode=\(RunLoop.main.currentMode?.rawValue ?? "none")")
            if !window.performKeyEquivalent(with: enter) { window.sendEvent(enter) }
            progress.record("delivered Return to \(window.title)")
        }
    }

    private func alertButton(_ title: String, for window: NSWindow) -> NSButton? {
        func find(_ view: NSView) -> NSButton? {
            if let button = view as? NSButton, button.title == title { return button }
            for child in view.subviews { if let button = find(child) { return button } }
            return nil
        }
        guard let alert = window.attachedSheet ?? NSApp.modalWindow, let content = alert.contentView else { return nil }
        return find(content)
    }

    private func snapshot(_ window: NSWindow, name: String) throws {
        progress.record("rendering snapshot \(name)")
        guard let view = window.contentView else { throw ClientError.message("Fixture window has no content view") }
        view.layoutSubtreeIfNeeded()
        window.displayIfNeeded()
        guard let bitmap = view.bitmapImageRepForCachingDisplay(in: view.bounds) else {
            throw ClientError.message("Could not render the bootstrap fixture window")
        }
        view.cacheDisplay(in: view.bounds, to: bitmap)
        let png = try NativeSnapshotRenderer.png(from: bitmap, background: window.backgroundColor.cgColor)
        try png.write(to: output.appendingPathComponent("\(name).png"))
        pictures.append((name, png))
    }

    private func writeReport(error: String? = nil) throws {
        struct Result: Encodable { let passed: Bool; let checks: [String: Bool]; let error: String? }
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
        let passed = error == nil && !checks.isEmpty && checks.values.allSatisfy { $0 }
        try encoder.encode(Result(passed: passed, checks: checks, error: error)).write(to: output.appendingPathComponent("verification.json"))
        func escape(_ text: String) -> String {
            text.replacingOccurrences(of: "&", with: "&amp;").replacingOccurrences(of: "<", with: "&lt;")
                .replacingOccurrences(of: ">", with: "&gt;").replacingOccurrences(of: "\"", with: "&quot;")
        }
        let list = checks.sorted { $0.key < $1.key }.map { "<li>\($0.value ? "PASS" : "FAIL") \(escape($0.key))</li>" }.joined()
        let images = pictures.map { "<figure><figcaption>\(escape($0.0))</figcaption><img alt='\(escape($0.0))' src='data:image/png;base64,\($0.1.base64EncodedString())'></figure>" }.joined()
        let html = "<!doctype html><html lang='en'><meta charset='utf-8'><meta name='viewport' content='width=device-width,initial-scale=1'><title>Bootstrap fixture verification</title><style>body{font:16px system-ui;margin:2rem;background:#f2f2f5;color:#202026}main{max-width:1000px;margin:auto}li{margin:.5rem 0}figure{margin:2rem 0}img{display:block;max-width:100%;height:auto;margin-top:1rem}figcaption{font-weight:600}</style><main><h1>Bootstrap fixture: \(passed ? "passed" : "failed")</h1><p>Production startup menu and explicit diagnostic fixtures, injected executor, disposable home and simulated queue.</p><p>\(escape(error ?? ""))</p><ul>\(list)</ul>\(images)</main></html>"
        let markdownChecks = checks.sorted { $0.key < $1.key }.map { "- \($0.value ? "PASS" : "FAIL") \($0.key)" }.joined(separator: "\n")
        let markdownPictures = pictures.map { "![\($0.0)](\($0.0).png)" }.joined(separator: "\n\n")
        let markdown = "# Menu-bar startup fixture: \(passed ? "passed" : "failed")\n\n\(error ?? "Injected executor, disposable home and simulated queue.")\n\n\(markdownChecks)\n\n\(markdownPictures)\n"
        try Data(markdown.utf8).write(to: output.appendingPathComponent("verification.md"))
        try Data(html.utf8).write(to: output.appendingPathComponent("index.html"))
    }
}

@main
struct BootstrapUITests {
    @MainActor static func main() throws {
        let arguments = CommandLine.arguments
        guard let outputIndex = arguments.firstIndex(of: "--output"), arguments.indices.contains(outputIndex + 1),
              let tempIndex = arguments.firstIndex(of: "--temporary"), arguments.indices.contains(tempIndex + 1) else {
            throw ClientError.message("Run native/tests/run-bootstrap-ui-tests.sh OUTPUT_DIRECTORY")
        }
        let app = BootstrapFixtureApplication.shared
        app.setActivationPolicy(.accessory)
        let delegate = BootstrapUIFixtureDelegate(output: URL(fileURLWithPath: arguments[outputIndex + 1]),
            temporary: URL(fileURLWithPath: arguments[tempIndex + 1]))
        app.delegate = delegate
        withExtendedLifetime(delegate) { app.run() }
    }
}

private final class HelperLaunchCounter: @unchecked Sendable { var count = 0 }
