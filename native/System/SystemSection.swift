import SwiftUI

/// The Mac's resources as the scheduler sees them: memory and CPU against the headroom, the swap
/// brake, the queue-length advice and, while the Mac is short, the apps using the most.
struct SystemSection: View {
    @ObservedObject var store: QueueStore
    @ObservedObject var settings: QueueSettingsStore
    let openScheduling: () -> Void

    var body: some View {
        PageScroll {
            if let scheduler = store.snapshot?.scheduler {
                resources(scheduler)
                if let text = overHeadroomText(scheduler, settings: settings.settings, running: store.snapshot?.queue.running ?? 0) {
                    NoticeLine(text: text, link: ("Lower the limit or the headroom in Scheduling", openScheduling))
                }
                hogs(scheduler.hogs)
                advice
            } else {
                EmptyState(symbol: "gauge.with.dots.needle.0percent", title: "Resource monitoring unavailable",
                           message: store.snapshot == nil ? "The queue cannot be read right now." : "Update the queue controller to enable resource monitoring.")
            }
            if let error = settings.error { NoticeLine(text: error) }
        }
    }

    private func resources(_ scheduler: QueueScheduler) -> some View {
        Card(title: "Resources", subtitle: scheduler.summary) {
            if let host = scheduler.host {
                let running = store.snapshot?.jobs.filter(\.isRunning).compactMap { $0.resources?.observed } ?? []
                let total = Double(max(host.totalMemoryBytes, 1))
                let queueMemory = Double(running.reduce(Int64(0)) { $0 + $1.memoryBytes })
                let used = Double(host.totalMemoryBytes - host.availableMemoryBytes)
                CapacityMeter(title: "Memory", queue: queueMemory / total, other: max(used - queueMemory, 0) / total,
                    headroom: settings.settings.map { (memoryHeadroomLabel(percent: $0.memory, total: host.totalMemoryBytes),
                                                       memoryHeadroomShare(percent: $0.memory, total: host.totalMemoryBytes)) },
                    legend: "Queue jobs \(resourceBytes(Int64(queueMemory))) · other apps \(resourceBytes(Int64(max(used - queueMemory, 0)))) · \(resourceBytes(host.availableMemoryBytes)) free of \(resourceBytes(host.totalMemoryBytes))",
                    state: pressureWords(host.memoryPressure))
                let cores = Double(max(host.cpuCores, 1))
                let queueCPU = running.reduce(0) { $0 + $1.cpuCores }
                CapacityMeter(title: "CPU", queue: queueCPU / cores, other: max(host.cpuBusyCores - queueCPU, 0) / cores,
                    headroom: settings.settings.map { ("Headroom \($0.cpu)%", Double($0.cpu) / 100) },
                    legend: "Queue jobs \(resourceCores(queueCPU)) · other apps \(resourceCores(max(host.cpuBusyCores - queueCPU, 0))) · \(host.cpuCores) cores",
                    state: nil)
                swap(scheduler)
                Text("Swap \(resourceBytes(host.swapUsedBytes)) used · disk \(resourceBytes(host.diskFreeBytes)) free\(host.complete == false ? " · collecting rates" : "")")
                    .font(.caption.monospacedDigit()).foregroundStyle(Theme.secondary)
            } else {
                Text("Host measurements unavailable.").font(.callout).foregroundStyle(Theme.secondary)
            }
            // Only while the controller is unavailable or still collecting: otherwise the brake and the notice say it.
            if !scheduler.available, !scheduler.reason.isEmpty {
                // Labelled, so the controller's word on this moment is not read as the 7-day advice.
                HStack(alignment: .firstTextBaseline, spacing: Theme.space2) {
                    Text("Scheduler now").font(.callout.weight(.medium))
                    Text(scheduler.reason).font(.callout).foregroundStyle(scheduler.available ? Theme.secondary : Theme.orange)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .accessibilityElement(children: .combine)
            }
        }
    }

    /// The swap brake's state in plain words.
    private func swap(_ scheduler: QueueScheduler) -> some View {
        let (word, detail, color): (String, String, Color) = {
            guard let brake = scheduler.brake else {
                return ("Unknown", "The resource controller has not reported the swap brake.", Theme.secondary)
            }
            if scheduler.mode == .fixed { return ("Off in Fixed", "The swap brake only holds back the extra jobs Adaptive adds.", Theme.secondary) }
            if brake.engaged { return ("Holding extra jobs", brake.reason, Theme.orange) }
            return ("Not needed", "The Mac is not swapping, so Adaptive may add jobs.", Theme.green)
        }()
        return HStack(alignment: .firstTextBaseline, spacing: Theme.space2) {
            Text("Swap brake").font(.callout.weight(.medium))
            Text(word).font(.callout.weight(.medium)).foregroundStyle(color)
            Text(detail).font(.callout).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
        }
        .accessibilityElement(children: .combine)
    }

    @ViewBuilder private var advice: some View {
        Card(title: "Queue advice", subtitle: "From the last 7 days at the current limit") {
            if let advice = settings.advice {
                HStack(alignment: .firstTextBaseline, spacing: Theme.space2) {
                    Text(adviceWord(advice.action)).font(.callout.weight(.medium))
                        .foregroundStyle(advice.action == .keep ? Theme.green : Theme.orange)
                    Text(advice.reason).font(.callout).fixedSize(horizontal: false, vertical: true)
                }
                .accessibilityElement(children: .combine)
                let signals = advice.signals
                Text("\(signals.finishedJobs) finished jobs · at the limit \(percent(signals.fullShare)) of the time · \(durationText(signals.waitSeconds)) waiting · \(learningPlural(signals.kills, "kill"))")
                    .font(.caption.monospacedDigit()).foregroundStyle(Theme.secondary)
                if advice.otherAppsPressure {
                    Text("The pressure came from other apps, not the queue. The apps using the most are below while the Mac is short.")
                        .font(.caption).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
                }
                HStack(spacing: Theme.space1) {
                    Text("Advice only; nothing changes by itself.").font(.caption).foregroundStyle(Theme.secondary)
                    schedulingLink("Change the limit in Scheduling")
                }
            } else {
                Text(settings.isBusy ? "Reading the advice…" : "No advice yet. Use Refresh to read it.").font(.callout).foregroundStyle(Theme.secondary)
            }
        }
    }

    private func hogs(_ hogs: [ResourceHog]?) -> some View {
        Card(title: "Using the most", subtitle: "Listed while the Mac is short of memory or CPU") {
            if let hogs, !hogs.isEmpty {
                ForEach(Array(hogs.enumerated()), id: \.offset) { index, hog in
                    if index > 0 { Divider() }
                    HogRow(hog: hog)
                }
            } else {
                EmptyState(symbol: "checkmark.circle", title: hogs == nil ? "Nothing to point at" : "No single app stands out",
                    message: hogs == nil ? "The Mac has room, so no app is named." : "The Mac is short, but no one app is large enough to name.")
            }
        }
    }

    /// A mention of the Scheduling page, as a link that opens it.
    private func schedulingLink(_ title: String) -> some View {
        Button(title, action: openScheduling).linkStyle().font(.caption)
    }

    private func adviceWord(_ action: QueueAdvice.Action) -> String {
        switch action { case .raise: "Raise"; case .lower: "Lower"; case .keep: "Keep" }
    }
    private func percent(_ share: Double) -> String { share.formatted(.percent.precision(.fractionLength(0))) }
}

/// One resource as a bar: the queue's share, other apps' share and the free rest, with a mark where the headroom starts.
struct CapacityMeter: View {
    let title: String
    let queue: Double
    let other: Double
    /// The headroom's label and the share it keeps free, where the mark sits; nil hides both.
    let headroom: (label: String, share: Double)?
    let legend: String
    let state: (String, Color)?

    var body: some View {
        VStack(alignment: .leading, spacing: Theme.space1) {
            HStack(alignment: .firstTextBaseline) {
                Text(title).font(.callout.weight(.medium))
                if let state { Text(state.0).font(.caption.weight(.medium)).foregroundStyle(state.1) }
                Spacer()
                if let headroom { Text(headroom.label).font(.caption.monospacedDigit()).foregroundStyle(Theme.secondary) }
            }
            GeometryReader { geometry in
                let width = geometry.size.width
                ZStack(alignment: .leading) {
                    Capsule().fill(.quaternary)
                    HStack(spacing: 0) {
                        Rectangle().fill(Color.accentColor).frame(width: width * clamp(queue))
                        Rectangle().fill(Theme.secondary.opacity(0.55)).frame(width: width * clamp(min(other, 1 - clamp(queue))))
                    }
                    .clipShape(Capsule())
                    if let headroom {
                        Rectangle().fill(.primary).frame(width: 2, height: 14)
                            .offset(x: width * (1 - clamp(headroom.share)) - 1)
                    }
                }
            }
            .frame(height: 10)
            .queueMotion(queue + other)
            Text(legend).font(.caption.monospacedDigit()).foregroundStyle(Theme.secondary)
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel([title, state?.0, legend, headroom?.label].compactMap { $0 }.joined(separator: ". "))
    }

    private func clamp(_ value: Double) -> Double { min(max(value, 0), 1) }
}

/// An app or category using much of the Mac, with what to do about it. Rows here open nothing, so they are not buttons.
struct HogRow: View {
    let hog: ResourceHog

    var body: some View {
        VStack(alignment: .leading, spacing: Theme.space1) {
            HStack(alignment: .firstTextBaseline, spacing: Theme.space2) {
                Text(hog.name).font(.callout.weight(.medium))
                TagChip(text: categoryName)
                Spacer()
                Text("\(resourceBytes(hog.memoryBytes)) · \(resourceCores(hog.cpuCores)) · \(learningPlural(hog.processes, "process", plural: "processes"))")
                    .font(.caption.monospacedDigit()).foregroundStyle(Theme.secondary)
            }
            if let suggestion = hog.suggestion {
                Text(suggestion).font(.caption).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
                    .textSelection(.enabled)
            }
        }
        .padding(.vertical, Theme.space1)
        .accessibilityElement(children: .combine)
    }

    private var categoryName: String {
        switch hog.category {
        case "containers": "Containers"
        case "simulators": "Simulators"
        case "agents": "Agents"
        case "browsers": "Browsers"
        case "ides": "Editors"
        case "queue": "Queue jobs"
        default: "App"
        }
    }
}
