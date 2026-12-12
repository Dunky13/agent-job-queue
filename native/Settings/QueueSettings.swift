import SwiftUI

/// The admission settings, the queue-length advice and the login item: what System, General and
/// Scheduling read beside the queue's status.
@MainActor
final class QueueSettingsStore: ObservableObject {
    @Published private(set) var settings: ResourceSettings?
    @Published private(set) var advice: QueueAdvice?
    @Published private(set) var loginItem: QueueServiceManagement.Status?
    /// Reading or saving the headroom and advice.
    @Published private(set) var isBusy = false
    /// Reading or changing the login item; separate, so General never waits on the headroom.
    @Published private(set) var isChangingLogin = false
    @Published private(set) var error: String?
    @Published private(set) var notice: String?
    private let command: @Sendable (QueueClient.Command) async throws -> Data
    private let login: QueueServiceManagement.Adapter

    init(command: @escaping @Sendable (QueueClient.Command) async throws -> Data, loginItem: QueueServiceManagement.Adapter) {
        self.command = command
        login = loginItem
    }

    /// Reads the headroom and the advice for System and Scheduling; a failed read leaves the other and says which failed.
    func refresh() async {
        guard !isBusy else { return }
        isBusy = true
        defer { isBusy = false }
        var failures: [String] = []
        do { settings = try JSONDecoder().decode(ResourceSettings.self, from: try await command(.settingsGet)) }
        catch { failures.append("Could not read the headroom. \(error.localizedDescription)") }
        do { advice = try JSONDecoder().decode(QueueAdvice.self, from: try await command(.advice)) }
        catch { failures.append("Could not read the queue advice. \(error.localizedDescription)") }
        error = failures.isEmpty ? nil : failures.joined(separator: " ")
    }

    /// Reads the login item for General.
    func refreshLogin() async {
        guard !isChangingLogin else { return }
        isChangingLogin = true
        defer { isChangingLogin = false }
        loginItem = await readLoginItem()
    }

    /// Saves one headroom. Values outside 5 to 50 percent never reach the backend.
    @discardableResult
    func setHeadroom(_ key: ResourceSettings.Key, percent: Int) -> Task<Void, Never>? {
        guard !isBusy else { return nil }
        guard ResourceSettings.headroomRange.contains(percent) else {
            error = "Headroom is a whole percent from \(ResourceSettings.headroomRange.lowerBound) to \(ResourceSettings.headroomRange.upperBound)."
            return nil
        }
        isBusy = true
        error = nil
        notice = nil
        return Task {
            defer { isBusy = false }
            do {
                _ = try await command(.setting(key, percent: percent))
                settings = try JSONDecoder().decode(ResourceSettings.self, from: try await command(.settingsGet))
                notice = "\(key == .memory ? "Memory" : "CPU") headroom saved. The next admission decision uses it."
            } catch {
                self.error = "Could not save the headroom. \(error.localizedDescription)"
            }
        }
    }

    @discardableResult
    func setLoginItem(_ enabled: Bool) -> Task<Void, Never>? {
        guard !isChangingLogin else { return nil }
        isChangingLogin = true
        error = nil
        notice = nil
        let login = login
        return Task {
            defer { isChangingLogin = false }
            // Unregistering waits for the system, so it runs off the main actor.
            let result = await Task.detached { () -> Result<Void, Error> in
                Result { try enabled ? login.register() : login.unregister() }
            }.value
            if case .failure(let failure) = result { error = "Could not change the login item. \(failure.localizedDescription)" }
            loginItem = await readLoginItem()
        }
    }

    private func readLoginItem() async -> QueueServiceManagement.Status? {
        let login = login
        return await Task.detached { try? login.status() }.value
    }
}

extension QueueServiceManagement.Status {
    /// The login item's state in plain words.
    var loginWords: String {
        switch self {
        case .enabled: "Agent Queue opens when you log in."
        case .notRegistered: "Agent Queue does not open at login. Setup and updates leave it off."
        case .requiresApproval: "Waiting for your approval in System Settings > General > Login Items & Extensions."
        case .notFound: "This copy of Agent Queue cannot be a login item. Open the installed app to change it."
        }
    }
}

/// Settings > General: whether the app opens at login.
struct GeneralSettings: View {
    @ObservedObject var store: QueueSettingsStore
    let desktop: QueueDesktop

    var body: some View {
        PageScroll {
            Card(title: "Login") {
                Toggle(isOn: Binding(
                    get: { store.loginItem == .enabled || store.loginItem == .requiresApproval },
                    set: { store.setLoginItem($0) })) {
                    // The switch trails the row, as on every Settings page.
                    Text("Open Agent Queue at login").frame(maxWidth: .infinity, alignment: .leading)
                }
                    .toggleStyle(.switch)
                    .disabled(store.isChangingLogin || store.loginItem == nil || store.loginItem == .notFound)
                Text(store.loginItem?.loginWords ?? "Reading the login item…").font(.callout).foregroundStyle(Theme.secondary)
                    .fixedSize(horizontal: false, vertical: true)
                if store.loginItem == .requiresApproval {
                    Button("Open Login Items Settings") {
                        if let url = URL(string: "x-apple.systempreferences:com.apple.LoginItems-Settings.extension") { desktop(.open(url)) }
                    }
                }
                Text("Agent Queue starts its queue, resource scheduler and phone access while it runs, so jobs wait until it opens.")
                    .font(.caption).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
            }
            if let error = store.error { NoticeLine(text: error) }
        }
    }
}

/// Settings > Scheduling: the parallel limit, the scheduling mode and the headroom, with their controls in one column.
struct SchedulingSettings: View {
    @ObservedObject var queue: QueueStore
    @ObservedObject var store: QueueSettingsStore

    var body: some View {
        PageScroll {
            Card(title: "Parallel jobs", subtitle: "Always allowed to run") {
                row("Limit") { QueueSchedulingPickers(store: queue, compact: false, showsMode: false) }
                caption("That many jobs may always run, whatever the Mac has free. Lowering it lets active jobs finish.")
            }
            Card(title: "Mode", subtitle: "Whether extra jobs may start") {
                row("Scheduling") { QueueSchedulingPickers(store: queue, compact: false, showsLimit: false) }
                caption("Fixed runs the limit. Adaptive also starts extra jobs it expects to fit in the spare memory and CPU. Running jobs are never stopped automatically.")
            }
            Card(title: "Headroom", subtitle: "Kept free when Adaptive adds jobs") {
                if let settings = store.settings {
                    headroom("Memory", key: .memory, value: settings.memory)
                    headroom("CPU", key: .cpu, value: settings.cpu)
                } else {
                    Text(store.isBusy ? "Reading the headroom…" : "The headroom could not be read. Use Refresh to try again.")
                        .font(.callout).foregroundStyle(Theme.secondary)
                }
                caption("Extra jobs start only while this much stays free. It never holds back the jobs the limit allows. From \(ResourceSettings.headroomRange.lowerBound) to \(ResourceSettings.headroomRange.upperBound) percent.")
            }
            if let scheduler = queue.snapshot?.scheduler,
               let text = overHeadroomText(scheduler, settings: store.settings, running: queue.snapshot?.queue.running ?? 0) {
                NoticeLine(text: text)
            }
            if let error = store.error { NoticeLine(text: error) }
            if let notice = store.notice { NoticeLine(text: notice, symbol: "checkmark.circle", color: Theme.secondary) }
        }
    }

    /// One control row: the label in a fixed column, so every control on the page starts at the same edge.
    private func row<Control: View>(_ title: String, @ViewBuilder control: () -> Control) -> some View {
        HStack(spacing: Theme.space3) {
            Text(title).frame(width: 96, alignment: .leading)
            control()
            Spacer(minLength: 0)
        }
    }
    private func caption(_ text: String) -> some View {
        Text(text).font(.caption).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
    }

    private func headroom(_ title: String, key: ResourceSettings.Key, value: Int) -> some View {
        row(title) {
            Stepper(value: Binding(get: { value }, set: { store.setHeadroom(key, percent: $0) }), in: ResourceSettings.headroomRange) {
                Text("\(value)%").monospacedDigit().frame(width: 40, alignment: .leading)
            }
            .disabled(store.isBusy)
            .accessibilityLabel("\(title) headroom")
            .accessibilityValue("\(value) percent")
        }
    }
}

/// The over-headroom notice in numbers, for the resource the controller says is over, or nil while the floor
/// leaves the headroom free.
func overHeadroomText(_ scheduler: QueueScheduler, settings: ResourceSettings?, running: Int) -> String? {
    guard scheduler.floorOverHeadroom == true, let host = scheduler.host else { return nil }
    let total = Double(max(host.totalMemoryBytes, 1))
    let free = Double(host.availableMemoryBytes) / total
    let idle = 1 - host.cpuBusyCores / Double(max(host.cpuCores, 1))
    let percent = { (share: Double) in share.formatted(.percent.precision(.fractionLength(0)).rounded(rule: .toNearestOrAwayFromZero)) }
    let jobs = running == 1 ? "1 queue job is" : "\(running) queue jobs are"
    var memory = "\(resourceBytes(host.availableMemoryBytes)) of memory is free (\(percent(free)))"
    if let settings {
        // The controller keeps at least 1 GiB free, more than a small headroom on a small Mac.
        memory += total * Double(settings.memory) / 100 < 1_073_741_824 ? ", less than the 1 GiB minimum headroom" : ", less than your \(settings.memory)% headroom"
    }
    let cpu = "\(percent(idle)) of the CPU is idle\(settings.map { ", less than your \($0.cpu)% headroom" } ?? "")"
    let state = switch scheduler.overHeadroom {
    case .memory: memory
    case .cpu: cpu
    case .both: "\(memory), and \(cpu)"
    // A controller that does not say which resource is over: claim neither.
    case nil: "less than your headroom is free"
    }
    return "Over headroom: \(jobs) running and \(state). The jobs your limit guarantees keep running; no extra job starts until it clears."
}

/// The share of memory the controller keeps free: the operator's headroom, at least 1 GiB.
func memoryHeadroomShare(percent: Int, total: Int64) -> Double {
    max(Double(percent) / 100, 1_073_741_824 / Double(max(total, 1)))
}
/// The memory headroom's label, naming the 1 GiB minimum while it is the larger.
func memoryHeadroomLabel(percent: Int, total: Int64) -> String {
    memoryHeadroomShare(percent: percent, total: total) > Double(percent) / 100 ? "Headroom \(percent)%, at least 1 GiB" : "Headroom \(percent)%"
}

/// The queue advice in a few words beside the Parallel menu, while it says to change the current limit.
func adviceHint(_ advice: QueueAdvice?, limit: Int?) -> String? {
    guard let advice, let current = advice.limit, current == limit else { return nil }
    switch advice.action {
    case .raise: return "Advice: raise to \(current + 1)"
    case .lower: return current > 1 ? "Advice: lower to \(current - 1)" : nil
    case .keep: return nil
    }
}
