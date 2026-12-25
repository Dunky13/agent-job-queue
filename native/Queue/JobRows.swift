import SwiftUI

extension QueueJob {
    /// The status word the detail line names, or nil when Go says the line leaves it out (a plain running job).
    var detailLineStatusWord: String? { statusInLine ? statusWord : nil }
    /// Whether the elapsed time reads "over ~expected": Go's tone for it is not neutral.
    var runsOverEstimate: Bool { elapsedTone != .neutral }
    /// Whether the row offers Open log: Go shows the action for a finished job that kept a log.
    var showsOpenLogButton: Bool { actions.openLog.visible }
    /// Whether the row offers Pause (a running command) or Resume (a paused one): Go shows exactly one of them.
    var showsPauseButton: Bool { actions.pause.visible }
    var showsResumeButton: Bool { actions.resume.visible }
}

/// What one job row says, shared by the main window and the menu bar panel: its state, name,
/// the line that matters for its section and its labels.
struct JobRowContent: View {
    let job: QueueJob

    var body: some View {
        HStack(alignment: .top, spacing: Theme.space3) {
            Group {
                if job.isWaiting, let position = job.queuePosition {
                    Text(String(position)).font(.callout.weight(.semibold).monospacedDigit()).foregroundStyle(Theme.secondary)
                        .frame(width: 18, height: 18).accessibilityLabel("Position \(position)")
                } else {
                    StatusGlyph(job: job)
                }
            }
            VStack(alignment: .leading, spacing: 3) {
                Text(job.name).font(.body.weight(.medium)).foregroundStyle(.primary).lineLimit(1)
                detailLine.font(.caption.monospacedDigit()).foregroundStyle(Theme.secondary).lineLimit(1)
                TagRow(job: job)
            }
        }
        .accessibilityElement(children: .combine)
        // The detail line leaves the word out for a plain running job; VoiceOver still hears it.
        .accessibilityValue(job.statusInLine ? "" : job.statusWord)
    }

    /// Running: elapsed time and memory against the prediction. Waiting: why it waits.
    /// Finished: the outcome, how long it ran and when it finished.
    @ViewBuilder private var detailLine: some View {
        let prediction = job.resources?.prediction
        if job.isRunning {
            HStack(spacing: Theme.space1) {
                // Under Running, beside its green glyph, a running job need not say Running again; Paused or Leased differ.
                let word = job.detailLineStatusWord
                if let word { Text(word).foregroundStyle(job.color) }
                if let start = job.startedAt.flatMap(parseDate) {
                    if word != nil { Text("·") }
                    TimelineView(.periodic(from: .now, by: 1)) { context in
                        let elapsed = max(0, context.date.timeIntervalSince(start))
                        if let expected = prediction?.durationSeconds, job.runsOverEstimate {
                            Text("\(durationText(elapsed)), over ~\(durationText(expected))").foregroundStyle(job.elapsedTone.color)
                                .help("Running longer than its ~\(durationText(expected)) estimate")
                        } else {
                            Text("\(durationText(elapsed))\(prediction?.durationSeconds.map { " of ~\(durationText($0))" } ?? "")")
                        }
                    }
                }
                if let observed = job.resources?.observed {
                    if word != nil || job.startedAt.flatMap(parseDate) != nil { Text("·") }
                    Text("\(resourceBytes(observed.memoryBytes))\(prediction.map { " of est. \(resourceBytes($0.memoryBytes))" } ?? "")")
                }
            }
        } else if job.isWaiting {
            HStack(spacing: Theme.space1) {
                Text(job.statusWord).foregroundStyle(job.color)
                Text(job.waitInline ? job.waitDetail : "· \(job.waitDetail)")
                if let prediction { Text("· est. \(resourceBytes(prediction.memoryBytes))") }
            }
        } else {
            HStack(spacing: Theme.space1) {
                Text(job.statusWord).foregroundStyle(job.color)
                if let elapsed = job.elapsed() { Text("· ran \(durationText(elapsed))") }
                if let finished = job.finishedAt.flatMap(parseDate) { Text("· \(finishedText(finished))") }
            }
        }
    }

    private func finishedText(_ date: Date) -> String {
        Calendar.current.isDateInToday(date) ? "finished \(date.formatted(date: .omitted, time: .shortened))"
            : "finished \(date.formatted(date: .abbreviated, time: .shortened))"
    }
}

/// A job row in the main window: a click opens the detail, actions are trailing buttons and the context menu.
struct QueueJobRow: View {
    let job: QueueJob
    let selected: Bool
    @ObservedObject var store: QueueStore
    @ObservedObject var navigation: QueueNavigation
    let app: QueueAppRoutes

    var body: some View {
        ClickableRow(selected: selected, help: "Show details and output for job #\(job.id)", action: { navigation.show(job) }) {
            JobRowContent(job: job)
        } actions: {
            actions.disabled(store.actionsDisabled)
        }
        .contextMenu { menu }
    }

    @ViewBuilder private var actions: some View {
        if job.actions.next.visible {
            RowAction(title: "Run job \(job.id) next", symbol: "arrow.up.to.line", label: "Run next") { navigation.perform(.next(job), in: store) }
        }
        if job.actions.start.visible {
            RowAction(title: "Start job \(job.id) now", symbol: "play", label: "Start now") { navigation.perform(.start(job), in: store) }
        }
        if job.showsPauseButton {
            RowAction(title: "Pause job \(job.id)", symbol: "pause.circle", label: "Pause") { navigation.perform(.pauseJob(job), in: store) }
        }
        if job.showsResumeButton {
            RowAction(title: "Resume job \(job.id)", symbol: "play.circle", label: "Resume") { navigation.perform(.resumeJob(job), in: store) }
        }
        if job.actions.cancel.visible {
            RowAction(title: "Cancel job \(job.id)", symbol: "xmark.circle", label: "Cancel", role: .destructive) { navigation.perform(.cancel(job), in: store) }
        }
        if job.showsOpenLogButton {
            RowAction(title: "Open the log of job \(job.id)", symbol: "doc.text", label: "Open log") { app.desktop(.open(URL(fileURLWithPath: job.logPath))) }
        }
    }

    @ViewBuilder private var menu: some View {
        Button("Show details", systemImage: "sidebar.right") { navigation.show(job) }
        if let learning = job.resources?.learning {
            Button("Open learned workload", systemImage: "chart.bar.doc.horizontal") { app.openLearning(learning.id) }
        }
        if !job.logPath.isEmpty {
            Button("Open log", systemImage: "doc.text") { app.desktop(.open(URL(fileURLWithPath: job.logPath))) }
        }
        Divider()
        Group {
            if job.actions.next.visible {
                Button("Run next", systemImage: "arrow.up.to.line") { navigation.perform(.next(job), in: store) }
            }
            if job.actions.last.visible {
                Button("Move to end", systemImage: "arrow.down.to.line") { navigation.perform(.last(job), in: store) }
            }
            if job.actions.start.visible { Button("Start now…", systemImage: "play") { navigation.perform(.start(job), in: store) } }
            if job.showsPauseButton { Button("Pause job", systemImage: "pause.circle") { navigation.perform(.pauseJob(job), in: store) } }
            if job.showsResumeButton { Button("Resume job", systemImage: "play.circle") { navigation.perform(.resumeJob(job), in: store) } }
            if job.actions.cancel.visible {
                Button("Cancel job…", systemImage: "xmark.circle", role: .destructive) { navigation.perform(.cancel(job), in: store) }
            }
        }.disabled(store.actionsDisabled)
    }
}

/// The queue's state notices: paused with Resume, a drain with its end, and the legacy slot.
/// Shared by the main window and the menu bar panel.
struct QueueBanners: View {
    @ObservedObject var store: QueueStore

    var body: some View {
        if store.isPaused {
            banner(store.snapshot?.queue.pausedText ?? "", symbol: "pause.circle") {
                Button(store.isResuming ? "Resuming…" : "Resume", systemImage: "play.fill") { store.dispatch(.resume) }
                    .buttonStyle(.borderedProminent)
                    .disabled(store.actionsDisabled)
                    .accessibilityLabel("Resume queue").accessibilityIdentifier("queue.resume")
                    .help("Resume automatic starts for waiting jobs.")
            }
        }
        if let queue = store.snapshot?.queue, queue.actions.undrain.visible {
            banner(drainBanner(queue), symbol: queue.drainError == nil ? "hourglass" : "exclamationmark.triangle") {
                Button(queue.drainError == nil ? "Stop draining" : "Remove drain", systemImage: "xmark.circle") { store.dispatch(.undrain) }
                    .buttonStyle(.bordered)
                    .disabled(store.actionsDisabled)
                    .accessibilityLabel(queue.drainError == nil ? "Stop draining" : "Remove drain file")
                    .accessibilityIdentifier("queue.undrain")
                    .help("Accept new jobs again now. A paused queue stays paused.")
            }
        }
        if store.snapshot?.queue.legacyOccupied == true {
            Label("The shared job slot has no valid owner record, so jobs cannot start. Inspect it before clearing anything.", systemImage: "exclamationmark.triangle")
                .font(.callout).foregroundStyle(Theme.secondary).padding(.top, 10)
        }
    }

    private func banner<Action: View>(_ text: String, symbol: String, @ViewBuilder action: () -> Action) -> some View {
        HStack(spacing: Theme.space3) {
            NoticeLine(text: text, symbol: symbol)
            Spacer(minLength: 0)
            action().fixedSize()
        }
        .font(.callout)
        .padding(.top, 10)
        .transition(.opacity)
    }
}

/// Shown instead of the queue while the controller cannot be read.
struct QueueErrorBanner: View {
    @ObservedObject var store: QueueStore

    var body: some View {
        if let error = store.error {
            HStack(alignment: .top, spacing: Theme.space2) {
                Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(Theme.orange)
                VStack(alignment: .leading, spacing: 3) {
                    Text(store.snapshot == nil ? "Queue unavailable" : "Connection interrupted").font(.headline)
                    Text(error).font(.caption).textSelection(.enabled).lineLimit(4)
                    if store.snapshot != nil {
                        Text("Showing the last received queue. Actions are disabled.").font(.caption).foregroundStyle(Theme.secondary)
                    }
                }
                Spacer(minLength: 0)
            }
            .padding(Theme.space3)
            .background(RoundedRectangle(cornerRadius: Theme.radiusM).fill(Theme.orange.opacity(0.1)))
        }
    }
}
