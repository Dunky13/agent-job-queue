import SwiftUI

/// The main window: a sidebar with the sections and settings groups, and the chosen page beside it.
/// It holds the stores and routes it shows, not the coordinator that owns the window.
struct AppShell: View {
    @ObservedObject var shell: AppShellModel
    @ObservedObject var store: QueueStore
    @ObservedObject var navigation: QueueNavigation
    let routes: QueueAppRoutes
    // Observed for the refresh button's busy state.
    @ObservedObject var learningStore: LearningStore
    @ObservedObject var integrationStore: AgentIntegrationStore
    @ObservedObject var remoteStore: RemoteAccessStore
    @ObservedObject var updateStore: QueueUpdateStore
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
                PageHeader(title: destination.title, subtitle: destination.subtitle, busy: busy(destination),
                           refresh: destination == .permissions ? nil : { refresh(destination) })
                Divider()
                content.frame(maxWidth: .infinity, maxHeight: .infinity)
            }
            // Attached to the whole page: inside it, the inspector laid a toolbar band over the Queue controls.
            .modifier(JobInspector(store: store, navigation: navigation, app: routes, isActive: destination == .queue))
            .navigationTitle(destination.title)
        }
        // A confirmation covers the whole window: sidebar, header and list are disabled and dimmed under it.
        .disabled(navigation.confirmation != nil)
        .accessibilityHidden(navigation.confirmation != nil)
        .overlay { ConfirmationOverlay(store: store, navigation: navigation) }
        .frame(minWidth: 760, minHeight: 520)
    }

    private func busy(_ destination: AppDestination) -> Bool {
        switch destination {
        case .queue, .system: store.isRefreshing || store.isMutating
        case .learning: learningStore.isLoading || learningStore.isMutating
        case .agents: integrationStore.isBusy
        case .phoneAccess: remoteStore.isBusy || remoteStore.isRefreshing
        case .updates: updateStore.isReadingVersion
        case .permissions: false
        }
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
