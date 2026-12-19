import AppKit
import SwiftUI
import Foundation
import Darwin
import Combine

enum QueueStatusActivation: Equatable {
    case primaryClick, doubleClick, contextMenu, accessible

    static func from(_ event: NSEvent?) -> Self {
        guard let event else { return .accessible }
        switch event.type {
        case .rightMouseDown, .rightMouseUp: return .contextMenu
        case .leftMouseDown, .leftMouseUp:
            if event.modifierFlags.contains(.control) { return .contextMenu }
            return event.clickCount > 1 ? .doubleClick : .primaryClick
        default:
            // clickCount raises an Objective-C exception for keyboard and other events.
            return .accessible
        }
    }
}

struct QueueStatusPresentation {
    let title: String
    /// The queue's own state, which the status pill words.
    let mark: QueueBrand.Mark
    /// The status item's image: the attention mark also while the Mac runs over the headroom or the swap brake holds.
    let icon: QueueBrand.Mark
    let accessibilityLabel: String
    init(snapshot: QueueSnapshot?, error: String?) {
        let running = snapshot?.queue.running ?? 0
        let waiting = snapshot?.queue.waiting ?? 0
        // An untrusted drain file keeps intake closed until someone runs undrain, so it needs attention.
        let untrustedDrain = error == nil && snapshot?.queue.drainError != nil
        title = error != nil ? "!" : (running == 0 && waiting == 0 ? "" : "\(running) · \(waiting)")
        // The controller chooses the state; a read that failed is the shell's own attention.
        mark = error != nil ? .attention : QueueBrand.Mark(snapshot?.queue.mark ?? .idle)
        let state = switch mark {
        case .paused, .draining: "\(snapshot?.queue.statusWord.lowercased() ?? ""), "
        case .attention where untrustedDrain: "\(snapshot?.queue.statusWord.lowercased() ?? ""), "
        default: ""
        }
        let pressure = error == nil ? snapshot?.scheduler?.notes.map { $0.text.lowercased() } ?? [] : []
        icon = pressure.isEmpty ? mark : .attention
        accessibilityLabel = (["Agent Queue, \(state)\(running) running, \(waiting) waiting"] + pressure).joined(separator: ", ")
            + (error == nil ? "" : ", queue unavailable")
    }
}

// Owns only startup presentation. It never creates the window coordinator or exposes
// queue commands until the bootstrap controller has verified readiness.
@MainActor
final class QueueStartupMenuBarController: NSObject, NSMenuDelegate {
    let statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
    let menu = NSMenu(title: "Agent Queue")
    private let model: QueueBootstrapModel
    private var observation: AnyCancellable?
    private var ownsStatusItem = true
    private(set) var isTornDown = false
    private let status = NSMenuItem(title: "Starting…", action: nil, keyEquivalent: "")
    private let detail = NSMenuItem()
    private var detailText: String?
    private let stopWaiting = NSMenuItem(title: "Stop waiting", action: #selector(stopWaitingForJobs), keyEquivalent: "")
    private let retry = NSMenuItem(title: "Retry", action: #selector(retryStartup), keyEquivalent: "")
    private let applications = NSMenuItem(title: "Open Applications", action: #selector(openApplications), keyEquivalent: "")
    private let download = NSMenuItem(title: "Download Agent Queue…", action: #selector(downloadRelease), keyEquivalent: "")

    init(model: QueueBootstrapModel) {
        self.model = model
        super.init()
        menu.autoenablesItems = false
        menu.delegate = self
        status.isEnabled = false
        menu.addItem(status)
        menu.addItem(detail)
        menu.addItem(.separator())
        for item in [stopWaiting, retry, applications, download] {
            item.target = self
            menu.addItem(item)
        }
        menu.addItem(.separator())
        let quit = NSMenuItem(title: "Quit Agent Queue", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        menu.addItem(quit)
        if let button = statusItem.button {
            button.image = QueueBrand.image(.idle)
            button.imagePosition = .imageLeading
            button.setAccessibilityIdentifier("agent-queue-status-item")
        }
        statusItem.menu = menu
        // @Published sends before changing the value. Render on the next main
        // actor turn so phase, output and the final approval hint agree.
        observation = model.objectWillChange.sink { [weak self] _ in
            Task { @MainActor [weak self] in self?.update() }
        }
        update()
    }

    func menuNeedsUpdate(_ menu: NSMenu) { update() }

    static let waitingLine = "Finishing running jobs before completing the update…"

    func update() {
        guard !isTornDown else { return }
        let blocked = !model.isRunning && model.phase != .complete && model.phase != .idle
        // A successful launch is one step for the user: setup wording and diagnostics
        // appear only once preparation has actually failed. The one exception is the
        // wait for running jobs, which names its reason in neutral words and can be stopped.
        let waiting = model.phase == .waiting
        status.title = blocked ? model.message : waiting ? Self.waitingLine : "Starting…"
        let summary = "Agent Queue, " + status.title
        statusItem.button?.title = blocked ? "!" : ""
        statusItem.button?.image = QueueBrand.image(blocked ? .attention : .idle)
        statusItem.button?.toolTip = summary
        statusItem.button?.setAccessibilityLabel(summary)
        // Keep the controller's bounded diagnostic readable from the menu,
        // including unknown failures. Scroll long output without opening a window.
        let text = blocked ? ([model.output] + model.issues.map { $0.title + "\n" + $0.detail })
            .filter { !$0.isEmpty }.joined(separator: "\n\n") : ""
        detail.isHidden = text.isEmpty
        if detailText != text {
            detailText = text
            let label = NSTextField(wrappingLabelWithString: text)
            label.font = .menuFont(ofSize: NSFont.smallSystemFontSize)
            label.textColor = Theme.secondaryLabel
            label.frame.size.width = 340
            let height = max(24, label.sizeThatFits(NSSize(width: 340, height: CGFloat.greatestFiniteMagnitude)).height)
            label.frame = NSRect(x: 12, y: 8, width: 340, height: height)
            let content = NSView(frame: NSRect(x: 0, y: 0, width: 364, height: height + 16))
            content.addSubview(label)
            let scroll = NSScrollView(frame: NSRect(x: 0, y: 0, width: 364, height: min(240, height + 16)))
            scroll.drawsBackground = false
            scroll.hasVerticalScroller = height + 16 > 240
            scroll.documentView = content
            detail.view = scroll
        }
        stopWaiting.isHidden = !(waiting && model.canStopWaiting)
        stopWaiting.isEnabled = !stopWaiting.isHidden
        retry.isHidden = !blocked || !model.allowsInstallation
        applications.isHidden = !model.issues.contains { $0.actions.contains { $0.id == "move-app" } }
        download.isHidden = !blocked
        retry.isEnabled = !model.isRunning
    }

    @objc private func stopWaitingForJobs() { model.cancelWaiting() }
    @objc private func retryStartup() { model.start() }
    @objc private func openApplications() { model.showApplications() }
    @objc private func downloadRelease() { model.downloadRelease() }

    func transferStatusItem() -> NSStatusItem {
        ownsStatusItem = false
        tearDown()
        return statusItem
    }

    func tearDown() {
        guard !isTornDown else { return }
        isTornDown = true
        observation = nil
        menu.cancelTracking()
        menu.delegate = nil
        statusItem.menu = nil
        if ownsStatusItem { NSStatusBar.system.removeStatusItem(statusItem) }
    }
}

@MainActor
final class QueueMenuBarController: NSObject, QueueSurface {
    let statusItem: NSStatusItem
    let panel: QueueMenuBarPanel
    let menu = NSMenu()
    private var observation: AnyCancellable?
    private var keyObservation: AnyCancellable?
    private var mark = QueueBrand.Mark.idle
    private var outsideClickMonitor: Any?
    var isMonitoringEvents: Bool { outsideClickMonitor != nil }
    private var isTornDown = false
    private let store: QueueStore
    private(set) var isVisible = false
    private let app: QueueAppRoutes
    private let updates: QueueUpdateStore?
    private var updateObservation: AnyCancellable?
    let installUpdate = NSMenuItem(title: "", action: #selector(installAvailableUpdate), keyEquivalent: "")
    let updateWaiting = NSMenuItem(title: "", action: nil, keyEquivalent: "")
    /// Shown only while the helpers could not start, with the reason and Retry. A tag no QueueAppAction uses.
    let helperStatus = NSMenuItem(title: "", action: nil, keyEquivalent: "")
    let helperRetry = NSMenuItem(title: "Retry", action: #selector(retryHelpers), keyEquivalent: "")
    private let helperSeparator = NSMenuItem.separator()
    private var helperObservation: AnyCancellable?
    var helpers: QueueHelperSupervisor? {
        didSet {
            helperObservation = helpers?.$startup.receive(on: DispatchQueue.main).sink { [weak self] startup in
                guard let self else { return }
                var reason: String?
                if case .failed(let text) = startup { reason = text }
                // The menu shows the start of the reason; the whole of it is the tooltip.
                helperStatus.title = reason.map { $0.count > 60 ? String($0.prefix(59)) + "…" : $0 } ?? ""
                helperStatus.toolTip = reason
                helperStatus.isHidden = reason == nil
                helperRetry.isHidden = reason == nil
                helperSeparator.isHidden = reason == nil
            }
        }
    }

    init(store: QueueStore, statusItem: NSStatusItem? = nil, updates: QueueUpdateStore? = nil, app: QueueAppRoutes,
         openJob: @escaping @MainActor (QueueJob) -> Void = { _ in }) {
        self.statusItem = statusItem ?? NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        self.store = store
        self.updates = updates
        self.app = app
        let content = NSHostingView(rootView: MenuBarPanelView(store: store, updates: updates, app: app, openJob: openJob))
        // The panel follows the content's height, so a job starting or finishing resizes it.
        content.sizingOptions = [.intrinsicContentSize]
        panel = QueueMenuBarPanel(content: content)
        super.init()
        store.surfaces.add(self)
        panel.onCancel = { [weak self] in self?.closePanel() }
        if let button = self.statusItem.button {
            button.image = QueueBrand.image(.idle)
            button.imagePosition = .imageLeading
            button.font = .monospacedDigitSystemFont(ofSize: NSFont.systemFontSize, weight: .regular)
            button.target = self
            button.action = #selector(activateStatusItem(_:))
            button.sendAction(on: [.leftMouseUp, .rightMouseUp])
            button.setAccessibilityIdentifier("agent-queue-status-item")
        }
        buildMenu()
        observation = store.snapshotPublisher.combineLatest(store.$error).sink { [weak self] snapshot, error in
            guard let self else { return }
            let presentation = QueueStatusPresentation(snapshot: snapshot, error: error)
            self.statusItem.button?.title = presentation.title
            if self.mark != presentation.icon {
                self.mark = presentation.icon
                self.statusItem.button?.image = QueueBrand.image(presentation.icon)
            }
            self.statusItem.button?.setAccessibilityLabel(presentation.accessibilityLabel)
            self.statusItem.button?.toolTip = presentation.accessibilityLabel
            // A wider or narrower title moves the status item; keep the panel under it.
            if self.isVisible { DispatchQueue.main.async { self.positionPanel() } }
        }
        // Another window of this app taking key closes the panel. Another app taking focus does not:
        // agent jobs launch browsers and simulators while the operator watches the panel.
        keyObservation = NotificationCenter.default.publisher(for: NSWindow.didBecomeKeyNotification)
            .sink { [weak self] note in
                guard let self, let window = note.object as? NSWindow, window !== panel, isVisible else { return }
                closePanel()
            }
    }

    private func buildMenu() {
        menu.autoenablesItems = false
        if let updates {
            installUpdate.target = self
            // A tag no QueueAppAction uses, so lookups by action tag never find it.
            installUpdate.tag = -1
            installUpdate.image = NSImage(systemSymbolName: "arrow.down.circle", accessibilityDescription: nil)
            updateWaiting.isEnabled = false
            updateWaiting.tag = -1
            let separator = NSMenuItem.separator()
            let items = [installUpdate, updateWaiting, separator]
            items.forEach { $0.isHidden = true; menu.addItem($0) }
            updateObservation = Publishers.CombineLatest(updates.$availableUpdate, updates.$waitingToInstall)
                .receive(on: DispatchQueue.main).sink { [weak self] version, waiting in
                    guard let self else { return }
                    installUpdate.title = version.map { "Install Update \($0)…" } ?? ""
                    installUpdate.isHidden = version == nil
                    updateWaiting.title = waiting?.menuTitle ?? ""
                    updateWaiting.isHidden = waiting == nil
                    separator.isHidden = version == nil && waiting == nil
                }
        }
        helperStatus.isEnabled = false
        helperRetry.target = self
        helperRetry.image = NSImage(systemSymbolName: "arrow.clockwise", accessibilityDescription: nil)
        for item in [helperStatus, helperRetry, helperSeparator] {
            item.tag = -2
            item.isHidden = true
            menu.addItem(item)
        }
        for action in QueueAppAction.allCases {
            if action == .quit {
                menu.addItem(.separator())
                let explanation = NSMenuItem(title: QueueAppAction.quitExplanation, action: nil, keyEquivalent: "")
                explanation.isEnabled = false
                menu.addItem(explanation)
                menu.addItem(.separator())
            }
            let item = NSMenuItem(title: action.title, action: #selector(selectMenuAction(_:)),
                                  keyEquivalent: action.keyEquivalent)
            item.target = self
            item.tag = action.rawValue
            item.image = NSImage(systemSymbolName: action.symbol, accessibilityDescription: nil)
            menu.addItem(item)
        }
    }

    @objc private func activateStatusItem(_ sender: NSStatusBarButton) {
        activate(.from(NSApp.currentEvent))
    }

    func activate(_ activation: QueueStatusActivation) {
        guard !isTornDown else { return }
        switch activation {
        case .primaryClick, .accessible: togglePanel()
        case .doubleClick: performAction(.openWindow)
        case .contextMenu: showContextMenu()
        }
    }

    @objc private func installAvailableUpdate() { app.installUpdate() }

    @objc private func retryHelpers() { helpers?.retry() }

    @objc private func selectMenuAction(_ sender: NSMenuItem) {
        guard let action = QueueAppAction(rawValue: sender.tag) else { return }
        performAction(action)
    }

    private func performAction(_ action: QueueAppAction) {
        closePanel()
        app.perform(action)
    }

    private func togglePanel() {
        if isVisible { closePanel(); return }
        isVisible = true
        positionPanel()
        // Key without activation: the app stays in the background and nothing it opens is dismissed by an activation.
        panel.orderFrontRegardless()
        panel.makeKey()
        startMonitoringClicks()
        store.appear()
    }

    /// Places the panel under the status item, inside the screen, sized to its content.
    func positionPanel() {
        guard let button = statusItem.button, let window = button.window else { return }
        let anchor = window.convertToScreen(button.convert(button.bounds, to: nil))
        let size = panel.contentView?.fittingSize ?? panel.frame.size
        let visible = (window.screen ?? NSScreen.main)?.visibleFrame ?? anchor
        let height = min(size.height, visible.height - 8)
        let x = min(max(anchor.midX - size.width / 2, visible.minX + 8), visible.maxX - size.width - 8)
        panel.setFrame(NSRect(x: x, y: anchor.minY - height - 4, width: size.width, height: height), display: true)
    }

    private func startMonitoringClicks() {
        guard outsideClickMonitor == nil else { return }
        // The panel never activates the app, so a click in another app reaches only a global monitor.
        outsideClickMonitor = NSEvent.addGlobalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown, .otherMouseDown]) { [weak self] _ in
            MainActor.assumeIsolated { self?.closePanel() }
        }
    }

    private func showContextMenu() {
        closePanel()
        guard let button = statusItem.button else { return }
        menu.popUp(positioning: nil, at: NSPoint(x: button.bounds.minX, y: button.bounds.minY), in: button)
    }

    func closePanel() {
        if let outsideClickMonitor { NSEvent.removeMonitor(outsideClickMonitor); self.outsideClickMonitor = nil }
        guard isVisible else { return }
        isVisible = false
        panel.orderOut(nil)
    }

    func tearDown() {
        guard !isTornDown else { return }
        isTornDown = true
        closePanel()
        observation = nil
        keyObservation = nil
        NSStatusBar.system.removeStatusItem(statusItem)
    }
}
