import Foundation

/// An operator decision on the queue or one job. The action owns its rules; callers ask it
/// instead of reading job flags, so menus, confirmations and the store cannot disagree.
enum QueueAction: Equatable {
    case next(QueueJob), last(QueueJob), start(QueueJob), cancel(QueueJob)
    /// Moves several waiting jobs to the front or end of their lanes in one change, in the order they have.
    case move([QueueJob], toFront: Bool)
    /// Stops a running job's processes, or starts a paused job's again.
    case pauseJob(QueueJob), resumeJob(QueueJob)
    case resume
    /// Closes intake for a while; the daemon reopens it on its own when the time is up.
    case drain(minutes: Int)
    case undrain
    case limit(Int)
    case scheduling(SchedulingMode)

    /// The job a job action targets.
    var job: QueueJob? {
        switch self {
        case .next(let job), .last(let job), .start(let job), .cancel(let job), .pauseJob(let job), .resumeJob(let job): job
        case .move, .resume, .drain, .undrain, .limit, .scheduling: nil
        }
    }

    /// The controller verb; for confirmations it is also the command-line spelling.
    var name: String {
        switch self {
        case .next: "next"
        case .last: "last"
        case .move(_, let toFront): toFront ? "next" : "last"
        case .start: "start"
        case .cancel: "cancel"
        case .pauseJob: "pause-job"
        case .resumeJob: "resume-job"
        case .resume: "resume"
        case .drain: "drain"
        case .undrain: "undrain"
        case .limit: "limit"
        case .scheduling: "scheduling"
        }
    }

    /// The one list of actions that ask for confirmation.
    var confirmation: QueueConfirmationKind? {
        switch self {
        case .start: .start
        case .cancel: .cancel
        case .next, .last, .move, .pauseJob, .resumeJob, .resume, .drain, .undrain, .limit, .scheduling: nil
        }
    }

    /// Whether the controller permits this action now. Store-level busy and read-only
    /// states are separate and apply on top.
    func isAllowed(in snapshot: QueueSnapshot?) -> Bool {
        let actions = snapshot?.queue.actions
        switch self {
        case .next(let job): return job.actions.next.enabled
        case .last(let job): return job.actions.last.enabled
        case .move(let jobs, let toFront):
            return !jobs.isEmpty && jobs.allSatisfy { toFront ? $0.actions.next.enabled : $0.actions.last.enabled }
        case .start(let job): return job.actions.start.enabled
        case .cancel(let job): return job.actions.cancel.enabled
        case .pauseJob(let job): return job.actions.pause.enabled
        case .resumeJob(let job): return job.actions.resume.enabled
        case .resume: return actions?.resume.enabled ?? false
        case .drain(let minutes): return actions.map { $0.drain.enabled && $0.drain.choices.contains { $0.value == minutes && $0.enabled } } ?? false
        case .undrain: return actions?.undrain.enabled ?? false
        case .limit(let limit): return actions?.limit.allows(limit) ?? false
        case .scheduling(let mode): return actions?.scheduling.allows(mode) ?? false
        }
    }

    var command: QueueClient.Command {
        switch self {
        case .resume: .resume
        case .drain(let minutes): .drain(minutes: minutes)
        // Ending a drain leaves a pause alone; Resume is its own control.
        case .undrain: .undrainKeepPausedWithMessage
        case .limit(let limit): .limit(limit)
        case .scheduling(let mode): .scheduling(mode)
        case .move(let jobs, _): .jobsAction(name, ids: jobs.map(\.id))
        case .next(let job), .last(let job), .start(let job), .cancel(let job), .pauseJob(let job), .resumeJob(let job): .jobAction(name, id: job.id)
        }
    }
}

/// The actions that need a second step before they are sent.
enum QueueConfirmationKind: String {
    case start, cancel

    func action(for job: QueueJob) -> QueueAction {
        switch self {
        case .start: .start(job)
        case .cancel: .cancel(job)
        }
    }

    /// The confirmation the controller words for `job`. It is there whether or not the action is still allowed
    /// (decoding refuses a job without it), so a panel opened before the job changed keeps its words.
    func confirm(for job: QueueJob) -> ActionConfirm {
        guard let confirm = switch self { case .start: job.actions.start.confirm; case .cancel: job.actions.cancel.confirm } else {
            preconditionFailure("A decoded job carries its start and cancel confirmations")
        }
        return confirm
    }

    /// Why the confirmation can no longer proceed, in the controller's words. A refused action always has one
    /// (decoding refuses it otherwise).
    func reason(for job: QueueJob) -> String {
        guard let reason = switch self { case .start: job.actions.start.reason; case .cancel: job.actions.cancel.reason } else {
            preconditionFailure("A decoded refused action carries its reason")
        }
        return reason
    }
}
