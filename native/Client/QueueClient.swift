import AppKit
import SwiftUI
import Foundation
import Darwin
import Combine

enum ClientError: LocalizedError {
    case message(String)
    var errorDescription: String? {
        switch self { case .message(let message): return message }
    }
}

// CLI I/O and deadline handling stay off the main actor. Drain the private pipe
// while the child runs so neither pipe capacity nor output size can block us.
private struct QueueControllerFailure: Decodable { let error: String }

private final class QueueReadCancellation: @unchecked Sendable {
    private let lock = NSLock()
    private var cancelled = false
    func cancel() { lock.withLock { cancelled = true } }
    var isCancelled: Bool { lock.withLock { cancelled } }
    func check() throws { if lock.withLock({ cancelled }) { throw CancellationError() } }
}

enum QueueClient {
    enum Controller: String, Sendable { case heavy = "agent-heavy", remote = "agent-remote" }
    // Private executable injection keeps transport tests off installed state and
    // lets setup run its selected installer. A timeout overrides the command's own.
    struct Transport: Sendable {
        let executable: URL
        var timeout: TimeInterval? = nil
    }

    /// One controller invocation and its whole policy. Call sites name a factory
    /// below; nothing downstream reads argv to decide how the command behaves.
    struct Command: Equatable, Sendable {
        enum Cancellation: Sendable {
            /// An accepted change finishes and returns its original response.
            case retain
            /// A known read ends its private child and throws CancellationError.
            case discard
            /// Automatic setup asks the backend to stop; only a reported wait ends as cancelled.
            case stopWhileWaiting
        }
        /// Output bounds and the wording of deadline and failure errors.
        enum Reporting: Sendable { case queue, setup }

        var controller = Controller.heavy
        var arguments: [String]
        var input: Data? = nil
        var timeout: TimeInterval = 25
        var cancellation = Cancellation.retain
        var reporting = Reporting.queue
        /// Decode `{"error": ...}` from a failed controller instead of showing its raw output.
        var decodesStructuredErrors = false
    }

    /// `install` target. Only an absolute path earns a discardable or unbounded setup policy.
    struct InstallTarget: Equatable, Sendable {
        enum Option: String, Sendable { case appBundle = "--app-bundle", payload = "--payload" }
        let option: Option
        let path: String
        fileprivate var arguments: [String] { ["install", option.rawValue, path] }
        fileprivate var isExactPath: Bool { path.hasPrefix("/") && !path.contains("\0") }
    }

    static func run(_ command: Command, transport: Transport? = nil,
                    onOutput: (@Sendable (Data) -> Void)? = nil) async throws -> Data {
        let cancellation = command.cancellation == .retain ? nil : QueueReadCancellation()
        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { continuation in
                DispatchQueue.global(qos: .utility).async {
                    do { continuation.resume(returning: try runBlocking(command, cancellation: cancellation,
                        transport: transport, onOutput: onOutput)) }
                    catch { continuation.resume(throwing: error) }
                }
            }
        } onCancel: {
            cancellation?.cancel()
        }
    }

    /// Applies one command's policy to the byte-level process runner beneath it.
    private static func runBlocking(_ command: Command, cancellation: QueueReadCancellation?, transport: Transport?,
                                    onOutput: (@Sendable (Data) -> Void)?) throws -> Data {
        try cancellation?.check()
        guard (command.input?.count ?? 0) <= 16_384 else { throw ClientError.message("Controller input exceeds the private-pipe limit.") }
        let executable = try transport?.executable ?? installedExecutable(command.controller)
        let timeout = transport?.timeout ?? command.timeout
        let result: (status: Int32, output: Data)
        do {
            result = try runProcess(executable: executable, arguments: command.arguments, input: command.input, timeout: timeout,
                capture: command.reporting == .setup ? .tail(32_768) : .rejectingOverflow(2_097_152),
                cancellation: cancellation,
                gracefulStop: command.cancellation != .stopWhileWaiting ? nil : GracefulStop(signal: SIGUSR1) {
                    QueueSetupProgress.parse(String(decoding: $0, as: UTF8.self)).isWaiting
                }, onOutput: onOutput)
        } catch ProcessRunnerFailure.deadline(let partial) {
            throw command.deadlineError(timeout: timeout, partial: partial)
        } catch ProcessRunnerFailure.overflow {
            throw ClientError.message("The queue response exceeds the 2 MB display limit.")
        } catch ProcessRunnerFailure.stopSignal {
            throw ClientError.message("Could not ask setup to stop waiting. Its installation evidence is preserved.")
        }
        guard result.status == 0 else { throw command.failure(output: result.output, status: result.status) }
        return result.output
    }

    private static func installedExecutable(_ controller: Controller) throws -> URL {
        guard Bundle.main.object(forInfoDictionaryKey: "AgentQueueServiceManagement") as? Bool == true else {
            return FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".local/bin/\(controller.rawValue)")
        }
        let app = Bundle.main.bundleURL
        let executable = app.appendingPathComponent("Contents/MacOS/\(controller.rawValue)")
        guard try QueueBootstrapFiles.safeExecutable(executable, scope: .init(root: app, bundled: true)) else {
            throw ClientError.message("The bundled controller is missing or unsafe. Download Agent Queue again and drag it into Applications.")
        }
        return executable
    }

    private enum Capture {
        case rejectingOverflow(Int)
        case tail(Int)
    }
    private enum ProcessRunnerFailure: Error {
        case deadline(partial: Data), overflow, stopSignal
    }
    /// Keeps a cancelled child running until it exits; cancellation then applies
    /// only if the output read so far says stopping was safe.
    private struct GracefulStop {
        let signal: Int32
        let isStoppable: @Sendable (Data) -> Bool
    }

    private static func runProcess(executable: URL, arguments: [String], input: Data?, timeout: TimeInterval, capture: Capture,
                                   cancellation: QueueReadCancellation?, gracefulStop: GracefulStop?,
                                   onOutput: (@Sendable (Data) -> Void)?) throws -> (status: Int32, output: Data) {
        let output = Pipe()
        defer {
            try? output.fileHandleForReading.close()
            try? output.fileHandleForWriting.close()
        }
        guard fcntl(output.fileHandleForReading.fileDescriptor, F_SETFL, O_NONBLOCK) != -1 else {
            throw ClientError.message("Could not prepare the private controller output pipe.")
        }
        let process = Process()
        process.executableURL = executable
        process.arguments = arguments
        let inputPipe = input == nil ? nil : Pipe()
        if let inputPipe {
            guard fcntl(inputPipe.fileHandleForWriting.fileDescriptor, F_SETNOSIGPIPE, 1) != -1,
                  fcntl(inputPipe.fileHandleForWriting.fileDescriptor, F_SETFL, O_NONBLOCK) != -1 else {
                throw ClientError.message("Could not prepare the private controller input pipe.")
            }
            process.standardInput = inputPipe.fileHandleForReading
        } else { process.standardInput = FileHandle.nullDevice }
        defer {
            try? inputPipe?.fileHandleForReading.close()
            try? inputPipe?.fileHandleForWriting.close()
        }
        process.standardOutput = output.fileHandleForWriting
        process.standardError = output.fileHandleForWriting
        try cancellation?.check()
        try process.run()
        // Every exit path tears down and reaps only this private controller child.
        // Queue daemon jobs have their own ownership and are never signalled here.
        defer {
            if process.isRunning {
                process.terminate()
                for _ in 0..<25 {
                    if !process.isRunning { break }
                    Thread.sleep(forTimeInterval: 0.01)
                }
                if process.isRunning { kill(process.processIdentifier, SIGKILL) }
            }
            process.waitUntilExit()
        }
        try output.fileHandleForWriting.close()
        try inputPipe?.fileHandleForReading.close()
        var inputOffset = 0
        var inputClosed = inputPipe == nil
        let deadline = ProcessInfo.processInfo.systemUptime + timeout
        var response = Data()
        var lastOutputDelivery = 0.0
        var pendingOutputDelivery = false
        var buffer = [UInt8](repeating: 0, count: 16_384)
        var observedChildExit = false
        var stoppable = false
        var requestedStop = false
        while true {
            // Progress can lag a mutation. The backend, rather than this cached
            // display state, decides when a stop request is safe to honor.
            if let gracefulStop {
                if !requestedStop, cancellation?.isCancelled == true, process.isRunning {
                    guard kill(process.processIdentifier, gracefulStop.signal) == 0 || errno == ESRCH else {
                        throw ProcessRunnerFailure.stopSignal
                    }
                    requestedStop = true
                }
            } else { try cancellation?.check() }
            if ProcessInfo.processInfo.systemUptime >= deadline { throw ProcessRunnerFailure.deadline(partial: response) }
            // Bound each read, including the one that detects overflow. No output
            // is written to disk and retained response bytes never exceed the cap.
            let readLimit: Int
            switch capture {
            case .tail: readLimit = buffer.count
            case .rejectingOverflow(let limit): readLimit = min(buffer.count, limit - response.count + 1)
            }
            let count = read(output.fileHandleForReading.fileDescriptor, &buffer, readLimit)
            let readError = count < 0 ? errno : 0
            if count > 0 {
                if case .rejectingOverflow(let limit) = capture, count > limit - response.count {
                    throw ProcessRunnerFailure.overflow
                }
                response.append(contentsOf: buffer.prefix(count))
                if let gracefulStop { stoppable = gracefulStop.isStoppable(response) }
                if case .tail(let limit) = capture, response.count > limit { response.removeFirst(response.count - limit) }
                pendingOutputDelivery = true
            } else if count < 0 && readError != EAGAIN && readError != EINTR {
                throw ClientError.message("Could not read the private controller response.")
            }
            // Flush the last throttled update even when the child then waits
            // silently for jobs or approval and emits no additional bytes.
            if pendingOutputDelivery, let onOutput, ProcessInfo.processInfo.systemUptime - lastOutputDelivery >= 0.1 {
                onOutput(response)
                lastOutputDelivery = ProcessInfo.processInfo.systemUptime
                pendingOutputDelivery = false
            }
            if !inputClosed, let input, let inputPipe {
                let written = input.withUnsafeBytes { bytes in
                    write(inputPipe.fileHandleForWriting.fileDescriptor,
                          bytes.baseAddress?.advanced(by: inputOffset), input.count - inputOffset)
                }
                if written > 0 { inputOffset += written }
                else if written < 0 && errno != EAGAIN && errno != EINTR {
                    throw ClientError.message("Could not send private configuration to the controller.")
                }
                if inputOffset == input.count {
                    try inputPipe.fileHandleForWriting.close()
                    inputClosed = true
                }
            }
            // Drain remaining buffered bytes after exit without waiting on a pipe
            // descriptor inherited by an independently running daemon.
            if count < 0 && readError == EINTR { continue }
            if count <= 0 && !process.isRunning {
                if observedChildExit { break }
                // The child may have written its final bytes between our empty
                // read and the exit observation. Drain once more after that fence.
                observedChildExit = true
                continue
            }
            if count < 0 && readError == EAGAIN {
                // Wake as soon as the child writes again. Fixed sleeps can be
                // coalesced at utility QoS and repeatedly stall a blocked writer.
                // The bounded wait still checks cancellation and the deadline.
                var descriptor = pollfd(fd: output.fileHandleForReading.fileDescriptor,
                                        events: Int16(POLLIN), revents: 0)
                if poll(&descriptor, 1, 10) < 0 && errno != EINTR {
                    throw ClientError.message("Could not wait for the private controller response.")
                }
            } else if count == 0 {
                // EOF may precede child exit. Avoid spinning on persistent HUP.
                Thread.sleep(forTimeInterval: 0.01)
            }
        }
        if gracefulStop == nil || stoppable { try cancellation?.check() }
        onOutput?(response)
        return (process.terminationStatus, response)
    }

    static func logTail(_ path: String) async throws -> String {
        try await Task.detached(priority: .utility) {
            let handle = try FileHandle(forReadingFrom: URL(fileURLWithPath: path))
            defer { try? handle.close() }
            let length = try handle.seekToEnd()
            let start = length > 65_536 ? length - 65_536 : 0
            try handle.seek(toOffset: start)
            let bytes = try handle.read(upToCount: 65_536) ?? Data()
            let text = String(decoding: bytes, as: UTF8.self)
            if start > 0 { return "[Showing the latest 64 KB]\n\n" + text }
            return text.isEmpty ? "No output yet." : text
        }.value
    }
}

extension QueueClient.Command {
    fileprivate func deadlineError(timeout: TimeInterval, partial: Data) -> ClientError {
        switch reporting {
        case .setup:
            .message("Setup did not finish within \(Int(timeout)) seconds. Quit and reopen Agent Queue, or retry setup.\n" + String(decoding: partial.suffix(8_000), as: UTF8.self))
        case .queue:
            .message("The queue did not respond within \(Int(timeout)) seconds. Jobs continue independently. Refresh to check whether the change was applied.")
        }
    }

    fileprivate func failure(output: Data, status: Int32) -> ClientError {
        if decodesStructuredErrors, let failure = try? JSONDecoder().decode(QueueControllerFailure.self, from: output) {
            return .message(failure.error)
        }
        let message = String(decoding: reporting == .setup ? Data(output.suffix(8_000)) : Data(output.prefix(1_000)), as: UTF8.self)
            .trimmingCharacters(in: .whitespacesAndNewlines)
        return .message(message.isEmpty ? "Queue command failed (\(status))." : message)
    }

    // Queue. A snapshot is a discardable read; accepted changes keep the 25-second default.
    static let status = Self(arguments: ["status", "--json"], timeout: 8, cancellation: .discard)
    // The update gate. Prepare waits up to 30 seconds for starting jobs; cancel resumes dispatch.
    static let prepareUpdateRestart = Self(arguments: ["update-restart", "prepare", "--json"], timeout: 45)
    static let cancelUpdateRestart = Self(arguments: ["update-restart", "cancel"])
    static func jobAction(_ action: String, id: Int) -> Self { .init(arguments: [action, String(id)]) }
    static let resume = Self(arguments: ["resume"])
    static func drain(minutes: Int) -> Self { .init(arguments: ["drain", "--for", "\(minutes)m"]) }
    static func limit(_ limit: Int) -> Self { .init(arguments: ["limit", String(limit)]) }
    static func scheduling(_ mode: SchedulingMode) -> Self { .init(arguments: ["scheduling", mode.rawValue]) }
    static let version = Self(arguments: ["version", "--json"])
    // Admission settings and the queue-length advice. Both reads are discardable.
    static let settingsGet = Self(arguments: ["settings", "get"], timeout: 8, cancellation: .discard)
    static func setting(_ key: ResourceSettings.Key, percent: Int) -> Self {
        .init(arguments: ["settings", "set", key.rawValue, String(percent)])
    }
    static let advice = Self(arguments: ["advice", "--json"], timeout: 8, cancellation: .discard)

    // Agent instructions. Their status read is not discardable.
    static let agentsStatus = Self(arguments: ["agents", "status", "--json"])
    static func agents(_ action: String, runner: String) -> Self {
        .init(arguments: ["agents", action, "--runner", runner, "--json"])
    }

    // Learning. Reads are discardable; every profiles command reports structured errors.
    private static func profilesRead(_ arguments: [String]) -> Self {
        .init(arguments: ["profiles"] + arguments + ["--json"], cancellation: .discard, decodesStructuredErrors: true)
    }
    static func profilesList(offset: Int, limit: Int, query: String, filter: LearningFilter = LearningFilter()) -> Self {
        var arguments = ["list", "--offset", String(offset), "--limit", String(limit), "--query", query]
        if let project = filter.project { arguments += ["--project", project] }
        if let tool = filter.tool { arguments += ["--tool", tool] }
        if let confidence = filter.confidence { arguments += ["--confidence", confidence] }
        if filter.significant { arguments.append("--significant") }
        return profilesRead(arguments)
    }
    static func profilesHierarchy(limit: Int) -> Self { profilesRead(["list", "--hierarchy", "--limit", String(limit)]) }
    static func profilesShow(_ id: String) -> Self { profilesRead(["show", id]) }
    static func profilesShow(_ id: String, membersQuery: String, membersOffset: Int) -> Self {
        profilesRead(["show", id, "--members-query", membersQuery, "--members-offset", String(membersOffset)])
    }
    static func profilesChange(_ operation: String, _ id: String, payload: Data) -> Self {
        .init(arguments: ["profiles", operation, id, "--json"], input: payload, decodesStructuredErrors: true)
    }

    // The Sparkle flow closes queue intake for a fixed 4 hours before it restarts the app, and releases only that drain.
    static let drain = Self(arguments: ["drain", "--for", "4h"])
    static let undrain = Self(arguments: ["undrain"])
    static let undrainKeepPaused = Self(arguments: ["undrain", "--keep-paused"])

    // Phone lifecycle owns up to 120 seconds for native stop/start and
    // readiness. Its caller must allow startup and result delivery too.
    static let remoteStatus = Self(controller: .remote, arguments: ["status", "--json"], timeout: 8, cancellation: .discard)
    static func remoteEnabled(_ enabled: Bool) -> Self {
        .init(controller: .remote, arguments: [enabled ? "enable" : "disable"], timeout: 125)
    }
    static func remoteConfigure(_ input: Data) -> Self {
        .init(controller: .remote, arguments: ["configure"], input: input, timeout: 125)
    }

    // Setup. The backend bounds each inspection and mutation independently.
    /// Any setup argv without a named read or wait policy stays finite and retained.
    static func setup(_ arguments: [String], timeout: TimeInterval = 330, cancellation: Cancellation = .retain) -> Self {
        .init(arguments: arguments, timeout: timeout, cancellation: cancellation, reporting: .setup)
    }
    static func install(_ target: QueueClient.InstallTarget) -> Self { setup(target.arguments) }
    /// Only the complete read-only form is discardable. Additional recovery
    /// options can mutate state and must retain their accepted response.
    static func installPreflight(_ target: QueueClient.InstallTarget) -> Self {
        setup(target.arguments + ["--preflight", "--json"], cancellation: target.isExactPath ? .discard : .retain)
    }
    /// Waiting for existing work to drain has no aggregate deadline. It can stop
    /// only while its controller reports a wait; pending identity and custody survive.
    /// The setup window passes keepingCustomCallback so the backend never replaces a callback for it.
    static func installRepairAndContinue(_ target: QueueClient.InstallTarget, keepingCustomCallback: Bool = false) -> Self {
        let arguments = target.arguments + ["--repair-and-continue"] + (keepingCustomCallback ? ["--keep-custom-callback"] : [])
        return target.isExactPath ? setup(arguments, timeout: .infinity, cancellation: .stopWhileWaiting) : setup(arguments)
    }
    static func installDisablingPhoneAccess(_ target: QueueClient.InstallTarget) -> Self {
        setup(target.arguments + ["--disable-phone-access"])
    }
    static func installRecovery(_ target: QueueClient.InstallTarget, action: String, jobID: Int? = nil,
                                expectedRevision: String? = nil) -> Self {
        setup(target.arguments + ["--recover", action] + (jobID.map { ["--job-id", String($0)] } ?? [])
            + (expectedRevision.map { ["--expected-revision", $0] } ?? []))
    }
    static func serviceStatus(_ service: QueueServiceManagement.Service) -> Self {
        setup(["--service-management", "status", service.rawValue], timeout: 5, cancellation: .discard)
    }
}
