import SwiftUI

/// The main window's Queue: what runs, what waits and what finished, with the selected job's
/// detail in the inspector. A row click opens the detail; actions are trailing buttons.
struct QueueSection: View {
    @ObservedObject var store: QueueStore
    @ObservedObject var navigation: QueueNavigation
    let app: QueueAppRoutes

    var body: some View {
        VStack(spacing: 0) {
            QueueControls(store: store)
            Divider()
            if store.snapshot == nil {
                VStack(spacing: Theme.space3) {
                    QueueErrorBanner(store: store)
                    ContentUnavailableView(store.isRefreshing ? "Connecting to queue" : "Cannot load the queue",
                        systemImage: store.isRefreshing ? "arrow.triangle.2.circlepath" : "network.slash",
                        description: Text("Use Refresh to reconnect to agent-heavy."))
                }.padding(Theme.space4).frame(maxHeight: .infinity)
            } else {
                QueueJobList(store: store, navigation: navigation, app: app)
            }
            Divider()
            QueueFooter(store: store)
        }
        .overlay { confirmation }
        .inspector(isPresented: Binding(get: { navigation.selected != nil }, set: { if !$0 { navigation.back() } })) {
            Group {
                if let job = navigation.selected {
                    JobDetail(job: store.snapshot?.jobs.first(where: { $0.id == job.id }) ?? job, logTail: app.logTail,
                              desktop: app.desktop, openLearning: app.openLearning, onClose: navigation.back)
                        .id(job.id)
                }
            }
            .inspectorColumnWidth(min: 320, ideal: 380, max: 560)
        }
        .queueMotion(navigation.selected?.id)
    }

    @ViewBuilder private var confirmation: some View {
        if let confirmation = navigation.confirmation {
            let job = store.snapshot?.jobs.first(where: { $0.id == confirmation.job.id }) ?? confirmation.job
            ZStack {
                Rectangle().fill(.black.opacity(0.18)).onTapGesture { navigation.decline() }
                JobConfirmationPanel(kind: confirmation.kind, job: job,
                    unavailable: navigation.unavailability(in: store), error: store.error,
                    disabled: store.actionsDisabled, onDecline: navigation.decline,
                    onConfirm: { navigation.confirm(in: store) })
                    .frame(width: 460, height: 380)
                    .background(.regularMaterial, in: RoundedRectangle(cornerRadius: Theme.radiusM))
                    .shadow(radius: 24, y: 8)
            }
            .transition(.opacity)
        }
    }
}

/// The three lists, each with a one-line subtitle.
struct QueueJobList: View {
    @ObservedObject var store: QueueStore
    @ObservedObject var navigation: QueueNavigation
    let app: QueueAppRoutes

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 2) {
                QueueErrorBanner(store: store).padding(.top, Theme.space2)
                QueueBanners(store: store)
                SectionHeader(title: "Running", subtitle: "Jobs running now", count: store.running.count).padding(.top, Theme.space4)
                if store.running.isEmpty {
                    EmptyState(symbol: store.isPaused ? "pause.circle" : "checkmark.circle",
                        title: store.isPaused ? "Queue paused" : store.waiting.isEmpty ? "Nothing running" : "Waiting for a free slot",
                        message: store.isPaused ? "Resume the queue to start jobs automatically."
                            : store.waiting.isEmpty ? "Agents add heavy commands by running them through the queue:"
                            : "Waiting jobs start when the queue has room.",
                        snippet: store.isPaused || !store.waiting.isEmpty ? nil : "agent-heavy run -- <command>",
                        copy: { app.desktop(.copy($0)) })
                }
                // A lazy stack reuses a row's old content when its ID moves to another section, so IDs name the section.
                ForEach(store.running) { row($0).id("running-\($0.id)") }
                SectionHeader(title: "Waiting", subtitle: "In start order", count: store.waiting.count).padding(.top, Theme.space4)
                if store.waiting.isEmpty {
                    Text("No jobs waiting.").font(.callout).foregroundStyle(.secondary).padding(.vertical, Theme.space2)
                }
                ForEach(store.waiting) { row($0).id("waiting-\($0.id)") }
                if !store.finished.isEmpty {
                    SectionHeader(title: "Finished", subtitle: "Newest first", count: store.finished.count).padding(.top, Theme.space4)
                    ForEach(store.finished) { row($0).id("finished-\($0.id)") }
                }
            }
            .padding(.horizontal, Theme.space4).padding(.bottom, Theme.space3)
            .queueMotion(store.snapshot?.jobs.map(\.id))
        }
    }

    private func row(_ job: QueueJob) -> some View {
        QueueJobRow(job: job, selected: navigation.selected?.id == job.id, store: store, navigation: navigation, app: app)
            .transition(.opacity.combined(with: .move(edge: .top)))
    }
}

/// The queue's state and controls above the lists: parallel limit, scheduling, drain and refresh.
struct QueueControls: View {
    @ObservedObject var store: QueueStore
    // The requested value shows until the queue reports it, so a menu never snaps back mid-change.
    @State private var pendingLimit: Int?
    @State private var pendingMode: SchedulingMode?

    var body: some View {
        VStack(alignment: .leading, spacing: Theme.space2) {
            // One row when it fits; with the inspector open the controls move under the status.
            ViewThatFits(in: .horizontal) {
                HStack(spacing: Theme.space3) { status; Spacer(minLength: Theme.space2); controls; refresh }
                VStack(alignment: .leading, spacing: Theme.space2) {
                    HStack { status; Spacer(minLength: Theme.space2); refresh }
                    controls
                }
            }
            if let host = store.snapshot?.scheduler?.host {
                HostMeters(host: host)
            } else if store.snapshot != nil, store.snapshot?.scheduler == nil {
                Text("Resource monitoring unavailable. Update the queue controller to enable scheduling controls.")
                    .font(.caption).foregroundStyle(.secondary)
            }
        }
        .padding(.horizontal, Theme.space4).padding(.vertical, Theme.space3)
        .onChange(of: store.snapshot?.queue.limit) { pendingLimit = nil }
        .onChange(of: store.snapshot?.scheduler?.mode) { pendingMode = nil }
        .onChange(of: store.error) { pendingLimit = nil; pendingMode = nil }
    }

    private var status: some View { StatusPill(snapshot: store.snapshot, error: store.error).fixedSize() }

    private var refresh: some View {
        Button { Task { await store.refresh(manual: true) } } label: { Image(systemName: "arrow.clockwise") }
            .buttonStyle(.borderless).help("Refresh queue (Command-R)").accessibilityLabel("Refresh queue")
            .keyboardShortcut("r").disabled(store.isRefreshing || store.isMutating)
    }

    /// Menus apply on selection. They are disabled while an action runs, so no choice is silently refused.
    private var controls: some View {
            HStack(spacing: Theme.space3) {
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
                .accessibilityLabel("Drain queue").accessibilityIdentifier("queue.drain")
            }
            .pickerStyle(.menu).controlSize(.small).font(.caption)
            .disabled(store.snapshot == nil || store.actionsDisabled)
    }

    private var limitSelection: Binding<Int> {
        Binding(get: { pendingLimit ?? store.snapshot?.queue.limit ?? 1 },
                set: { value in if store.dispatch(.limit(value)) != nil { pendingLimit = value } })
    }
    private var modeSelection: Binding<SchedulingMode> {
        Binding(get: { pendingMode ?? store.snapshot?.scheduler?.mode ?? .fixed },
                set: { value in if store.dispatch(.scheduling(value)) != nil { pendingMode = value } })
    }
}

/// The last change, or a notice that briefly takes its place so the list never changes height.
struct QueueFooter: View {
    @ObservedObject var store: QueueStore

    var body: some View {
        HStack(spacing: Theme.space2) {
            if let notice = store.notice {
                Label(notice, systemImage: "checkmark.circle").foregroundStyle(.primary).lineLimit(1).truncationMode(.tail)
                    .transition(.opacity)
            } else {
                Circle().fill(store.error != nil ? Color.orange : Color.green).frame(width: 6, height: 6)
                if store.isMutating { Text("Updating queue…") }
                else if let updated = store.lastRefreshed { Text("Last change \(updated.formatted(date: .omitted, time: .shortened))") }
                else { Text("Connecting…") }
            }
            Spacer(minLength: 0)
        }
        .font(.caption).foregroundStyle(.secondary)
        .padding(.horizontal, Theme.space4).padding(.vertical, Theme.space2)
        .queueMotion(store.notice)
        .task(id: store.notice) {
            guard let shown = store.notice, (try? await Task.sleep(for: .seconds(5))) != nil, store.notice == shown else { return }
            store.notice = nil
        }
    }
}
