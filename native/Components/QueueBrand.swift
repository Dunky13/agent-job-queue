import AppKit

// Shared by the app, installer, and icon asset generator.
enum QueueBrand {
    /// The queue's own mark: a plate on two stacked layers, drawn on a 16-point grid.
    /// The top plate carries the state, so the outline stays the same in every state.
    enum Mark: Sendable, CaseIterable {
        case idle, running, paused, draining, attention
    }

    /// A one-colour template image, tinted by the menu bar or the view like an SF Symbol.
    static func image(_ mark: Mark = .running, height: CGFloat = 16) -> NSImage {
        // AppKit may draw an image on any thread.
        let image = NSImage(size: NSSize(width: height, height: height), flipped: true) { @Sendable _ in
            draw(mark, scale: height / Tokens.Mark.grid)
            return true
        }
        image.isTemplate = true
        return image
    }

    /// Draws the mark on the current context, flipped (y down), at 16 points times `scale`.
    static func draw(_ mark: Mark, scale: CGFloat, color: NSColor = .black) {
        let transform = AffineTransform(scale: scale)
        func stroked(_ points: [NSPoint], closed: Bool, dashed: Bool = false) {
            let path = NSBezierPath()
            path.move(to: points[0])
            points.dropFirst().forEach(path.line(to:))
            if closed { path.close() }
            path.transform(using: transform)
            path.lineWidth = Tokens.Mark.strokeWidth * scale
            // Round caps would close the gaps of a dash, so the dashed plate uses butt caps.
            path.lineCapStyle = dashed ? .butt : .round
            path.lineJoinStyle = .round
            if dashed { path.setLineDash(Tokens.Mark.dash.map { $0 * scale }, count: 2, phase: 0) }
            path.stroke()
        }
        color.set()
        Tokens.Mark.layers.forEach { stroked($0, closed: false) }
        switch mark {
        case .idle, .draining:
            // Outlined while nothing runs; dashed while intake closes.
            stroked(Tokens.Mark.plateOutline, closed: true, dashed: mark == .draining)
        case .running, .paused, .attention:
            let plate = NSBezierPath()
            plate.windingRule = .evenOdd
            plate.move(to: Tokens.Mark.plateSolid[0])
            Tokens.Mark.plateSolid.dropFirst().forEach(plate.line(to:))
            plate.close()
            // Even-odd fill cuts these out of the plate.
            let holes: [NSRect] = switch mark {
            case .paused: Tokens.Mark.pausedHoles
            case .attention: Tokens.Mark.attentionHoles
            default: []
            }
            holes.forEach { plate.appendRect($0) }
            plate.transform(using: transform)
            plate.fill()
        }
    }
}
