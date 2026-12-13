import AppKit
import Foundation

struct IconServicesNotReady: LocalizedError {
    let seconds: Int
    var errorDescription: String? { "IconServices agent did not answer within \(seconds) s on this runner" }
}

private final class IconLookup: @unchecked Sendable {
    private let lock = NSLock()
    private var finished = false
    var isDone: Bool { lock.withLock { finished } }
    func done() { lock.withLock { finished = true } }
}

/// The first icon lookup in a process makes a synchronous XPC call to the IconServices agent, and
/// every NSAlert does one while loading. A cold or unresponsive agent would otherwise surface as a
/// main-thread stall inside a scenario. Do that first lookup off the main thread, with a deadline.
/// Returns the seconds the agent took to answer.
func warmIconServices(seconds: Int) async throws -> Double {
    let started = ContinuousClock.now
    let lookup = IconLookup()
    Thread.detachNewThread {
        _ = NSWorkspace.shared.icon(forFile: "/Applications")
        lookup.done()
    }
    while !lookup.isDone {
        guard ContinuousClock.now - started < .seconds(seconds) else { throw IconServicesNotReady(seconds: seconds) }
        try await Task.sleep(for: .milliseconds(50))
    }
    let elapsed = ContinuousClock.now - started
    return Double(elapsed.components.seconds) + Double(elapsed.components.attoseconds) / 1e18
}
