import Foundation

/// The app-level actions. The status item's menu, the main menu and the panel all list them from here,
/// so their names, symbols and shortcuts match everywhere.
enum QueueAppAction: Int, CaseIterable, Identifiable {
    case openWindow, settings, quit
    var id: Int { rawValue }
    static let quitExplanation = "Quitting stops the queue. Running jobs continue; the queue reopens paused if any were active."

    var title: String {
        switch self {
        case .openWindow: "Open Agent Queue"
        case .settings: "Settings…"
        case .quit: "Quit Agent Queue"
        }
    }
    var symbol: String {
        switch self {
        case .openWindow: "macwindow"
        case .settings: "gearshape"
        case .quit: "power"
        }
    }
    var keyEquivalent: String {
        switch self {
        case .openWindow: ""
        case .settings: ","
        case .quit: "q"
        }
    }
}
