import AppKit

// Shared by the app, installer, and icon asset generator.
enum QueueBrand {
    /// The queue's own mark: a plate on two stacked layers, drawn on a 16-point grid.
    /// The top plate carries the state, so the outline stays the same in every state.
    /// The state set is defined by the token generator (`Tokens.Mark.Kind`), so a state without a drawing rule cannot compile.
    typealias Mark = Tokens.Mark.Kind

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
        let state = mark.state
        let transform = AffineTransform(scale: scale)
        func stroked(_ points: [NSPoint], closed: Bool, dashed: Bool = false) {
            let path = NSBezierPath()
            path.move(to: points[0])
            points.dropFirst().forEach(path.line(to:))
            if closed { path.close() }
            path.transform(using: transform)
            path.lineWidth = Tokens.Mark.strokeWidth * scale
            // Round caps would close the gaps of a dash, so the dashed plate uses its own cap.
            path.lineCapStyle = dashed ? Tokens.Mark.dashedLineCap : Tokens.Mark.lineCap
            path.lineJoinStyle = Tokens.Mark.lineJoin
            path.miterLimit = Tokens.Mark.miterLimit
            if dashed { path.setLineDash(Tokens.Mark.dash.map { $0 * scale }, count: Tokens.Mark.dash.count, phase: 0) }
            path.stroke()
        }
        color.set()
        Tokens.Mark.layers.forEach { stroked($0, closed: false) }
        switch state.plate {
        case .outline:
            stroked(Tokens.Mark.plateOutline, closed: true, dashed: state.dashed)
        case .solid:
            let plate = NSBezierPath()
            plate.windingRule = .evenOdd
            plate.move(to: Tokens.Mark.plateSolid[0])
            Tokens.Mark.plateSolid.dropFirst().forEach(plate.line(to:))
            plate.close()
            // Even-odd fill cuts these out of the plate.
            state.holes.forEach { plate.appendRect($0) }
            plate.transform(using: transform)
            plate.fill()
        }
    }
}

extension QueueBrand.Mark {
    /// The state the controller reports.
    init(_ name: QueueMarkName) {
        switch name {
        case .idle: self = .idle
        case .running: self = .running
        case .paused: self = .paused
        case .draining: self = .draining
        case .attention: self = .attention
        }
    }
}
