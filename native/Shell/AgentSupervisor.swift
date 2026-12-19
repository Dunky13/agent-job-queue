import Darwin
import Foundation
import Combine

/// Process-level plumbing for the one helper the menu bar app starts, `agent-heavy supervise`, and for
/// the short-lived commands it runs. Everything here is nonisolated and free of app state so it can run
/// off the main actor.
enum QueueHelper {
    /// The helpers `supervise` starts and reports on, by the names its status channel uses.
    enum Name: String, CaseIterable, Sendable {
        case queue, resources, remote
    }

    enum Exit: Equatable, Sendable {
        case code(Int32)
        case signal(Int32)
        case launchFailed(Int32)

        var isSuccess: Bool { self == .code(0) }

        init(waitStatus status: Int32) {
            let signal = status & 0x7f
            if signal == 0 { self = .code((status >> 8) & 0xff) }
            else if signal != 0x7f { self = .signal(signal) }
            else { self = .code(-1) }
        }
    }

    struct Launch: Sendable {
        let executable: URL
        let arguments: [String]
        let environment: [String: String]
        /// Where the child's error output goes, and its output too when `output` is nil.
        let log: URL?
        /// Read end of the app's lifeline pipe, handed to the child as descriptor 3. Nil for short-lived helpers.
        var lifeline: Int32?
        /// Descriptors the child gets as standard input and output instead of /dev/null and the log.
        var input: Int32?
        var output: Int32?
    }

    /// The child's end of the lifeline is always this descriptor, announced by `lifelineVariable`.
    static let lifelineDescriptor: Int32 = 3
    static let lifelineVariable = "AGENT_QUEUE_LIFELINE"

    /// A pipe the app keeps the write end of for its whole life. Supervised helpers receive the
    /// read end and exit when it reaches end-of-file, which happens when the app exits for any
    /// reason, including a crash or force quit, because the kernel then closes the write end.
    /// Both ends are close-on-exec and above descriptor 9, so nothing but an explicit spawn
    /// file action ever hands them to another process.
    final class Lifeline: @unchecked Sendable {
        private let lock = NSLock()
        private var read: Int32
        private var write: Int32

        private init(read: Int32, write: Int32) {
            self.read = read
            self.write = write
        }

        static func make() -> Lifeline? {
            var ends: [Int32] = [-1, -1]
            guard pipe(&ends) == 0 else { return nil }
            defer { ends.forEach { close($0) } }
            let read = fcntl(ends[0], F_DUPFD_CLOEXEC, 10)
            guard read >= 0 else { return nil }
            let write = fcntl(ends[1], F_DUPFD_CLOEXEC, 10)
            guard write >= 0 else {
                close(read)
                return nil
            }
            return Lifeline(read: read, write: write)
        }

        /// The descriptor to duplicate into a child, or nil once released.
        var readEnd: Int32? { lock.withLock { read >= 0 ? read : nil } }
        var isReleased: Bool { lock.withLock { write < 0 } }

        /// Closes the write end so every child sees end-of-file. Safe to call repeatedly.
        func release() {
            lock.withLock {
                if write >= 0 { close(write) }
                if read >= 0 { close(read) }
                write = -1
                read = -1
            }
        }

        deinit { release() }
    }

    /// `signal` only ever reaches a process that has not been reaped, so a recycled
    /// pid is never signalled.
    struct Child: Sendable {
        let pid: Int32
        let signal: @Sendable (Int32) -> Void
    }

    /// Starts a helper and calls `onExit` exactly once from any thread.
    typealias Spawner = @Sendable (Launch, @escaping @Sendable (Exit) -> Void) throws -> Child
    typealias Probe = @Sendable () async -> Bool

    static let logLimit: Int64 = 1 << 20
    static let path = "/usr/bin:/bin:/usr/sbin:/sbin"

    /// Mirrors a launchd user agent: an allowlist, never the app's own variables
    /// (which may carry `AGENT_HEAVY_*` or `AGENT_REMOTE_*` test and override settings).
    static func childEnvironment(from environment: [String: String]) -> [String: String] {
        var result = ["PATH": path]
        for key in ["HOME", "USER", "LOGNAME", "TMPDIR", "LANG"] {
            if let value = environment[key], !value.contains("\0") { result[key] = value }
        }
        return result
    }

    static var defaultStateDirectory: URL {
        FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".local/state/agent-heavy", isDirectory: true)
    }

    // MARK: Logs

    private static func privateDirectory(_ url: URL) -> Bool {
        let path = url.path
        if mkdir(path, 0o700) != 0 && errno == ENOENT {
            guard (try? FileManager.default.createDirectory(
                at: url, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])) != nil else { return false }
        }
        var info = stat()
        return lstat(path, &info) == 0 && (info.st_mode & S_IFMT) == S_IFDIR && info.st_uid == getuid() && info.st_mode & 0o022 == 0
    }

    /// Returns a descriptor above 2 that appends to the bounded private log, or nil
    /// when the directory or file is unsafe or unavailable.
    static func openLog(_ url: URL, limit: Int64 = logLimit) -> Int32? {
        guard privateDirectory(url.deletingLastPathComponent()) else { return nil }
        let descriptor = open(url.path, O_WRONLY | O_APPEND | O_CREAT | O_NOFOLLOW | O_CLOEXEC, 0o600)
        guard descriptor >= 0 else { return nil }
        var info = stat()
        guard fstat(descriptor, &info) == 0, (info.st_mode & S_IFMT) == S_IFREG, info.st_uid == getuid(), info.st_nlink == 1,
              info.st_mode & 0o077 == 0 || fchmod(descriptor, 0o600) == 0,
              info.st_size <= limit || ftruncate(descriptor, 0) == 0 else {
            close(descriptor)
            return nil
        }
        return descriptor
    }

    // MARK: Spawning

    private final class Reaper: @unchecked Sendable {
        private let lock = NSLock()
        private var reaped = false
        let pid: Int32
        init(pid: Int32) { self.pid = pid }

        func send(_ signal: Int32) {
            lock.lock()
            defer { lock.unlock() }
            if !reaped { kill(pid, signal) }
        }

        func reap() -> Exit {
            lock.lock()
            defer { lock.unlock() }
            var status: Int32 = 0
            var result: pid_t
            repeat { result = waitpid(pid, &status, 0) } while result < 0 && errno == EINTR
            reaped = true
            return result == pid ? Exit(waitStatus: status) : .code(-1)
        }
    }

    private final class SourceBox: @unchecked Sendable {
        var source: (any DispatchSourceProcess)?
    }

    private static func fdActions(_ actions: inout posix_spawn_file_actions_t?, log: Int32, input: Int32?, output: Int32?) -> Int32 {
        var result: Int32
        if let input {
            result = posix_spawn_file_actions_adddup2(&actions, input, 0)
        } else {
            result = posix_spawn_file_actions_addopen(&actions, 0, "/dev/null", O_RDONLY, 0)
        }
        if result == 0 { result = posix_spawn_file_actions_adddup2(&actions, output ?? log, 1) }
        if result == 0 { result = posix_spawn_file_actions_adddup2(&actions, log, 2) }
        return result
    }

    /// Own session so group signals sent to the app never reach the helper; every
    /// descriptor except 0-2 (and the lifeline, as 3, when given) is closed in the child. Each child is reaped by pid
    /// only, never with waitpid(-1), so other children in the app are untouched.
    static func spawn(_ launch: Launch, onExit: @escaping @Sendable (Exit) -> Void) throws -> Child {
        var output = launch.log.flatMap { openLog($0) } ?? -1
        if output < 0 { output = open("/dev/null", O_RDWR | O_CLOEXEC) }
        guard output >= 0 else { throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EIO) }
        if output <= 2 {
            let moved = fcntl(output, F_DUPFD_CLOEXEC, 3)
            close(output)
            guard moved >= 0 else { throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EMFILE) }
            output = moved
        }
        defer { close(output) }

        var attributes: posix_spawnattr_t?
        var actions: posix_spawn_file_actions_t?
        guard posix_spawnattr_init(&attributes) == 0 else { throw POSIXError(.ENOMEM) }
        defer { posix_spawnattr_destroy(&attributes) }
        guard posix_spawn_file_actions_init(&actions) == 0 else { throw POSIXError(.ENOMEM) }
        defer { posix_spawn_file_actions_destroy(&actions) }
        var everything = sigset_t(), none = sigset_t()
        sigfillset(&everything)
        sigemptyset(&none)
        var result = posix_spawnattr_setflags(&attributes, Int16(POSIX_SPAWN_SETSID | POSIX_SPAWN_CLOEXEC_DEFAULT
                                                                | POSIX_SPAWN_SETSIGMASK | POSIX_SPAWN_SETSIGDEF))
        if result == 0 { result = posix_spawnattr_setsigmask(&attributes, &none) }
        if result == 0 { result = posix_spawnattr_setsigdefault(&attributes, &everything) }
        if result == 0 { result = fdActions(&actions, log: output, input: launch.input, output: launch.output) }
        // Last, so a log descriptor that happens to be 3 is already duplicated onto 1 and 2.
        if result == 0, let lifeline = launch.lifeline {
            result = lifeline == lifelineDescriptor ? EINVAL
                : posix_spawn_file_actions_adddup2(&actions, lifeline, lifelineDescriptor)
        }
        guard result == 0 else { throw POSIXError(POSIXErrorCode(rawValue: result) ?? .EINVAL) }

        let arguments = [launch.executable.lastPathComponent] + launch.arguments
        let environment = launch.environment.map { "\($0.key)=\($0.value)" }.sorted()
        let argv: [UnsafeMutablePointer<CChar>?] = arguments.map { strdup($0) } + [nil]
        let envp: [UnsafeMutablePointer<CChar>?] = environment.map { strdup($0) } + [nil]
        defer {
            argv.forEach { free($0) }
            envp.forEach { free($0) }
        }
        var pid: pid_t = 0
        result = posix_spawn(&pid, launch.executable.path, &actions, &attributes, argv, envp)
        guard result == 0 else { throw POSIXError(POSIXErrorCode(rawValue: result) ?? .EIO) }

        let reaper = Reaper(pid: pid)
        let box = SourceBox()
        // The exit source only reports; the single waitpid below reaps this pid. A
        // child that already died still reports because it remains our zombie.
        let source = DispatchSource.makeProcessSource(identifier: pid, eventMask: .exit, queue: .global(qos: .utility))
        box.source = source
        source.setEventHandler {
            let exit = reaper.reap()
            box.source?.cancel()
            box.source = nil
            onExit(exit)
        }
        source.resume()
        return Child(pid: pid, signal: { reaper.send($0) })
    }

    /// Runs a short-lived helper with output discarded; nil if it could not run or timed out.
    static func run(_ executable: URL, arguments: [String], environment: [String: String], timeout: Duration,
                    spawner: Spawner = spawn) async -> Exit? {
        let launch = Launch(executable: executable, arguments: arguments, environment: environment, log: nil)
        return await withCheckedContinuation { (continuation: CheckedContinuation<Exit?, Never>) in
            let once = Once(continuation)
            guard let child = try? spawner(launch, { _ = once.finish($0) }) else {
                once.finish(nil)
                return
            }
            Task.detached {
                try? await Task.sleep(for: timeout)
                if once.finish(nil) { child.signal(SIGKILL) }
            }
        }
    }

    private final class Once: @unchecked Sendable {
        private let lock = NSLock()
        private var continuation: CheckedContinuation<Exit?, Never>?
        init(_ continuation: CheckedContinuation<Exit?, Never>) { self.continuation = continuation }

        @discardableResult func finish(_ value: Exit?) -> Bool {
            lock.lock()
            let pending = continuation
            continuation = nil
            lock.unlock()
            pending?.resume(returning: value)
            return pending != nil
        }
    }

    /// Succeeds when `agent-heavy status --json` exits 0, meaning some daemon is serving.
    static func statusProbe(app: URL, environment: [String: String], timeout: Duration = .seconds(5)) -> Probe {
        let executable = app.appendingPathComponent("Contents/MacOS/agent-heavy")
        let environment = childEnvironment(from: environment)
        return { await run(executable, arguments: ["status", "--json"], environment: environment, timeout: timeout) == .code(0) }
    }
}

extension QueueHelper {
    /// Two close-on-exec descriptors above 9, so nothing but an explicit spawn file action hands them to a child.
    static func pipePair() -> (read: Int32, write: Int32)? {
        var ends: [Int32] = [-1, -1]
        guard pipe(&ends) == 0 else { return nil }
        defer { ends.forEach { close($0) } }
        let read = fcntl(ends[0], F_DUPFD_CLOEXEC, 10)
        guard read >= 0 else { return nil }
        let write = fcntl(ends[1], F_DUPFD_CLOEXEC, 10)
        guard write >= 0 else {
            close(read)
            return nil
        }
        // A write to a child that already exited fails with EPIPE instead of ending the app with SIGPIPE.
        _ = fcntl(write, F_SETNOSIGPIPE, 1)
        return (read, write)
    }

    /// The build `agent-heavy version --build` prints for the file at `executable`: the number linked into that
    /// file, which is what the app compares with its own before it launches it (ADR 0014, decision 8).
    static func buildOnDisk(_ executable: URL, environment: [String: String], timeout: Duration = .seconds(10)) async -> Int? {
        await Task.detached { () -> Int? in
            let process = Process()
            let output = Pipe()
            process.executableURL = executable
            process.arguments = ["version", "--build"]
            process.environment = childEnvironment(from: environment)
            process.standardOutput = output
            process.standardError = FileHandle.nullDevice
            process.standardInput = FileHandle.nullDevice
            guard (try? process.run()) != nil else { return nil }
            let watchdog = Task {
                try? await Task.sleep(for: timeout)
                if process.isRunning { process.terminate() }
            }
            let data = output.fileHandleForReading.readDataToEndOfFile()
            process.waitUntilExit()
            watchdog.cancel()
            guard process.terminationStatus == 0 else { return nil }
            return Int(String(decoding: data, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines))
        }.value
    }

    /// One line of `supervise`'s status channel. Go writes it (`superviseLine`) and ships in the same build, so
    /// a line with an unknown key, type, helper, phase or state, or a `running` phase without its pid, is
    /// refused, never half-read.
    struct SuperviseLine: Equatable, Sendable {
        let type: String
        var helper: String?
        var phase: String?
        var pid: Int32?
        var reason: String?
        var state: String?
        var message: String?

        static let types: Set<String> = ["helper", "startup", "error", "stopped"]
        static let phases: Set<String> = ["starting", "running", "failed", "waiting-to-restart", "adopted", "stopping", "stopped"]
        static let states: Set<String> = ["starting", "ready", "failed"]
        private static let keys: Set<String> = ["type", "helper", "phase", "pid", "reason", "state", "message"]

        init?(_ data: Data) {
            guard let object = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
                  Set(object.keys).isSubset(of: Self.keys), let type = object["type"] as? String, Self.types.contains(type) else { return nil }
            func text(_ key: String) -> String?? {
                guard let value = object[key] else { return .some(nil) }
                guard let string = value as? String else { return nil }
                return .some(string)
            }
            guard let helper = text("helper"), let phase = text("phase"), let reason = text("reason"),
                  let state = text("state"), let message = text("message") else { return nil }
            var pid: Int32?
            if let raw = object["pid"] {
                guard let number = raw as? Int, let value = Int32(exactly: number), value > 0 else { return nil }
                pid = value
            }
            if type == "helper" {
                guard let helper, Name(rawValue: helper) != nil, let phase, Self.phases.contains(phase),
                      (phase == "running") == (pid != nil) else { return nil }
            } else if type == "startup" {
                guard let state, Self.states.contains(state) else { return nil }
            }
            self.type = type
            self.helper = helper
            self.phase = phase
            self.pid = pid
            self.reason = reason
            self.state = state
            self.message = message
        }
    }

    /// The commands the app writes on `supervise`'s standard input, one JSON line each.
    enum SuperviseCommand: Sendable {
        case retry, stopWaiting, stop
        case phoneAccess(Bool)

        var line: Data {
            let text: String
            switch self {
            case .retry: text = #"{"command":"retry"}"#
            case .stopWaiting: text = #"{"command":"stop-waiting"}"#
            case .stop: text = #"{"command":"stop"}"#
            case .phoneAccess(let enabled): text = #"{"command":"phone-access","enabled":\#(enabled)}"#
            }
            return Data((text + "\n").utf8)
        }
    }
}

/// The app's side of `agent-heavy supervise` (ADR 0014, decision 8), the one helper it starts. `supervise`
/// starts the daemon, the scheduler and, while phone access is on, the phone service, and owns their
/// restart throttle, adoption of a running daemon, logs and graceful stop. The app keeps what only it can: the
/// lifeline whose write end it holds for its whole life, so a crash or force quit ends every helper while queue
/// jobs run on, the build check before each launch, and relaunching `supervise` itself if it ends unexpectedly.
@MainActor
final class QueueHelperSupervisor: ObservableObject {
    typealias Name = QueueHelper.Name

    /// Keep restart timing controllable independently of process and shutdown I/O.
    struct RestartClock {
        var now: @MainActor () -> ContinuousClock.Instant = { .now }
        var sleep: @MainActor (Duration) async throws -> Void = { try await Task.sleep(for: $0) }
    }

    /// A helper's phase, as `supervise` last reported it.
    enum Phase: Equatable, Sendable {
        case stopped, starting, waiting, adopted, stopping
        case running(pid: Int32)
        case failed(String)
    }

    struct State: Equatable, Sendable {
        var phase: Phase = .stopped
    }

    /// What the tray shows while the queue comes up: "Starting…", or a failure with Retry.
    enum Startup: Equatable, Sendable {
        case notStarted, starting, ready
        case failed(String)
    }

    private let app: URL
    private let stateDirectory: URL
    private let environment: [String: String]
    private let throttle: Duration
    private let exitDrain: Duration
    private let restartClock: RestartClock
    private let probe: QueueHelper.Probe
    private let spawner: QueueHelper.Spawner
    private let ownBuild: Int
    private let buildOnDisk: @Sendable (URL, [String: String]) async -> Int?
    private let makeLifeline: () -> QueueHelper.Lifeline?
    private var lifeline: QueueHelper.Lifeline?
    private var states: [Name: State] = Dictionary(uniqueKeysWithValues: Name.allCases.map { ($0, State()) })
    @Published private(set) var startup = Startup.notStarted
    /// Called after any state change.
    var onChange: (@MainActor () -> Void)?

    private var wanted = false
    private var isShutDown = false
    private var child: QueueHelper.Child?
    private var generation = 0
    private var lastStart: ContinuousClock.Instant?
    private var pending: Task<Void, Never>?
    private var commands: FileHandle?
    private var reading: Task<Void, Never>?
    /// The read end of the status channel; the readability handler does not keep it open by itself.
    private var status: FileHandle?
    private var buffer = Data()
    private var exits: [CheckedContinuation<Void, Never>] = []

    init(app: URL, stateDirectory: URL = QueueHelper.defaultStateDirectory,
         environment: [String: String] = ProcessInfo.processInfo.environment, throttle: Duration = .seconds(10),
         restartClock: RestartClock = .init(), probe: QueueHelper.Probe? = nil, exitDrain: Duration = .seconds(2),
         build: Int = QueueHelperSupervisor.ownBuild(),
         buildOnDisk: (@Sendable (URL, [String: String]) async -> Int?)? = nil,
         makeLifeline: @escaping () -> QueueHelper.Lifeline? = QueueHelper.Lifeline.make,
         spawner: @escaping QueueHelper.Spawner = QueueHelper.spawn) {
        let scrubbed = QueueHelper.childEnvironment(from: environment)
        self.makeLifeline = makeLifeline
        lifeline = makeLifeline()
        self.app = app
        self.stateDirectory = stateDirectory
        self.environment = scrubbed
        self.throttle = throttle
        self.exitDrain = exitDrain
        self.restartClock = restartClock
        self.probe = probe ?? QueueHelper.statusProbe(app: app, environment: scrubbed)
        self.spawner = spawner
        ownBuild = build
        self.buildOnDisk = buildOnDisk ?? { await QueueHelper.buildOnDisk($0, environment: $1) }
    }

    /// The build this app was published as; an untracked build has none, as with `agent-heavy version --build`.
    nonisolated static func ownBuild(bundle: Bundle = .main) -> Int {
        Int((bundle.object(forInfoDictionaryKey: "CFBundleVersion") as? String) ?? "") ?? 0
    }

    private var executable: URL { app.appendingPathComponent("Contents/MacOS/agent-heavy") }

    func state(_ name: Name) -> State { states[name] ?? State() }

    // MARK: Commands

    /// What the app runs after setup. `supervise` reads phone access from its settings itself, so a launch needs
    /// no more than this.
    func startAll() {
        guard !isShutDown else { return }
        wanted = true
        if startup == .notStarted { setStartup(.starting) }
        schedule()
    }

    /// Phone access on: `agent-remote enable` has written its settings, and `supervise` starts the service.
    func start(_ name: Name) {
        guard name == .remote else { return }
        send(.phoneAccess(true))
    }

    /// Phone access off. Returns once the service has stopped, or after a bounded wait.
    func stop(_ name: Name) async {
        guard name == .remote, child != nil else { return }
        send(.phoneAccess(false))
        let deadline = ContinuousClock.now + .seconds(12)
        while state(.remote).phase != .stopped, child != nil, ContinuousClock.now < deadline {
            try? await Task.sleep(for: .milliseconds(10))
        }
    }

    /// Ask `supervise` for the graceful stop and wait for it, then force it. Adopted daemons are not ours and
    /// are left running; queue jobs always are.
    func stopAll(grace: Duration = .seconds(12), escalation: Duration = .seconds(3)) async {
        isShutDown = true
        wanted = false
        pending?.cancel()
        pending = nil
        guard let child else { return }
        send(.stop)
        // Belt and braces: a supervise that misses the command still ends on end-of-file.
        lifeline?.release()
        await waitForExit(within: grace)
        if self.child != nil {
            child.signal(SIGTERM)
            await waitForExit(within: escalation)
        }
        if self.child != nil {
            child.signal(SIGKILL)
            await waitForExit(within: .seconds(2))
        }
    }

    /// Synchronous last resort for the moment the app exits: end the lifeline and ask `supervise` to stop, and
    /// never launch anything afterwards.
    func terminateRemaining() {
        isShutDown = true
        wanted = false
        pending?.cancel()
        pending = nil
        send(.stop)
        child?.signal(SIGTERM)
        lifeline?.release()
    }

    /// `supervise` retries a failed helper itself; Retry ends its throttle wait now.
    func retry() {
        if !isShutDown { wanted = true }
        guard child != nil else {
            pending?.cancel()
            pending = nil
            schedule(after: .zero)
            return
        }
        send(.retry)
    }

    /// True once some daemon answers the probe, so the menu need not flash an error at launch.
    func waitUntilQueueReachable(timeout: Duration = .seconds(10)) async -> Bool {
        let deadline = ContinuousClock.now + timeout
        while true {
            if await probe() { return true }
            guard ContinuousClock.now < deadline, !Task.isCancelled else { return false }
            try? await Task.sleep(for: .milliseconds(250))
        }
    }

    private func send(_ command: QueueHelperSupervisor.Command) {
        guard let commands else { return }
        // A closed pipe means supervise is gone; its exit is reported separately.
        try? commands.write(contentsOf: command.line)
    }

    // MARK: Launching supervise

    private func change(_ update: () -> Void) {
        update()
        onChange?()
    }

    private func setStartup(_ value: Startup) {
        guard startup != value else { return }
        change { startup = value }
    }

    private func schedule(after delay: Duration? = nil) {
        guard wanted, !isShutDown, child == nil, pending == nil else { return }
        let wait = delay ?? lastStart.map { throttle - $0.duration(to: restartClock.now()) } ?? .zero
        pending = Task { [weak self, restartClock] in
            if wait > .zero { try? await restartClock.sleep(wait) }
            guard !Task.isCancelled, let self else { return }
            await self.attempt()
        }
    }

    private func attempt() async {
        // A build that changed on disk is never launched or relaunched: the update gate runs first.
        let onDisk = await buildOnDisk(executable, environment)
        guard !Task.isCancelled else { return }
        pending = nil
        guard wanted, !isShutDown, child == nil else { return }
        guard let onDisk else {
            // A build that cannot be read right now (a timeout, a file mid-replacement) is tried again at the throttle's pace.
            lastStart = restartClock.now()
            setStartup(.failed("The build of the helpers on disk cannot be read, so they were not started. Trying again."))
            schedule()
            return
        }
        guard onDisk == ownBuild else {
            // A real mismatch waits for the update to finish: Retry, or the next launch, tries again.
            wanted = false
            setStartup(.failed("The helpers on disk are build \(onDisk) but this app is build \(ownBuild). Quit and reopen Agent Queue so the update can finish."))
            return
        }
        launch()
    }

    private func launch() {
        lastStart = restartClock.now()
        // Without the pipe these own-session children would survive an app crash.
        if lifeline == nil { lifeline = makeLifeline() }
        guard let descriptor = lifeline?.readEnd, let input = QueueHelper.pipePair() else {
            setStartup(.failed("Agent Queue could not prepare to start its helpers."))
            schedule()
            return
        }
        guard let output = QueueHelper.pipePair() else {
            close(input.read)
            close(input.write)
            setStartup(.failed("Agent Queue could not prepare to start its helpers."))
            schedule()
            return
        }
        // The child owns its ends once it has them, whether or not it started.
        defer {
            close(input.read)
            close(output.write)
        }
        generation += 1
        let mine = generation
        var launch = QueueHelper.Launch(executable: executable, arguments: ["supervise"], environment: helperEnvironment(),
                                        log: stateDirectory.appendingPathComponent("supervise.log"), lifeline: descriptor)
        launch.input = input.read
        launch.output = output.write
        do {
            child = try spawner(launch) { [weak self] exit in
                Task { @MainActor in await self?.exited(generation: mine, exit) }
            }
        } catch {
            close(input.write)
            close(output.read)
            let code = (error as? POSIXError)?.errorCode ?? Int(EIO)
            setStartup(.failed("Agent Queue could not start its helpers (error \(code))."))
            schedule()
            return
        }
        commands = FileHandle(fileDescriptor: input.write, closeOnDealloc: true)
        read(from: output.read)
        setStartup(.starting)
    }

    private func helperEnvironment() -> [String: String] {
        environment.merging([QueueHelper.lifelineVariable: String(QueueHelper.lifelineDescriptor)]) { _, new in new }
    }

    private func read(from descriptor: Int32) {
        let handle = FileHandle(fileDescriptor: descriptor, closeOnDealloc: true)
        status = handle
        let (lines, continuation) = AsyncStream<Data>.makeStream()
        handle.readabilityHandler = { handle in
            let data = handle.availableData
            if data.isEmpty {
                handle.readabilityHandler = nil
                continuation.finish()
            } else {
                continuation.yield(data)
            }
        }
        reading = Task { @MainActor [weak self] in
            for await data in lines { self?.receive(data) }
        }
    }

    // MARK: Status channel

    /// Feeds bytes from `supervise`'s standard output; every complete line is one status line.
    func receive(_ data: Data) {
        buffer.append(data)
        while let end = buffer.firstIndex(of: UInt8(ascii: "\n")) {
            let line = buffer[buffer.startIndex..<end]
            buffer.removeSubrange(buffer.startIndex...end)
            if !line.isEmpty { apply(Data(line)) }
        }
        // A line that never ends is not a status line.
        if buffer.count > 65_536 { buffer.removeAll() }
    }

    private func apply(_ data: Data) {
        guard let line = QueueHelper.SuperviseLine(data) else {
            NSLog("Agent Queue ignored an unreadable status line from its helper supervisor")
            return
        }
        switch line.type {
        case "helper":
            guard let helper = line.helper.flatMap(Name.init(rawValue:)), let phase = line.phase.flatMap({ phase(line, $0) }) else { return }
            change { states[helper] = State(phase: phase) }
        case "startup":
            switch line.state {
            case "starting": setStartup(.starting)
            case "ready": setStartup(.ready)
            case "failed": setStartup(.failed(line.message ?? "Agent Queue could not start."))
            default: break
            }
        case "error":
            NSLog("Agent Queue's helper supervisor reported: %@", line.message ?? "an error")
        default:
            break
        }
    }

    private func phase(_ line: QueueHelper.SuperviseLine, _ name: String) -> Phase? {
        switch name {
        case "starting": .starting
        case "running": line.pid.map { .running(pid: $0) }
        case "failed": .failed(line.reason ?? "failed")
        case "waiting-to-restart": .waiting
        case "adopted": .adopted
        case "stopping": .stopping
        case "stopped": .stopped
        default: nil
        }
    }

    // MARK: Exit

    /// The status reader is not cancelled: supervise's last lines are still in the pipe when the process is gone, and
    /// the reader ends by itself at end of file. A bounded wait covers a pipe some other process still holds open.
    private func exited(generation exitedGeneration: Int, _ exit: QueueHelper.Exit) async {
        guard exitedGeneration == generation, child != nil else { return }
        commands = nil
        if let reader = reading {
            let bound = Task { try? await Task.sleep(for: exitDrain); reader.cancel() }
            await reader.value
            bound.cancel()
        }
        guard exitedGeneration == generation, child != nil else { return }
        child = nil
        status?.readabilityHandler = nil
        status = nil
        reading = nil
        buffer.removeAll()
        change { Name.allCases.forEach { states[$0] = State() } }
        let waiters = exits
        exits = []
        waiters.forEach { $0.resume() }
        guard wanted, !isShutDown else { return }
        // Its helpers ended with it, so it is relaunched, after the throttle measured from its own start.
        setStartup(.failed("Agent Queue's helpers stopped unexpectedly. Restarting them."))
        schedule()
    }

    private func waitForExit(within limit: Duration) async {
        guard child != nil else { return }
        let timeout = Task { [weak self] in
            try? await Task.sleep(for: limit)
            self?.releaseWaiters()
        }
        await withCheckedContinuation { exits.append($0) }
        timeout.cancel()
    }

    private func releaseWaiters() {
        let waiters = exits
        exits = []
        waiters.forEach { $0.resume() }
    }

    typealias Command = QueueHelper.SuperviseCommand
}
