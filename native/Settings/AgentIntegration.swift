import AppKit
import Foundation
import SwiftUI

struct AgentRunnerConfiguration: Codable, Identifiable, Equatable, Sendable {
    let id: String
    let name: String
    let path: String?
    let configured: Bool
    let error: String?
}

struct AgentIntegrationSnapshot: Codable, Sendable {
    let runners: [AgentRunnerConfiguration]
    let instruction: String
}

@MainActor
final class AgentIntegrationStore: ObservableObject {
    @Published private(set) var snapshot: AgentIntegrationSnapshot?
    @Published private(set) var isBusy = false
    @Published private(set) var error: String?
    @Published private(set) var notice: String?
    @Published private(set) var selected: Set<String> = []
    private let command: @Sendable (QueueClient.Command) async throws -> Data

    init(command: @escaping @Sendable (QueueClient.Command) async throws -> Data) {
        self.command = command
    }

    var hasChanges: Bool {
        snapshot?.runners.contains { $0.error == nil && $0.configured != selected.contains($0.id) } ?? false
    }
    var canSave: Bool { !isBusy && hasChanges }

    func select(_ id: String, enabled: Bool) {
        guard !isBusy, snapshot?.runners.contains(where: { $0.id == id && $0.error == nil }) == true else { return }
        if enabled { selected.insert(id) } else { selected.remove(id) }
    }

    func refresh() async {
        guard !isBusy else { return }
        isBusy = true
        defer { isBusy = false }
        do {
            let result = try decode(try await command(.agentsStatus))
            snapshot = result
            selected = Set(result.runners.filter(\.configured).map(\.id))
            error = nil
        } catch { self.error = error.localizedDescription }
    }

    @discardableResult
    func save() -> Task<Void, Never>? {
        guard canSave, let snapshot else { return nil }
        let changes = snapshot.runners.filter { $0.error == nil && $0.configured != selected.contains($0.id) }
        let desired = selected
        isBusy = true
        notice = nil
        error = nil
        return Task {
            defer { isBusy = false }
            do {
                for runner in changes {
                    let action = desired.contains(runner.id) ? "install" : "remove"
                    self.snapshot = try decode(try await command(.agents(action, runner: runner.id)))
                }
                notice = "Instructions saved. Start a new agent session to load them."
            } catch {
                // A preceding runner may have succeeded. Reconcile before offering a retry.
                self.error = "\(error.localizedDescription) Refresh status before retrying; some changes may have been saved."
                if let data = try? await command(.agentsStatus), let latest = try? decode(data) {
                    self.snapshot = latest
                    // The switches show what is installed, not what failed to save.
                    selected = Set(latest.runners.filter(\.configured).map(\.id))
                }
            }
        }
    }

    private func decode(_ data: Data) throws -> AgentIntegrationSnapshot {
        let result = try JSONDecoder().decode(AgentIntegrationSnapshot.self, from: data)
        // Ids follow the CLI pattern; "runners.json" is the registry error row's reserved id.
        let validIds = result.runners.allSatisfy { $0.id == "runners.json" || $0.id.range(of: "^[a-z][a-z0-9-]{0,31}$", options: .regularExpression) != nil }
        guard !result.runners.isEmpty, validIds, Set(result.runners.map(\.id)).count == result.runners.count else {
            throw ClientError.message("Agent integration returned an unexpected runner list.")
        }
        return result
    }
}

struct AgentIntegrationSettings: View {
    @ObservedObject var store: AgentIntegrationStore
    @State private var showInstructions = false

    var body: some View {
        PageScroll {
            Card(title: "Queue instructions", subtitle: "For this macOS account") {
                if let snapshot = store.snapshot {
                    ForEach(Array(snapshot.runners.enumerated()), id: \.element.id) { index, runner in
                        if index > 0 { Divider() }
                        runnerRow(runner)
                    }
                } else if store.isBusy {
                    ProgressView("Checking instruction files…").controlSize(.small)
                }
                if store.isBusy {
                    HStack(spacing: Theme.space2) { ProgressView().controlSize(.small); Text("Updating…").font(.caption).foregroundStyle(Theme.secondary) }
                }
                Text("Turning an agent on adds a marked queue section to its instructions and backs up the file; existing instructions stay in place. Turning it off removes only that section. These are instructions, not enforcement: agents can still run commands directly. Start new sessions afterwards.")
                    .font(.caption).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
            }
            if let error = store.error { NoticeLine(text: error) }
            if let notice = store.notice { NoticeLine(text: notice, symbol: "checkmark.circle", color: Theme.green) }
            if let snapshot = store.snapshot {
                Card(title: "Other harness") {
                    Text("Copy the queue instructions into the harness's shared instructions, or list it in ~/.config/agent-heavy/runners.json to manage it here.")
                        .font(.callout).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
                    DisclosureGroup("Queue instructions", isExpanded: $showInstructions) {
                        Text(snapshot.instruction).font(.system(.caption, design: .monospaced))
                            .frame(maxWidth: .infinity, alignment: .leading).textSelection(.enabled).padding(.top, Theme.space2)
                    }
                }
            }
        }
    }

    /// One switch per agent: on installs the instructions when saved. The state is a word, so nothing else looks clickable.
    private func runnerRow(_ runner: AgentRunnerConfiguration) -> some View {
        // Applies on toggle, like Phone access.
        Toggle(isOn: Binding(get: { store.selected.contains(runner.id) }, set: { store.select(runner.id, enabled: $0); store.save() })) {
            VStack(alignment: .leading, spacing: Theme.space1) {
                HStack(alignment: .firstTextBaseline, spacing: Theme.space2) {
                    Text(runner.name).font(.callout.weight(.medium))
                    Text(runner.configured ? "Installed" : "Not installed").font(.caption.weight(.medium))
                        .foregroundStyle(runner.configured ? Theme.green : Theme.secondary)
                }
                Text(runner.path ?? "Instruction path unavailable").font(.system(.caption, design: .monospaced))
                    .foregroundStyle(Theme.secondary).textSelection(.enabled)
                if let error = runner.error {
                    Text(error).font(.caption).foregroundStyle(Theme.orange).textSelection(.enabled)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .toggleStyle(.switch)
        .disabled(store.isBusy || runner.error != nil)
    }
}
