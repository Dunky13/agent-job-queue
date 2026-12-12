import AppKit
import SwiftUI
import Foundation
import Darwin
import Combine

struct JobConfirmationPanel: View {
    let kind: QueueConfirmationKind
    let job: QueueJob
    let unavailable: String?
    let error: String?
    let disabled: Bool
    let onDecline: () -> Void
    let onConfirm: () -> Void

    private var starts: Bool { kind == .start }
    private var title: String { starts ? "Start this job now?" : "Cancel this job?" }
    private var confirmLabel: String { starts ? "Start now" : "Cancel job" }
    private var declineLabel: String { starts ? "Keep waiting" : "Keep job" }
    private var explanation: String {
        if starts {
            return "This bypasses the parallel limit and adaptive resource checks and may increase CPU and memory pressure. Other queued jobs keep their order."
        }
        if job.isLease { return "This ends the lease or its request. No process is stopped." }
        return job.isRunning
            ? "This stops the running command and its managed child processes. Work already written to disk remains."
            : "This removes the waiting command before it starts."
    }

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Button("Queue", systemImage: "chevron.left", action: onDecline).buttonStyle(.borderless)
                Spacer()
                Text("Review action").font(.caption).foregroundStyle(.secondary)
            }.padding(18)
            Divider()
            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    Image(systemName: starts ? "play.circle" : "stop.circle")
                        .font(.system(size: 34, weight: .regular)).foregroundStyle(starts ? Color.orange : Color.red)
                        .accessibilityHidden(true)
                    Text(title).font(.title2.weight(.semibold))
                    VStack(alignment: .leading, spacing: 7) {
                        Text(job.name).font(.headline).textSelection(.enabled)
                        if !job.context.isEmpty { Text(job.context).font(.callout).foregroundStyle(.secondary) }
                        Text("Job #\(job.id) · \(job.stateLabel)").font(.caption).foregroundStyle(job.color)
                    }
                    Text(explanation).font(.callout).fixedSize(horizontal: false, vertical: true)
                    if let unavailable {
                        Label(unavailable, systemImage: "info.circle").font(.callout).foregroundStyle(.secondary)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    if let error {
                        Label(error, systemImage: "exclamationmark.triangle").font(.caption).foregroundStyle(.orange)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }.frame(maxWidth: .infinity, alignment: .leading).padding(24)
            }.frame(maxWidth: .infinity, maxHeight: .infinity)
            Divider()
            HStack(spacing: 10) {
                Spacer()
                Button(declineLabel, action: onDecline).keyboardShortcut(.cancelAction)
                Button(confirmLabel, action: onConfirm).buttonStyle(.borderedProminent)
                    .tint(starts ? Color.accentColor : Color.red)
                    .disabled(disabled || unavailable != nil)
                    .accessibilityIdentifier("confirm-\(kind.rawValue)-job")
            }.padding(18)
        }.frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

/// The drain banner text: when intake reopens, or why the drain cannot be trusted.
func drainBanner(_ queue: QueueSummary, now: Date = Date()) -> String {
    if let problem = queue.drainError { return problem }
    guard let text = queue.drainUntil, let until = parseDate(text) else { return "Draining until \(queue.drainUntil ?? "an unknown time"). \(QueueAction.drainEffect)" }
    let calendar = Calendar.current
    let time = until.formatted(date: .omitted, time: .shortened)
    let end: String
    if calendar.isDate(until, inSameDayAs: now) {
        end = time
    } else if let tomorrow = calendar.date(byAdding: .day, value: 1, to: now), calendar.isDate(until, inSameDayAs: tomorrow) {
        end = "tomorrow \(time)"
    } else {
        end = until.formatted(date: .abbreviated, time: .shortened)
    }
    return "Draining until \(end). \(QueueAction.drainEffect)"
}

func parseDate(_ value: String) -> Date? {
    let formatter = ISO8601DateFormatter()
    formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
    if let date = formatter.date(from: value) { return date }
    formatter.formatOptions = [.withInternetDateTime]
    return formatter.date(from: value)
}

struct JobDetail: View {
    let job: QueueJob
    let logTail: QueueLogTail
    let desktop: QueueDesktop
    let openLearning: @MainActor (String) -> Void
    let onClose: () -> Void
    @State private var output = "Loading output…"
    @State private var loading = false

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack(alignment: .top) {
                VStack(alignment: .leading, spacing: 5) {
                    Text(job.name).font(.title3.weight(.semibold)).textSelection(.enabled).lineLimit(3)
                    Text("Job #\(job.id) · \(job.stateLabel)").font(.caption).foregroundStyle(job.color)
                }
                Spacer()
                Button("Done", action: onClose).keyboardShortcut(.defaultAction)
                    .accessibilityIdentifier("job-detail-done")
            }
            ScrollView {
            Grid(alignment: .leading, horizontalSpacing: 14, verticalSpacing: 7) {
                detail("Project", job.project)
                detail("Branch", job.branch)
                detail("Directory", job.directory)
                detail("Executable", job.executable)
                if !job.phase.isEmpty { detail("Phase", job.phase) }
                if let value = job.submittedAt { detail("Submitted", formatted(value)) }
                if let value = job.startedAt { detail("Started", formatted(value)) }
                if let value = job.finishedAt { detail("Finished", formatted(value)) }
                if let resources = job.resources {
                    detail("Prediction", resources.prediction.summary)
                    if let duration = resources.prediction.durationSeconds { detail("Expected duration", "\(Int(duration.rounded())) seconds") }
                    detail("Measured usage", resources.observed?.summary ?? "No measurements available.")
                    if let observed = resources.observed {
                        detail("CPU cost", "\(observed.cpuSeconds.formatted(.number.precision(.fractionLength(1)))) CPU-seconds over \(observed.durationSeconds.formatted(.number.precision(.fractionLength(1)))) seconds (\(observed.samples) samples)")
                    }
                    if let decision = resources.decision { detail("Admission", decision.reason) }
                    if let learning = resources.learning {
                        GridRow {
                            Text("Learning").foregroundStyle(.secondary)
                            VStack(alignment: .leading, spacing: 5) {
                                Button(learning.label) { openLearning(learning.id) }
                                    .buttonStyle(.link)
                                Text(learning.reason).foregroundStyle(.secondary).textSelection(.enabled)
                            }.frame(maxWidth: .infinity, alignment: .leading)
                        }
                    }
                } else { detail("Resources", "No measurements or predictions available.") }
            }.font(.caption).frame(maxWidth: .infinity, alignment: .leading)
            }.frame(maxHeight: 200)
            Divider()
            HStack {
                Text("Output").font(.headline)
                Text("Latest 64 KB").font(.caption).foregroundStyle(.secondary)
                Spacer()
                Button("Refresh", systemImage: "arrow.clockwise") { Task { await loadLog() } }.disabled(loading)
                Button("Open log", systemImage: "arrow.up.forward.square") {
                    desktop(.open(URL(fileURLWithPath: job.logPath)))
                }.disabled(job.logPath.isEmpty)
            }
            ScrollView([.horizontal, .vertical]) {
                Text(output).font(.system(size: 11, design: .monospaced)).textSelection(.enabled)
                    .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading).padding(12)
            }.frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(Color(nsColor: .textBackgroundColor)).clipShape(RoundedRectangle(cornerRadius: 6))
        }.padding(18).frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            .task { await loadLog() }
            // Done already has Return; this gives Escape the same action in the full window.
            .background { Button("Done", action: onClose).keyboardShortcut(.cancelAction).opacity(0).accessibilityHidden(true) }
    }

    private func detail(_ label: String, _ value: String) -> some View {
        GridRow {
            Text(label).foregroundStyle(.secondary)
            Text(value.isEmpty ? "Not provided" : value).textSelection(.enabled).lineLimit(3)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
    }
    private func formatted(_ value: String) -> String { parseDate(value)?.formatted(date: .abbreviated, time: .standard) ?? value }
    private func loadLog() async {
        guard !job.logPath.isEmpty else { output = "This job has no output log."; return }
        loading = true
        defer { loading = false }
        do { output = try await logTail(job.logPath) }
        catch { output = "Cannot read output: \(error.localizedDescription)" }
    }
}

