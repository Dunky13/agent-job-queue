import Foundation
import Darwin

/// Removes what identifies the person or the Mac from the free text of a report (the exception reason and thread names).
/// The rest of a report is an allowlist of typed fields, so identifiers elsewhere in the file never get this far.
struct CrashRedaction {
    var home: String
    var user: String
    var hosts: [String]

    static func current() -> CrashRedaction {
        // ProcessInfo.hostName can block on a DNS lookup.
        var buffer = [UInt8](repeating: 0, count: 256)
        let host = gethostname(&buffer, buffer.count) == 0 ? String(decoding: buffer.prefix { $0 != 0 }, as: UTF8.self) : ""
        return CrashRedaction(home: NSHomeDirectory(), user: NSUserName(),
            hosts: [host, host.split(separator: ".").first.map(String.init) ?? host])
    }

    private static let uuid = try! NSRegularExpression(
        pattern: "\\b[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}\\b")
    private static let userHome = try! NSRegularExpression(pattern: "/Users/[^/\\s\"']+")
    private static let volume = try! NSRegularExpression(pattern: "/Volumes/[^/\\s\"']+")
    private static let temporary = try! NSRegularExpression(pattern: "/(private/)?var/folders/[^/\\s\"']+/[^/\\s\"']+")

    func redact(_ text: String) -> String {
        // JSON escapes slashes in some writers; undo that so one path rule covers both.
        var result = text.replacingOccurrences(of: "\\/", with: "/")
        func replace(_ expression: NSRegularExpression, _ template: String) {
            result = expression.stringByReplacingMatches(in: result, range: NSRange(result.startIndex..., in: result),
                withTemplate: template)
        }
        if home.count > 1 { result = result.replacingOccurrences(of: home, with: "~") }
        replace(Self.userHome, "~")
        replace(Self.volume, "/Volumes/<volume>")
        replace(Self.temporary, "/private/var/folders/<x>/<x>")
        // A short name would match inside ordinary words, so hosts under four characters are left alone.
        for host in hosts where host.count >= 4 {
            if let name = try? NSRegularExpression(pattern: "\\b\(NSRegularExpression.escapedPattern(for: host))\\b", options: .caseInsensitive) {
                replace(name, "<host>")
            }
        }
        // The user name is removed only as a path component: bare, it would also hit ordinary words.
        if !user.isEmpty, let name = try? NSRegularExpression(pattern: "/\(NSRegularExpression.escapedPattern(for: user))(?=/|\\s|$|[\"'])") {
            replace(name, "/<user>")
        }
        replace(Self.uuid, "<id>")
        return result
    }
}
