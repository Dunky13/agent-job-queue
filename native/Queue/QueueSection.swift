import SwiftUI

/// The main window's Queue: what runs, what waits and what finished. A row click opens the job's
/// detail in the window's inspector (`JobInspector`); actions are trailing buttons.
struct QueueSection: View {
    @ObservedObject var store: QueueStore
    @ObservedObject var navigation: QueueNavigation
    @ObservedObject var settings: QueueSettingsStore
    let app: QueueAppRoutes

    var body: some View {
        VStack(spacing: 0) {
            QueueControls(store: store, settings: settings, openSystem: { app.show(.system) })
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
    }
}

/// Start now and Cancel ask here, over the whole window. While it shows, the window underneath is
/// disabled, dimmed and hidden from VoiceOver (see `AppShell`), so focus stays on the card.
struct ConfirmationOverlay: View {
    @ObservedObject var store: QueueStore
    @ObservedObject var navigation: QueueNavigation

    var body: some View {
        if let confirmation = navigation.confirmation {
            let job = store.snapshot?.jobs.first(where: { $0.id == confirmation.job.id }) ?? confirmation.job
            ZStack {
                Rectangle().fill(.black.opacity(0.4)).ignoresSafeArea()
                    .onTapGesture { navigation.decline() }.accessibilityHidden(true)
                JobConfirmationPanel(kind: confirmation.kind, job: job,
                    unavailable: navigation.unavailability(in: store), error: store.error,
                    disabled: store.actionsDisabled, onDecline: navigation.decline,
                    onConfirm: { navigation.confirm(in: store) })
                    .frame(width: 460, height: 330)
                    // The shadow belongs to the card's shape only, not to each control inside it.
                    .background(RoundedRectangle(cornerRadius: Theme.radiusM).fill(Color(nsColor: .windowBackgroundColor))
                        .shadow(color: .black.opacity(0.5), radius: 30, y: 10))
                    .overlay(RoundedRectangle(cornerRadius: Theme.radiusM).strokeBorder(.separator))
            }
            .transition(.opacity)
        }
    }
}

/// The fold's button while it hides waiting jobs.
func moreWaitingText(_ hidden: Int) -> String { "Show \(hidden) more waiting" }

/// The three lists. Past a few waiting jobs the rest fold away, so Finished and its failures stay in reach.
struct QueueJobList: View {
    @ObservedObject var store: QueueStore
    @ObservedObject var navigation: QueueNavigation
    let app: QueueAppRoutes
    @State private var showsAllWaiting = false
    @State private var picked: Set<Int> = []
    static let waitingPreview = 5

    /// The waiting jobs with a checkbox. One waiting job has nowhere to move.
    private var pickable: [QueueJob] { store.waiting.count > 1 ? store.waiting.filter(\.actions.next.enabled) : [] }
    /// The picked jobs that still wait: a job that started or was cancelled leaves the selection.
    private var selection: [QueueJob] { pickable.filter { picked.contains($0.id) } }

    var body: some View {
        VStack(spacing: 0) {
            list
            // Below the list, so the first pick does not shift the rows under the pointer.
            if !selection.isEmpty {
                Divider()
                QueueSelectionBar(count: selection.count, disabled: store.actionsDisabled, clear: { picked = [] }, move: move)
            }
        }
    }

    /// Moves the selection in one change and keeps it when that fails.
    private func move(toFront: Bool) {
        let jobs = selection
        guard let task = store.dispatch(.move(jobs, toFront: toFront)) else { return }
        Task {
            await task.value
            if store.error == nil { picked.subtract(jobs.map(\.id)) }
        }
    }

    private var list: some View {
        ScrollViewReader { proxy in
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 2) {
                Group {
                    QueueErrorBanner(store: store).padding(.top, Theme.space2)
                    QueueBanners(store: store)
                }.padding(.horizontal, Theme.space2)
                header("Running", "", store.running.count)
                if store.running.isEmpty {
                    empty(symbol: store.isPaused ? "pause.circle" : "play.circle",
                        title: store.isPaused ? "Queue paused" : "Nothing running",
                        message: store.isPaused ? "Resume the queue to start waiting jobs."
                            : store.waiting.isEmpty ? "Agents add heavy commands by running them through the queue:"
                            : "Waiting jobs start when the queue has room.",
                        snippet: store.isPaused || !store.waiting.isEmpty ? nil : "agent-heavy run -- <command>")
                }
                // A lazy stack reuses a row's old content when its ID moves to another section, so IDs name the section.
                ForEach(store.running) { row($0).id("running-\($0.id)") }
                header("Waiting", "In start order", store.waiting.count)
                if store.waiting.isEmpty {
                    empty(symbol: "clock", title: "Nothing waiting", message: "Jobs wait here while the queue is full or paused.")
                }
                let waiting = store.waiting
                ForEach(showsAllWaiting ? waiting : Array(waiting.prefix(Self.waitingPreview))) { waitingRow($0).id("waiting-\($0.id)") }
                if waiting.count > Self.waitingPreview {
                    Button(showsAllWaiting ? "Show fewer" : moreWaitingText(waiting.count - Self.waitingPreview)) { showsAllWaiting.toggle() }
                        .linkStyle().font(.caption).padding(.horizontal, Theme.space2).padding(.vertical, Theme.space1)
                }
                header("Finished", "Newest first", store.finished.count).id(QueueNavigation.finished)
                if store.finished.isEmpty {
                    empty(symbol: "checkmark.circle", title: "Nothing finished yet", message: "Jobs appear here with their outcome once they end.")
                }
                ForEach(store.finished) { row($0).id("finished-\($0.id)") }
            }
            .padding(.horizontal, Theme.space4).padding(.bottom, Theme.space3)
            .queueMotion(store.snapshot?.jobs.map(\.id))
        }
        .onAppear { reveal(proxy) }
        .onChange(of: navigation.reveal) { reveal(proxy) }
        }
    }

    /// Scrolls once to the section the panel asked for.
    private func reveal(_ proxy: ScrollViewProxy) {
        guard let target = navigation.reveal else { return }
        navigation.reveal = nil
        // After this layout pass, so a list that has just appeared has its rows to scroll to.
        DispatchQueue.main.async { withAnimation { proxy.scrollTo(target, anchor: .top) } }
    }

    private func header(_ title: String, _ subtitle: String, _ count: Int) -> some View {
        SectionHeader(title: title, subtitle: subtitle, count: count).padding(.horizontal, Theme.space2).padding(.top, Theme.space4)
    }

    /// Every section says the same three things when empty: a symbol, what is missing and how it fills.
    private func empty(symbol: String, title: String, message: String, snippet: String? = nil) -> some View {
        EmptyState(symbol: symbol, title: title, message: message, snippet: snippet, copy: { app.desktop(.copy($0)) })
            .padding(.horizontal, Theme.space2)
    }

    private func waitingRow(_ job: QueueJob) -> some View {
        HStack(spacing: 0) {
            if store.waiting.count > 1, job.actions.next.enabled {
                Toggle("Select job \(String(job.id))", isOn: Binding(get: { picked.contains(job.id) },
                    set: { if $0 { picked.insert(job.id) } else { picked.remove(job.id) } }))
                    .toggleStyle(.checkbox).labelsHidden().help("Select to move together with other waiting jobs")
                    .padding(.leading, Theme.space2)
            }
            row(job)
        }
        .transition(.opacity.combined(with: .move(edge: .top)))
    }

    private func row(_ job: QueueJob) -> some View {
        QueueJobRow(job: job, selected: navigation.selected?.id == job.id, store: store, navigation: navigation, app: app)
            .transition(.opacity.combined(with: .move(edge: .top)))
    }
}

/// What the picked waiting jobs can do together.
struct QueueSelectionBar: View {
    let count: Int
    let disabled: Bool
    let clear: () -> Void
    let move: (_ toFront: Bool) -> Void

    var body: some View {
        HStack(spacing: Theme.space2) {
            Text("\(count) selected").font(.callout.monospacedDigit()).lineLimit(1)
            Spacer(minLength: Theme.space2)
            Button("Clear", action: clear)
            Group {
                Button("Move to top", systemImage: "arrow.up.to.line") { move(true) }
                    .help("Run the selected jobs next, in the order they have")
                Button("Move to end", systemImage: "arrow.down.to.line") { move(false) }
                    .help("Run the selected jobs last, in the order they have")
            }.disabled(disabled)
        }
        .controlSize(.small)
        .padding(.horizontal, Theme.space5).padding(.vertical, Theme.space2)
        .background(Color.accentColor.opacity(0.08))
    }
}

/// The queue's state and controls above the lists: parallel limit, scheduling, drain and refresh.
struct QueueControls: View {
    @ObservedObject var store: QueueStore
    @ObservedObject var settings: QueueSettingsStore
    let openSystem: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: Theme.space2) {
            // Stacked, so the controls fit beside an open inspector.
            status
            controls
            if let scheduler = store.snapshot?.scheduler, scheduler.host != nil {
                HostMeters(scheduler: scheduler)
            } else if store.snapshot != nil, store.snapshot?.scheduler == nil {
                Text("Resource monitoring unavailable. Update the queue controller to enable scheduling controls.")
                    .font(.caption).foregroundStyle(Theme.secondary)
            }
        }
        .padding(.horizontal, Theme.space5).padding(.vertical, Theme.space3)
    }

    private var status: some View { StatusPill(snapshot: store.snapshot, error: store.error, openSystem: openSystem).fixedSize() }

    /// Menus apply on selection. They are disabled while an action runs, so no choice is silently refused.
    private var controls: some View {
            HStack(spacing: Theme.space3) {
                QueueSchedulingPickers(store: store)
                Menu("Drain") {
                    // Durations count from now, so a new choice replaces the current end time.
                    Section(store.snapshot?.queue.drainUntil == nil ? "Close intake for" : "Restart the drain for") {
                        ForEach(store.snapshot?.queue.actions.drain.choices ?? [], id: \.value) { choice in
                            Button(choice.label) { store.dispatch(.drain(minutes: choice.value)) }
                        }
                    }
                }
                .fixedSize()
                .help("Hold new jobs back for a while, for example before an update or a restart. Queued and running jobs continue, and intake reopens on its own when the time is up.")
                .accessibilityLabel("Drain queue").accessibilityIdentifier("queue.drain")
                // The 7-day advice, in sight where the limit is changed; System has its reasons.
                if let hint = settings.advice?.hint(for: store.snapshot?.queue.limit) {
                    Text(hint).foregroundStyle(Theme.orange).help(settings.advice?.reason ?? "").fixedSize()
                        .accessibilityLabel("\(hint). \(settings.advice?.reason ?? "")")
                }
            }
            .pickerStyle(.menu).controlSize(.small).font(.caption)
            .disabled(store.snapshot == nil || store.actionsDisabled)
    }
}

/// The parallel limit and scheduling mode, shared by the Queue controls and Settings > Scheduling.
struct QueueSchedulingPickers: View {
    @ObservedObject var store: QueueStore
    /// The Queue header packs them small with their labels; Settings shows them full size under its own labels.
    var compact = true
    var showsLimit = true
    var showsMode = true
    // The requested value shows until the queue reports it, so a menu never snaps back mid-change.
    @State private var pendingLimit: Int?
    @State private var pendingMode: SchedulingMode?

    var body: some View {
        Group { if compact { pickers } else { pickers.labelsHidden() } }
        .onChange(of: store.snapshot?.queue.limit) { pendingLimit = nil }
        .onChange(of: store.snapshot?.scheduler?.mode) { pendingMode = nil }
        .onChange(of: store.error) { pendingLimit = nil; pendingMode = nil }
    }

    private var pickers: some View {
        Group {
            if showsLimit {
                Picker("Parallel", selection: limitSelection) {
                    // Before the first status the menu shows the limit it falls back to, so it never opens blank.
                    ForEach(store.snapshot?.queue.actions.limit.choices.map { ($0.value, $0.label) } ?? [(1, "1")], id: \.0) { Text($0.1).tag($0.0) }
                }
                .fixedSize()
                .help("How many jobs run at a time\(limitRange). Lowering the limit lets active jobs finish.")
                .accessibilityLabel("Parallel job limit")
            }
            if showsMode, store.snapshot?.scheduler != nil {
                Picker("Scheduling", selection: modeSelection) {
                    ForEach(store.snapshot?.queue.actions.scheduling.choices ?? [], id: \.value) { Text($0.label).tag($0.value) }
                }
                .fixedSize()
                .help("Fixed runs your parallel limit. Adaptive also starts jobs it knows will fit the spare memory and CPU. Running jobs are never stopped automatically.")
            }
        }
        .pickerStyle(.menu).controlSize(compact ? .small : .regular).font(compact ? .caption : .body)
        .disabled(store.snapshot == nil || store.actionsDisabled)
    }

    /// ", 1 to 8", from the limits the controller offers; empty before the first status.
    private var limitRange: String {
        guard let choices = store.snapshot?.queue.actions.limit.choices, let first = choices.first, let last = choices.last else { return "" }
        return ", \(first.value) to \(last.value)"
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
                Circle().fill(store.error != nil ? Theme.orange : Theme.green).frame(width: 6, height: 6)
                if store.isMutating { Text("Updating queue…") }
                else if let updated = store.lastRefreshed { Text("Last change \(updated.formatted(date: .omitted, time: .shortened))") }
                else { Text("Connecting…") }
            }
            Spacer(minLength: 0)
        }
        .font(.caption).foregroundStyle(Theme.secondary)
        .padding(.horizontal, Theme.space5).padding(.vertical, Theme.space2)
        .queueMotion(store.notice)
        .task(id: store.notice) {
            guard let shown = store.notice, (try? await Task.sleep(for: .seconds(5))) != nil, store.notice == shown else { return }
            store.notice = nil
        }
    }
}

/// The selected job's detail, shown in the main window's inspector column beside the whole page (see `AppShell`).
struct JobInspector: View {
    @ObservedObject var store: QueueStore
    @ObservedObject var navigation: QueueNavigation
    let app: QueueAppRoutes

    var body: some View {
        if let job = navigation.selected {
            JobDetail(job: store.snapshot?.jobs.first(where: { $0.id == job.id }) ?? job, logTail: app.logTail,
                      desktop: app.desktop, openLearning: app.openLearning, onClose: navigation.back)
                .id(job.id)
        }
    }
}
