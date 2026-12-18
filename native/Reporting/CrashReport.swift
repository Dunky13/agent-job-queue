import Foundation

/// The parts of an Apple `.ips` crash report this app reports. The file is a one-line JSON header, a newline and a JSON body.
/// Only fields read here can ever leave the app: everything else in the file, such as process paths, parent and
/// responsible process names, user ids and experiment ids, is dropped by never being decoded.
struct CrashReport {
    struct Frame {
        var image: String
        var symbol: String?
        var offset: Int?
        /// Generic SwiftUI symbols run to thousands of characters; the start names the function.
        var line: String { symbol.map { String($0.prefix(CrashReport.maximumSymbolLength)) } ?? offset.map { "+ \($0)" } ?? "?" }
    }

    struct Thread {
        var name: String?
        var queue: String?
        var frames: [Frame]
    }

    /// Image uuids identify a build, not a machine, so they stay; image paths never do.
    struct Image {
        var name: String
        var version: String?
        var uuid: String?
    }

    static let maximumSignatureLength = 500
    static let maximumSymbolLength = 300
    static let maximumReasonLength = 2_000
    /// GitHub refuses issue bodies over 65,536 characters, and the prefilled form fields take up to about 8,000 of them.
    static let maximumReportBytes = 55_000

    var appName: String
    var version: String?
    var build: String?
    var osVersion: String?
    var hardware: String?
    var exceptionType: String?
    var signal: String?
    var codes: String?
    var termination: String?
    var objcReason: String?
    var exceptionFrames: [Frame]
    var threads: [Thread]
    var crashedThread: Int?
    var images: [Image]

    /// The Objective-C throw site when the report has one, else the faulting thread.
    var frames: [Frame] { exceptionFrames.isEmpty ? crashedThread.map { threads[$0].frames } ?? [] : exceptionFrames }
    var frameSource: String {
        exceptionFrames.isEmpty ? crashedThread.map { "Crashed thread \($0)" } ?? "No crashed thread" : "Last exception backtrace"
    }

    /// Nil for anything that is not an app crash report: malformed JSON, a header alone, another report kind, or a body
    /// with neither an exception nor a stack.
    static func parse(_ data: Data) -> CrashReport? {
        guard let newline = data.firstIndex(of: UInt8(ascii: "\n")) else { return nil }
        let decoder = JSONDecoder()
        guard let header = try? decoder.decode(Header.self, from: data[..<newline]), header.bugType == "309",
              let body = try? decoder.decode(Body.self, from: data[data.index(after: newline)...]) else { return nil }
        let images = body.usedImages ?? []
        func frame(_ raw: RawFrame) -> Frame {
            Frame(image: raw.imageIndex.flatMap { images.indices.contains($0) ? images[$0].name : nil } ?? "?",
                symbol: raw.symbol, offset: raw.imageOffset)
        }
        let threads = (body.threads ?? []).map { Thread(name: $0.name, queue: $0.queue, frames: ($0.frames ?? []).map(frame)) }
        let faulting = body.faultingThread ?? (body.threads ?? []).firstIndex { $0.triggered == true }
        let crashed = faulting.flatMap { threads.indices.contains($0) ? $0 : nil }
        let exceptionFrames = (body.lastExceptionBacktrace ?? []).map(frame)
        guard body.exception != nil || !exceptionFrames.isEmpty || crashed.map({ !threads[$0].frames.isEmpty }) == true else { return nil }
        let bundle = body.bundleInfo
        let termination = body.termination.map {
            [$0.namespace, $0.code.map(String.init), $0.indicator].compactMap { $0 }.joined(separator: " ")
        }
        return CrashReport(appName: body.procName ?? header.appName ?? "AgentQueue",
            version: bundle?.version ?? header.appVersion.flatMap { $0.isEmpty ? nil : $0 },
            build: bundle?.build ?? header.buildVersion.flatMap { $0.isEmpty ? nil : $0 },
            osVersion: body.osVersion?.train.map { "\($0)\(body.osVersion?.build.map { " (\($0))" } ?? "")" } ?? header.osVersion,
            hardware: body.modelCode, exceptionType: body.exception?.type, signal: body.exception?.signal,
            codes: body.exception?.codes, termination: termination,
            objcReason: body.asi?.sorted { $0.key < $1.key }.flatMap(\.value)
                .first { $0.contains("reason:") || $0.contains("uncaught exception") }.map { String($0.prefix(maximumReasonLength)) },
            exceptionFrames: exceptionFrames, threads: threads, crashedThread: crashed,
            images: images.map { Image(name: $0.name ?? "?", version: $0.CFBundleShortVersionString, uuid: $0.uuid) })
    }

    /// The exception type and the first symbolized frames, without addresses or offsets, so the same bug gives the same text
    /// for everyone. Frames in the app's own image come first when there are any.
    func signature(frameCount: Int = 3) -> String {
        let symbolized = frames.filter { $0.symbol != nil }
        let own = symbolized.filter { $0.image == appName }
        let symbols = (own.isEmpty ? symbolized : own).prefix(frameCount).compactMap(\.symbol)
        return String(([exceptionType ?? signal ?? "crash"] + symbols).joined(separator: " > ").prefix(Self.maximumSignatureLength))
    }

    /// The same report with the free text, which can hold paths and names, passed through `redaction`.
    func redacted(by redaction: CrashRedaction) -> CrashReport {
        var result = self
        result.objcReason = objcReason.map(redaction.redact)
        result.threads = threads.map { Thread(name: $0.name.map(redaction.redact), queue: $0.queue.map(redaction.redact), frames: $0.frames) }
        return result
    }

    func summary(frameCount: Int = 12) -> String {
        var lines = headerLines()
        let queue = exceptionFrames.isEmpty ? crashedThread.flatMap { threads[$0].queue } : nil
        lines.append("\(frameSource)\(queue.map { " (\($0))" } ?? ""):")
        lines += frameLines(frames.prefix(frameCount))
        return lines.joined(separator: "\n")
    }

    /// Everything the app reports, under `maximumReportBytes`: the header, then the throw site and the crashed thread
    /// line by line, then the other threads and the images whole, each for as long as it fits.
    func fullReport() -> String {
        var lines = headerLines()
        var size = lines.reduce(0) { $0 + $1.utf8.count + 1 }
        func append(_ block: [String]) -> Bool {
            let cost = block.reduce(0) { $0 + $1.utf8.count + 1 }
            guard size + cost <= Self.maximumReportBytes else { return false }
            lines += block
            size += cost
            return true
        }
        if !exceptionFrames.isEmpty {
            for line in ["", "Last exception backtrace:"] + frameLines(exceptionFrames.prefix(200)) { if !append([line]) { break } }
        }
        if let crashed = crashedThread { for line in threadLines(crashed) { if !append([line]) { break } } }
        for index in threads.indices where index != crashedThread { if !append(threadLines(index)) { break } }
        if !images.isEmpty, append(["", "Binary images:"]) {
            for image in images {
                if !append([[image.name, image.version, image.uuid].compactMap { $0 }.joined(separator: "  ")]) { break }
            }
        }
        return lines.joined(separator: "\n")
    }

    private func headerLines() -> [String] {
        var lines = ["\(appName) \(version ?? "unknown") (build \(build ?? "unknown"))",
            "macOS: \(osVersion ?? "unknown"), \(hardware ?? "unknown")",
            "Exception: \([exceptionType, signal.map { "(\($0))" }, codes].compactMap { $0 }.joined(separator: " "))"]
        if let termination { lines.append("Termination: \(termination)") }
        if let objcReason { lines.append("Reason: \(objcReason)") }
        return lines
    }

    private func threadLines(_ index: Int) -> [String] {
        let thread = threads[index]
        let label = [thread.name, thread.queue].compactMap { $0 }.joined(separator: ", ")
        return ["", "Thread \(index)\(index == crashedThread ? " (crashed)" : "")\(label.isEmpty ? "" : ": " + label)"]
            + frameLines(thread.frames.prefix(200))
    }

    private func frameLines(_ frames: ArraySlice<Frame>) -> [String] {
        frames.enumerated().map { "\($0.offset)  \($0.element.image)  \($0.element.line)" }
    }

    private struct Header: Decodable {
        var appName: String?
        var appVersion: String?
        var buildVersion: String?
        var bugType: String?
        var osVersion: String?
        enum CodingKeys: String, CodingKey {
            case appName = "app_name", appVersion = "app_version", buildVersion = "build_version", bugType = "bug_type", osVersion = "os_version"
        }
    }

    private struct RawFrame: Decodable {
        var imageIndex: Int?
        var symbol: String?
        var imageOffset: Int?
    }

    private struct Body: Decodable {
        struct Exception: Decodable { var type: String?; var signal: String?; var codes: String? }
        struct Termination: Decodable { var namespace: String?; var code: Int?; var indicator: String? }
        struct Thread: Decodable { var triggered: Bool?; var name: String?; var queue: String?; var frames: [RawFrame]? }
        struct Image: Decodable { var name: String?; var CFBundleShortVersionString: String?; var uuid: String? }
        struct OSVersion: Decodable { var train: String?; var build: String? }
        struct Bundle: Decodable {
            var version: String?
            var build: String?
            enum CodingKeys: String, CodingKey { case version = "CFBundleShortVersionString", build = "CFBundleVersion" }
        }
        var procName: String?
        var modelCode: String?
        var osVersion: OSVersion?
        var bundleInfo: Bundle?
        var exception: Exception?
        var termination: Termination?
        var faultingThread: Int?
        var threads: [Thread]?
        var lastExceptionBacktrace: [RawFrame]?
        var usedImages: [Image]?
        var asi: [String: [String]]?
    }
}
