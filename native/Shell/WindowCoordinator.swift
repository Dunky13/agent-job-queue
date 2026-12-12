import AppKit
import SwiftUI
import Combine

/// A popover or window that shows live data. Stores ask each tracked surface on every poll,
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
            }, runningVersion: { .current() }, environment: { .current() })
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
    case queue, learning, system, agents, phoneAccess, updates, permissions
    var id: String { rawValue }
    static let sections: [Self] = [.queue, .learning, .system]
    static let settings: [Self] = [.agents, .phoneAccess, .updates, .permissions]

    var title: String {
        switch self {
        case .queue: "Queue"
        case .learning: "Learning"
        case .system: "System"
        case .agents: "Agents"
        case .phoneAccess: "Phone access"
        case .updates: "About and updates"
        case .permissions: "Permissions"
        }
    }
    var symbol: String {
        switch self {
        case .queue: "list.bullet.rectangle"
        case .learning: "chart.bar.doc.horizontal"
        case .system: "gauge.with.dots.needle.50percent"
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
@MainActor final class WindowCoordinator: NSObject, NSWindowDelegate {
    let store: QueueStore
    // Built on first use: the update store reads the bundle's build metadata when it is created.
    // The menu bar builds it at launch; Sparkle's updater starts only in `updateStore.start()`, after setup.
    private(set) lazy var remoteStore = RemoteAccessStore(command: backend.command, pollSleep: pollSleep)
    private(set) lazy var integrationStore = AgentIntegrationStore(command: backend.command)
    private(set) lazy var updateStore = QueueUpdateStore(running: backend.runningVersion(),
        environment: backend.environment, command: backend.command)
    private(set) lazy var learningStore = LearningStore(command: backend.command)
    /// The Queue section's selection and confirmation.
    let navigation = QueueNavigation()
    let shell = AppShellModel()
    private(set) var mainWindow: NSWindow?
    var menuBarController: QueueMenuBarController?
    private let backend: QueueBackend
    private let pollSleep: PollSleep
    private lazy var phoneSurface = DestinationSurface(shell: shell, destination: .phoneAccess)
    private var destinationObservation: AnyCancellable?

    /// `backend` has no default: only the app's launch names the live one.
    init(backend: QueueBackend,
         pollSleep: @escaping PollSleep = { try await Task.sleep(for: $0, clock: .continuous) }) {
        self.backend = backend
        self.pollSleep = pollSleep
        let command = backend.command
        store = QueueStore(statusLoader: { try await command(.status) }, command: command, pollSleep: pollSleep)
        super.init()
        destinationObservation = shell.$destination.dropFirst().removeDuplicates().sink { [weak self] destination in
            // The publisher fires before the value is stored; act once it is.
            DispatchQueue.main.async { self?.arrived(at: destination) }
        }
    }

    var routes: QueueAppRoutes {
        QueueAppRoutes(perform: { [weak self] in self?.perform($0) },
                       openLearning: { [weak self] in self?.show(.learning, profileID: $0) },
                       logTail: backend.logTail, desktop: backend.desktop,
                       installUpdate: { [weak self] in self?.installUpdate() })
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
        case .settings: show(AppDestination.settings.contains(shell.destination) ? shell.destination : .agents)
        case .quit: NSApp.terminate(nil)
        }
    }

    /// Opens the main window at a job's detail.
    func showJob(_ job: QueueJob) {
        menuBarController?.closePanel()
        navigation.decline()
        navigation.show(job)
        show(.queue)
    }

    /// Opens the main window, or brings it forward, at `destination` or where it was.
    /// `profileID` selects a workload in Learning.
    func show(_ destination: AppDestination? = nil, profileID: String? = nil) {
        if let destination { shell.destination = destination }
        let window = mainWindow ?? makeMainWindow()
        // The Dock icon and Command-Tab entry exist only while the window is open. Switching the policy
        // neither activates the app nor brings the window forward, so both follow explicitly.
        NSApp.setActivationPolicy(.regular)
        NSApp.activate()
        window.makeKeyAndOrderFront(nil)
        if let profileID {
            if learningStore.catalog != nil || learningStore.hierarchy != nil { learningStore.select(profileID); return }
            Task {
                await learningStore.loadPage(preserveSelection: true)?.value
                await learningStore.select(profileID)?.value
            }
        }
        arrived(at: shell.destination)
    }

    /// Starts what a destination needs while it shows. Views load their own data when they appear.
    private func arrived(at destination: AppDestination) {
        guard mainWindow?.isVisible == true else { return }
        if destination == .phoneAccess { remoteStore.startPolling() }
        if destination == .queue { store.appear() }
    }

    func windowWillClose(_ notification: Notification) {
        guard (notification.object as? NSWindow) === mainWindow else { return }
        navigation.decline()
        NSApp.setActivationPolicy(.accessory)
    }

    private func makeMainWindow() -> NSWindow {
        let host = NSHostingController(rootView: AppShell(coordinator: self, shell: shell, store: store))
        host.sceneBridgingOptions = [.title, .toolbars]
        host.sizingOptions = [.minSize]
        let window = NSWindow(contentViewController: host)
        window.styleMask = [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView]
        window.toolbarStyle = .unified
        window.title = "Agent Queue"
        window.isReleasedWhenClosed = false
        window.delegate = self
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
