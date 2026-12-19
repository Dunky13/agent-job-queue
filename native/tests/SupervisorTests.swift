import Darwin
import Foundation

private typealias Helper = QueueHelper
private typealias Supervisor = QueueHelperSupervisor

/// Records launches and lets a test decide when each fake `supervise` exits and what it says. It starts no
/// process and signals no real pid. It keeps its own copies of the descriptors the app hands the child, as a
/// real child would, so a test reads the app's commands and writes status lines.
private final class FakeSpawner: @unchecked Sendable {
    struct Record {
        let launch: Helper.Launch
        let input: Int32
        var output: Int32
        var signals: [Int32] = []
        var onExit: (@Sendable (Helper.Exit) -> Void)?
    }

    private let lock = NSLock()
    private var records: [Record] = []
    private var failures = 0
    private var ignoresTerm = false

    var spawner: Helper.Spawner {
        { launch, onExit in try self.begin(launch, onExit) }
    }

    func failNext(_ count: Int = 1) { lock.withLock { failures = count } }
    func ignoreTerm(_ value: Bool) { lock.withLock { ignoresTerm = value } }
    var launches: [Record] { lock.withLock { records } }
    var count: Int { launches.count }

    private func begin(_ launch: Helper.Launch, _ onExit: @escaping @Sendable (Helper.Exit) -> Void) throws -> Helper.Child {
        let index: Int = try lock.withLock {
            if failures > 0 {
                failures -= 1
                throw POSIXError(.ENOENT)
            }
            // The app closes its copies of the child's ends once this returns.
            records.append(Record(launch: launch, input: dup(launch.input ?? -1), output: dup(launch.output ?? -1), onExit: onExit))
            return records.count - 1
        }
        let pid = 70_000 + Int32(index) + 1
        return Helper.Child(pid: pid, signal: { signal in
            let callback: (@Sendable (Helper.Exit) -> Void)? = self.lock.withLock {
                self.records[index].signals.append(signal)
                guard signal == SIGKILL || (signal == SIGTERM && !self.ignoresTerm) else { return nil }
                defer { self.records[index].onExit = nil }
                return self.records[index].onExit
            }
            callback?(.signal(signal))
            self.closeOutput(index)
        })
    }

    /// The commands the app has written to the last child so far, one string per line.
    func commands(_ index: Int? = nil) -> [String] {
        let record = lock.withLock { index.map { records[$0] } ?? records.last }
        guard let record else { return [] }
        var data = Data()
        var bytes = [UInt8](repeating: 0, count: 4096)
        let flags = fcntl(record.input, F_GETFL)
        _ = fcntl(record.input, F_SETFL, flags | O_NONBLOCK)
        while true {
            let n = read(record.input, &bytes, bytes.count)
            if n <= 0 { break }
            data.append(contentsOf: bytes[0..<n])
        }
        let key = ObjectIdentifier(self)
        _ = key
        return String(decoding: data, as: UTF8.self).split(separator: "\n").map(String.init)
    }

    /// Writes a status line, as `supervise` does on its standard output.
    func say(_ line: String, to index: Int? = nil) {
        let record = lock.withLock { index.map { records[$0] } ?? records.last }
        guard let record else { return }
        let data = Array((line + "\n").utf8)
        _ = write(record.output, data, data.count)
    }

    /// Ends the most recent fake child as if it exited by itself.
    func finish(_ exit: Helper.Exit) {
        let ended: (index: Int, callback: (@Sendable (Helper.Exit) -> Void)?)? = lock.withLock {
            guard let index = records.lastIndex(where: { $0.onExit != nil }) else { return nil }
            defer { records[index].onExit = nil }
            return (index, records[index].onExit)
        }
        guard let ended else { return }
        ended.callback?(exit)
        closeOutput(ended.index)
    }

    /// The child is gone, so nothing holds its end of the status pipe any more.
    private func closeOutput(_ index: Int) {
        let descriptor = lock.withLock { () -> Int32 in
            defer { records[index].output = -1 }
            return records[index].output
        }
        if descriptor >= 0 { close(descriptor) }
    }

    func closeAll() {
        lock.withLock { records.forEach { close($0.input); if $0.output >= 0 { close($0.output) } } }
    }
}

private final class Flag: @unchecked Sendable {
    private let lock = NSLock()
    private var current: Bool
    private var count = 0
    init(_ value: Bool) { current = value }
    var value: Bool {
        get { lock.withLock { current } }
        set { lock.withLock { current = newValue } }
    }
    var calls: Int { lock.withLock { count } }
    var probe: Helper.Probe {
        { self.lock.withLock { self.count += 1; return self.current } }
    }
}

/// Advances restart time explicitly; cancellation releases every suspended task.
@MainActor
private final class ManualRestartClock {
    private var instant = ContinuousClock.now
    private var waiters: [UUID: (deadline: ContinuousClock.Instant, continuation: CheckedContinuation<Void, Error>)] = [:]
    private(set) var requests: [Duration] = []
    var pending: Int { waiters.count }

    var clock: Supervisor.RestartClock {
        .init(now: { self.instant }, sleep: { try await self.sleep($0) })
    }

    private func sleep(_ duration: Duration) async throws {
        let id = UUID()
        try await withTaskCancellationHandler {
            try Task.checkCancellation()
            try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
                if Task.isCancelled {
                    continuation.resume(throwing: CancellationError())
                } else {
                    requests.append(duration)
                    waiters[id] = (instant + duration, continuation)
                }
            }
        } onCancel: {
            Task { @MainActor in
                self.waiters.removeValue(forKey: id)?.continuation.resume(throwing: CancellationError())
            }
        }
    }

    func advance(_ duration: Duration) {
        instant += duration
        let ready = waiters.filter { $0.value.deadline <= instant }.map(\.key)
        for id in ready { waiters.removeValue(forKey: id)?.continuation.resume() }
    }
}

private func sleep(_ seconds: Double) async {
    try? await Task.sleep(for: .milliseconds(Int(seconds * 1000)))
}

private func eventually(_ seconds: Double = 10, _ condition: @MainActor () -> Bool) async -> Bool {
    let deadline = ContinuousClock.now + .milliseconds(Int(seconds * 1000))
    while ContinuousClock.now < deadline {
        if await condition() { return true }
        await sleep(0.02)
    }
    return await condition()
}

private func seconds(_ duration: Duration) -> Double {
    Double(duration.components.seconds) + Double(duration.components.attoseconds) / 1e18
}

private func lineData(_ text: String) -> Data { Data((text + "\n").utf8) }

private func text(_ url: URL) -> String { (try? String(contentsOf: url, encoding: .utf8)) ?? "" }


private func mode(_ url: URL) -> mode_t? {
    var info = stat()
    return lstat(url.path, &info) == 0 ? info.st_mode & 0o7777 : nil
}

/// A stand-in `agent-heavy` the supervisor runs for real: it answers `version --build`, `status`, and as `supervise`
/// it says what its mode files tell it to, records what it was given, and follows the app's commands.
private let helperScript = """
#!/bin/sh
d=$(dirname "$0")
case "$1" in
  version) cat "$d/build"; exit 0 ;;
  status) exit "$(cat "$d/status.code" 2>/dev/null || echo 1)" ;;
  supervise) ;;
  *) exit 64 ;;
esac
echo "$$" >> "$d/supervise.runs"
env > "$d/supervise.env"
echo "$0 $*" > "$d/supervise.args"
if ( : <&3 ) 2>/dev/null; then echo open > "$d/lifeline.state"; else echo none > "$d/lifeline.state"; fi
case "$(cat "$d/supervise.mode" 2>/dev/null)" in
  exit3) exit 3 ;;
  ignore) trap '' TERM; echo ready > "$d/supervise.ready"; while :; do /bin/sleep 0.05; done ;;
esac
# The lifeline closing ends it, as it ends supervise: this is the second line behind the stop command.
( cat <&3 > /dev/null; echo eof > "$d/supervise.eof"; kill "$$" ) &
echo '{"type":"startup","state":"starting","message":"Starting Agent Queue…"}'
echo '{"type":"helper","helper":"queue","phase":"running","pid":4242}'
echo '{"type":"helper","helper":"remote","phase":"running","pid":4243}'
echo '{"type":"startup","state":"ready"}'
echo ready > "$d/supervise.ready"
while IFS= read -r line; do
  echo "$line" >> "$d/commands"
  case "$line" in
    *'"stop"'*) echo '{"type":"stopped"}'; exit 0 ;;
    *'"enabled":false'*) echo '{"type":"helper","helper":"remote","phase":"stopped"}' ;;
  esac
done
exit 0
"""

@MainActor
private final class Fixture {
    let root: URL
    let app: URL
    let macOS: URL
    let state: URL
    let throttle: Duration

    init(throttle: Duration = .milliseconds(300), build: Int = 0) throws {
        root = URL(fileURLWithPath: try FileManager.default.url(
            for: .itemReplacementDirectory, in: .userDomainMask, appropriateFor: FileManager.default.temporaryDirectory, create: true
        ).path).resolvingSymlinksInPath()
        app = root.appendingPathComponent("Agent Queue.app")
        macOS = app.appendingPathComponent("Contents/MacOS")
        state = root.appendingPathComponent("state/agent-heavy")
        self.throttle = throttle
        try FileManager.default.createDirectory(at: macOS, withIntermediateDirectories: true)
        let url = macOS.appendingPathComponent("agent-heavy")
        try helperScript.write(to: url, atomically: true, encoding: .utf8)
        chmod(url.path, 0o755)
        setBuild(build)
    }

    func cleanup() { try? FileManager.default.removeItem(at: root) }
    func file(_ name: String) -> URL { macOS.appendingPathComponent(name) }
    func setBuild(_ build: Int) { try? "\(build)\n".write(to: file("build"), atomically: true, encoding: .utf8) }
    func setMode(_ value: String) { try? value.write(to: file("supervise.mode"), atomically: true, encoding: .utf8) }
    var runs: [String] { text(file("supervise.runs")).split(separator: "\n").map(String.init) }

    var environment: [String: String] {
        ["HOME": root.path, "USER": "tester", "LOGNAME": "tester", "TMPDIR": "/tmp/", "LANG": "C", "PATH": "/evil/bin",
         "AGENT_HEAVY_HOME": "/nowhere", "AGENT_REMOTE_PORT": "1", "AGENT_QUEUE_TEST": "1", "FOO": "bar"]
    }

    /// A supervisor over the stand-in script: real pipes, a real lifeline and a real process.
    func real(build: Int = 0, probe: Helper.Probe? = { false }) -> Supervisor {
        Supervisor(app: app, stateDirectory: state, environment: environment, throttle: throttle, probe: probe, build: build)
    }

    func fake(_ spawner: FakeSpawner, restartClock: Supervisor.RestartClock = .init(), build: Int = 0,
              onDisk: @escaping @Sendable (URL, [String: String]) async -> Int? = { _, _ in 0 },
              probe: @escaping Helper.Probe = { false }) -> Supervisor {
        Supervisor(app: app, stateDirectory: state, environment: environment, throttle: throttle,
                   restartClock: restartClock, probe: probe, build: build, buildOnDisk: onDisk, spawner: spawner.spawner)
    }
}

@main
struct SupervisorTests {
    @MainActor static func main() async throws {
        setvbuf(stdout, nil, _IOLBF, 0)
        func scenario(throttle: Duration = .milliseconds(300), build: Int = 0, _ body: (Fixture) async throws -> Void) async throws {
            let fixture = try Fixture(throttle: throttle, build: build)
            defer { fixture.cleanup() }
            try await body(fixture)
        }
        func alive(_ pid: Int32) -> Bool { kill(pid, 0) == 0 }

        // Pure helpers.
        let scrubbed = Helper.childEnvironment(from: [
            "HOME": "/Users/x", "USER": "x", "LOGNAME": "x", "TMPDIR": "/var/t/", "LANG": "en_NL.UTF-8", "PATH": "/opt/evil",
            "AGENT_HEAVY_HOME": "/y", "AGENT_REMOTE_TOKEN": "z", "SSH_AUTH_SOCK": "/s", "DYLD_INSERT_LIBRARIES": "/lib",
        ])
        try check(scrubbed == ["HOME": "/Users/x", "USER": "x", "LOGNAME": "x", "TMPDIR": "/var/t/", "LANG": "en_NL.UTF-8",
                               "PATH": "/usr/bin:/bin:/usr/sbin:/sbin"], "children get an allowlisted environment and a fixed PATH")
        try check(Helper.childEnvironment(from: [:]) == ["PATH": "/usr/bin:/bin:/usr/sbin:/sbin"], "absent variables are not invented")
        try check(Helper.Exit(waitStatus: 0) == .code(0) && Helper.Exit(waitStatus: 3 << 8) == .code(3)
                  && Helper.Exit(waitStatus: SIGKILL) == .signal(SIGKILL), "wait statuses decode")
        try check(String(decoding: Helper.SuperviseCommand.retry.line, as: UTF8.self) == #"{"command":"retry"}"# + "\n"
                  && String(decoding: Helper.SuperviseCommand.stop.line, as: UTF8.self) == #"{"command":"stop"}"# + "\n"
                  && String(decoding: Helper.SuperviseCommand.stopWaiting.line, as: UTF8.self) == #"{"command":"stop-waiting"}"# + "\n"
                  && String(decoding: Helper.SuperviseCommand.phoneAccess(true).line, as: UTF8.self) == #"{"command":"phone-access","enabled":true}"# + "\n"
                  && String(decoding: Helper.SuperviseCommand.phoneAccess(false).line, as: UTF8.self) == #"{"command":"phone-access","enabled":false}"# + "\n",
                  "commands are the JSON lines supervise reads")
        try check(Supervisor.ownBuild(bundle: Bundle(path: "/nonexistent") ?? .main) >= 0, "a missing bundle build is untracked, not an error")

        // A command written to a child that already exited fails; it never ends the app with SIGPIPE.
        if let pair = Helper.pipePair() {
            close(pair.read)
            let written = write(pair.write, "x", 1)
            try check(written == -1 && errno == EPIPE, "a write to a closed command pipe reports EPIPE and raises no signal")
            close(pair.write)
        } else {
            throw TestFailure(message: "no pipe")
        }

        // The status channel: lines build helper and startup state, partial lines wait, unreadable lines are ignored.
        try await scenario { f in
            let supervisor = f.fake(FakeSpawner())
            var changes = 0
            supervisor.onChange = { changes += 1 }
            supervisor.receive(Data(#"{"type":"helper","helper":"queue","phase":"running","pid":77}"#.utf8))
            try check(supervisor.state(.queue).phase == .stopped, "a line without its newline is not a line yet")
            supervisor.receive(Data("\n{\"type\":\"helper\",\"helper\":\"resources\",\"phase\":\"failed\",\"reason\":\"exited with code 1\"}\nnot json\n".utf8))
            try check(supervisor.state(.queue).phase == .running(pid: 77)
                      && supervisor.state(.resources).phase == .failed("exited with code 1"), "helper phases are kept")
            supervisor.receive(lineData(#"{"type":"helper","helper":"remote","phase":"waiting-to-restart"}"#))
            supervisor.receive(lineData(#"{"type":"helper","helper":"queue","phase":"adopted"}"#))
            try check(supervisor.state(.remote).phase == .waiting && supervisor.state(.queue).phase == .adopted,
                      "waiting and adopted phases are accepted")
            // A line this build does not understand is refused whole, never half-read.
            for hostile in [#"{"type":"helper","helper":"queue","phase":"failed","extra":1}"#,
                            #"{"type":"helper","helper":"queue","phase":"running"}"#,
                            #"{"type":"helper","helper":"queue","phase":"stopped","pid":7}"#,
                            #"{"type":"helper","helper":"queue","phase":"sleeping"}"#,
                            #"{"type":"helper","helper":"nobody","phase":"stopped"}"#,
                            #"{"type":"startup","state":"maybe"}"#, #"{"type":"mystery"}"#,
                            #"{"type":"helper","helper":"queue","phase":"failed","reason":3}"#] {
                supervisor.receive(lineData(hostile))
            }
            try check(supervisor.state(.queue).phase == .adopted && supervisor.startup == .notStarted,
                      "unknown keys, types, helpers, phases and states, and a running phase without its pid, are refused")
            supervisor.receive(lineData(#"{"type":"startup","state":"starting"}"#))
            try check(supervisor.startup == .starting, "the startup state follows")
            supervisor.receive(lineData(#"{"type":"startup","state":"failed","message":"Agent Queue could not start."}"#))
            try check(supervisor.startup == .failed("Agent Queue could not start."), "a startup failure carries its message")
            supervisor.receive(lineData(#"{"type":"startup","state":"ready"}"#))
            try check(supervisor.startup == .ready && changes >= 5, "ready follows, and every change is announced")

        }

        // Launch shape against a real process: arguments, environment, lifeline, status and commands.
        try await scenario { f in
            let supervisor = f.real()
            supervisor.startAll()
            try check(await eventually { supervisor.startup == .ready && supervisor.state(.queue).phase == .running(pid: 4242) },
                      "status lines from a real supervise reach the app")
            try check(f.runs.count == 1 && text(f.file("supervise.args")).hasSuffix("agent-heavy supervise\n"),
                      "the bundle's agent-heavy runs once as `supervise`")
            let environment = text(f.file("supervise.env"))
            try check(environment.contains("AGENT_QUEUE_LIFELINE=3\n") && environment.contains("PATH=/usr/bin:/bin:/usr/sbin:/sbin\n")
                      && !environment.contains("FOO=") && !environment.contains("AGENT_HEAVY_HOME") && !environment.contains("AGENT_REMOTE_PORT"),
                      "supervise gets the allowlisted environment and its lifeline, never the app's own variables")
            try check(text(f.file("lifeline.state")) == "open\n", "the lifeline is open on descriptor 3")
            try check(mode(f.state.appendingPathComponent("supervise.log")) == 0o600, "supervise's own errors go to a private log")
            supervisor.start(.remote)
            try check(await eventually { text(f.file("commands")).contains(#"{"command":"phone-access","enabled":true}"#) },
                      "phone access on is a command")
            await supervisor.stop(.remote)
            try check(text(f.file("commands")).contains(#"{"command":"phone-access","enabled":false}"#)
                      && supervisor.state(.remote).phase == .stopped, "phone access off is a command and stop waits for the service to stop")
            let before = f.runs
            await supervisor.stopAll()
            try check(text(f.file("commands")).contains(#"{"command":"stop"}"#) && f.runs == before
                      && !alive(Int32(before[0]) ?? 0), "stopAll asks for the graceful stop, waits for it, and never restarts")
            try check(Name.allCases.allSatisfy { supervisor.state($0).phase == .stopped }, "every helper reads stopped afterwards")
        }

        // The lifeline ends supervise when the app goes away, without a stop command.
        try await scenario { f in
            let supervisor = f.real()
            supervisor.startAll()
            _ = await eventually { supervisor.startup == .ready }
            let pid = Int32(f.runs.first ?? "") ?? 0
            supervisor.terminateRemaining()
            try check(await eventually { text(f.file("supervise.eof")) == "eof\n" && !alive(pid) },
                      "ending the app's lifeline ends supervise, as a crash or force quit would")
            try check(f.runs.count == 1, "terminateRemaining never starts anything")
        }

        // A supervise that ignores the stop command and SIGTERM is killed after the grace periods.
        try await scenario { f in
            f.setMode("ignore")
            let supervisor = f.real()
            supervisor.startAll()
            _ = await eventually { text(f.file("supervise.ready")) == "ready\n" }
            let pid = Int32(f.runs.first ?? "") ?? 0
            await supervisor.stopAll(grace: .milliseconds(200), escalation: .milliseconds(200))
            try check(await eventually { !alive(pid) }, "a supervise that ignores the stop and SIGTERM is killed")
        }

        // Build pinning: the app refuses to launch supervise from a changed build.
        try await scenario(build: 7) { f in
            let supervisor = f.real(build: 8)
            supervisor.startAll()
            try check(await eventually { if case .failed = supervisor.startup { true } else { false } },
                      "a changed build on disk is reported")
            guard case .failed(let reason) = supervisor.startup else { throw TestFailure(message: "no failure") }
            try check(reason.contains("build 7") && reason.contains("build 8") && reason.contains("Quit and reopen"),
                      "the report says both builds and what to do")
            await sleep(0.3)
            try check(f.runs.isEmpty, "supervise was never launched from a changed build")
            f.setBuild(8)
            supervisor.retry()
            try check(await eventually { f.runs.count == 1 && supervisor.startup == .ready }, "once the builds match, Retry launches it")
            await supervisor.stopAll()
        }

        // A supervise that fails to launch, or dies, is relaunched after the throttle measured from its start.
        try await scenario(throttle: .milliseconds(500)) { f in
            let spawner = FakeSpawner()
            let clock = ManualRestartClock()
            let onDiskBuild = Flag(true)
            let supervisor = f.fake(spawner, restartClock: clock.clock, onDisk: { _, _ in onDiskBuild.value ? 0 : 9 })
            supervisor.startAll()
            try check(await eventually { spawner.count == 1 }, "startAll launches supervise once")
            try check(spawner.launches[0].launch.arguments == ["supervise"]
                      && spawner.launches[0].launch.executable == f.file("agent-heavy")
                      && spawner.launches[0].launch.lifeline != nil
                      && spawner.launches[0].launch.input != nil && spawner.launches[0].launch.output != nil,
                      "supervise runs from the bundle with a lifeline and both pipes")
            spawner.finish(.code(1))
            try check(await eventually { clock.pending == 1 }, "an early exit schedules the rest of the throttle")
            try check(clock.requests.count == 1 && clock.requests[0] <= .milliseconds(500), "measured from the start, not the exit")
            await sleep(0.1)
            try check(spawner.count == 1, "supervise is not relaunched before its throttle boundary")
            clock.advance(.milliseconds(500))
            try check(await eventually { spawner.count == 2 }, "supervise is relaunched at the boundary")
            // A changed build on disk is neither launched nor relaunched.
            onDiskBuild.value = false
            spawner.finish(.signal(SIGSEGV))
            try check(await eventually { clock.pending == 1 }, "the second exit also waits out the throttle")
            clock.advance(.milliseconds(500))
            try check(await eventually { if case .failed = supervisor.startup { true } else { false } }, "the relaunch is refused")
            await sleep(0.1)
            try check(spawner.count == 2, "a changed build is never relaunched")
            spawner.closeAll()
        }

        // A build that cannot be read right now is tried again at the throttle's pace, and says so.
        try await scenario(throttle: .milliseconds(500)) { f in
            let spawner = FakeSpawner()
            let clock = ManualRestartClock()
            let reads = Flag(false)
            let supervisor = f.fake(spawner, restartClock: clock.clock, onDisk: { _, _ in reads.value ? 0 : nil })
            supervisor.startAll()
            try check(await eventually { if case .failed(let reason) = supervisor.startup { reason.contains("cannot be read") } else { false } },
                      "an unreadable build is reported")
            try check(await eventually { clock.pending == 1 }, "and retried after the throttle")
            reads.value = true
            clock.advance(.milliseconds(500))
            try check(await eventually { spawner.count == 1 }, "supervise starts once the build can be read")
            spawner.closeAll()
        }

        // supervise's last lines survive its exit: the reader runs to end of file.
        try await scenario { f in
            let spawner = FakeSpawner()
            let supervisor = f.fake(spawner)
            var seen: [QueueHelperSupervisor.Startup] = []
            let observation = supervisor.$startup.sink { seen.append($0) }
            supervisor.startAll()
            _ = await eventually { spawner.count == 1 }
            spawner.say(#"{"type":"startup","state":"ready"}"#)
            spawner.finish(.code(1))
            try check(await eventually { seen.contains(.ready) }, "a status line written just before supervise exited is still read")
            observation.cancel()
            spawner.closeAll()
        }

        // Spawn failures are retried after the throttle.
        try await scenario(throttle: .milliseconds(100)) { f in
            let spawner = FakeSpawner()
            spawner.failNext()
            let supervisor = f.fake(spawner)
            supervisor.startAll()
            try check(await eventually { spawner.count == 1 }, "a failed spawn is retried")
            try check(supervisor.startup != .notStarted, "and reported")
            spawner.closeAll()
        }

        // Lifeline exhaustion must never leave an unsupervised child behind.
        try await scenario(throttle: .milliseconds(100)) { f in
            let spawner = FakeSpawner()
            var attempts = 0
            let supervisor = Supervisor(app: f.app, stateDirectory: f.state, environment: f.environment, throttle: .milliseconds(100), probe: { false },
                                        buildOnDisk: { _, _ in 0 }, makeLifeline: { attempts += 1; return nil }, spawner: spawner.spawner)
            supervisor.startAll()
            await sleep(0.4)
            try check(spawner.count == 0 && attempts >= 1, "without a lifeline nothing is spawned, and it is tried again")
            try check({ if case .failed = supervisor.startup { true } else { false } }(), "and the failure is reported")
        }

        // Stop with fake children: the command, then SIGTERM, then SIGKILL; an app that quits starts nothing.
        try await scenario { f in
            let spawner = FakeSpawner()
            spawner.ignoreTerm(true)
            let supervisor = f.fake(spawner)
            supervisor.startAll()
            _ = await eventually { spawner.count == 1 }
            await supervisor.stopAll(grace: .milliseconds(100), escalation: .milliseconds(100))
            try check(spawner.launches[0].signals == [SIGTERM, SIGKILL], "stopAll escalates from the command to SIGTERM to SIGKILL")
            try check(spawner.commands().contains(#"{"command":"stop"}"#), "the graceful stop is a command")
            supervisor.startAll()
            await sleep(0.2)
            try check(spawner.count == 1, "nothing starts after a stop")
            spawner.closeAll()
        }

        // Reachability.
        try await scenario { f in
            let serving = Flag(true)
            let supervisor = f.fake(FakeSpawner(), probe: serving.probe)
            try check(await supervisor.waitUntilQueueReachable(timeout: .seconds(1)), "reachable when the probe succeeds")
            serving.value = false
            let begin = ContinuousClock.now
            try check(!(await supervisor.waitUntilQueueReachable(timeout: .milliseconds(500))) && seconds(begin.duration(to: .now)) >= 0.5,
                      "unreachable after the timeout")
        }
    }
}

private typealias Name = QueueHelper.Name
