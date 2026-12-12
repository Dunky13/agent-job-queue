import SwiftUI

/// The main window: a sidebar with the sections and settings groups, and the chosen page beside it.
/// It holds the stores and routes it shows, not the coordinator that owns the window.
struct AppShell: View {
    @ObservedObject var shell: AppShellModel
    @ObservedObject var store: QueueStore
    let navigation: QueueNavigation
    let routes: QueueAppRoutes
    let learningStore: LearningStore
    let integrationStore: AgentIntegrationStore
    let remoteStore: RemoteAccessStore
    let updateStore: QueueUpdateStore
    /// Reloads a page; nil for pages with nothing to reload.
    let refresh: @MainActor (AppDestination) -> Void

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
            let destination = shell.destination
            VStack(spacing: 0) {
                PageHeader(title: destination.title, subtitle: destination.subtitle,
                           refresh: destination == .permissions ? nil : { refresh(destination) })
                Divider()
                content.frame(maxWidth: .infinity, maxHeight: .infinity)
            }
            // Attached to the whole page: inside it, the inspector laid a toolbar band over the Queue controls.
            .modifier(JobInspector(store: store, navigation: navigation, app: routes, isActive: destination == .queue))
            .navigationTitle(destination.title)
        }
        .frame(minWidth: 760, minHeight: 520)
    }

    @ViewBuilder private var content: some View {
        switch shell.destination {
        case .queue: QueueSection(store: store, navigation: navigation, app: routes)
        case .learning: LearningWindow(store: learningStore)
        case .system: SystemSection(store: store)
        case .agents: AgentIntegrationSettings(store: integrationStore)
        case .phoneAccess: RemoteAccessSettings(store: remoteStore, desktop: routes.desktop)
        case .updates: QueueUpdatesSettings(store: updateStore, desktop: routes.desktop)
        case .permissions: PermissionsSettings(desktop: routes.desktop)
        }
    }
}
