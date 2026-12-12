import SwiftUI

/// The Mac's resources as the scheduler sees them. PR 5b adds advice, hogs and the swap brake.
struct SystemSection: View {
    @ObservedObject var store: QueueStore

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: Theme.space4) {
                AssistButton().frame(maxWidth: .infinity, alignment: .trailing)
                if let scheduler = store.snapshot?.scheduler {
                    card("Resources", subtitle: scheduler.summary) {
                        if let host = scheduler.host {
                            HostMeters(host: host, reason: scheduler.reason)
                            Text(host.summary).font(.caption).foregroundStyle(Theme.secondary)
                            Text("Swap \(resourceBytes(host.swapUsedBytes)) used · disk \(resourceBytes(host.diskFreeBytes)) free")
                                .font(.caption.monospacedDigit()).foregroundStyle(Theme.secondary)
                        } else {
                            Text("Host measurements unavailable.").font(.callout).foregroundStyle(Theme.secondary)
                        }
                        if !scheduler.reason.isEmpty {
                            Text(scheduler.reason).font(.callout).foregroundStyle(scheduler.available ? Theme.secondary : Theme.orange)
                        }
                    }
                } else {
                    EmptyState(symbol: "gauge.with.dots.needle.0percent", title: "Resource monitoring unavailable",
                               message: store.snapshot == nil ? "The queue cannot be read right now." : "Update the queue controller to enable resource monitoring.")
                }
            }
            .padding(Theme.space5)
            .frame(maxWidth: 720, alignment: .leading)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }

    private func card<Content: View>(_ title: String, subtitle: String, @ViewBuilder content: () -> Content) -> some View {
        VStack(alignment: .leading, spacing: Theme.space2) {
            SectionHeader(title: title, subtitle: subtitle)
            content()
        }
        .padding(Theme.space4)
        .background(RoundedRectangle(cornerRadius: Theme.radiusM).fill(.quaternary.opacity(0.5)))
    }
}
