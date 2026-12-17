import AppKit

/// Offers the newest unseen crash report once. Nothing is sent: Report opens a prefilled GitHub page.
@MainActor
enum CrashReportPrompt {
    static func offerIfNeeded(scanner: CrashReportScanner = .standard()) {
        guard let found = scanner.newest() else { return }
        let report = found.redacted(by: .current())
        let summary = report.summary()
        let alert = NSAlert()
        alert.messageText = "Agent Queue quit unexpectedly. Report it?"
        alert.informativeText = "This summary was redacted on your Mac. Report… replaces the clipboard with the full redacted report, to paste into the GitHub issue form that opens. You review the form before posting. Nothing is sent automatically."
        let text = NSTextView(frame: NSRect(x: 0, y: 0, width: 460, height: 200))
        text.string = summary
        text.isEditable = false
        text.font = .monospacedSystemFont(ofSize: 11, weight: .regular)
        text.textContainerInset = NSSize(width: 4, height: 4)
        let scroll = NSScrollView(frame: text.frame)
        scroll.documentView = text
        scroll.hasVerticalScroller = true
        scroll.borderType = .bezelBorder
        alert.accessoryView = scroll
        alert.addButton(withTitle: "Report…")
        alert.addButton(withTitle: "Not Now")
        guard alert.runModal() == .alertFirstButtonReturn else { return }
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(report.fullReport(), forType: .string)
        let signature = report.signature()
        NSWorkspace.shared.open(ProblemReport.crash(report).url(title: "Crash: \(signature)", signature: signature,
            summary: summary, whatHappened: "Agent Queue quit unexpectedly.\n\nThe full redacted crash report is on my clipboard. Pasted below:\n\n"))
    }
}
