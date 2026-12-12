import AppKit
import SwiftUI
import Foundation
import Darwin
import Combine

enum QueueAppAction: Int, CaseIterable, Identifiable {
    case openWindow, learnedWorkloads, updates, integration, remoteAccess, quit
    var id: Int { rawValue }
    static let settings: [Self] = [.learnedWorkloads, .updates, .integration, .remoteAccess]
    static let quitExplanation = "Quitting stops the queue. Running jobs continue; the queue reopens paused if any were active."

    var title: String {
        switch self {
        case .openWindow: "Open window"
        case .learnedWorkloads: "Learned workloads…"
        case .updates: "About and updates…"
        case .integration: "Agent integration…"
        case .remoteAccess: "Remote access settings…"
        case .quit: "Quit Agent Queue"
        }
    }
    var symbol: String {
        switch self {
        case .openWindow: "arrow.up.left.and.arrow.down.right"
        case .learnedWorkloads: "chart.bar.doc.horizontal"
        case .updates: "info.circle"
        case .integration: "terminal"
        case .remoteAccess: "network"
        case .quit: "power"
        }
    }
}
