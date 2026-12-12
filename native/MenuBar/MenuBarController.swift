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
    let mark: QueueBrand.Mark
    let accessibilityLabel: String
    init(snapshot: QueueSnapshot?, error: String?) {
        let running = snapshot?.queue.running ?? 0
        let waiting = snapshot?.queue.waiting ?? 0
        // An untrusted drain file keeps intake closed until someone runs undrain, so it needs attention.
        let untrustedDrain = error == nil && snapshot?.queue.drainError != nil
        title = error != nil ? "!" : (running == 0 && waiting == 0 ? "" : "\(running) · \(waiting)")
        // A pause outranks a drain: queued jobs wait for a resume either way.
        mark = error != nil || untrustedDrain ? .attention : QueueAction.resume.isAllowed(in: snapshot) ? .paused
            : snapshot?.queue.drainUntil != nil ? .draining : running > 0 ? .running : .idle
        let state = switch mark {
        case .paused: "paused, "
        case .draining: "draining, "
        case .attention where untrustedDrain: "drain needs attention, "
        default: ""
        }
        accessibilityLabel = "Agent Queue, \(state)\(running) running, \(waiting) waiting" + (error == nil ? "" : ", queue unavailable")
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
            label.textColor = .secondaryLabelColor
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
final class QueueMenuBarController: NSObject, NSPopoverDelegate, QueueSurface {
    let statusItem: NSStatusItem
    let popover = NSPopover()
    let menu = NSMenu()
    private var observation: AnyCancellable?
    private var pendingTitle: String?
    private var mark = QueueBrand.Mark.idle
    private var trackingObservations: [AnyCancellable] = []
    private var menuTrackingDepth = 0
    private var eventMonitor: Any?
    private var globalMouseMonitor: Any?
    private var isReplaying = false
    /// Follows the notifications: NSApp.isActive also reads true after macOS declined an activation.
    private var hasFocus = NSApp.isActive && NSWorkspace.shared.frontmostApplication?.processIdentifier == getpid()
    var isMonitoringEvents: Bool { eventMonitor != nil || globalMouseMonitor != nil }
    private var isTornDown = false
    private let store: QueueStore
    let navigation = QueueNavigation()
    /// True from `popoverWillShow` until the popover is closed, ahead of its close animation.
    private(set) var isVisible = false
    private let app: QueueAppRoutes
    private let updates: QueueUpdateStore?
    private var updateObservation: AnyCancellable?
    let installUpdate = NSMenuItem(title: "", action: #selector(installAvailableUpdate), keyEquivalent: "")
    let updateWaiting = NSMenuItem(title: "", action: nil, keyEquivalent: "")

    init(store: QueueStore, statusItem: NSStatusItem? = nil, updates: QueueUpdateStore? = nil, app: QueueAppRoutes) {
        self.statusItem = statusItem ?? NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        self.store = store
        self.updates = updates
        self.app = app
        super.init()
        store.surfaces.add(self)
        // Transient popovers consume Control-clicks on the status button while
        // shown. Own dismissal so every status-button gesture remains available.
        popover.behavior = .applicationDefined
        popover.delegate = self
        popover.contentSize = NSSize(width: 500, height: 650)
        popover.contentViewController = NSHostingController(rootView: QueuePanel(store: store, app: app, refreshesOnAppear: false, navigation: navigation, updates: updates))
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
            // A wider or narrower title moves the anchored popover sideways, so hold it while shown.
            // Digits are monospaced, so a title of the same length keeps its width.
            if self.popover.isShown && self.statusItem.button?.title.count != presentation.title.count {
                self.pendingTitle = presentation.title
                // An idle title is blank; until close, zero counts avoid showing work that has ended.
                if presentation.title.isEmpty, self.statusItem.button?.title.count == 5 { self.statusItem.button?.title = "0 · 0" }
            } else {
                self.pendingTitle = nil
                self.statusItem.button?.title = presentation.title
            }
            if self.mark != presentation.mark {
                self.mark = presentation.mark
                self.statusItem.button?.image = QueueBrand.image(presentation.mark)
            }
            self.statusItem.button?.setAccessibilityLabel(presentation.accessibilityLabel)
            self.statusItem.button?.toolTip = presentation.accessibilityLabel
        }
        // The popover deliberately survives another app taking focus (agent jobs launch browsers
        // and simulators). Outside clicks, Escape and the status item still dismiss it.
        trackingObservations = [
            NotificationCenter.default.publisher(for: NSMenu.didBeginTrackingNotification)
                .sink { [weak self] _ in self?.menuTrackingDepth += 1 },
            NotificationCenter.default.publisher(for: NSMenu.didEndTrackingNotification)
                .sink { [weak self] _ in
                    guard let self else { return }
                    self.menuTrackingDepth = max(0, self.menuTrackingDepth - 1)
                },
            NotificationCenter.default.publisher(for: NSApplication.didBecomeActiveNotification)
                .sink { [weak self] _ in self?.hasFocus = true },
            NotificationCenter.default.publisher(for: NSApplication.didResignActiveNotification)
                .sink { [weak self] _ in self?.hasFocus = false }
        ]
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
        for action in QueueAppAction.allCases {
            if action == .learnedWorkloads { menu.addItem(.separator()) }
            if action == .quit {
                menu.addItem(.separator())
                let explanation = NSMenuItem(title: QueueAppAction.quitExplanation, action: nil, keyEquivalent: "")
                explanation.isEnabled = false
                menu.addItem(explanation)
                menu.addItem(.separator())
            }
            let item = NSMenuItem(title: action.title, action: #selector(selectMenuAction(_:)),
                                  keyEquivalent: action == .quit ? "q" : "")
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
        case .primaryClick, .accessible: togglePopover()
        case .doubleClick: performAction(.openWindow)
        case .contextMenu: showContextMenu()
        }
    }

    private func handleLocalEvent(type: NSEvent.EventType, keyCode: UInt16, windowNumber: Int) -> Bool {
        // Native and SwiftUI menus may track in separate windows. Let their
        // selection/dismissal finish without destroying the originating popover.
        guard menuTrackingDepth == 0 else { return false }
        if type == .keyDown {
            if keyCode == 53 && popover.isShown {
                if !navigation.dismiss() { closePopover() }
                return true
            }
        } else if windowNumber != statusItem.button?.window?.windowNumber {
            if popover.isShown && windowNumber != popover.contentViewController?.view.window?.windowNumber { closePopover() }
        }
        return false
    }

    /// A click that activates the app closes the menu it opened. When another app has focus,
    /// activate first and then send the click again.
    private func replayAfterActivation(_ location: NSPoint, _ flags: NSEvent.ModifierFlags, windowNumber: Int) -> Bool {
        if isReplaying { isReplaying = false; return false }
        guard !hasFocus, menuTrackingDepth == 0, popover.isShown,
              windowNumber == popover.contentViewController?.view.window?.windowNumber else { return false }
        NSApp.activate()
        Task {
            // If macOS declines, the click still goes through after a second.
            let deadline = ContinuousClock.now + .seconds(1)
            while !hasFocus && ContinuousClock.now < deadline { try? await Task.sleep(for: .milliseconds(10)) }
            // Like any click, it counts when the button is released.
            while NSEvent.pressedMouseButtons & 1 != 0 && isVisible { try? await Task.sleep(for: .milliseconds(10)) }
            guard isVisible, menuTrackingDepth == 0, !isReplaying,
                  windowNumber == popover.contentViewController?.view.window?.windowNumber else { return }
            let events = [NSEvent.EventType.leftMouseDown, .leftMouseUp].compactMap {
                NSEvent.mouseEvent(with: $0, location: location, modifierFlags: flags,
                    timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: windowNumber, context: nil,
                    eventNumber: 0, clickCount: 1, pressure: $0 == .leftMouseDown ? 1 : 0)
            }
            guard events.count == 2 else { return }
            // The monitor sees the copy too and must let it pass.
            isReplaying = true
            for event in events { NSApp.postEvent(event, atStart: false) }
        }
        return true
    }

    private func startMonitoringEvents() {
        guard eventMonitor == nil else { return }
        eventMonitor = NSEvent.addLocalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown, .otherMouseDown, .keyDown]) { [weak self] event in
            let type = event.type
            let keyCode = type == .keyDown ? event.keyCode : 0
            let windowNumber = event.windowNumber
            let location = event.locationInWindow
            let flags = event.modifierFlags
            let suppress = MainActor.assumeIsolated {
                guard let self else { return false }
                return self.handleLocalEvent(type: type, keyCode: keyCode, windowNumber: windowNumber)
                    || (type == .leftMouseDown && self.replayAfterActivation(location, flags, windowNumber: windowNumber))
            }
            return suppress ? nil : event
        }
        // An accessory app can show its popover without becoming active. In
        // that state an outside click produces no local event or deactivation.
        globalMouseMonitor = NSEvent.addGlobalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown, .otherMouseDown]) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self, self.menuTrackingDepth == 0 else { return }
                self.closePopover()
            }
        }
    }

    private func stopMonitoringEvents() {
        isReplaying = false
        if let eventMonitor { NSEvent.removeMonitor(eventMonitor); self.eventMonitor = nil }
        if let globalMouseMonitor { NSEvent.removeMonitor(globalMouseMonitor); self.globalMouseMonitor = nil }
    }

    @objc private func installAvailableUpdate() { app.installUpdate() }

    @objc private func selectMenuAction(_ sender: NSMenuItem) {
        guard let action = QueueAppAction(rawValue: sender.tag) else { return }
        performAction(action)
    }

    private func performAction(_ action: QueueAppAction) {
        closePopover()
        app.perform(action)
    }

    private func togglePopover() {
        if popover.isShown { closePopover(); return }
        guard let button = statusItem.button else { return }
        NSApp.activate()
        popover.show(relativeTo: button.bounds, of: button, preferredEdge: .minY)
        popover.contentViewController?.view.window?.makeKey()
    }

    private func showContextMenu() {
        closePopover()
        guard let button = statusItem.button else { return }
        menu.popUp(positioning: nil, at: NSPoint(x: button.bounds.minX, y: button.bounds.minY), in: button)
    }

    func closePopover() {
        popover.performClose(nil)
        releaseVisibleSurface()
    }

    func popoverWillShow(_ notification: Notification) {
        guard !isVisible else { return }
        isVisible = true
        startMonitoringEvents()
        store.appear()
    }

    func popoverDidClose(_ notification: Notification) {
        if !popover.isShown {
            navigation.decline()
            releaseVisibleSurface()
        }
    }

    private func releaseVisibleSurface() {
        stopMonitoringEvents()
        if let pendingTitle { statusItem.button?.title = pendingTitle; self.pendingTitle = nil }
        isVisible = false
    }

    func tearDown() {
        guard !isTornDown else { return }
        isTornDown = true
        closePopover()
        observation = nil
        trackingObservations = []
        NSStatusBar.system.removeStatusItem(statusItem)
    }
}
