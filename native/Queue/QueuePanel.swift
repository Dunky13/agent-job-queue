import AppKit
import SwiftUI
import Foundation
import Darwin
import Combine

struct QueuePanel: View {
    @ObservedObject var store: QueueStore
    let app: QueueAppRoutes
    var fullWindow = false
    var refreshesOnAppear = true
    var updates: QueueUpdateStore?
    @StateObject private var navigation: QueueNavigation
    // The requested value shows until the queue reports it, so a menu never snaps back mid-change.
    @State private var pendingLimit: Int?
    @State private var pendingMode: SchedulingMode?

    init(store: QueueStore, app: QueueAppRoutes, fullWindow: Bool = false, refreshesOnAppear: Bool = true,
         navigation: QueueNavigation = QueueNavigation(), updates: QueueUpdateStore? = nil) {
        self.store = store
        self.app = app
        self.fullWindow = fullWindow
        self.refreshesOnAppear = refreshesOnAppear
        self.updates = updates
        _navigation = StateObject(wrappedValue: navigation)
    }

    var body: some View {
        let overlaid = navigation.confirmation != nil || navigation.selected != nil
        ZStack {
            // The queue stays alive under details and confirmations so returning keeps its scroll position.
            VStack(spacing: 0) {
                header
                Divider()
                if let error = store.error {
                    HStack(alignment: .top, spacing: 9) {
                        Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.orange)
                        VStack(alignment: .leading, spacing: 3) {
                            Text(store.snapshot == nil ? "Queue unavailable" : "Connection interrupted").font(.headline)
                            Text(error).font(.caption).textSelection(.enabled)
                            if store.snapshot != nil { Text("Showing the last received queue. Actions are disabled.").font(.caption).foregroundStyle(.secondary) }
                        }
                        Spacer(minLength: 0)
                    }.padding(14).background(.orange.opacity(0.08))
                }
                if store.snapshot == nil {
                    Spacer()
                    ContentUnavailableView(store.isRefreshing ? "Connecting to queue" : "Cannot load the queue",
                        systemImage: store.isRefreshing ? "arrow.triangle.2.circlepath" : "network.slash",
                        description: Text("Use Refresh to reconnect to agent-heavy."))
                    Spacer()
                } else {
                    queueList
                }
                Divider()
                footer
            }
            .opacity(overlaid ? 0 : 1).disabled(overlaid).accessibilityHidden(overlaid)
            if let confirmation = navigation.confirmation {
                let currentJob = store.snapshot?.jobs.first(where: { $0.id == confirmation.job.id }) ?? confirmation.job
                JobConfirmationPanel(kind: confirmation.kind, job: currentJob,
                    unavailable: navigation.unavailability(in: store), error: store.error,
                    disabled: store.actionsDisabled, onDecline: navigation.decline,
                    onConfirm: { navigation.confirm(in: store) })
                    .background(Color(nsColor: .windowBackgroundColor))
            } else if let job = navigation.selected {
                let currentJob = store.snapshot?.jobs.first(where: { $0.id == job.id }) ?? job
                JobDetail(job: currentJob, logTail: app.logTail, desktop: app.desktop,
                          openLearning: app.openLearning, onClose: navigation.back)
                    .background(Color(nsColor: .windowBackgroundColor))
            }
        }
        .frame(minWidth: 470, minHeight: 440)
        .frame(width: fullWindow ? nil : 500, height: fullWindow ? nil : 650)
        .background(Color(nsColor: .windowBackgroundColor))
        .onAppear { if refreshesOnAppear { store.appear() } }
        .onChange(of: store.snapshot?.queue.limit) { pendingLimit = nil }
        .onChange(of: store.snapshot?.scheduler?.mode) { pendingMode = nil }
        .onChange(of: store.error) { pendingLimit = nil; pendingMode = nil }
    }

    // Menus apply on selection. They are disabled while an action runs, so no choice is silently refused.
    private var limitSelection: Binding<Int> {
        Binding(get: { pendingLimit ?? store.snapshot?.queue.limit ?? 1 },
                set: { value in
                    guard store.dispatch(.limit(value)) != nil else { return }
                    pendingLimit = value
                })
    }
    private var modeSelection: Binding<SchedulingMode> {
        Binding(get: { pendingMode ?? store.snapshot?.scheduler?.mode ?? .fixed },
                set: { value in if store.dispatch(.scheduling(value)) != nil { pendingMode = value } })
    }

    private var header: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Label { Text("Agent Queue") } icon: { Image(nsImage: QueueBrand.image(height: 17)).renderingMode(.template) }
                    .font(.system(size: 15, weight: .semibold))
                Spacer()
                Button { Task { await store.refresh(manual: true) } } label: {
                    Image(systemName: "arrow.clockwise").frame(width: 20, height: 20)
                }.buttonStyle(.borderless).help("Refresh queue (Command-R)")
                    .accessibilityLabel("Refresh queue").keyboardShortcut("r")
                    .disabled(store.isRefreshing || store.isMutating)
            }
            HStack(spacing: 14) {
                Label("\(store.snapshot?.queue.running ?? 0) running", systemImage: "play.fill")
                    .foregroundStyle((store.snapshot?.queue.running ?? 0) > 0 ? Color.green : .secondary)
                Label("\(store.snapshot?.queue.waiting ?? 0) waiting", systemImage: "clock").foregroundStyle(.secondary)
            }.font(.system(size: 12, weight: .medium))
            HStack(spacing: 14) {
                Picker("Parallel", selection: limitSelection) {
                    ForEach(QueueAction.limits, id: \.self) { Text(String($0)).tag($0) }
                }
                .fixedSize()
                .help("How many jobs run at a time, 1 to 8. Lowering the limit lets active jobs finish.")
                .accessibilityLabel("Parallel job limit")
                if store.snapshot?.scheduler != nil {
                    Picker("Scheduling", selection: modeSelection) {
                        ForEach(SchedulingMode.allCases, id: \.self) { mode in Text(mode.label).tag(mode) }
                    }
                    .fixedSize()
                    .help("Fixed runs your parallel limit. Adaptive also starts jobs it knows will fit the spare memory and CPU. Running jobs are never stopped automatically.")
                }
                Menu("Drain") {
                    // Durations count from now, so a new choice replaces the current end time.
                    Section(store.snapshot?.queue.drainUntil == nil ? "Close intake for" : "Restart the drain for") {
                        ForEach(QueueAction.drainMinutes, id: \.self) { minutes in
                            Button(QueueAction.drainLabel(minutes)) { store.dispatch(.drain(minutes: minutes)) }
                        }
                    }
                }
                .fixedSize()
                .help("Hold new jobs back for a while, for example before an update or a restart. Queued and running jobs continue, and intake reopens on its own when the time is up.")
                .accessibilityLabel("Drain queue")
                .accessibilityIdentifier("queue.drain")
                Spacer(minLength: 0)
            }
            .pickerStyle(.menu).controlSize(.small).font(.caption)
            .disabled(store.actionsDisabled || store.snapshot == nil)
            if let scheduler = store.snapshot?.scheduler {
                hostLine(scheduler)
            } else {
                Text("Resource monitoring unavailable. Update the queue controller to enable scheduling controls.")
                    .font(.caption2).foregroundStyle(.secondary)
            }
        }.padding(.horizontal, 16).padding(.vertical, 12)
    }

    private func hostLine(_ scheduler: QueueScheduler) -> some View {
        let details = [scheduler.host?.summary, scheduler.summary, scheduler.reason.isEmpty ? nil : scheduler.reason]
            .compactMap { $0 }.joined(separator: "\n")
        return VStack(alignment: .leading, spacing: 3) {
            if let host = scheduler.host {
                HStack(spacing: 6) {
                    Text("Memory")
                    meter(1 - Double(host.availableMemoryBytes) / Double(max(host.totalMemoryBytes, 1)),
                          tint: ["normal": .green, "warning": .orange, "critical": .red][host.memoryPressure] ?? .secondary)
                    Text("\(resourceBytes(host.availableMemoryBytes)) free")
                    Text("·")
                    Text("CPU")
                    meter(host.cpuBusyCores / Double(max(host.cpuCores, 1)), tint: .accentColor)
                    Text("\(host.cpuBusyCores.formatted(.number.precision(.fractionLength(1))))/\(host.cpuCores)")
                }
                .lineLimit(1)
                .accessibilityElement(children: .ignore)
                .accessibilityLabel([host.summary, scheduler.reason].filter { !$0.isEmpty }.joined(separator: ". "))
            } else {
                Text("Host measurements unavailable.")
            }
            if !scheduler.available {
                Text(scheduler.reason.isEmpty ? "Resource monitoring unavailable." : scheduler.reason).foregroundStyle(.orange)
            }
        }
        .font(.caption2.monospacedDigit()).foregroundStyle(.secondary)
        .help(details)
    }

    private func meter(_ fraction: Double, tint: Color) -> some View {
        // Drawn rather than a ProgressView, which ignores the tint in inactive popovers.
        Capsule().fill(.quaternary).frame(width: 44, height: 4)
            .overlay(alignment: .leading) { Capsule().fill(tint).frame(width: 44 * min(max(fraction, 0), 1)) }
    }

    private var queueList: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 0) {
                if store.isPaused {
                    HStack(spacing: 12) {
                        Label("Queue paused. Waiting jobs will not start automatically.", systemImage: "pause.circle")
                            .foregroundStyle(.orange)
                        Spacer(minLength: 0)
                        Button(store.isResuming ? "Resuming…" : "Resume", systemImage: "play.fill") {
                            store.dispatch(.resume)
                        }
                        .buttonStyle(.bordered)
                        .fixedSize()
                        .disabled(store.actionsDisabled)
                        .accessibilityLabel("Resume queue")
                        .accessibilityIdentifier("queue.resume")
                        .help("Resume automatic starts for waiting jobs.")
                    }.font(.callout).padding(.top, 10)
                }
                if let queue = store.snapshot?.queue, queue.drainUntil != nil || queue.drainError != nil {
                    HStack(spacing: 12) {
                        Label(drainBanner(queue), systemImage: queue.drainError == nil ? "hourglass" : "exclamationmark.triangle")
                            .foregroundStyle(.orange)
                        Spacer(minLength: 0)
                        Button(queue.drainError == nil ? "Stop draining" : "Remove drain", systemImage: "xmark.circle") {
                            store.dispatch(.undrain)
                        }
                        .buttonStyle(.bordered)
                        .fixedSize()
                        .disabled(store.actionsDisabled)
                        .accessibilityLabel(queue.drainError == nil ? "Stop draining" : "Remove drain file")
                        .accessibilityIdentifier("queue.undrain")
                        .help("Accept new jobs again now. A paused queue stays paused.")
                    }.font(.callout).padding(.top, 10)
                }
                if store.snapshot?.queue.legacyOccupied == true {
                    Label("A legacy validation batch holds the shared slot.", systemImage: "hourglass")
                        .font(.callout).foregroundStyle(.secondary).padding(.top, 10)
                }
                sectionHeader("Running", count: store.running.count)
                if store.running.isEmpty {
                    HStack(spacing: 10) {
                        Image(systemName: store.isPaused ? "pause.circle" : store.waiting.isEmpty ? "checkmark.circle" : "hourglass")
                            .foregroundStyle(.secondary)
                        VStack(alignment: .leading, spacing: 3) {
                            Text(store.isPaused ? "Queue paused" : store.waiting.isEmpty ? "Ready for the next command" : "Waiting for the shared slot").font(.callout)
                            Text(store.isPaused ? "Resume the queue to start jobs automatically."
                                 : store.waiting.isEmpty ? "Heavy jobs appear here when agents submit them." : "Queued jobs start automatically when the slot is available.")
                                .font(.caption).foregroundStyle(.secondary)
                        }
                    }.padding(.vertical, 8)
                }
                // A lazy stack reuses a row's old content when its ID moves to another section, so IDs name the section.
                ForEach(store.running) { job in row(job).id("running-\(job.id)") }
                sectionHeader("Up next", count: store.waiting.count)
                if store.waiting.isEmpty {
                    Text("No waiting jobs").font(.callout).foregroundStyle(.secondary).padding(.vertical, 8)
                }
                ForEach(store.waiting) { job in row(job).id("waiting-\(job.id)") }
                if !store.recent.isEmpty {
                    sectionHeader("Recent")
                    ForEach(store.recent) { job in row(job).id("recent-\(job.id)") }
                }
            }.padding(.horizontal, 16).padding(.bottom, 10)
        }
    }

    private func sectionHeader(_ title: String, count: Int? = nil) -> some View {
        VStack(spacing: 4) {
            HStack { Text(title.uppercased()); Spacer(); if let count { Text(String(count)).monospacedDigit() } }
                .font(.caption2.weight(.semibold)).foregroundStyle(.secondary)
            Divider()
        }.padding(.top, 12).accessibilityElement(children: .combine).accessibilityAddTraits(.isHeader)
    }

    private func row(_ job: QueueJob) -> some View {
        VStack(spacing: 0) {
            HStack(alignment: .top, spacing: 10) {
                Group {
                    if let position = job.queuePosition, job.isWaiting {
                        Text(String(position)).font(.system(size: 12, weight: .semibold, design: .rounded)).foregroundStyle(.secondary)
                    } else {
                        Image(systemName: job.symbol)
                            .font(.system(size: 12)).foregroundStyle(job.color)
                    }
                }.frame(width: 18, height: 18)
                Button { navigation.show(job) } label: {
                    VStack(alignment: .leading, spacing: 3) {
                        Text(job.name).font(.system(size: 13, weight: .semibold)).foregroundStyle(.primary)
                            .multilineTextAlignment(.leading).lineLimit(2).frame(maxWidth: .infinity, alignment: .leading)
                        HStack(spacing: 5) {
                            if !job.context.isEmpty {
                                Text(job.context).lineLimit(1).truncationMode(.middle)
                                Text("·")
                            }
                            Text("#\(job.id)").fixedSize()
                            Text("·")
                            Text(job.stateLabel).foregroundStyle(job.color).fixedSize()
                            if job.isRunning, let startedAt = job.startedAt, let date = parseDate(startedAt) {
                                Text("·")
                                Text(date, style: .relative).fixedSize()
                            }
                        }.font(.caption.monospacedDigit()).foregroundStyle(.secondary)
                        if let line = job.resourceLine {
                            Text(line.text).font(.caption2).foregroundStyle(.secondary).lineLimit(1).help(line.details)
                        }
                    }.contentShape(Rectangle())
                }.buttonStyle(.plain).help("View details and output for job #\(job.id)")
                HStack(spacing: 2) {
                    // Icon buttons keep every row the same height; titles are in the tooltips and the ⋯ menu.
                    if QueueAction.next(job).isAllowed(in: store.snapshot) {
                        iconAction("Run job \(job.id) next", symbol: "arrow.up.to.line", help: "Run job #\(job.id) after the current job finishes") {
                            navigation.perform(.next(job), in: store)
                        }
                        iconAction("Move job \(job.id) to the end", symbol: "arrow.down.to.line", help: "Move job #\(job.id) to the end of the queue") {
                            navigation.perform(.last(job), in: store)
                        }
                    }
                    if QueueAction.start(job).isAllowed(in: store.snapshot) {
                        iconAction("Start job \(job.id) now", symbol: "play.fill", help: "Start job #\(job.id) now, bypassing the parallel limit and adaptive resource checks") {
                            navigation.perform(.start(job), in: store)
                        }
                    }
                    Menu {
                        Button("View details and output", systemImage: "doc.text") { navigation.show(job) }
                        if let learning = job.resources?.learning {
                            Button("View learned workload", systemImage: "chart.bar.doc.horizontal") {
                                app.openLearning(learning.id)
                            }
                        }
                        if QueueAction.next(job).isAllowed(in: store.snapshot) || QueueAction.start(job).isAllowed(in: store.snapshot) {
                            Divider()
                            if QueueAction.next(job).isAllowed(in: store.snapshot) {
                                Button("Run next", systemImage: "arrow.up.to.line") { navigation.perform(.next(job), in: store) }.disabled(store.actionsDisabled)
                                Button("Move to end", systemImage: "arrow.down.to.line") { navigation.perform(.last(job), in: store) }.disabled(store.actionsDisabled)
                            }
                            if QueueAction.start(job).isAllowed(in: store.snapshot) {
                                Button("Start now…", systemImage: "play.fill") { navigation.perform(.start(job), in: store) }.disabled(store.actionsDisabled)
                            }
                        }
                        if QueueAction.cancel(job).isAllowed(in: store.snapshot) {
                            Divider()
                            Button("Cancel job…", systemImage: "stop.circle", role: .destructive) { navigation.perform(.cancel(job), in: store) }.disabled(store.actionsDisabled)
                        }
                    } label: { Image(systemName: "ellipsis").frame(width: 22, height: 22) }
                        .menuStyle(.borderlessButton).menuIndicator(.hidden).fixedSize().help("Actions for job #\(job.id)")
                        .accessibilityLabel("Actions for job \(job.id)")
                }
            }.padding(.vertical, 8)
            Divider().padding(.leading, 28)
        }
    }

    private func iconAction(_ title: String, symbol: String, help: String, action: @escaping () -> Void) -> some View {
        Button(action: action) { Image(systemName: symbol).frame(width: 22, height: 22) }
            .buttonStyle(.borderless).foregroundStyle(.secondary)
            .help(help).accessibilityLabel(title)
            .disabled(store.actionsDisabled)
    }

    private var footer: some View {
        HStack(spacing: 8) {
            // A notice briefly takes the status line's place so the list never changes height.
            if let notice = store.notice {
                Label(notice, systemImage: "checkmark.circle").foregroundStyle(.primary).lineLimit(1).truncationMode(.tail)
            } else {
                Circle().fill(store.error != nil ? Color.orange : Color.green).frame(width: 6, height: 6)
                if store.isMutating { Text("Updating queue…") }
                else if let updated = store.lastRefreshed { Text("Last change \(updated.formatted(date: .omitted, time: .shortened))") }
                else { Text("Connecting…") }
            }
            Spacer(minLength: 8)
            if let updates { QueueUpdateButton(store: updates, install: app.installUpdate) }
            if !fullWindow { Button(QueueAppAction.openWindow.title, systemImage: QueueAppAction.openWindow.symbol) { app.perform(.openWindow) }.buttonStyle(.borderless) }
            Menu {
                ForEach(QueueAppAction.settings) { action in
                    Button(action.title, systemImage: action.symbol) { app.perform(action) }
                }
                Divider()
                Text(QueueAppAction.quitExplanation)
                Divider()
                Button(QueueAppAction.quit.title, systemImage: QueueAppAction.quit.symbol) { app.perform(.quit) }.keyboardShortcut("q")
            } label: { Image(systemName: "gearshape") }.menuStyle(.borderlessButton).allowsWindowActivationEvents(true).fixedSize().help("Application options").accessibilityLabel("Application options")
        }
        .font(.caption).foregroundStyle(.secondary)
        .padding(.horizontal, 16).padding(.vertical, 10)
        .task(id: store.notice) {
            guard let shown = store.notice, (try? await Task.sleep(for: .seconds(5))) != nil, store.notice == shown else { return }
            store.notice = nil
        }
    }
}
