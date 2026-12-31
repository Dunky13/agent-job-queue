import AppKit
import SwiftUI
import Foundation
import Darwin
import Combine

struct QueueSnapshot: Codable, Sendable {
    let updatedAt: String
    var queue: QueueSummary
    let jobs: [QueueJob]
    var scheduler: QueueScheduler? = nil
    // Daemons that predate plugin lanes omit these; treat that as the default lane alone.
    var lanes: [QueueLane]? = nil
    var plugins: [QueuePlugin]? = nil

    func hasSameContent(as other: QueueSnapshot) -> Bool {
        queue == other.queue && jobs == other.jobs && scheduler == other.scheduler && lanes == other.lanes && plugins == other.plugins
    }
}

struct QueueLane: Codable, Sendable, Equatable {
    let name: String
    let label: String
    let plugin: String?
    let concurrency: Int
    let priority: Int
    let sharesLimit: Bool
    let running: Int
    let held: Int
    let waiting: Int
    var removed: Bool? = nil
}

struct QueuePlugin: Codable, Sendable, Equatable {
    let name: String
    let loaded: Bool
    let error: String?
    var warning: String? = nil
    let lanes: [String]
}

/// How the controller says a word is colored; each surface maps it to its own color token.
enum QueueTone: String, Codable, Sendable {
    case neutral, positive, caution, critical
    var color: Color {
        switch self {
        case .neutral: Theme.secondary
        case .positive: Theme.green
        case .caution: Theme.orange
        case .critical: Theme.red
        }
    }
}

/// The glyph the controller names for a job, and the list it belongs to.
enum JobIcon: String, Codable, CaseIterable, Sendable { case running, paused, waiting, failed, succeeded, stopped }
enum JobList: String, Codable, Sendable { case running, waiting, finished }

/// The queue's icon state the controller reports; `QueueBrand.Mark` draws it.
enum QueueMarkName: String, Codable, Sendable { case idle, running, paused, draining, attention }

/// A confirmation the controller asks before an action: its title, body and the two buttons.
struct ActionConfirm: Codable, Sendable, Equatable {
    let action: String
    let body: String
    let decline: String
    let title: String
}

/// One control as the controller reports it: whether to show it, whether it may be used, and why not.
struct ActionState: Codable, Sendable, Equatable {
    let visible: Bool
    let enabled: Bool
    var reason: String? = nil
    var confirm: ActionConfirm? = nil

    init(visible: Bool, enabled: Bool, reason: String? = nil, confirm: ActionConfirm? = nil) {
        self.visible = visible; self.enabled = enabled; self.reason = reason; self.confirm = confirm
    }

    /// A refused action always says why; a controller that does not is not understood.
    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        visible = try values.decode(Bool.self, forKey: .visible)
        enabled = try values.decode(Bool.self, forKey: .enabled)
        reason = try values.decodeIfPresent(String.self, forKey: .reason)
        confirm = try values.decodeIfPresent(ActionConfirm.self, forKey: .confirm)
        guard enabled || reason?.isEmpty == false else {
            throw DecodingError.dataCorruptedError(forKey: .reason, in: values, debugDescription: "A refused action carries its reason")
        }
    }
}

struct JobActions: Codable, Sendable, Equatable {
    let cancel: ActionState
    let last: ActionState
    let next: ActionState
    /// Open the log: Go shows it for a finished job that kept one.
    let openLog: ActionState
    /// Pause a running command or resume a paused one: Go shows Pause for a running command and Resume for a paused one.
    let pause: ActionState
    let resume: ActionState
    let start: ActionState
}

struct ActionChoice<Value: Codable & Sendable & Equatable>: Codable, Sendable, Equatable {
    let enabled: Bool
    let label: String
    let value: Value
}

struct ChoiceActionState<Value: Codable & Sendable & Equatable>: Codable, Sendable, Equatable {
    let choices: [ActionChoice<Value>]
    let enabled: Bool
    let visible: Bool
    var reason: String? = nil

    init(choices: [ActionChoice<Value>], enabled: Bool, visible: Bool, reason: String? = nil) {
        self.choices = choices; self.enabled = enabled; self.visible = visible; self.reason = reason
    }

    /// A refused action always says why, as for any other control.
    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        choices = try values.decode([ActionChoice<Value>].self, forKey: .choices)
        enabled = try values.decode(Bool.self, forKey: .enabled)
        visible = try values.decode(Bool.self, forKey: .visible)
        reason = try values.decodeIfPresent(String.self, forKey: .reason)
        guard enabled || reason?.isEmpty == false else {
            throw DecodingError.dataCorruptedError(forKey: .reason, in: values, debugDescription: "A refused action carries its reason")
        }
    }

    /// Whether `value` may be chosen now.
    func allows(_ value: Value) -> Bool { enabled && choices.contains { $0.value == value && $0.enabled } }
}

struct DrainActionState: Codable, Sendable, Equatable {
    let choices: [ActionChoice<Int>]
    /// What a drain does, wherever a surface mentions one.
    let effect: String
    let enabled: Bool
    let visible: Bool
}

struct QueueActionStates: Codable, Sendable, Equatable {
    let drain: DrainActionState
    let limit: ChoiceActionState<Int>
    let resume: ActionState
    var scheduling: ChoiceActionState<SchedulingMode>
    let undrain: ActionState
}

struct QueueSummary: Codable, Sendable, Equatable {
    let status: String
    let limit: Int
    let running: Int
    let waiting: Int
    let legacyOccupied: Bool
    // What the controller says of the queue: its word and tone, icon state, count line and actions.
    let statusWord: String
    let tone: QueueTone
    let mark: QueueMarkName
    let activeText: String
    var pausedText: String? = nil
    /// The jobs that failed in the last hour, leaving out the kills and stops a cancel causes.
    let recentFailures: Int
    var actions: QueueActionStates
    // Absent from older daemons: the daemon paused the queue itself after an unclean restart.
    var pausedByRestart: Bool? = nil
    // Set by the daemon only while a drain closes intake, or when its drain file cannot be trusted.
    var drainUntil: String? = nil
    var drainError: String? = nil
}

enum SchedulingMode: String, Codable, CaseIterable, Sendable {
    case fixed, adaptive
}

struct QueueScheduler: Codable, Sendable, Equatable {
    let mode: SchedulingMode
    let available: Bool
    let reason: String
    let updatedAt: String?
    let host: HostResources?
    // Present only while the Mac is short of resources.
    var hogs: [ResourceHog]? = nil
    // Absent from controllers that predate the swap brake.
    var brake: QueueBrake? = nil
    var floorOverHeadroom: Bool? = nil
    /// The resource the floor runs over while it does.
    enum OverHeadroom: String, Codable, Sendable { case memory, cpu, both }
    var overHeadroom: OverHeadroom? = nil
    /// What the Queue header and the panel add to the status pill, as the controller words them.
    var notes: [SchedulerNote] = []
    /// The over-headroom notice as the controller words it, with placeholders for its numbers; nil while the
    /// floor leaves the headroom free. `overHeadroomNotice()` fills them.
    var overHeadroomText: String? = nil
    var overHeadroomValues: OverHeadroomValues? = nil
    /// What the capacity meters mark as kept free; nil while the host is unmeasured.
    var headroom: SchedulerHeadroom? = nil
    /// The swap brake in words, and the memory pressure as a word in its tone.
    var brakeState = SchedulerBrakeState(detail: "", tone: .neutral, word: "")
    var pressure: SchedulerPressure? = nil
    /// The mode and whether the resource monitoring is active.
    var summary: String = ""
    enum CodingKeys: String, CodingKey {
        case mode, available, reason, updatedAt, host, hogs, brake, floorOverHeadroom, overHeadroom, notes
        case overHeadroomText, overHeadroomValues, headroom, brakeState, pressure, summary
    }
    /// The over-headroom template and its numbers come together; one without the other is not understood.
    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        mode = try values.decode(SchedulingMode.self, forKey: .mode)
        available = try values.decode(Bool.self, forKey: .available)
        reason = try values.decode(String.self, forKey: .reason)
        updatedAt = try values.decodeIfPresent(String.self, forKey: .updatedAt)
        host = try values.decodeIfPresent(HostResources.self, forKey: .host)
        hogs = try values.decodeIfPresent([ResourceHog].self, forKey: .hogs)
        brake = try values.decodeIfPresent(QueueBrake.self, forKey: .brake)
        floorOverHeadroom = try values.decodeIfPresent(Bool.self, forKey: .floorOverHeadroom)
        overHeadroom = try values.decodeIfPresent(OverHeadroom.self, forKey: .overHeadroom)
        notes = try values.decode([SchedulerNote].self, forKey: .notes)
        overHeadroomText = try values.decodeIfPresent(String.self, forKey: .overHeadroomText)
        overHeadroomValues = try values.decodeIfPresent(OverHeadroomValues.self, forKey: .overHeadroomValues)
        guard (overHeadroomText == nil) == (overHeadroomValues == nil) else {
            throw DecodingError.dataCorruptedError(forKey: .overHeadroomValues, in: values, debugDescription: "The over-headroom notice and its numbers come together")
        }
        headroom = try values.decodeIfPresent(SchedulerHeadroom.self, forKey: .headroom)
        brakeState = try values.decode(SchedulerBrakeState.self, forKey: .brakeState)
        pressure = try values.decodeIfPresent(SchedulerPressure.self, forKey: .pressure)
        guard host == nil || pressure != nil else {
            throw DecodingError.dataCorruptedError(forKey: .pressure, in: values, debugDescription: "A measured host comes with its pressure word")
        }
        summary = try values.decode(String.self, forKey: .summary)
    }
    init(mode: SchedulingMode, available: Bool, reason: String, updatedAt: String?, host: HostResources?, hogs: [ResourceHog]? = nil,
         brake: QueueBrake? = nil, floorOverHeadroom: Bool? = nil, overHeadroom: OverHeadroom? = nil, notes: [SchedulerNote] = [],
         overHeadroomText: String? = nil, overHeadroomValues: OverHeadroomValues? = nil, headroom: SchedulerHeadroom? = nil,
         brakeState: SchedulerBrakeState = SchedulerBrakeState(detail: "", tone: .neutral, word: ""), pressure: SchedulerPressure? = nil, summary: String = "") {
        self.mode = mode; self.available = available; self.reason = reason; self.updatedAt = updatedAt; self.host = host; self.hogs = hogs
        self.brake = brake; self.floorOverHeadroom = floorOverHeadroom; self.overHeadroom = overHeadroom; self.notes = notes
        self.overHeadroomText = overHeadroomText; self.overHeadroomValues = overHeadroomValues; self.headroom = headroom
        self.brakeState = brakeState; self.pressure = pressure; self.summary = summary
    }
    static func == (lhs: QueueScheduler, rhs: QueueScheduler) -> Bool {
        // Acquisition timestamps do not change the rendered dashboard.
        lhs.mode == rhs.mode && lhs.available == rhs.available && lhs.reason == rhs.reason && lhs.host == rhs.host
            && lhs.brake == rhs.brake && lhs.floorOverHeadroom == rhs.floorOverHeadroom && lhs.overHeadroom == rhs.overHeadroom
            && lhs.hogs == rhs.hogs && lhs.notes == rhs.notes && lhs.headroom == rhs.headroom && lhs.brakeState == rhs.brakeState && lhs.pressure == rhs.pressure && lhs.overHeadroomText == rhs.overHeadroomText && lhs.overHeadroomValues == rhs.overHeadroomValues && lhs.summary == rhs.summary
    }
}

/// What `agent-heavy settings get` prints: the share of memory and CPU admission above the limit keeps free.
struct ResourceSettings: Codable, Sendable, Equatable {
    enum Key: String, Sendable { case memory = "headroom.memory", cpu = "headroom.cpu" }
    /// The whole percents the backend accepts, with the sentences that name and refuse them.
    struct Range: Codable, Sendable, Equatable {
        let cpuError: String
        let max: Int
        let memoryError: String
        let min: Int
        let text: String

        init(cpuError: String, max: Int, memoryError: String, min: Int, text: String) {
            self.cpuError = cpuError; self.max = max; self.memoryError = memoryError; self.min = min; self.text = text
        }

        init(from decoder: Decoder) throws {
            let values = try decoder.container(keyedBy: CodingKeys.self)
            cpuError = try values.decode(String.self, forKey: .cpuError)
            max = try values.decode(Int.self, forKey: .max)
            memoryError = try values.decode(String.self, forKey: .memoryError)
            min = try values.decode(Int.self, forKey: .min)
            text = try values.decode(String.self, forKey: .text)
            guard min <= max else {
                throw DecodingError.dataCorruptedError(forKey: .min, in: values, debugDescription: "The headroom range runs backwards")
            }
        }
    }
    var memory: Int
    var cpu: Int
    var range: Range
    enum CodingKeys: String, CodingKey { case memory = "headroom.memory", cpu = "headroom.cpu", range = "headroomRange" }
}

/// What an action command prints with --json: the sentence to show once it succeeded.
struct QueueActionResult: Codable, Sendable { let message: String }

struct QueueBrake: Codable, Sendable, Equatable {
    let engaged: Bool
    let reason: String
}

struct OverHeadroomValues: Codable, Sendable, Equatable {
    let cpuIdleShare: Double
    let memoryFreeBytes: Int64
    let memoryFreeShare: Double
}

extension QueueScheduler {
    /// The over-headroom notice with its numbers formatted as the job rows format theirs.
    func overHeadroomNotice(locale: Locale = .current) -> String? {
        guard let template = overHeadroomText else { return nil }
        guard let values = overHeadroomValues else { return template }
        func percent(_ share: Double) -> String {
            share.formatted(.percent.precision(.fractionLength(0)).rounded(rule: .toNearestOrAwayFromZero).locale(locale))
        }
        return template
            .replacingOccurrences(of: "{memoryFree}", with: resourceBytes(values.memoryFreeBytes, locale: locale))
            .replacingOccurrences(of: "{memoryFreeShare}", with: percent(values.memoryFreeShare))
            .replacingOccurrences(of: "{cpuIdleShare}", with: percent(values.cpuIdleShare))
    }
}

struct SchedulerBrakeState: Codable, Sendable, Equatable {
    let detail: String
    let tone: QueueTone
    let word: String
}

struct SchedulerPressure: Codable, Sendable, Equatable {
    let tone: QueueTone
    let word: String
}

struct SchedulerHeadroom: Codable, Sendable, Equatable {
    let cpuLabel: String
    let cpuShare: Double
    let memoryLabel: String
    let memoryShare: Double
}

struct SchedulerNote: Codable, Sendable, Equatable {
    let text: String
    let detail: String
}

struct ResourceHog: Codable, Sendable, Equatable {
    let category: String
    let cpuCores: Double
    let memoryBytes: Int64
    let name: String
    let processes: Int
    var suggestion: String? = nil
}

struct HostResources: Codable, Sendable, Equatable {
    let sampledAt: Double
    let totalMemoryBytes: Int64
    let availableMemoryBytes: Int64
    let cpuCores: Int
    let cpuBusyCores: Double
    let memoryPressure: String
    let swapUsedBytes: Int64
    let swapInBytesPerSecond: Double
    let swapOutBytesPerSecond: Double
    let diskFreeBytes: Int64
    let machine: String
    var complete: Bool? = nil
    static func == (lhs: HostResources, rhs: HostResources) -> Bool {
        lhs.totalMemoryBytes == rhs.totalMemoryBytes && lhs.availableMemoryBytes == rhs.availableMemoryBytes &&
        lhs.cpuCores == rhs.cpuCores && lhs.cpuBusyCores == rhs.cpuBusyCores && lhs.memoryPressure == rhs.memoryPressure &&
        lhs.swapUsedBytes == rhs.swapUsedBytes && lhs.swapInBytesPerSecond == rhs.swapInBytesPerSecond &&
        lhs.swapOutBytesPerSecond == rhs.swapOutBytesPerSecond && lhs.diskFreeBytes == rhs.diskFreeBytes &&
        lhs.machine == rhs.machine && lhs.complete == rhs.complete
    }
    /// The meters in words for VoiceOver; `pressure` is the controller's memory pressure word.
    func summary(pressure: String?) -> String {
        "\(pressure ?? "Pressure unknown") · \(resourceBytes(availableMemoryBytes)) available · CPU \(cpuLoad(cpuBusyCores, of: cpuCores))\(complete == false ? " · Collecting rates" : "")"
    }
}

struct ResourcePrediction: Codable, Sendable, Equatable {
    let memoryBytes: Int64
    let cpuCores: Double
    let durationSeconds: Double?
    let samples: Int
    let confidence: String
    let source: String
    var familySamples: Int? = nil
    var summary: String {
        "Estimate \(resourceBytes(memoryBytes)) · \(resourceCores(cpuCores)) · \(confidence) confidence (\(samples) runs, \(source))"
    }
}

struct ResourceObservation: Codable, Sendable, Equatable {
    let memoryBytes: Int64
    let peakMemoryBytes: Int64
    let cpuSeconds: Double
    let cpuCores: Double
    let durationSeconds: Double
    let samples: Int
    let complete: Bool
    var summary: String {
        "Memory \(resourceBytes(memoryBytes)) · peak \(resourceBytes(peakMemoryBytes)) · \(resourceCores(cpuCores))\(complete ? "" : samples > 0 ? " · partial sample coverage" : " · collecting")"
    }
}

struct ResourceDecision: Codable, Sendable, Equatable { let allowed: Bool; let reason: String }
struct JobResources: Codable, Sendable, Equatable {
    let prediction: ResourcePrediction
    let observed: ResourceObservation?
    let decision: ResourceDecision?
    var learning: JobLearningReference? = nil
}

// Halves round away from zero, as the dashboard's toLocaleString does, so 1.25 reads 1.3 on both.
func resourceBytes(_ value: Int64, locale: Locale = .current) -> String {
    "\((Double(value) / 1_073_741_824).formatted(.number.precision(.fractionLength(0...2)).rounded(rule: .toNearestOrAwayFromZero).locale(locale))) GiB"
}
func resourceCores(_ value: Double) -> String {
    let count = value.formatted(.number.precision(.fractionLength(0...1)).rounded(rule: .toNearestOrAwayFromZero))
    return "\(count) CPU \(count == "1" ? "core" : "cores")"
}
/// The busy cores of the Mac's total: "2.5/8 cores".
func cpuLoad(_ busy: Double, of cores: Int) -> String {
    "\(busy.formatted(.number.precision(.fractionLength(1)).rounded(rule: .toNearestOrAwayFromZero)))/\(cores) cores"
}
struct JobTag: Codable, Sendable, Equatable {
    let accent: Bool
    let text: String
}

struct QueueJob: Codable, Identifiable, Sendable, Equatable {
    let id: Int
    let state: String
    let title: String
    let project: String
    let branch: String
    let directory: String
    let executable: String
    /// The command line as submitted; absent for a lease and for a job from before commands were recorded.
    var command: String? = nil
    let priority: Int
    let queuePosition: Int?
    let submittedAt: String?
    let startedAt: String?
    let finishedAt: String?
    let exitCode: Int?
    let logPath: String
    let phase: String
    /// The phase when it says more than the state; why a waiting job waits, and how the row is labelled.
    var phaseText: String = ""
    var tags: [JobTag] = []
    var waitDetail: String = ""
    var waitInline: Bool = false
    /// Go's rules for the row's detail line: the tone of the elapsed time (caution once past its estimate), and whether the
    /// line names the status (a plain running job's does not).
    var elapsedTone: QueueTone = .neutral
    var statusInLine: Bool = true
    // The controller's word for the job, its color, and what the operator may do with it.
    let statusWord: String
    let tone: QueueTone
    let icon: JobIcon
    let list: JobList
    var actions: JobActions
    var resources: JobResources? = nil
    var lane: String? = nil
    var kind: String? = nil
    // Lease fields; absent for ordinary commands.
    var label: String? = nil
    var meta: [String: String]? = nil
    var ownerPid: Int? = nil
    var ownerAlive: Bool? = nil
    var position: Int? = nil
    var queuedAt: String? = nil
    var grantedAt: String? = nil
    var renewedAt: String? = nil
    var expiresAt: String? = nil
    var reason: String? = nil

    var isLease: Bool { kind == "lease" }
    var name: String { title.isEmpty ? executable : title }
    var isWaiting: Bool { list == .waiting }
    // The daemon counts paused commands and held leases as active.
    var isRunning: Bool { list == .running }
    var context: String { [project, branch].filter { !$0.isEmpty }.joined(separator: " / ") }
    /// How long the job ran, or has run so far.
    func elapsed(at now: Date = Date()) -> TimeInterval? {
        guard let start = startedAt.flatMap(parseDate) else { return nil }
        return max(0, (finishedAt.flatMap(parseDate) ?? now).timeIntervalSince(start))
    }
    var symbol: String {
        switch icon {
        case .paused: "pause.fill"
        case .running: "play.fill"
        case .failed: "exclamationmark.circle"
        case .waiting: "clock"
        case .succeeded: "checkmark.circle"
        case .stopped: "xmark.circle"
        }
    }
    var color: Color { tone.color }
}

/// A duration such as "4m 35s".
func durationText(_ seconds: TimeInterval) -> String {
    Duration.seconds(seconds.rounded()).formatted(.units(allowed: [.days, .hours, .minutes, .seconds], width: .narrow, maximumUnitCount: 2))
}

extension QueueSnapshot {
    /// Start and Cancel carry their confirmation on every unfinished job, so a panel opened on it keeps its words.
    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        updatedAt = try values.decode(String.self, forKey: .updatedAt)
        queue = try values.decode(QueueSummary.self, forKey: .queue)
        jobs = try values.decode([QueueJob].self, forKey: .jobs)
        scheduler = try values.decodeIfPresent(QueueScheduler.self, forKey: .scheduler)
        lanes = try values.decodeIfPresent([QueueLane].self, forKey: .lanes)
        plugins = try values.decodeIfPresent([QueuePlugin].self, forKey: .plugins)
        for job in jobs where job.list != .finished && (job.actions.start.confirm == nil || job.actions.cancel.confirm == nil) {
            throw DecodingError.dataCorruptedError(forKey: .jobs, in: values, debugDescription: "Job \(job.id) carries its start and cancel confirmations")
        }
    }
}
