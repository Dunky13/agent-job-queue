import AppKit
import SwiftUI

/// The layout tokens every surface shares. The dashboard defines the same values as CSS custom properties.
enum Theme {
    static let space1: CGFloat = 4
    static let space2: CGFloat = 8
    static let space3: CGFloat = 12
    static let space4: CGFloat = 16
    static let space5: CGFloat = 24
    static let radiusS: CGFloat = 6
    static let radiusM: CGFloat = 10
    /// The menu bar panel's width.
    static let panelWidth: CGFloat = 360
    /// The widest a System or Settings page's content grows, so lines stay readable in a wide window.
    static let contentWidth: CGFloat = 720

    /// Status colours for text: the system colours in dark mode, darker shades in light mode so small
    /// text keeps at least 4.5:1 on the window and on the light panel material.
    // Dark values keep 4.5:1 on the dark window, the opaque panel and their hover and selection fills.
    static let green = adaptive(light: NSColor(srgbRed: 0.0, green: 0.42, blue: 0.13, alpha: 1),
                                dark: NSColor(srgbRed: 0.40, green: 0.88, blue: 0.48, alpha: 1))
    // Light orange measured 4.0:1 on the selection fill at 0.62/0.29; this shade keeps 4.5:1 on it, cards and the inspector.
    static let orange = adaptive(light: NSColor(srgbRed: 0.56, green: 0.26, blue: 0.0, alpha: 1),
                                 dark: NSColor(srgbRed: 1.0, green: 0.70, blue: 0.30, alpha: 1))
    static let red = adaptive(light: NSColor(srgbRed: 0.72, green: 0.07, blue: 0.07, alpha: 1),
                              dark: NSColor(srgbRed: 1.0, green: 0.58, blue: 0.55, alpha: 1))

    /// Secondary text: darker than the system's in light mode and lighter in dark mode, for 4.5:1 on hover and chip fills.
    static let secondary = Color(nsColor: secondaryLabel)
    /// The same secondary text colour for AppKit labels.
    static let secondaryLabel = adaptiveColor(light: NSColor(white: 0.32, alpha: 1), dark: NSColor(white: 0.74, alpha: 1))
    /// Link text: the system link blue measured 3.8:1 on light cards, so light mode uses a darker blue.
    static let link = Color(nsColor: adaptiveColor(light: NSColor(srgbRed: 0.0, green: 0.30, blue: 0.72, alpha: 1), dark: .linkColor))
    /// A prominent destructive button's fill: white text on it keeps 4.5:1 in both appearances.
    static let destructiveFill = Color(nsColor: NSColor(srgbRed: 0.72, green: 0.07, blue: 0.07, alpha: 1))

    private static func adaptive(light: NSColor, dark: NSColor) -> Color { Color(nsColor: adaptiveColor(light: light, dark: dark)) }
    private static func adaptiveColor(light: NSColor, dark: NSColor) -> NSColor {
        NSColor(name: nil) { $0.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? dark : light }
    }

    /// The one spring the app animates with; none under Reduce Motion.
    static func motion(reduceMotion: Bool) -> Animation? { reduceMotion ? nil : .snappy(duration: 0.25) }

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
