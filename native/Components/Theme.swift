import AppKit
import SwiftUI

/// The shared tokens every surface uses, read from `Tokens` (generated from design/tokens.json).
enum Theme {
    static let space1 = Tokens.space1
    static let space2 = Tokens.space2
    static let space3 = Tokens.space3
    static let space4 = Tokens.space4
    static let space5 = Tokens.space5
    static let radiusS = Tokens.radiusS
    static let radiusM = Tokens.radiusM
    /// The menu bar panel's width.
    static let panelWidth = Tokens.panelWidth
    /// The widest a System or Settings page's content grows, so lines stay readable in a wide window.
    static let contentWidth = Tokens.contentWidth

    /// Status colours for text: each keeps at least 4.5:1 on every reference surface (the contrast gate in tokens.json).
    static let green = adaptive(light: Tokens.positiveLight, dark: Tokens.positiveDark)
    static let orange = adaptive(light: Tokens.cautionLight, dark: Tokens.cautionDark)
    static let red = adaptive(light: Tokens.criticalLight, dark: Tokens.criticalDark)

    /// Secondary text: darker than the system's in light mode and lighter in dark mode, for 4.5:1 on hover and chip fills.
    static let secondary = Color(nsColor: secondaryLabel)
    /// The same secondary text colour for AppKit labels.
    static let secondaryLabel = adaptiveColor(light: Tokens.secondaryTextLight, dark: Tokens.secondaryTextDark)
    /// Link text: the system link blue measured 3.8:1 on light cards, so both appearances use the token blue.
    static let link = adaptive(light: Tokens.linkLight, dark: Tokens.linkDark)
    /// A prominent destructive button's fill. The system draws white label text on a prominent button, which
    /// keeps 4.5:1 on this fill (the gate in internal/tooling/tokens.go checks `destructiveTextOn` against it).
    static let destructiveFill = adaptive(light: Tokens.destructiveFillLight, dark: Tokens.destructiveFillDark)

    private static func adaptive(light: NSColor, dark: NSColor) -> Color { Color(nsColor: adaptiveColor(light: light, dark: dark)) }
    private static func adaptiveColor(light: NSColor, dark: NSColor) -> NSColor {
        NSColor(name: nil) { $0.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? dark : light }
    }

    /// The one spring the app animates with; none under Reduce Motion.
    static func motion(reduceMotion: Bool) -> Animation? { reduceMotion ? nil : .snappy(duration: Tokens.motionDuration) }

    /// The fill of a hovered or selected row.
    static func rowFill(hovering: Bool, selected: Bool) -> some ShapeStyle {
        selected ? AnyShapeStyle(Color.accentColor.opacity(0.18)) : hovering ? AnyShapeStyle(.quaternary) : AnyShapeStyle(.clear)
    }
}

/// The status words every surface shares, so the panel, the pill, rows and the inspector never disagree.
enum StatusWord {
    static let running = "Running"
    static let paused = "Paused"
    static let draining = "Draining"
    static let idle = "Idle"
    static let waiting = "Waiting"
    static let unavailable = "Unavailable"
    static let drainAttention = "Drain needs attention"
    /// A lease that holds its slot; distinct from any wait reason.
    static let leased = "Leased"
}

extension View {
    /// Animates a value change with the shared spring, or not at all under Reduce Motion.
    func queueMotion<Value: Equatable>(_ value: Value) -> some View { modifier(QueueMotion(value: value)) }
}

private struct QueueMotion<Value: Equatable>: ViewModifier {
    let value: Value
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    func body(content: Content) -> some View { content.animation(Theme.motion(reduceMotion: reduceMotion), value: value) }
}
