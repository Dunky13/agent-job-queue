import SwiftUI

/// The main window: a sidebar with the sections and settings groups, and the chosen one beside it.
struct AppShell: View {
    let coordinator: WindowCoordinator
    @ObservedObject var shell: AppShellModel
    @ObservedObject var store: QueueStore

    var body: some View {
        NavigationSplitView {
            List(selection: Binding<AppDestination?>(get: { shell.destination }, set: { if let value = $0 { shell.destination = value } })) {
                Section {
                    ForEach(AppDestination.sections) { destination in
                        Label(destination.title, systemImage: destination.symbol)
                            .badge(destination == .queue ? (store.snapshot.map { $0.queue.running + $0.queue.waiting } ?? 0) : 0)
                            .tag(destination)
                    }
                }
                Section("Settings") {
                    ForEach(AppDestination.settings) { destination in
                        Label(destination.title, systemImage: destination.symbol).tag(destination)
                    }
                }
            }
            .navigationSplitViewColumnWidth(min: 180, ideal: 200, max: 260)
        } detail: {
            content
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .navigationTitle(shell.destination.title)
        }
        .frame(minWidth: 760, minHeight: 520)
    }

    @ViewBuilder private var content: some View {
        let routes = coordinator.routes
        switch shell.destination {
        case .queue: QueueSection(store: store, navigation: coordinator.navigation, app: routes)
        case .learning: LearningWindow(store: coordinator.learningStore)
        case .system: SystemSection(store: store)
        case .agents: AgentIntegrationSettings(store: coordinator.integrationStore)
        case .phoneAccess: RemoteAccessSettings(store: coordinator.remoteStore, desktop: routes.desktop)
        case .updates: QueueUpdatesSettings(store: coordinator.updateStore, desktop: routes.desktop)
        case .permissions: PermissionsSettings(desktop: routes.desktop)
        }
    }
}
