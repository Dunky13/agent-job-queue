import AppKit
import SwiftUI
import Foundation
import Darwin
import Combine

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    private(set) var bootstrap: QueueBootstrapModel?
    private(set) var setupWindow: NSWindow?
    private(set) var startupMenuBarController: QueueStartupMenuBarController?
    private(set) var supervisor: QueueHelperSupervisor?
    /// Nil until setup is verified: nothing before that may reach the queue.
    private(set) var coordinator: WindowCoordinator?
    private var helperStartup: Task<Void, Never>?
    private var terminationPending = false
    private var normalLaunchStarted = false
    /// The open-application event's ID and launch property, when Launch Services launched the app.
    private var launchEvent: (id: AEEventID, property: OSType?)?
    /// Decided once setup completes: whether this launch shows the main window.
    private var opensWindowAtLaunch = false
    private var bootstrapEnvironment: QueueBootstrapEnvironment?
    private var bootstrapExecutor: QueueBootstrapModel.Executor = QueueBootstrapModel.runInstaller
    private var replyToTermination: @MainActor () -> Void = { NSApp.reply(toApplicationShouldTerminate: true) }
    private var makeSupervisor: @MainActor (QueueBootstrapEnvironment) -> QueueHelperSupervisor? = {
        $0.makeSupervisor()
    }

    override init() { super.init() }

    // The separate graphical fixture supplies a private bundle/home and an inert
    // executor. Normal launch still follows the production path.
    // Fixtures never supervise helpers unless a test injects a fake supervisor.
    init(environment: QueueBootstrapEnvironment,
         terminationReply: @escaping @MainActor () -> Void = { NSApp.reply(toApplicationShouldTerminate: true) },
         supervisor: QueueHelperSupervisor? = nil,
         executor: @escaping QueueBootstrapModel.Executor) {
        bootstrapEnvironment = environment
        bootstrapExecutor = executor
        replyToTermination = terminationReply
        makeSupervisor = { _ in supervisor }
        super.init()
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        // The open-application event says how the app was launched; a login item stays menu-bar-only.
        if let event = NSAppleEventManager.shared().currentAppleEvent {
            launchEvent = (event.eventID, event.paramDescriptor(forKeyword: AEKeyword(keyAEPropData))?.enumCodeValue)
        }
        let environment = bootstrapEnvironment ?? .current()
        do { try environment.validateDiagnostics() }
        catch { diagnostic(error.localizedDescription); exit(EXIT_FAILURE) }
        let bootstrap = QueueBootstrapModel(environment: environment, execute: bootstrapExecutor) { [weak self] in
            guard let self else { return }
            self.setupWindow?.close()
            self.setupWindow = nil
            self.finishLaunching()
        }
        self.bootstrap = bootstrap
        // Present the menu before inspection starts, without touching queue state.
        startupMenuBarController = QueueStartupMenuBarController(model: bootstrap)
        let main = NSMenu()
        let application = NSMenuItem()
        let menu = NSMenu(title: "Agent Queue")
        menu.addItem(withTitle: "Quit Agent Queue", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        application.submenu = menu
        main.addItem(application)
        NSApp.mainMenu = main
        bootstrap.onSetupRequired = { [weak self] in
            if environment.arguments.contains("--setup") { self?.showSetupWindow() }
        }
        bootstrap.start()
    }

    private func showSetupWindow() {
        guard (bootstrapEnvironment ?? .current()).arguments.contains("--setup"),
              setupWindow == nil, let bootstrap else { return }
        let main = NSMenu()
        let application = NSMenuItem()
        let menu = NSMenu(title: "Agent Queue")
        menu.addItem(withTitle: "Quit Agent Queue", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        application.submenu = menu
        main.addItem(application)
        NSApp.mainMenu = main
        let window = QueueWindowSpec(title: "Set up Agent Queue", size: NSSize(width: 560, height: 410),
                                     style: [.titled, .miniaturizable])
            .makeWindow(content: NSHostingView(rootView: QueueBootstrapView(model: bootstrap)))
        setupWindow = window
        window.present(isNew: true)
    }

    private func finishLaunching() {
        guard !normalLaunchStarted else { return }
        normalLaunchStarted = true
        NSApp.mainMenu = makeMainMenu()
        let statusItem = startupMenuBarController?.transferStatusItem()
        startupMenuBarController = nil
        let environment = bootstrapEnvironment ?? .current()
        #if AGENT_QUEUE_TEST_HOOKS
        // `--fixture` in either argument list selects the stand-in backend, never the live one.
        let fixture = QueueFixture.launch(arguments: environment.arguments + CommandLine.arguments)
        let coordinator = fixture ?? WindowCoordinator(backend: .live)
        #else
        let coordinator = WindowCoordinator(backend: .live)
        #endif
        let helpers = makeSupervisor(environment)
        self.coordinator = coordinator
        coordinator.showMenuBar(statusItem: statusItem)
        // Without helpers (fixture, setup-disabled and unmanaged launches) there is no queue to release a drain on, so a marker stays for a later launch.
        if let helpers {
            startHelpers(helpers, for: coordinator)
        } else { coordinator.store.start() }
        // Setup is complete here. The store creates no updater for untracked or test-hook builds.
        coordinator.updateStore.start()
        // A build that differs from the last launch is Sparkle's relaunch, as is a pending update drain.
        let build = Bundle.main.object(forInfoDictionaryKey: "CFBundleVersion") as? String
        let lastBuild = UserDefaults.standard.string(forKey: Self.lastBuildKey)
        if let build { UserDefaults.standard.set(build, forKey: Self.lastBuildKey) }
        // Test-hook builds back the fixture and snapshot runs, where a modal alert would hang the run. A login-item
        // launch stays in the menu bar, so the offer waits for the window. The alert runs from a run loop block,
        // because a modal session inside a main-actor task would hold up helper startup and termination.
        #if !AGENT_QUEUE_TEST_HOOKS
        coordinator.onFirstShow = {
            RunLoop.main.perform(inModes: [.default]) { MainActor.assumeIsolated { CrashReportPrompt.offerIfNeeded() } }
        }
        #endif
        opensWindowAtLaunch = Self.opensWindowAtLaunch(openEvent: launchEvent?.id, launchProperty: launchEvent?.property,
            explicit: CommandLine.arguments.contains("--open-window"),
            updateRelaunch: coordinator.updateStore.hasPendingDrain || (build != nil && lastBuild != nil && build != lastBuild))
        #if AGENT_QUEUE_TEST_HOOKS
        if runSnapshotHooks(coordinator) { return }
        #endif
        if opensWindowAtLaunch, supervisor == nil { coordinator.show(.queue) }
    }

    /// Bootstrap has completed, so setup is no longer running: nothing here can race the installer.
    private func startHelpers(_ helpers: QueueHelperSupervisor, for coordinator: WindowCoordinator) {
        supervisor = helpers
        coordinator.remoteStore.supervisor = helpers
        coordinator.menuBarController?.helpers = helpers
        // The phone service is always started: it exits at once while phone access is off.
        helpers.startAll()
        helperStartup = Task { @MainActor in
            // Let the daemon come up first so the menu does not flash "Queue unavailable".
            let reachable = await helpers.waitUntilQueueReachable(timeout: .seconds(5))
            guard !Task.isCancelled else { return }
            coordinator.store.start()
            if self.opensWindowAtLaunch { coordinator.show(.queue) }
            // A relaunch after an update ends the drain that update started, once the queue is up.
            guard coordinator.updateStore.hasPendingDrain else { return }
            // A queue that stays unreachable leaves the marker for the next launch (or it lapses with the drain).
            if !reachable { guard await helpers.waitUntilQueueReachable(timeout: .seconds(60)), !Task.isCancelled else { return } }
            await coordinator.updateStore.releaseDrainAfterRelaunch()
        }
    }

    func applicationWillTerminate(_ notification: Notification) {
        helperStartup?.cancel()
        supervisor?.terminateRemaining()
        startupMenuBarController?.tearDown()
        startupMenuBarController = nil
        coordinator?.tearDown()
    }

    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        let setupRunning = bootstrap?.isRunning == true
        guard setupRunning || supervisor != nil else { return .terminateNow }
        if terminationPending { return .terminateLater }
        var setupStop: Task<Void, Never>?
        if setupRunning, let bootstrap {
            guard let stopped = bootstrap.stopForTermination() else {
                // Explicit diagnostic mutations retain their existing guard.
                showSetupWindow()
                return .terminateCancel
            }
            setupStop = stopped
        }
        terminationPending = true
        helperStartup?.cancel()
        let helpers = supervisor
        Task { @MainActor in
            await setupStop?.value
            await helpers?.stopAll()
            self.replyToTermination()
        }
        return .terminateLater
    }

    /// Opening the running app from Finder or the Dock shows the main window.
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        guard let bootstrap, bootstrap.phase != .complete else {
            coordinator?.show()
            return false
        }
        if (bootstrapEnvironment ?? .current()).arguments.contains("--setup") { showSetupWindow() }
        return false
    }

    static let lastBuildKey = "LastLaunchedBuild"

    /// `--open-window` always shows the main window. Otherwise only a launch from Finder, the Dock or `open` does:
    /// Launch Services marks a login item's open-application event with `keyAELaunchedAsLogInItem`, a direct
    /// exec has no event, and a relaunch after an update stays in the menu bar like the app it replaced.
    static func opensWindowAtLaunch(openEvent: AEEventID?, launchProperty: OSType?, explicit: Bool, updateRelaunch: Bool) -> Bool {
        if explicit { return true }
        guard !updateRelaunch, openEvent == AEEventID(kAEOpenApplication) else { return false }
        return launchProperty != OSType(keyAELaunchedAsLogInItem)
    }

    @objc private func reportProblem(_ sender: Any?) { NSWorkspace.shared.open(ProblemReport.current().url()) }

    @objc private func showAbout(_ sender: Any?) { coordinator?.show(.updates) }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { false }

    @objc private func selectApplicationAction(_ sender: NSMenuItem) {
        guard let action = QueueAppAction(rawValue: sender.tag) else { preconditionFailure("Application menu item has no app action") }
        guard let coordinator else { preconditionFailure("Application menu used before the coordinator exists") }
        coordinator.perform(action)
    }

    func makeMainMenu() -> NSMenu {
        let main = NSMenu()
        func submenu(_ title: String) -> NSMenu {
            let item = NSMenuItem(title: title, action: nil, keyEquivalent: "")
            let menu = NSMenu(title: title)
            item.submenu = menu
            main.addItem(item)
            return menu
        }
        func applicationItem(_ action: QueueAppAction, key: String = "") -> NSMenuItem {
            let item = NSMenuItem(title: action.title, action: #selector(selectApplicationAction(_:)), keyEquivalent: key)
            item.target = self
            item.tag = action.rawValue
            return item
        }
        let application = submenu("Agent Queue")
        let about = application.addItem(withTitle: "About Agent Queue", action: #selector(showAbout(_:)), keyEquivalent: "")
        about.target = self
        application.addItem(.separator())
        application.addItem(applicationItem(.settings, key: QueueAppAction.settings.keyEquivalent))
        application.addItem(.separator())
        let services = NSMenu(title: "Services")
        let servicesItem = NSMenuItem(title: "Services", action: nil, keyEquivalent: "")
        servicesItem.submenu = services
        application.addItem(servicesItem)
        NSApp.servicesMenu = services
        application.addItem(.separator())
        application.addItem(withTitle: "Hide Agent Queue", action: #selector(NSApplication.hide(_:)), keyEquivalent: "h")
        let hideOthers = application.addItem(withTitle: "Hide Others", action: #selector(NSApplication.hideOtherApplications(_:)), keyEquivalent: "h")
        hideOthers.keyEquivalentModifierMask = [.command, .option]
        application.addItem(withTitle: "Show All", action: #selector(NSApplication.unhideAllApplications(_:)), keyEquivalent: "")
        application.addItem(.separator())
        application.addItem(applicationItem(.quit, key: "q"))
        let file = submenu("File")
        file.addItem(applicationItem(.openWindow))
        file.addItem(withTitle: "Close Window", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        let edit = submenu("Edit")
        edit.addItem(withTitle: "Undo", action: NSSelectorFromString("undo:"), keyEquivalent: "z")
        let redo = edit.addItem(withTitle: "Redo", action: NSSelectorFromString("redo:"), keyEquivalent: "z")
        redo.keyEquivalentModifierMask = [.command, .shift]
        edit.addItem(.separator())
        edit.addItem(withTitle: "Cut", action: #selector(NSText.cut(_:)), keyEquivalent: "x")
        edit.addItem(withTitle: "Copy", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        edit.addItem(withTitle: "Paste", action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        edit.addItem(withTitle: "Select All", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        let window = submenu("Window")
        window.addItem(withTitle: "Minimize", action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m")
        window.addItem(withTitle: "Zoom", action: #selector(NSWindow.performZoom(_:)), keyEquivalent: "")
        window.addItem(.separator())
        window.addItem(withTitle: "Bring All to Front", action: #selector(NSApplication.arrangeInFront(_:)), keyEquivalent: "")
        NSApp.windowsMenu = window
        let help = submenu("Help")
        let report = help.addItem(withTitle: "Report a Problem…", action: #selector(reportProblem(_:)), keyEquivalent: "")
        report.target = self
        NSApp.helpMenu = help
        return main
    }

    func diagnostic(_ text: String) { FileHandle.standardError.write(Data((text + "\n").utf8)) }
}

public struct AgentQueueApp {
    @MainActor public static func main() {
        do {
            let arguments = Array(CommandLine.arguments.dropFirst())
            if let result = try QueueAppReplacement.handle(arguments: arguments)
                ?? QueueServiceManagement.handle(arguments: arguments) {
                FileHandle.standardOutput.write(Data((result.json + "\n").utf8))
                exit(result.exitCode)
            }
        } catch {
            FileHandle.standardError.write(Data((error.localizedDescription + "\n").utf8))
            exit(EXIT_FAILURE)
        }
        let application = NSApplication.shared
        application.setActivationPolicy(.accessory)
        let delegate = AppDelegate()
        application.delegate = delegate
        withExtendedLifetime(delegate) { application.run() }
    }
}
