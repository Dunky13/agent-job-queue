import Foundation

/// Finds the newest unseen crash report of this app. Nothing is read from disk until `newest()` runs.
struct CrashReportScanner {
    static let markerKey = "LastSeenCrashReportDate"
    static let futureNamesKey = "FutureDatedCrashReportNames"
    static let firstScanWindow: TimeInterval = 7 * 24 * 3600

    var directory: URL
    var defaults: UserDefaults
    var now: () -> Date = Date.init

    static func standard(defaults: UserDefaults = .standard) -> CrashReportScanner {
        CrashReportScanner(directory: FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/Logs/DiagnosticReports"), defaults: defaults)
    }

    /// The newest parseable report newer than the marker. The marker moves past every report seen, parseable or not,
    /// so the same crash is never offered twice; with no marker only the last 7 days count. A malformed newest file
    /// therefore means the next older parseable one is offered. The marker is a `Date`, since a rounded interval would
    /// fall before the file's own modification time, and never later than now, so a future-dated file cannot hide crashes;
    /// the names of files dated after the stored marker are kept instead, so such a file is offered once.
    func newest() -> CrashReport? {
        let current = now()
        let marker = defaults.object(forKey: Self.markerKey) as? Date
        let cutoff = marker ?? current.addingTimeInterval(-Self.firstScanWindow)
        let seenFuture = Set(defaults.stringArray(forKey: Self.futureNamesKey) ?? [])
        // An unreadable folder leaves the marker alone, so its crashes are still offered once it can be read.
        guard let names = try? FileManager.default.contentsOfDirectory(atPath: directory.path) else { return nil }
        let reports = names.filter { $0.hasPrefix("AgentQueue-") && $0.hasSuffix(".ips") }.compactMap { name -> (URL, Date)? in
            let url = directory.appendingPathComponent(name)
            guard let date = (try? url.resourceValues(forKeys: [.contentModificationDateKey]))?.contentModificationDate else { return nil }
            return (url, date)
        }
        let candidates = reports.filter { $0.1 > cutoff && !seenFuture.contains($0.0.lastPathComponent) }.sorted { $0.1 > $1.1 }
        let newMarker = min(candidates.first?.1 ?? marker ?? current, current)
        defaults.set(newMarker, forKey: Self.markerKey)
        defaults.set(reports.filter { $0.1 > newMarker }.map(\.0.lastPathComponent), forKey: Self.futureNamesKey)
        for (url, _) in candidates {
            if let data = try? Data(contentsOf: url), let report = CrashReport.parse(data) { return report }
        }
        return nil
    }
}
