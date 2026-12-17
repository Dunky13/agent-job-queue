import Foundation
import Darwin

/// What a problem report says about the app and the Mac, and the GitHub new-issue link that carries it.
struct ProblemReport {
    var version: String
    var build: String
    var macOS: String
    var hardware: String

    static let issuesURL = "https://github.com/Dunky13/agent-job-queue/issues/new"
    /// GitHub rejects very long query strings with 414; staying well under keeps older proxies happy too.
    static let maximumURLLength = 8000
    static let maximumTitleLength = 150

    static func current(bundle: Bundle = .main, process: ProcessInfo = .processInfo) -> ProblemReport {
        ProblemReport(version: bundle.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "unknown",
            build: bundle.object(forInfoDictionaryKey: "CFBundleVersion") as? String ?? "unknown",
            macOS: process.operatingSystemVersionString, hardware: hardwareModel())
    }

    static func hardwareModel() -> String {
        var size = 0
        guard sysctlbyname("hw.model", nil, &size, nil, 0) == 0, size > 1 else { return "unknown" }
        var buffer = [UInt8](repeating: 0, count: size)
        guard sysctlbyname("hw.model", &buffer, &size, nil, 0) == 0 else { return "unknown" }
        return String(decoding: buffer.prefix { $0 != 0 }, as: UTF8.self)
    }

    /// The crashed build and macOS come from the report, since the Mac may have been updated since; the hardware stays current
    /// when the report lacks it.
    static func crash(_ report: CrashReport, current: ProblemReport = .current()) -> ProblemReport {
        ProblemReport(version: report.version ?? current.version, build: report.build ?? current.build,
            macOS: report.osVersion ?? current.macOS, hardware: report.hardware ?? current.hardware)
    }

    /// Title and signature are capped (150 and 500 characters), so with their worst-case encoding the link fits the limit
    /// before the summary is added. The summary is cut to fit what remains.
    func url(title: String = "", signature: String = "", summary: String = "", whatHappened: String = "") -> URL {
        let title = String(title.prefix(Self.maximumTitleLength))
        let signature = String(signature.prefix(CrashReport.maximumSignatureLength))
        func link(_ summary: String) -> URL {
            var fields = [("template", "problem.yml"), ("title", title.isEmpty ? "Problem: " : title),
                ("what_happened", whatHappened), ("app_version", "\(version) (build \(build))"), ("macos", macOS),
                ("hardware", hardware), ("signature", signature), ("summary", summary)]
            fields.removeAll { $0.1.isEmpty }
            var components = URLComponents(string: Self.issuesURL)!
            components.percentEncodedQuery = fields.map { "\(Self.encode($0.0))=\(Self.encode($0.1))" }.joined(separator: "&")
            return components.url!
        }
        var kept = Array(summary)
        var result = link(summary)
        while result.absoluteString.utf8.count > Self.maximumURLLength, !kept.isEmpty {
            // Each dropped character costs up to 9 encoded bytes, so shrink in proportion to the overshoot.
            let over = result.absoluteString.utf8.count - Self.maximumURLLength
            kept.removeLast(min(kept.count, max(1, over / 9)))
            result = link(kept.isEmpty ? "" : String(kept) + "\n[truncated]")
        }
        return result
    }

    private static let unreserved = CharacterSet(charactersIn: "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~")
    private static func encode(_ text: String) -> String { text.addingPercentEncoding(withAllowedCharacters: unreserved) ?? "" }
}
