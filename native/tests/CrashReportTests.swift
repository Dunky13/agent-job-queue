@testable import AgentQueueCore
import Foundation

private let fixture = URL(fileURLWithPath: #filePath).deletingLastPathComponent().appendingPathComponent("fixtures/crash-report.ips")
// Fake identity planted in the fixture, in fields the report must drop and in free text it must redact.
private let planted = ["jdoe", "jdoe-mbp", "FAKESERIAL01", "00000000-0000-4000-8000-0000000000aa", "0123456789abcdef0123456789abcdef01234567",
    "/Volumes/jdoe-home", "com.example", "crashReporterKey", "logWritingSignature", "incident", "trialInfo", "responsibleProc", "parentProc",
    "procPath", "cdef0123", "userID"]

private func report(_ name: String, at date: Date, in directory: URL, body: String? = nil) throws {
    let url = directory.appendingPathComponent(name)
    try (body.map { Data($0.utf8) } ?? Data(contentsOf: fixture)).write(to: url)
    try FileManager.default.setAttributes([.modificationDate: date], ofItemAtPath: url.path)
}

@main
struct CrashReportTests {
    static func main() throws {
        let raw = try Data(contentsOf: fixture)
        let text = String(decoding: raw, as: UTF8.self)
        guard let parsed = CrashReport.parse(raw) else { throw TestFailure(message: "fixture parses") }
        try check(text.contains("\"procPath\" : ") && text.contains("\\/Volumes\\/jdoe-home"), "Fixture is in Apple's pretty-printed, slash-escaped format")
        for value in ["jdoe-launcher", "com.example.jdoe.launcher", "FAKESERIAL01", "jdoe-mbp.local", "Volumes\\/jdoe-home\\/Applications", "worker for jdoe-mbp"] {
            try check(text.contains(value), "Fixture plants \(value)")
        }
        try check(parsed.version == "1.2.3" && parsed.build == "456" && parsed.osVersion == "macOS 27.2.1 (26B131)" && parsed.hardware == "Mac14,10",
            "Parses version, build, macOS and hardware")
        try check(parsed.exceptionType == "EXC_BREAKPOINT" && parsed.signal == "SIGTRAP" && parsed.termination == "SIGNAL 5 Trace/BPT trap: 5",
            "Parses exception, signal and termination")
        try check(parsed.objcReason?.contains("Layout failed") == true, "Parses the Objective-C exception reason")
        try check(parsed.frameSource == "Crashed thread 0" && parsed.frames.first?.symbol == "+[NSApplication _crashOnException:]" &&
            parsed.frames.first?.image == "AppKit", "Takes the faulting thread and resolves image names")
        let signature = parsed.signature()
        try check(signature.hasPrefix("EXC_BREAKPOINT > ") && !signature.contains("0x") && signature.count <= CrashReport.maximumSignatureLength,
            "Signature is the exception type and symbols, without addresses")
        let own = CrashReport(appName: "App", exceptionType: "T", exceptionFrames: [], threads: [.init(frames: [
            .init(image: "AppKit", symbol: "a"), .init(image: "App", symbol: "mine"), .init(image: "libc", symbol: "b")])],
            crashedThread: 0, images: [])
        try check(own.signature() == "T > mine" && own.signature(frameCount: 3) == "T > mine", "Signature prefers the app's own frames")
        let foreign = CrashReport(appName: "App", exceptionType: "T", exceptionFrames: [], threads: [.init(frames: [
            .init(image: "AppKit", symbol: "a"), .init(image: "libc", symbol: "b")])], crashedThread: 0, images: [])
        try check(foreign.signature() == "T > a > b", "Signature falls back to the top frames")

        let withBacktrace = text.replacingOccurrences(of: "  \"faultingThread\" :",
            with: "  \"lastExceptionBacktrace\" : [{\"imageIndex\":3,\"symbol\":\"objc_exception_throw\",\"imageOffset\":1}],\n  \"faultingThread\" :")
        try check(CrashReport.parse(Data(withBacktrace.utf8))?.frames.map(\.symbol) == ["objc_exception_throw"] &&
            CrashReport.parse(Data(withBacktrace.utf8))?.frameSource == "Last exception backtrace",
            "Prefers lastExceptionBacktrace over the faulting thread")

        let redaction = CrashRedaction(home: "/Volumes/jdoe-home", user: "jdoe", hosts: ["jdoe-mbp.local", "jdoe-mbp"])
        let clean = parsed.redacted(by: redaction)
        try check(clean.signature() == signature, "Redaction never changes the signature")
        let clipboard = clean.fullReport()
        let link = ProblemReport.crash(clean).url(title: "Crash: " + signature, signature: signature, summary: clean.summary()).absoluteString
        let decodedLink = link.removingPercentEncoding ?? link
        for value in planted {
            try check(!clipboard.contains(value) && !decodedLink.contains(value), "Neither the clipboard text nor the link holds \(value)")
        }
        try check(clipboard.contains("Layout failed for ~/Library/Application Support/Agent Queue on <host>") &&
            clipboard.contains("/private/var/folders/<x>/<x>/T/x") && clipboard.contains("<id>") && clipboard.contains("worker for <host> in ~/q"),
            "Free text keeps readable placeholders")
        try check(clipboard.contains("Binary images:") && clipboard.contains("00000000-0000-4000-8000-") && !clipboard.contains("Frameworks"),
            "Images keep name, version and uuid and never a path")
        try check(clipboard.utf8.count < CrashReport.maximumReportBytes && clipboard.contains("Thread 0 (crashed)") && clipboard.contains("\nThread 1"),
            "The full report lists the crashed thread and other threads")
        try check(CrashReport.parse(Data(clipboard.utf8)) == nil, "The clipboard text is a summary, not the original file")

        let big = CrashReport(appName: "App", exceptionType: "T", exceptionFrames: [],
            threads: (0..<400).map { _ in CrashReport.Thread(frames: (0..<100).map { _ in .init(image: "Image", symbol: "symbol_name_long_enough") }) },
            crashedThread: 5, images: [])
        let capped = big.fullReport()
        try check(capped.utf8.count <= CrashReport.maximumReportBytes && capped.contains("Thread 5 (crashed)"),
            "A huge report is capped and keeps the crashed thread")
        let longFrames = (0..<200).map { _ in CrashReport.Frame(image: "SwiftUI", symbol: String(repeating: "Layout<", count: 100)) }
        let deep = CrashReport(appName: "App", exceptionType: "T", objcReason: String(repeating: "r", count: 30_000),
            exceptionFrames: longFrames, threads: [CrashReport.Thread(frames: longFrames)], crashedThread: 0, images: [])
        try check(deep.fullReport().utf8.count <= CrashReport.maximumReportBytes,
            "Long symbols on the throw site and the crashed thread stay under the cap")

        let tricky = CrashRedaction(home: "/Volumes/jdoe-home", user: "jdoe", hosts: ["ab", "jdoe-mbp.local"])
        try check(tricky.redact("/Volumes/other/x") == "/Volumes/<volume>/x", "Other volumes are replaced")
        let userPath = "\(["", "Users", "other", "x"].joined(separator: "/")) \(["", "Users"].joined(separator: "\\/"))\\/other\\/y"
        try check(tricky.redact(userPath) == "~/x ~/y", "Any home directory is replaced, escaped or not")
        try check(tricky.redact("jdoe is a name; /jdoe/x; ab") == "jdoe is a name; /<user>/x; ab", "The user name goes only as a path component and short hosts stay")
        try check(tricky.redact("NSPerformVisuallyAtomicChange ABCDE12345 NSApplication") == "NSPerformVisuallyAtomicChange ABCDE12345 NSApplication",
            "Ordinary symbols and all-caps tokens are kept")

        try check(CrashReport.parse(Data("not json\n{}".utf8)) == nil, "Skips a malformed header")
        try check(CrashReport.parse(Data("{\"app_name\":\"AgentQueue\",\"bug_type\":\"309\"}".utf8)) == nil, "Skips a header-only file")
        try check(CrashReport.parse(Data("{\"app_name\":\"AgentQueue\",\"bug_type\":\"309\"}\n{broken".utf8)) == nil, "Skips a malformed body")
        try check(CrashReport.parse(Data("{\"app_name\":\"AgentQueue\",\"bug_type\":\"309\"}\n{}".utf8)) == nil, "Skips a body with no exception or stack")
        try check(CrashReport.parse(Data(text.replacingOccurrences(of: "\"bug_type\":\"309\"", with: "\"bug_type\":\"298\"").utf8)) == nil,
            "Skips a report of another kind")
        try check(CrashReport.parse(Data()) == nil, "Skips an empty file")

        let problem = ProblemReport(version: "1.2.3", build: "456", macOS: "Version 27.2.1", hardware: "Mac14,10")
        let plain = problem.url()
        try check(plain.absoluteString.hasPrefix("https://github.com/Dunky13/agent-job-queue/issues/new?template=problem.yml&title=Problem%3A%20")
            && plain.absoluteString.contains("app_version=1.2.3%20%28build%20456%29") && plain.absoluteString.contains("hardware=Mac14%2C10"),
            "Problem URL names the template and prefills version, macOS and hardware")
        let current = ProblemReport(version: "9", build: "9", macOS: "new macOS", hardware: "new Mac")
        let crash = ProblemReport.crash(parsed, current: current)
        try check(crash.version == "1.2.3" && crash.build == "456" && crash.macOS == "macOS 27.2.1 (26B131)" && crash.hardware == "Mac14,10",
            "A crash issue reports the crashed build and macOS from the report")
        var bare = parsed
        bare.hardware = nil
        try check(ProblemReport.crash(bare, current: current).hardware == "new Mac", "Hardware falls back to this Mac")
        let long = problem.url(title: "Crash: " + signature, signature: signature,
            summary: String(repeating: "frame & more + text\n", count: 2000))
        let query = URLComponents(url: long, resolvingAgainstBaseURL: false)?.queryItems ?? []
        try check(long.absoluteString.utf8.count <= ProblemReport.maximumURLLength, "Long summaries keep the URL under the limit")
        try check(query.first { $0.name == "signature" }?.value == signature &&
            query.first { $0.name == "summary" }?.value?.hasSuffix("[truncated]") == true, "Truncation cuts the summary, not the signature")
        let huge = problem.url(title: String(repeating: "é€", count: 5000), signature: String(repeating: "€", count: 5000),
            summary: String(repeating: "x", count: 5000), whatHappened: "text")
        try check(huge.absoluteString.utf8.count <= ProblemReport.maximumURLLength, "A long title and signature still fit the limit")
        let hugeQuery = URLComponents(url: huge, resolvingAgainstBaseURL: false)?.queryItems ?? []
        try check(hugeQuery.first { $0.name == "signature" }?.value?.count == CrashReport.maximumSignatureLength &&
            hugeQuery.first { $0.name == "title" }?.value?.count == ProblemReport.maximumTitleLength, "Title and signature are capped")

        let directory = FileManager.default.temporaryDirectory.appendingPathComponent("crash-report-tests-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        let suite = "crash-report-tests-\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { try? FileManager.default.removeItem(at: directory); defaults.removePersistentDomain(forName: suite) }
        let now = Date(timeIntervalSince1970: 1_800_000_000)
        func scanner() -> CrashReportScanner { CrashReportScanner(directory: directory, defaults: defaults, now: { now }) }
        func marker() -> Date? { defaults.object(forKey: CrashReportScanner.markerKey) as? Date }
        func clear() throws {
            defaults.removeObject(forKey: CrashReportScanner.markerKey)
            defaults.removeObject(forKey: CrashReportScanner.futureNamesKey)
            for name in try FileManager.default.contentsOfDirectory(atPath: directory.path) {
                try FileManager.default.removeItem(at: directory.appendingPathComponent(name))
            }
        }
        let day: TimeInterval = 86_400

        try check(scanner().newest() == nil && marker() == now, "An empty folder offers nothing and the marker starts now")
        try clear()
        try report("AgentQueue-old.ips", at: now.addingTimeInterval(-8 * day), in: directory)
        try report("Other-2026.ips", at: now.addingTimeInterval(-day), in: directory)
        try check(scanner().newest() == nil, "With no marker, reports older than 7 days and other apps are ignored")
        try clear()
        try report("AgentQueue-a.ips", at: now.addingTimeInterval(-3 * day), in: directory)
        try report("AgentQueue-b.ips", at: now.addingTimeInterval(-2 * day), in: directory)
        try report("AgentQueue-broken.ips", at: now.addingTimeInterval(-day), in: directory, body: "garbage")
        try check(scanner().newest()?.signature() == signature, "With no marker the newest parseable report within 7 days is offered")
        try check(marker() == now.addingTimeInterval(-day), "The marker advances past the newest file, even a malformed one")
        try check(scanner().newest() == nil, "The same crash is never offered twice")
        try report("AgentQueue-c.ips", at: now.addingTimeInterval(-60), in: directory)
        try report("AgentQueue-d.ips", at: now.addingTimeInterval(-30), in: directory)
        try check(scanner().newest() != nil && marker() == now.addingTimeInterval(-30), "Newer reports than the marker offer one and move the marker to the newest")
        try check(scanner().newest() == nil, "The older sibling is not offered afterwards")

        for fraction in [0.0001, 0.123456, 0.5, 0.987654] {
            try clear()
            let moment = now.addingTimeInterval(-30 + fraction)
            try report("AgentQueue-fraction.ips", at: moment, in: directory)
            try check(scanner().newest() != nil && scanner().newest() == nil, "A fractional modification time (+\(fraction)) is offered once")
        }

        try clear()
        try report("AgentQueue-future.ips", at: now.addingTimeInterval(2 * day), in: directory)
        try check(scanner().newest() != nil && marker() == now, "A future-dated report is offered and the marker stays at now")
        try report("AgentQueue-later.ips", at: now.addingTimeInterval(60), in: directory)
        try check(scanner().newest() != nil, "A later crash is not hidden by a future-dated one")
        try check(scanner().newest() == nil, "A future-dated report is not offered again on the next launch")
        let later = CrashReportScanner(directory: directory, defaults: defaults, now: { now.addingTimeInterval(3 * day) })
        try check(later.newest() == nil, "A future-dated report is not offered again once the clock passes it")
        print("\(passedChecks.load(ordering: .relaxed)) checks passed")
    }
}
