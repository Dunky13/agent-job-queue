import AppKit
import SwiftUI

/// The status item's panel. It becomes key without activating the app, so the first click on
/// anything in it works while another app stays frontmost, and no activation can close it.
final class QueueMenuBarPanel: NSPanel {
    var onCancel: (@MainActor () -> Void)?

    init(content: NSView) {
        super.init(contentRect: NSRect(x: 0, y: 0, width: Theme.panelWidth, height: 200),
                   styleMask: [.nonactivatingPanel, .borderless], backing: .buffered, defer: true)
        isFloatingPanel = true
        level = .statusBar
        hidesOnDeactivate = false
        isMovable = false
        isOpaque = false
        hasShadow = true
        backgroundColor = .clear
        isReleasedWhenClosed = false
        animationBehavior = .utilityWindow
        collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .ignoresCycle, .transient]
        let material = NSVisualEffectView()
        // An opaque background, so status text keeps its contrast whatever is behind the panel.
        material.material = .windowBackground
        material.blendingMode = .behindWindow
        material.state = .active
        material.wantsLayer = true
        material.layer?.cornerRadius = Theme.radiusM
        material.layer?.masksToBounds = true
        content.translatesAutoresizingMaskIntoConstraints = false
        material.addSubview(content)
        NSLayoutConstraint.activate([
            content.leadingAnchor.constraint(equalTo: material.leadingAnchor),
            content.trailingAnchor.constraint(equalTo: material.trailingAnchor),
            content.topAnchor.constraint(equalTo: material.topAnchor),
            content.bottomAnchor.constraint(equalTo: material.bottomAnchor),
        ])
        contentView = material
    }

    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { false }
    // Escape closes the panel.
    override func cancelOperation(_ sender: Any?) { onCancel?() }
}

/// What the menu bar panel shows: the queue's state, the Mac's headroom, what runs now and
/// the way into the main window. Built from the same components as the main window.
struct MenuBarPanelView: View {
    @ObservedObject var store: QueueStore
    var updates: QueueUpdateStore?
    let app: QueueAppRoutes
    /// Opens a job's detail in the main window.
    let openJob: @MainActor (QueueJob) -> Void
    static let runningLimit = 5

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            header.padding(.horizontal, Theme.space4).padding(.top, Theme.space3).padding(.bottom, Theme.space2)
            Divider()
            ScrollView {
                VStack(alignment: .leading, spacing: 2) {
                    QueueErrorBanner(store: store).padding(.top, Theme.space2)
                    QueueBanners(store: store)
                    if store.snapshot != nil { jobs }
                }
                .padding(.horizontal, Theme.space3).padding(.bottom, Theme.space2)
                .queueMotion(store.snapshot?.jobs.map(\.id))
            }
            .scrollBounceBehavior(.basedOnSize)
            .frame(maxHeight: 400)
            .fixedSize(horizontal: false, vertical: true)
            // Under the scrolling list, so a long Running list never pushes them out of sight.
            if store.snapshot != nil { counts.padding(.horizontal, Theme.space3).padding(.bottom, Theme.space2) }
            Divider()
            footer.padding(.horizontal, Theme.space4).padding(.vertical, Theme.space2)
        }
        .frame(width: Theme.panelWidth)
    }

    private var header: some View {
        VStack(alignment: .leading, spacing: Theme.space2) {
            HStack(spacing: Theme.space2) {
                Image(nsImage: QueueBrand.image(height: 16)).renderingMode(.template).accessibilityHidden(true)
                Text("Agent Queue").font(.headline)
                Spacer()
                Button { app.perform(.settings) } label: { Image(systemName: "gearshape").frame(width: 22, height: 22).contentShape(Rectangle()) }
                    .buttonStyle(.borderless).help("Settings").accessibilityLabel("Settings")
                    .accessibilityIdentifier("agent-queue-settings")
            }
            StatusPill(snapshot: store.snapshot, error: store.error, openSystem: { app.show(.system) })
            if let scheduler = store.snapshot?.scheduler, scheduler.host != nil { HostMeters(scheduler: scheduler) }
        }
    }

    @ViewBuilder private var jobs: some View {
        let running = store.running
        if running.isEmpty && store.waiting.isEmpty {
            EmptyState(symbol: "play.circle", title: "Nothing running",
                       message: "Agents add heavy commands by running them through the queue:",
                       snippet: "agent-heavy run -- <command>", copy: { app.desktop(.copy($0)) })
                .padding(.horizontal, Theme.space2).padding(.top, Theme.space2)
        }
        if !running.isEmpty {
            SectionHeader(title: "Running", count: running.count)
                .padding(.horizontal, Theme.space2).padding(.top, Theme.space3).padding(.bottom, Theme.space1)
            ForEach(running.prefix(Self.runningLimit)) { job in
                ClickableRow(help: "Open job #\(job.id) in Agent Queue", action: { openJob(job) }) { JobRowContent(job: job) }
                    .id("running-\(job.id)")
                    .transition(.opacity)
            }
            if running.count > Self.runningLimit {
                Text("\(running.count - Self.runningLimit) more running").font(.caption).foregroundStyle(Theme.secondary)
                    .padding(.horizontal, Theme.space2)
            }
        }
    }

    /// What waits and what failed lately, each a row that opens the main window at it.
    @ViewBuilder private var counts: some View {
        if !store.waiting.isEmpty {
            ClickableRow(help: "Show the waiting jobs in Agent Queue", action: { app.perform(.openWindow) }) {
                countRow(symbol: "clock", color: Theme.orange, text: store.waiting.count == 1 ? "1 job waiting" : "\(store.waiting.count) jobs waiting")
            }
        }
        let failed = Self.recentFailures(store.finished)
        if failed > 0 {
            ClickableRow(help: "Show the finished jobs in Agent Queue", action: app.openFinished) {
                countRow(symbol: "exclamationmark.circle", color: Theme.red, text: "\(failed) failed recently")
            }
        }
    }

    /// Failures that finished in the last hour; older ones stay in Finished without calling for a glance.
    /// A Cancel ends a running job as killed (137) or stopped (143), so those are not the command failing.
    nonisolated static func recentFailures(_ finished: [QueueJob], now: Date = Date()) -> Int {
        finished.filter { job in
            job.isFailed && ![137, 143].contains(job.exitCode) && job.finishedAt.flatMap(parseDate).map { now.timeIntervalSince($0) < 3600 } == true
        }.count
    }

    private func countRow(symbol: String, color: Color, text: String) -> some View {
        HStack(spacing: Theme.space3) {
            Image(systemName: symbol).foregroundStyle(color).frame(width: 18, height: 18)
            Text(text).contentTransition(.numericText())
        }
    }

    private var footer: some View {
        HStack(spacing: Theme.space2) {
            if let notice = store.notice {
                Label(notice, systemImage: "checkmark.circle").lineLimit(1).truncationMode(.tail)
            } else if let updates {
                // Shows only while an update found in the background waits.
                QueueUpdateButton(store: updates, install: app.installUpdate)
            }
            Spacer(minLength: Theme.space2)
            Button("Open Agent Queue") { app.perform(.openWindow) }
                .buttonStyle(.borderedProminent).controlSize(.small)
                .accessibilityIdentifier("agent-queue-open-window")
        }
        .font(.caption).foregroundStyle(Theme.secondary)
    }
}
