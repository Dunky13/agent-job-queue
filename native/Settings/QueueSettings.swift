import SwiftUI

/// The admission settings, the queue-length advice and the login item: what System, General and
/// Scheduling read beside the queue's status.
@MainActor
final class QueueSettingsStore: ObservableObject {
    @Published private(set) var settings: ResourceSettings?
    @Published private(set) var advice: QueueAdvice?
    @Published private(set) var loginItem: QueueServiceManagement.Status?
    @Published private(set) var isBusy = false
    @Published private(set) var error: String?
    @Published private(set) var notice: String?
    private let command: @Sendable (QueueClient.Command) async throws -> Data
    private let login: QueueServiceManagement.Adapter

    init(command: @escaping @Sendable (QueueClient.Command) async throws -> Data, loginItem: QueueServiceManagement.Adapter) {
        self.command = command
        login = loginItem
    }

    /// Reads all three; a failed read leaves the others and says which one failed.
    func refresh() async {
        guard !isBusy else { return }
        isBusy = true
        defer { isBusy = false }
        var failures: [String] = []
        do { settings = try JSONDecoder().decode(ResourceSettings.self, from: try await command(.settingsGet)) }
        catch { failures.append("Could not read the headroom. \(error.localizedDescription)") }
        do { advice = try JSONDecoder().decode(QueueAdvice.self, from: try await command(.advice)) }
        catch { failures.append("Could not read the queue advice. \(error.localizedDescription)") }
        loginItem = await readLoginItem()
        error = failures.isEmpty ? nil : failures.joined(separator: " ")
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
        guard !isBusy else { return nil }
        isBusy = true
        error = nil
        notice = nil
        let login = login
        return Task {
            defer { isBusy = false }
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
        case .notRegistered: "Agent Queue does not open at login."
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
                    .disabled(store.isBusy || store.loginItem == nil || store.loginItem == .notFound)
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

/// Settings > Scheduling: the parallel limit, the scheduling mode and the headroom.
struct SchedulingSettings: View {
    @ObservedObject var queue: QueueStore
    @ObservedObject var store: QueueSettingsStore

    var body: some View {
        PageScroll {
            Card(title: "Parallel jobs", subtitle: "Always allowed to run") {
                QueueSchedulingPickers(store: queue, compact: false)
                Text("The limit is the floor: that many jobs may always run. Adaptive also starts extra jobs it expects to fit in the spare memory and CPU. Running jobs are never stopped automatically.")
                    .font(.caption).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
            }
            Card(title: "Headroom", subtitle: "Kept free when Adaptive adds jobs") {
                if let settings = store.settings {
                    headroom("Memory", key: .memory, value: settings.memory)
                    headroom("CPU", key: .cpu, value: settings.cpu)
                } else {
                    Text(store.isBusy ? "Reading the headroom…" : "The headroom could not be read. Use Refresh to try again.")
                        .font(.callout).foregroundStyle(Theme.secondary)
                }
                Text("Extra jobs above the limit start only while this much stays free. It never holds back the jobs the limit allows. From \(ResourceSettings.headroomRange.lowerBound) to \(ResourceSettings.headroomRange.upperBound) percent.")
                    .font(.caption).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
            }
            if queue.snapshot?.scheduler?.floorOverHeadroom == true {
                NoticeLine(text: "Over headroom: the jobs your parallel limit guarantees leave less than this headroom free. They keep running; lower the limit or the headroom to clear it.")
            }
            if let error = store.error { NoticeLine(text: error) }
            if let notice = store.notice { NoticeLine(text: notice, symbol: "checkmark.circle", color: Theme.secondary) }
        }
    }

    private func headroom(_ title: String, key: ResourceSettings.Key, value: Int) -> some View {
        Stepper(value: Binding(get: { value }, set: { store.setHeadroom(key, percent: $0) }), in: ResourceSettings.headroomRange) {
            HStack(spacing: Theme.space2) {
                Text(title).frame(width: 64, alignment: .leading)
                Text("\(value)%").monospacedDigit().frame(width: 40, alignment: .trailing)
            }
        }
        .disabled(store.isBusy)
        .accessibilityLabel("\(title) headroom")
        .accessibilityValue("\(value) percent")
    }
}
