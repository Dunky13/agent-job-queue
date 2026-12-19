import AppKit
import SwiftUI
import Combine

/// A window or the menu bar panel that shows live data. Stores ask each tracked surface on every poll,
/// so closing, miniaturising or hiding one needs no notification.
@MainActor protocol QueueSurface: AnyObject { var isVisible: Bool { get } }
extension NSWindow: QueueSurface {}

/// The surfaces a store polls for, held weakly because their creators own them.
@MainActor struct QueueSurfaces {
    private struct Entry { weak var surface: (any QueueSurface)? }
    private var entries: [Entry] = []
    var visibleCount: Int { entries.filter { $0.surface?.isVisible == true }.count }
    mutating func add(_ surface: any QueueSurface) {
        entries.removeAll { $0.surface == nil || $0.surface === surface }
        entries.append(Entry(surface: surface))
    }
}

/// The wait between two polls. The app sleeps on the continuous clock; tests advance their own.
typealias PollSleep = @MainActor (Duration) async throws -> Void

/// Something a window asks of the rest of the Mac.
enum QueueDesktopRequest: Equatable { case open(URL), reveal(URL), copy(String) }

typealias QueueDesktop = @MainActor (QueueDesktopRequest) -> Void
typealias QueueLogTail = @Sendable (String) async throws -> String

/// Everything the windows reach outside the app. A replacement supplies every member,
/// so none of it can stay live by omission.
struct QueueBackend {
    var command: @Sendable (QueueClient.Command) async throws -> Data
    var logTail: QueueLogTail
    var desktop: QueueDesktop
    var runningVersion: @MainActor () -> RunningQueueVersion
    /// Where the update flow finds setup's markers, including the drain it may release.
    var environment: @Sendable () -> QueueBootstrapEnvironment
    /// Starts an Ask agent harness; only the operator's Send reaches it.
    var assist: @Sendable (AssistRun) async throws -> Data
    /// Whether the app opens at login (Settings > General).
    var loginItem: QueueServiceManagement.Adapter

    /// The installed controllers and this Mac.
    @MainActor static var live: QueueBackend {
        QueueBackend(command: { try await QueueClient.run($0) }, logTail: { try await QueueClient.logTail($0) },
            desktop: { request in
                switch request {
                case .open(let url): NSWorkspace.shared.open(url)
                case .reveal(let url): NSWorkspace.shared.activateFileViewerSelecting([url])
                case .copy(let text):
                    NSPasteboard.general.clearContents()
                    NSPasteboard.general.setString(text, forType: .string)
                }
            }, runningVersion: { .current() }, environment: { .current() }, assist: { try await AssistHarness.run($0) },
            loginItem: QueueServiceManagement.loginItemAdapter(declinedMarker: QueueBootstrapEnvironment.current().loginDeclinedMarker,
                                                               system: QueueServiceManagement.systemAdapter(.mainApp)))
    }
}

/// The app-level requests a view may make.
struct QueueAppRoutes {
    let perform: @MainActor (QueueAppAction) -> Void
    let openLearning: @MainActor (String) -> Void
    let logTail: QueueLogTail
    let desktop: QueueDesktop
    /// Opens Sparkle's install dialog for an update a background check found.
    let installUpdate: @MainActor () -> Void
    /// Opens the main window at a page, such as System from the pill's pressure notes.
    var show: @MainActor (AppDestination) -> Void = { _ in }
    /// Opens Queue scrolled to Finished, where recent failures are.
    var openFinished: @MainActor () -> Void = {}
}

struct QueueWindowSpec {
    let title: String
    let size: NSSize
    var minSize: NSSize?
    var style: NSWindow.StyleMask = [.titled, .closable, .miniaturizable, .resizable]

    @MainActor func makeWindow(content: NSView) -> NSWindow {
        let window = NSWindow(contentRect: NSRect(origin: .zero, size: size), styleMask: style,
                              backing: .buffered, defer: false)
        window.title = title
        window.isReleasedWhenClosed = false
        if let minSize { window.minSize = minSize }
        window.contentView = content
        return window
    }
}

extension NSWindow {
    /// Only a new window is centred; an existing one stays where the operator left it.
    func present(isNew: Bool) {
        if isNew { center() }
        makeKeyAndOrderFront(nil)
        NSApp.activate()
    }
}

/// Where the main window's sidebar can go: three sections and the settings groups.
enum AppDestination: String, CaseIterable, Identifiable {
    case queue, learning, system, general, scheduling, agents, phoneAccess, updates, permissions
    var id: String { rawValue }
    static let sections: [Self] = [.queue, .learning, .system]
    static let settings: [Self] = [.general, .scheduling, .agents, .phoneAccess, .updates, .permissions]

    var title: String {
        switch self {
        case .queue: "Queue"
        case .learning: "Learning"
        case .system: "System"
        case .general: "General"
        case .scheduling: "Scheduling"
        case .agents: "Agents"
        case .phoneAccess: "Phone access"
        case .updates: "About and updates"
        case .permissions: "Permissions"
        }
    }
    var subtitle: String {
        switch self {
        // The Queue page needs its height for the lists; its title says enough.
        case .queue: ""
        case .learning: "Measured costs, and how future jobs share them."
        case .system: "This Mac's memory and CPU as the scheduler sees them."
        case .general: "How Agent Queue starts."
        case .scheduling: "How many jobs run, and how much of the Mac stays free."
        case .agents: "Help your coding agents share the heavy-command queue."
        case .phoneAccess: "Open the queue from your phone over your home network or existing VPN."
        case .updates: "The running version and its updates."
        case .permissions: "What macOS may ask about, and why."
        }
    }
    /// Pages laid out by `PageScroll`, whose header stops at the same content width.
    var usesContentWidth: Bool { ![.queue, .learning].contains(self) }
    var symbol: String {
        switch self {
        case .queue: "list.bullet.rectangle"
        case .learning: "chart.bar.doc.horizontal"
        case .system: "gauge.with.dots.needle.50percent"
        case .general: "gearshape"
        case .scheduling: "slider.horizontal.3"
        case .agents: "terminal"
        case .phoneAccess: "iphone"
        case .updates: "info.circle"
        case .permissions: "hand.raised"
        }
    }
}

/// The main window's current destination.
@MainActor final class AppShellModel: ObservableObject {
    @Published var destination: AppDestination = .queue
}

/// A surface that counts as visible only while the main window shows one destination.
@MainActor final class DestinationSurface: QueueSurface {
    weak var window: NSWindow?
    let shell: AppShellModel
    let destination: AppDestination
    init(shell: AppShellModel, destination: AppDestination) { self.shell = shell; self.destination = destination }
    var isVisible: Bool { window?.isVisible == true && shell.destination == destination }
}

/// The composition root once setup is complete: owns the stores, the menu bar controller and the main window.
@MainActor final class WindowCoordinator {
    let store: QueueStore
    // Built on first use: the update store reads the bundle's build metadata when it is created.
    // The menu bar builds it at launch; Sparkle's updater starts only in `updateStore.start()`, after setup.
    private(set) lazy var remoteStore = RemoteAccessStore(command: backend.command, pollSleep: pollSleep)
    private(set) lazy var integrationStore = AgentIntegrationStore(command: backend.command)
    private(set) lazy var updateStore = QueueUpdateStore(running: backend.runningVersion(),
        environment: backend.environment, command: backend.command)
    private(set) lazy var learningStore = LearningStore(command: backend.command)
    private(set) lazy var assistStore = AssistStore(command: backend.command, harness: backend.assist)
    private(set) lazy var settingsStore = QueueSettingsStore(command: backend.command, loginItem: backend.loginItem)
    /// The Queue section's selection and confirmation.
    let navigation = QueueNavigation()
    let shell = AppShellModel()
    private(set) var mainWindow: NSWindow?
    var menuBarController: QueueMenuBarController?
    /// Adds or removes the Dock icon. BehaviorTests records the request instead of switching the real Dock.
    var setActivationPolicy: @MainActor (NSApplication.ActivationPolicy) -> Void = { _ = NSApp.setActivationPolicy($0) }
    private let backend: QueueBackend
    private let pollSleep: PollSleep
    private lazy var phoneSurface = DestinationSurface(shell: shell, destination: .phoneAccess)
    private var destinationObservation: AnyCancellable?
    private var closeObservation: AnyCancellable?

    /// `backend` has no default: only the app's launch names the live one.
    init(backend: QueueBackend,
         pollSleep: @escaping PollSleep = { try await Task.sleep(for: $0, clock: .continuous) }) {
        self.backend = backend
        self.pollSleep = pollSleep
        let command = backend.command
        store = QueueStore(statusLoader: { try await command(.status) }, command: command, pollSleep: pollSleep)
        closeObservation = NotificationCenter.default.publisher(for: NSWindow.willCloseNotification)
            .sink { [weak self] note in
                guard let window = note.object as? NSWindow else { return }
                MainActor.assumeIsolated { self?.windowWillClose(window) }
            }
        destinationObservation = shell.$destination.dropFirst().removeDuplicates().sink { [weak self] destination in
            // The publisher fires before the value is stored; act once it is.
            DispatchQueue.main.async {
                // The hidden title still names the window in the Window menu and Mission Control.
                self?.mainWindow?.title = destination.title
                // Re-asserted after every navigation so no page switch can bring the title back.
                self?.mainWindow?.titleVisibility = .hidden
                self?.arrived(at: destination)
            }
        }
    }

    var routes: QueueAppRoutes {
        QueueAppRoutes(perform: { [weak self] in self?.perform($0) },
                       openLearning: { [weak self] in self?.show(.learning, profileID: $0) },
                       logTail: backend.logTail, desktop: backend.desktop,
                       installUpdate: { [weak self] in self?.installUpdate() },
                       show: { [weak self] in self?.show($0) },
                       openFinished: { [weak self] in self?.showFinished() })
    }

    func showMenuBar(statusItem: NSStatusItem?) {
        menuBarController = QueueMenuBarController(store: store, statusItem: statusItem, updates: updateStore, app: routes,
                                                   openJob: { [weak self] in self?.showJob($0) })
    }

    func installUpdate() {
        menuBarController?.closePanel()
        updateStore.installUpdate()
    }

    func tearDown() {
        menuBarController?.tearDown()
        menuBarController = nil
    }

    func perform(_ action: QueueAppAction) {
        menuBarController?.closePanel()
        switch action {
        case .openWindow: show()
        case .settings: show(AppDestination.settings.contains(shell.destination) ? shell.destination : .general)
        case .quit: NSApp.terminate(nil)
        }
    }

    /// Opens Queue at its Finished list.
    func showFinished() {
        menuBarController?.closePanel()
        navigation.decline()
        navigation.reveal = QueueNavigation.finished
        show(.queue)
    }

    /// Opens the main window at a job's detail.
    func showJob(_ job: QueueJob) {
        menuBarController?.closePanel()
        navigation.decline()
        navigation.show(job)
        show(.queue)
    }

    /// Runs once, the first time the main window opens.
    var onFirstShow: (@MainActor () -> Void)?

    /// Opens the main window, or brings it forward, at `destination` or where it was.
    /// `profileID` selects a workload in Learning.
    func show(_ destination: AppDestination? = nil, profileID: String? = nil) {
        // A new destination arrives through the shell's publisher; the same one arrives here, so each open loads once.
        let moves = destination.map { $0 != shell.destination } ?? false
        if let destination { shell.destination = destination }
        let window = mainWindow ?? makeMainWindow()
        window.title = shell.destination.title
        // The Dock icon and Command-Tab entry exist only while the window is open. Switching the policy
        // neither activates the app nor brings the window forward, so both follow explicitly.
        setActivationPolicy(.regular)
        NSApp.activate()
        window.makeKeyAndOrderFront(nil)
        if let profileID {
            if learningStore.catalog != nil {
                learningStore.select(profileID)
            } else {
                Task {
                    await learningStore.loadPage(preserveSelection: true)?.value
                    await learningStore.select(profileID)?.value
                }
            }
        }
        if !moves { arrived(at: shell.destination) }
        if let hook = onFirstShow {
            onFirstShow = nil
            hook()
        }
    }

    /// Loads what a destination shows each time it comes on screen. Learning loads itself once and keeps its place.
    private func arrived(at destination: AppDestination) {
        guard mainWindow?.isVisible == true else { return }
        switch destination {
        case .queue:
            store.appear()
            // The Parallel menu shows the queue advice beside it.
            Task { await settingsStore.refresh() }
        case .system, .scheduling:
            store.appear()
            Task { await settingsStore.refresh() }
        case .general: Task { await settingsStore.refreshLogin() }
        case .phoneAccess: remoteStore.startPolling()
        case .agents: Task { await integrationStore.refresh() }
        case .updates: Task { await updateStore.refreshInstalled() }
        case .learning, .permissions: break
        }
    }

    /// A page's refresh button.
    func refresh(_ destination: AppDestination) {
        switch destination {
        case .queue:
            Task { await store.refresh(manual: true) }
            Task { await settingsStore.refresh() }
        case .system, .scheduling:
            Task { await store.refresh(manual: true) }
            Task { await settingsStore.refresh() }
        case .general: Task { await settingsStore.refreshLogin() }
        case .learning: learningStore.reloadPage(preserveSelection: true)
        case .agents: Task { await integrationStore.refresh() }
        case .phoneAccess: Task { await remoteStore.refresh() }
        case .updates: Task { await updateStore.refreshInstalled() }
        case .permissions: break
        }
    }

    /// The Dock icon goes once no titled window is left, so a Sparkle or setup window keeps it while open.
    private func windowWillClose(_ closing: NSWindow) {
        if closing === mainWindow { navigation.decline() }
        guard closing.styleMask.contains(.titled),
              !NSApp.windows.contains(where: { $0 !== closing && $0.isVisible && $0.styleMask.contains(.titled) }) else { return }
        setActivationPolicy(.accessory)
    }

    private func makeMainWindow() -> NSWindow {
        let host = NSHostingController(rootView: AppShell(shell: shell, store: store, navigation: navigation, routes: routes,
            learningStore: learningStore, settingsStore: settingsStore, integrationStore: integrationStore, remoteStore: remoteStore, updateStore: updateStore,
            refresh: { [weak self] in self?.refresh($0) }).environmentObject(assistStore))
        // Toolbars only: a bridged navigation title made the hidden window title visible again on every page switch.
        host.sceneBridgingOptions = [.toolbars]
        host.sizingOptions = [.minSize]
        let window = NSWindow(contentViewController: host)
        window.styleMask = [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView]
        window.toolbarStyle = .unified
        // Each page carries its own header title; the window title stays for the Window menu and Mission Control.
        window.titleVisibility = .hidden
        window.isReleasedWhenClosed = false
        window.setContentSize(NSSize(width: 1040, height: 720))
        window.center()
        #if !AGENT_QUEUE_TEST_HOOKS
        // Test builds leave the operator's saved frame alone.
        window.setFrameAutosaveName("AgentQueueMainWindow")
        #endif
        mainWindow = window
        store.surfaces.add(window)
        phoneSurface.window = window
        remoteStore.surfaces.add(phoneSurface)
        return window
    }
}
