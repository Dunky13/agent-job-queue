// Generated from design/tokens.json by `go run ./cmd/queue-tool tokens`. Do not edit.
import AppKit

enum Tokens {
    static func color(_ hex: UInt32) -> NSColor {
        NSColor(srgbRed: CGFloat(hex >> 16 & 0xFF) / 255, green: CGFloat(hex >> 8 & 0xFF) / 255, blue: CGFloat(hex & 0xFF) / 255, alpha: 1)
    }

    static let space1: CGFloat = 4
    static let space2: CGFloat = 8
    static let space3: CGFloat = 12
    static let space4: CGFloat = 16
    static let space5: CGFloat = 24
    static let radiusS: CGFloat = 6
    static let radiusM: CGFloat = 10
    static let panelWidth: CGFloat = 360
    static let contentWidth: CGFloat = 720
    static let motionDuration: Double = 0.25
    static let positiveLight = color(0x006B21)
    static let positiveDark = color(0x66E07A)
    static let cautionLight = color(0x8F4300)
    static let cautionDark = color(0xFFB34D)
    static let criticalLight = color(0xB81212)
    static let criticalDark = color(0xFFA29B)
    static let secondaryTextLight = color(0x525258)
    static let secondaryTextDark = color(0xBDBDC4)
    static let linkLight = color(0x0058B0)
    static let linkDark = color(0x8CC2FF)
    static let primaryFillLight = color(0x0058B0)
    static let primaryFillDark = color(0x1466C0)
    static let primaryTextOn = color(0xFFFFFF)
    static let destructiveFillLight = color(0xB81212)
    static let destructiveFillDark = color(0xB81212)
    static let destructiveTextOn = color(0xFFFFFF)

    /// The queue mark on a 16-unit grid, y down. Open and closed paths are point lists.
    enum Mark {
        enum Plate: Sendable { case outline, solid }
        struct State: Sendable {
            let plate: Plate
            let dashed: Bool
            let holes: [NSRect]
        }

        static let grid: CGFloat = 16
        static let strokeWidth: CGFloat = 1.5
        static let dash: [CGFloat] = [1.5, 1.5]
        static let lineCap = NSBezierPath.LineCapStyle.round
        static let dashedLineCap = NSBezierPath.LineCapStyle.butt
        static let lineJoin = NSBezierPath.LineJoinStyle.round
        static let miterLimit: CGFloat = 10
        static let layers: [[NSPoint]] = [[NSPoint(x: 2, y: 8), NSPoint(x: 8, y: 11), NSPoint(x: 14, y: 8)], [NSPoint(x: 2, y: 11), NSPoint(x: 8, y: 14), NSPoint(x: 14, y: 11)]]
        static let plateOutline: [NSPoint] = [NSPoint(x: 8, y: 2), NSPoint(x: 14, y: 5), NSPoint(x: 8, y: 8), NSPoint(x: 2, y: 5)]
        static let plateSolid: [NSPoint] = [NSPoint(x: 8, y: 1.6), NSPoint(x: 14.6, y: 5), NSPoint(x: 8, y: 8.4), NSPoint(x: 1.4, y: 5)]
        static let pausedHoles: [NSRect] = [NSRect(x: 6.2, y: 3.5, width: 1.2, height: 3), NSRect(x: 8.6, y: 3.5, width: 1.2, height: 3)]
        static let attentionHoles: [NSRect] = [NSRect(x: 7.4, y: 3.2, width: 1.2, height: 2.2), NSRect(x: 7.4, y: 6, width: 1.2, height: 1)]

        /// A mark state; the generator defines the state set, so every switch over it must handle each case.
        enum Kind: String, Sendable, CaseIterable {
            case idle
            case running
            case paused
            case draining
            case attention

            var state: State {
                switch self {
                case .idle: State(plate: .outline, dashed: false, holes: [])
                case .running: State(plate: .solid, dashed: false, holes: [])
                case .paused: State(plate: .solid, dashed: false, holes: Mark.pausedHoles)
                case .draining: State(plate: .outline, dashed: true, holes: [])
                case .attention: State(plate: .solid, dashed: false, holes: Mark.attentionHoles)
                }
            }
        }
    }
}
