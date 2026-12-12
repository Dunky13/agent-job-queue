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
