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
    @ObservedObject var settingsStore: QueueSettingsStore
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
                           maxWidth: destination.usesContentWidth ? Theme.contentWidth : nil,
                           refresh: destination == .permissions ? nil : { refresh(destination) }) {
                    if destination == .system { AssistButton() }
                }
                Divider()
                content.frame(maxWidth: .infinity, maxHeight: .infinity)
            }
            // Attached to the whole page: inside it, the inspector laid a toolbar band over the Queue controls.
            // One inspector for every page; two chained inspectors drew an empty column.
            .inspector(isPresented: Binding(get: { inspecting(destination) }, set: { if !$0 { closeInspector(destination) } })) {
                Group {
                    switch destination {
                    case .queue: JobInspector(store: store, navigation: navigation, app: routes)
                    case .learning: LearningInspector(store: learningStore)
                    default: EmptyView()
                    }
                }
                // Narrower, the job detail truncates its Output buttons.
                .inspectorColumnWidth(min: 380, ideal: 380, max: 560)
            }
            .queueMotion(navigation.selected?.id)
            .queueMotion(learningStore.selectedID)
        }
        // A confirmation covers the whole window: sidebar, header and list are disabled and dimmed under it.
        .disabled(navigation.confirmation != nil)
        .accessibilityHidden(navigation.confirmation != nil)
        .overlay { ConfirmationOverlay(store: store, navigation: navigation) }
        // The sidebar's 180, the Queue list's own minimum (about 480, set by its controls) and the inspector's 380
        // must fit together, or the inspector is cut off at the window's edge.
        .frame(minWidth: 1040, minHeight: 520)
    }

    private func inspecting(_ destination: AppDestination) -> Bool {
        switch destination {
        case .queue: navigation.selected != nil
        case .learning: learningStore.selectedID != nil
        default: false
        }
    }
    private func closeInspector(_ destination: AppDestination) {
        if destination == .queue { navigation.back() } else if destination == .learning { learningStore.deselect() }
    }

    private func busy(_ destination: AppDestination) -> Bool {
        switch destination {
        case .queue: store.isRefreshing || store.isMutating
        case .system, .scheduling: store.isRefreshing || store.isMutating || settingsStore.isBusy
        case .general: settingsStore.isChangingLogin
        case .learning: learningStore.isLoading || learningStore.isMutating
        case .agents: integrationStore.isBusy
        case .phoneAccess: remoteStore.isBusy || remoteStore.isRefreshing
        case .updates: updateStore.isReadingVersion
        case .permissions: false
        }
    }

    @ViewBuilder private var content: some View {
        switch shell.destination {
        case .queue: QueueSection(store: store, navigation: navigation, settings: settingsStore, app: routes)
        case .learning: LearningSection(store: learningStore)
        case .system: SystemSection(store: store, settings: settingsStore, openScheduling: { shell.destination = .scheduling })
        case .general: GeneralSettings(store: settingsStore, desktop: routes.desktop)
        case .scheduling: SchedulingSettings(queue: store, store: settingsStore)
        case .agents: AgentIntegrationSettings(store: integrationStore)
        case .phoneAccess: RemoteAccessSettings(store: remoteStore, desktop: routes.desktop)
        case .updates: QueueUpdatesSettings(store: updateStore, desktop: routes.desktop)
        case .permissions: PermissionsSettings(desktop: routes.desktop)
        }
    }
}
