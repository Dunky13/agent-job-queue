import AppKit
import SwiftUI
import Foundation
import Darwin
import Combine

struct RemoteStatus: Codable, Sendable {
    let enabled: Bool
    let configured: Bool
    let running: Bool
    let url: String
    let port: Int
    let username: String
    let certificatePath: String
    let error: String?
}

private struct RemoteConfiguration: Encodable { let password: String }

@MainActor
final class RemoteAccessStore: ObservableObject {
    @Published var status: RemoteStatus?
    @Published var error: String?
    @Published var notice: String?
    @Published var isBusy = false
    @Published var isRefreshing = false
    var surfaces = QueueSurfaces()
    private var pollTask: Task<Void, Never>?
    private let pollSleep: PollSleep
    /// Runs `agent-remote serve` as a child of the app. Nil for unmanaged launches.
    var supervisor: QueueHelperSupervisor?
    private let command: @Sendable (QueueClient.Command) async throws -> Data

    init(command: @escaping @Sendable (QueueClient.Command) async throws -> Data,
         pollSleep: @escaping PollSleep = { try await Task.sleep(for: $0, clock: .continuous) }) {
        self.pollSleep = pollSleep
        self.command = command
    }

    var effectiveError: String? { status?.error ?? error }
    var needsAttention: Bool { effectiveError != nil }
    var statusLabel: String {
        if needsAttention { return "Needs attention" }
        if isBusy { return "Applying settings…" }
        guard let status else { return isRefreshing ? "Loading status…" : "Status unavailable" }
        if status.running { return "Available over HTTPS on your home LAN" }
        if status.enabled { return "Enabled, waiting for the HTTPS service" }
        return "Off"
    }

    /// Polls while a surface is visible. Returns the new loop, or nil when none was started.
    @discardableResult
    func startPolling() -> Task<Void, Never>? {
        guard pollTask == nil else { return nil }
        pollTask = Task { [weak self, pollSleep] in
            while !Task.isCancelled {
                guard let self else { return }
                guard surfaces.visibleCount > 0 else { pollTask = nil; return }
                await refresh()
                do { try await pollSleep(.seconds(5)) } catch { return }
            }
        }
        return pollTask
    }

    func refresh() async {
        guard !isBusy, !isRefreshing else { return }
        isRefreshing = true
        defer { isRefreshing = false }
        do {
            status = try JSONDecoder().decode(RemoteStatus.self,
                from: await command(.remoteStatus))
            error = status?.error
        } catch { self.error = error.localizedDescription }
    }

    func setEnabled(_ enabled: Bool) {
        guard !isBusy, !isRefreshing, let status,
              !enabled || status.configured else { return }
        isBusy = true
        notice = nil
        Task {
            defer { isBusy = false }
            do {
                let data = try await command(.remoteEnabled(enabled))
                self.status = try JSONDecoder().decode(RemoteStatus.self, from: data)
                if enabled { supervisor?.start(.remote) } else { await supervisor?.stop(.remote) }
                error = self.status?.error
                notice = enabled ? "Remote access enabled." : "Remote access disabled. Local jobs continue running."
            } catch { self.error = error.localizedDescription }
        }
    }

    static func acceptsPassword(_ password: String) -> Bool {
        guard password.unicodeScalars.count >= 4, password.utf8.count <= 72 else { return false }
        let forbidden = CharacterSet.controlCharacters.union(.illegalCharacters).union(.newlines)
        return password.unicodeScalars.allSatisfy { scalar in
            guard !forbidden.contains(scalar) else { return false }
            switch scalar.properties.generalCategory {
            case .control, .format, .surrogate, .privateUse, .unassigned, .lineSeparator, .paragraphSeparator:
                return false
            case .spaceSeparator:
                return scalar.value == 0x20
            default:
                return true
            }
        }
    }

    @discardableResult
    func configure(password: String, enable: Bool) -> Bool {
        guard !isBusy, !isRefreshing, Self.acceptsPassword(password) else { return false }
        isBusy = true
        error = nil
        notice = nil
        Task {
            defer { isBusy = false }
            do {
                // The password is JSON-encoded directly into a private stdin pipe.
                // It is never an argument, environment variable, log, or disk file.
                let input = try JSONEncoder().encode(RemoteConfiguration(password: password))
                let data = try await command(.remoteConfigure(input))
                status = try JSONDecoder().decode(RemoteStatus.self, from: data)
                if enable {
                    status = try JSONDecoder().decode(RemoteStatus.self,
                        from: await command(.remoteEnabled(true)))
                    supervisor?.start(.remote)
                }
                error = status?.error
                notice = enable ? "Password saved and remote access enabled." : "Remote access password updated."
            } catch {
                // Never reflect an accidentally echoed password into the settings UI.
                self.error = error.localizedDescription.replacingOccurrences(of: password, with: "[redacted]")
            }
        }
        return true
    }
}

struct RemoteAccessSettings: View {
    @ObservedObject var store: RemoteAccessStore
    let desktop: QueueDesktop
    @State private var password = ""
    @State private var copied = false

    private var canSave: Bool {
        !store.isBusy && !store.isRefreshing && RemoteAccessStore.acceptsPassword(password)
    }
    private var remoteURL: URL? {
        guard let value = store.status?.url, let url = URL(string: value), url.scheme == "https", url.host != nil else { return nil }
        return url
    }

    var body: some View {
        PageScroll {
            Card(title: "Remote access") {
                Toggle(isOn: Binding(get: { store.status?.enabled ?? false }, set: { store.setEnabled($0) })) {
                    HStack(spacing: Theme.space2) {
                        Text("Allow phone access")
                        Text(store.statusLabel).font(.caption.weight(.medium)).foregroundStyle(statusColor)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
                .toggleStyle(.switch)
                .disabled(store.isBusy || store.isRefreshing
                    || (store.status?.configured != true && store.status?.enabled != true))
                if store.status?.configured != true {
                    Text("Set a password below to enable access. Remote access starts turned off.")
                        .font(.caption).foregroundStyle(Theme.secondary)
                }
                if let error = store.effectiveError { NoticeLine(text: error) }
                if let notice = store.notice, !store.needsAttention { NoticeLine(text: notice, symbol: "checkmark.circle", color: Theme.secondary) }
            }
            Card(title: "Phone sign-in") {
                Grid(alignment: .leading, horizontalSpacing: Theme.space3, verticalSpacing: Theme.space2) {
                    GridRow {
                        Text("Username").foregroundStyle(Theme.secondary)
                        Text(store.status?.username ?? "agent").textSelection(.enabled)
                    }
                    GridRow {
                        Text("New password").foregroundStyle(Theme.secondary)
                        // A bordered field, so the input is visible before anything is typed.
                        SecureField("At least 4 characters", text: $password).textContentType(.newPassword)
                            .textFieldStyle(.roundedBorder).frame(maxWidth: 280)
                            .disabled(store.isBusy)
                            .accessibilityLabel("New password")
                    }
                }
                Text("No special characters required.").font(.caption).foregroundStyle(Theme.secondary)
                Button(store.status?.enabled == true ? "Update password" : "Save password and enable") {
                    let submittedPassword = password
                    if store.configure(password: submittedPassword, enable: store.status?.enabled != true) {
                        password = ""
                    }
                }.primaryAction(enabled: canSave)
            }
            Card(title: "Connect from your phone") {
                if let remoteURL {
                    Text(remoteURL.absoluteString).font(.system(.callout, design: .monospaced)).textSelection(.enabled)
                    HStack {
                        Button(copied ? "Copied" : "Copy address", systemImage: "doc.on.doc") {
                            desktop(.copy(remoteURL.absoluteString))
                            copied = true
                        }
                        Button("Open", systemImage: "arrow.up.forward.square") { desktop(.open(remoteURL)) }
                            .secondaryAction(enabled: store.status?.running == true)
                    }
                } else { Text("The phone address appears after setup.").font(.caption).foregroundStyle(Theme.secondary) }
                VStack(alignment: .leading, spacing: Theme.space3) {
                    instruction(1, "Transfer the certificate to your phone", "Send public root.crt to Android over USB or your preferred file transfer, or to iPhone with AirDrop or Files. Use Share certificate or Show in Finder below.")
                    if let path = store.status?.certificatePath, !path.isEmpty {
                        HStack {
                            ShareLink(item: URL(fileURLWithPath: path)) { Label("Share certificate", systemImage: "square.and.arrow.up") }
                            Button("Show in Finder", systemImage: "folder") {
                                desktop(.reveal(URL(fileURLWithPath: path)))
                            }
                        }
                    }
                    instruction(2, "On Android, install it as a CA certificate", "Go to Settings > Security & privacy > More security settings > Encryption & credentials > Install a certificate > CA certificate. Select root.crt and confirm your PIN. Labels vary by device; search Settings for CA certificate. Choose CA certificate for HTTPS.")
                    instruction(3, "On iPhone, install and trust the profile", "Open root.crt from AirDrop or Files. Install the downloaded profile under Settings > General > VPN & Device Management, then turn on full trust for it under Settings > General > About > Certificate Trust Settings.")
                    instruction(4, "Open the address and sign in", "Open the address above in Chrome, Safari or your browser. Sign in as agent with your saved password.")
                }
                Text("Your existing VPN must route to the home LAN. Use the same address while connected to that VPN.")
                    .font(.caption).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
            }
        }
        .onDisappear { password = "" }
    }

    private var statusColor: Color {
        if store.needsAttention { return Theme.orange }
        if store.status?.running == true { return Theme.green }
        return store.status?.enabled == true ? Theme.orange : Theme.secondary
    }
    private func instruction(_ number: Int, _ title: String, _ explanation: String) -> some View {
        HStack(alignment: .top, spacing: Theme.space2) {
            Text(String(number)).font(.caption.weight(.semibold)).foregroundStyle(Theme.secondary).frame(width: 16)
            VStack(alignment: .leading, spacing: Theme.space1) {
                Text(title).font(.callout.weight(.medium))
                Text(explanation).font(.caption).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
            }
        }
    }
}
