import AppKit
import SwiftUI
import Foundation
import Darwin
import Combine

struct PreparedQueueSnapshot: Sendable {
    let snapshot: QueueSnapshot
    let running: [QueueJob]
    let waiting: [QueueJob]
    /// Every finished job the status reports, newest first.
    let finished: [QueueJob]

    init(_ snapshot: QueueSnapshot) {
        self.snapshot = snapshot
        running = snapshot.jobs.filter(\.isRunning)
        waiting = snapshot.jobs.filter(\.isWaiting).sorted {
            ($0.queuePosition ?? Int.max, $0.id) < ($1.queuePosition ?? Int.max, $1.id)
        }
        finished = snapshot.jobs.filter { !$0.isRunning && !$0.isWaiting }
            .map { ($0.finishedAt.flatMap(parseDate) ?? .distantPast, $0) }
            .sorted { ($0.0, $0.1.id) > ($1.0, $1.1.id) }.map(\.1)
    }

    static func decode(_ data: Data, comparedTo previous: QueueSnapshot?) async throws -> Self? {
        let preparation = Task<Self?, Error>.detached(priority: .utility) {
            assert(!Thread.isMainThread, "Queue snapshot decoding must stay off the main thread.")
            try Task.checkCancellation()
            let next = try JSONDecoder().decode(QueueSnapshot.self, from: data)
            guard previous?.hasSameContent(as: next) != true else { return nil }
            try Task.checkCancellation()
            return Self(next)
        }
        return try await withTaskCancellationHandler {
            let next = try await preparation.value
            try Task.checkCancellation()
            return next
        } onCancel: { preparation.cancel() }
    }
}

@MainActor
final class QueueStore: ObservableObject {
    @Published private var prepared: PreparedQueueSnapshot?
    // Synchronous assignment is used only by isolated fixture navigation checks.
    // Live refresh publishes one complete, precomputed value from the worker.
    var snapshot: QueueSnapshot? {
        get { prepared?.snapshot }
        set { prepared = newValue.map(PreparedQueueSnapshot.init) }
    }
    var snapshotPublisher: AnyPublisher<QueueSnapshot?, Never> {
        $prepared.map { $0?.snapshot }.eraseToAnyPublisher()
    }
    @Published var error: String?
    @Published var lastRefreshed: Date?
    @Published var isRefreshing = false
    @Published var isMutating = false
    @Published private(set) var isResuming = false
    @Published var notice: String?
    var surfaces = QueueSurfaces()
    private var pollTask: Task<Void, Never>?
    private let pollSleep: PollSleep
    private let statusLoader: @Sendable () async throws -> Data
    private let command: @Sendable (QueueClient.Command) async throws -> Data
    private let snapshotPreparer: @Sendable (Data, QueueSnapshot?) async throws -> PreparedQueueSnapshot?
    private var refreshInFlight = false
    private var refreshRequested = false
    private var mutationRevision = 0
    init(statusLoader: @escaping @Sendable () async throws -> Data,
         command: @escaping @Sendable (QueueClient.Command) async throws -> Data,
         snapshotPreparer: @escaping @Sendable (Data, QueueSnapshot?) async throws -> PreparedQueueSnapshot? = {
             try await PreparedQueueSnapshot.decode($0, comparedTo: $1)
         },
         pollSleep: @escaping PollSleep = { try await Task.sleep(for: $0, clock: .continuous) }) {
        self.pollSleep = pollSleep
        self.statusLoader = statusLoader
        self.command = command
        self.snapshotPreparer = snapshotPreparer
    }

    var running: [QueueJob] { prepared?.running ?? [] }
    var waiting: [QueueJob] { prepared?.waiting ?? [] }
    var finished: [QueueJob] { prepared?.finished ?? [] }
    var isPaused: Bool { QueueAction.resume.isAllowed(in: snapshot) }
    var actionsDisabled: Bool { isRefreshing || isMutating || error != nil }
    func start() {
        guard pollTask == nil else { return }
        pollTask = Task { [weak self, pollSleep] in
            await self?.refresh()
            var ticks = 0
            while !Task.isCancelled {
                do { try await pollSleep(.seconds(2)) } catch { return }
                guard let self else { return }
                ticks += 1
                if surfaces.visibleCount > 0 || ticks % 5 == 0 { await refresh() }
            }
        }
    }

    /// A surface just came on screen: refresh without waiting for the next poll.
    @discardableResult
    func appear() -> Task<Void, Never> { Task { await refresh() } }

    func refresh(manual: Bool = false) async {
        guard !isMutating else { return }
        guard !refreshInFlight else { refreshRequested = true; return }
        refreshInFlight = true
        let revision = mutationRevision
        let showProgress = manual || snapshot == nil
        if showProgress { isRefreshing = true }
        defer {
            refreshInFlight = false
            if showProgress { isRefreshing = false }
            if refreshRequested {
                refreshRequested = false
                Task { await refresh() }
            }
        }
        do {
            let data = try await statusLoader()
            guard revision == mutationRevision, !isMutating else { return }
            let next = try await snapshotPreparer(data, snapshot)
            try Task.checkCancellation()
            guard revision == mutationRevision, !isMutating else { return }
            if let next {
                prepared = next
                lastRefreshed = Date()
            }
            if error != nil { error = nil }
        } catch is CancellationError {
            // A discarded refresh is not a controller failure.
        } catch {
            guard revision == mutationRevision, !isMutating else { return }
            if self.error != error.localizedDescription { self.error = error.localizedDescription }
        }
    }

    @discardableResult
    func dispatch(_ action: QueueAction) -> Task<Void, Never>? {
        guard !actionsDisabled, action.isAllowed(in: snapshot) else { return nil }
        // Reserve before scheduling asynchronous I/O so polling and other windows
        // cannot silently consume the user's confirmed action between these steps.
        isMutating = true
        if action == .resume { isResuming = true }
        mutationRevision += 1
        notice = nil
        return Task { await complete(action) }
    }

    private func complete(_ action: QueueAction) async {
        do {
            let answer = try await command(action.command)
            notice = try JSONDecoder().decode(QueueActionResult.self, from: answer).message
            error = nil
        } catch {
            self.error = error.localizedDescription
            isResuming = false
            isMutating = false
            return
        }
        isResuming = false
        isMutating = false
        await refresh()
    }
}

struct QueueConfirmation {
    let kind: QueueConfirmationKind
    let job: QueueJob
}

@MainActor
final class QueueNavigation: ObservableObject {
    @Published var selected: QueueJob?
    @Published var confirmation: QueueConfirmation?
    /// A list section the Queue page scrolls to once, then clears.
    @Published var reveal: String?
    static let finished = "finished"
    func show(_ job: QueueJob) { selected = job }
    func back() { selected = nil }
    func request(_ kind: QueueConfirmationKind, job: QueueJob) {
        selected = nil
        confirmation = QueueConfirmation(kind: kind, job: job)
    }
    func decline() { confirmation = nil }

    /// The one entry point for surfaces: asks first when the action needs confirmation.
    @discardableResult
    func perform(_ action: QueueAction, in store: QueueStore) -> Task<Void, Never>? {
        guard let kind = action.confirmation else { return store.dispatch(action) }
        if let job = action.job { request(kind, job: job) }
        return nil
    }

    func unavailability(in store: QueueStore) -> String? {
        guard let confirmation else { return "No action is awaiting confirmation." }
        guard let current = store.snapshot?.jobs.first(where: { $0.id == confirmation.job.id }) else {
            return "This job is no longer in the current queue. Return to the queue to see its latest status."
        }
        if !confirmation.kind.action(for: current).isAllowed(in: store.snapshot) {
            return confirmation.kind.reason(for: current) ?? "Return to the queue to see its latest status."
        }
        return nil
    }

    @discardableResult
    func confirm(in store: QueueStore) -> Task<Void, Never>? {
        guard !store.actionsDisabled, unavailability(in: store) == nil,
              let confirmation,
              let current = store.snapshot?.jobs.first(where: { $0.id == confirmation.job.id }) else { return nil }
        guard let dispatch = store.dispatch(confirmation.kind.action(for: current)) else { return nil }
        // Reservation and consumption both finish before yielding the main actor.
        self.confirmation = nil
        return dispatch
    }
}
