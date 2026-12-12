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

    /// Status colours for text: the system colours in dark mode, darker shades in light mode so small
    /// text keeps at least 4.5:1 on the window and on the light panel material.
    static let green = adaptive(light: NSColor(srgbRed: 0.0, green: 0.42, blue: 0.13, alpha: 1), dark: .systemGreen)
    static let orange = adaptive(light: NSColor(srgbRed: 0.62, green: 0.29, blue: 0.0, alpha: 1), dark: .systemOrange)
    static let red = adaptive(light: NSColor(srgbRed: 0.72, green: 0.07, blue: 0.07, alpha: 1), dark: .systemRed)

    private static func adaptive(light: NSColor, dark: NSColor) -> Color {
        Color(nsColor: NSColor(name: nil) { $0.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? dark : light })
    }

    /// The one spring the app animates with; none under Reduce Motion.
    static func motion(reduceMotion: Bool) -> Animation? { reduceMotion ? nil : .snappy(duration: 0.25) }

    /// The fill of a hovered or selected row.
    static func rowFill(hovering: Bool, selected: Bool) -> some ShapeStyle {
        selected ? AnyShapeStyle(Color.accentColor.opacity(0.18)) : hovering ? AnyShapeStyle(.quaternary) : AnyShapeStyle(.clear)
    }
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
