import SwiftUI

/// A job's state as a symbol in its semantic colour.
struct StatusGlyph: View {
    let job: QueueJob

    var body: some View {
        Image(systemName: job.symbol)
            .font(.callout)
            .foregroundStyle(job.color)
            .frame(width: 18, height: 18)
            .accessibilityHidden(true)
    }
}

/// A short label: a learned workload group, a project, a branch or a lane.
struct TagChip: View {
    let text: String
    var prominent = false
    /// Marks a chip, such as a significant parameter, with a small leading symbol.
    var symbol: String?

    var body: some View {
        HStack(spacing: 3) {
            if let symbol { Image(systemName: symbol).imageScale(.small).accessibilityHidden(true) }
            Text(text)
        }
            .font(.caption)
            .lineLimit(1)
            .truncationMode(.middle)
            .padding(.horizontal, 7)
            .padding(.vertical, 2)
            // The learned group reads in primary text on an accent tint, legible on window and panel materials.
            .foregroundStyle(prominent ? AnyShapeStyle(.primary) : AnyShapeStyle(Theme.secondary))
            .background(Capsule().fill(prominent ? AnyShapeStyle(Color.accentColor.opacity(0.3)) : AnyShapeStyle(.quaternary)))
    }
}

/// A row of tag chips; the first is the learned workload group when the job has one.
struct TagRow: View {
    let job: QueueJob

    var body: some View {
        let tags = job.tags
        if !tags.isEmpty {
            FlowLayout(spacing: Theme.space1) {
                ForEach(Array(tags.enumerated()), id: \.offset) { index, tag in
                    TagChip(text: tag, prominent: index == 0 && job.resources?.learning != nil)
                }
            }
            .accessibilityElement(children: .combine)
        }
    }
}

/// Lays chips out in rows, wrapping to the next row when one is full, so no chip is cut off.
struct FlowLayout: Layout {
    var spacing: CGFloat

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let frames = place(subviews, width: proposal.width ?? .infinity)
        return CGSize(width: frames.map(\.maxX).max() ?? 0, height: frames.map(\.maxY).max() ?? 0)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        for (subview, frame) in zip(subviews, place(subviews, width: bounds.width)) {
            subview.place(at: CGPoint(x: bounds.minX + frame.minX, y: bounds.minY + frame.minY), proposal: ProposedViewSize(frame.size))
        }
    }

    private func place(_ subviews: Subviews, width: CGFloat) -> [CGRect] {
        Self.frames(subviews.map { $0.sizeThatFits(.unspecified) }, width: width, spacing: spacing)
    }

    static func frames(_ sizes: [CGSize], width: CGFloat, spacing: CGFloat) -> [CGRect] {
        var frames: [CGRect] = []
        var x: CGFloat = 0, y: CGFloat = 0, row: CGFloat = 0
        for var size in sizes {
            // A chip wider than the row is clamped to it and truncates.
            size.width = min(size.width, width)
            if x > 0 && x + size.width > width { x = 0; y += row + spacing; row = 0 }
            frames.append(CGRect(origin: CGPoint(x: x, y: y), size: size))
            x += size.width + spacing
            row = max(row, size.height)
        }
        return frames
    }
}

/// A thin capacity bar. Drawn rather than a ProgressView, which ignores the tint in inactive panels.
struct Meter: View {
    let fraction: Double
    let tint: Color
    var width: CGFloat = 64

    var body: some View {
        Capsule().fill(.quaternary).frame(width: width, height: 5)
            .overlay(alignment: .leading) { Capsule().fill(tint).frame(width: width * min(max(fraction, 0), 1)) }
            .queueMotion(fraction)
    }
}

/// The memory pressure as a word in its status colour.
func pressureWords(_ pressure: String) -> (String, Color) {
    switch pressure {
    case "normal": ("Pressure normal", Theme.green)
    case "warning": ("Pressure high", Theme.orange)
    case "critical": ("Pressure critical", Theme.red)
    default: ("Pressure \(pressure)", Theme.secondary)
    }
}

/// The app using the most, as the meters' caption names it.
func topAppText(_ hog: ResourceHog) -> String { "Using the most: \(hog.name) \(resourceBytes(hog.memoryBytes))" }

/// Memory and CPU use of the Mac, with the pressure as the memory colour and, while it is not normal, a word,
/// and the app using the most while the Mac is short.
struct HostMeters: View {
    let scheduler: QueueScheduler

    var body: some View {
        if let host = scheduler.host {
            VStack(alignment: .leading, spacing: Theme.space1) {
                // One row where it fits, as in the window; stacked in the panel, so nothing is cut off.
                ViewThatFits(in: .horizontal) {
                    HStack(spacing: Theme.space2) { memory(host); Spacer(minLength: Theme.space2); cpu(host) }
                    Grid(alignment: .leading, horizontalSpacing: Theme.space2, verticalSpacing: Theme.space1) {
                        GridRow { memory(host) }
                        GridRow { cpu(host) }
                    }
                }
                if let hog = scheduler.hogs?.first { Text(topAppText(hog)) }
            }
            .font(.caption.monospacedDigit()).foregroundStyle(Theme.secondary).lineLimit(1)
            .accessibilityElement(children: .ignore)
            .accessibilityLabel([host.summary, scheduler.hogs?.first.map(topAppText), scheduler.reason]
                .compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: ". "))
        }
    }

    @ViewBuilder private func memory(_ host: HostResources) -> some View {
        let (word, color) = pressureWords(host.memoryPressure)
        Text("Memory")
        Meter(fraction: 1 - Double(host.availableMemoryBytes) / Double(max(host.totalMemoryBytes, 1)),
              tint: color)
        HStack(spacing: 0) {
            Text("\(resourceBytes(host.availableMemoryBytes)) free")
            if host.memoryPressure != "normal" { Text(" · \(word.lowercased())").foregroundStyle(color) }
        }
    }

    @ViewBuilder private func cpu(_ host: HostResources) -> some View {
        Text("CPU")
        Meter(fraction: host.cpuBusyCores / Double(max(host.cpuCores, 1)), tint: .accentColor)
        Text(cpuLoad(host.cpuBusyCores, of: host.cpuCores))
    }
}

/// The queue's state in one capsule: paused, draining or unavailable as a word, the counts, and the pressure
/// notes as one button that opens System, where they are explained.
struct StatusPill: View {
    let snapshot: QueueSnapshot?
    let error: String?
    /// Opens System; nil shows the notes as text.
    var openSystem: (() -> Void)?

    var body: some View {
        let mark = QueueStatusPresentation(snapshot: snapshot, error: error).mark
        // Running needs no word: the green dot and "3 running" say it.
        let (word, color): (String?, Color) = switch mark {
        case .attention: (error == nil ? StatusWord.drainAttention : StatusWord.unavailable, Theme.red)
        case .paused: (StatusWord.paused, Theme.orange)
        case .draining: (StatusWord.draining, Theme.orange)
        case .running: (nil, Theme.green)
        case .idle: (StatusWord.idle, Theme.secondary)
        }
        let notes = error == nil ? snapshot?.scheduler?.notes ?? [] : []
        // The notes sit beside the capsule where they fit, as in the window, and under it in the panel.
        ViewThatFits(in: .horizontal) {
            HStack(spacing: Theme.space2) { capsule(word: word, color: color); pressure(notes) }
            VStack(alignment: .leading, spacing: Theme.space1) { capsule(word: word, color: color); pressure(notes) }
        }
        .font(.caption.monospacedDigit())
        .accessibilityElement(children: .contain)
    }

    private func capsule(word: String?, color: Color) -> some View {
        HStack(spacing: 6) {
            Circle().fill(color).frame(width: 7, height: 7)
            if let word { Text(word).fontWeight(.medium) }
            if let snapshot, error == nil {
                Text("\(activeText(snapshot.jobs)) · \(snapshot.jobs.filter(\.isWaiting).count) waiting")
                    .foregroundStyle(Theme.secondary).contentTransition(.numericText())
            }
        }
        .lineLimit(1)
        .padding(.horizontal, Theme.space2).padding(.vertical, 3)
        .background(Capsule().fill(.quaternary.opacity(0.6)))
        .queueMotion(snapshot?.queue)
        .accessibilityElement(children: .combine)
    }

    @ViewBuilder private func pressure(_ notes: [SchedulerNote]) -> some View {
        if !notes.isEmpty {
            let text = notes.map(\.text).joined(separator: " · ")
            let detail = notes.map(\.detail).joined(separator: " ")
            if let openSystem {
                Button(action: openSystem) {
                    HStack(spacing: 2) { Text(text); Image(systemName: "chevron.right").imageScale(.small) }
                        .fontWeight(.medium).foregroundStyle(Theme.orange).contentShape(Rectangle())
                }
                .buttonStyle(.plain).help("\(detail) Opens System.")
                .accessibilityLabel(text).accessibilityHint("Opens System")
            } else {
                Text(text).fontWeight(.medium).foregroundStyle(Theme.orange).help(detail)
            }
        }
    }
}

/// A list section's title with an optional one-line subtitle and a count.
struct SectionHeader: View {
    let title: String
    var subtitle = ""
    var count: Int?

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: Theme.space2) {
            Text(title).font(.headline).foregroundStyle(.primary)
            if !subtitle.isEmpty { Text(subtitle).font(.caption).foregroundStyle(Theme.secondary) }
            Spacer()
            if let count { Text(String(count)).font(.caption.monospacedDigit()).foregroundStyle(Theme.secondary).contentTransition(.numericText()) }
        }
        .accessibilityElement(children: .combine).accessibilityAddTraits(.isHeader)
    }
}

/// What an empty list shows: a symbol, one sentence and, optionally, how to fill it.
struct EmptyState: View {
    let symbol: String
    let title: String
    let message: String
    var snippet: String?
    var copy: ((String) -> Void)?

    var body: some View {
        HStack(alignment: .top, spacing: Theme.space3) {
            // The same 18-point column and type as a row's status glyph, so titles line up with job names.
            Image(systemName: symbol).font(.callout).foregroundStyle(Theme.secondary).frame(width: 18, height: 18)
            VStack(alignment: .leading, spacing: Theme.space1) {
                Text(title).font(.callout.weight(.medium))
                Text(message).font(.caption).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
                if let snippet, let copy {
                    HStack(spacing: Theme.space1) {
                        Text(snippet).font(.caption.monospaced()).textSelection(.enabled)
                        Button { copy(snippet) } label: { Image(systemName: "doc.on.doc") }
                            .buttonStyle(.borderless).help("Copy command").accessibilityLabel("Copy command")
                    }
                    .padding(.horizontal, Theme.space2).padding(.vertical, Theme.space1)
                    .background(RoundedRectangle(cornerRadius: Theme.radiusS).fill(.quaternary.opacity(0.6)))
                }
            }
            Spacer(minLength: 0)
        }
        .padding(.vertical, Theme.space2)
    }
}

/// A trailing row action: an icon with help text and an accessible name, and the phone's short label beside it
/// when it has one.
struct RowAction: View {
    let title: String
    let symbol: String
    /// The visible label, as the dashboard words it ("Run next"); nil leaves the icon alone, as for paging.
    var label: String?
    var role: ButtonRole?
    let action: () -> Void

    /// Set by a narrow row, where labels would leave the row's own text no room; the icon then stands alone.
    @Environment(\.compactRowActions) private var compact

    var body: some View {
        Button(role: role, action: action) {
            HStack(spacing: 3) {
                Image(systemName: symbol)
                if let label, !compact { Text(label).font(.caption) }
            }
            .frame(minWidth: 22, minHeight: 22).contentShape(Rectangle())
        }
            .buttonStyle(.borderless)
            .foregroundStyle(role == .destructive ? AnyShapeStyle(Theme.red) : AnyShapeStyle(Theme.secondary))
            .help(title).accessibilityLabel(title)
    }
}

extension EnvironmentValues {
    /// Row actions show their icons without labels.
    @Entry var compactRowActions = false
}

/// The press feedback of a clickable row: it scales down slightly while held.
struct RowPressStyle: ButtonStyle {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .scaleEffect(configuration.isPressed && !reduceMotion ? 0.98 : 1)
            .animation(Theme.motion(reduceMotion: reduceMotion), value: configuration.isPressed)
    }
}

/// A clickable row: the whole row opens its detail, trailing actions sit inside the same hover and selection fill.
struct ClickableRow<Content: View, Actions: View>: View {
    var selected = false
    let help: String
    let action: () -> Void
    @ViewBuilder let content: Content
    @ViewBuilder var actions: Actions
    @State private var hovering = false
    @State private var width: CGFloat = .infinity
    /// Below this row width the trailing actions drop their labels, as in a narrow window beside the inspector.
    /// A width, not ViewThatFits: a job's name can always shrink, so a per-row fit would flip with name length.
    static var labelledActionsWidth: CGFloat { 560 }

    var body: some View {
        HStack(spacing: Theme.space1) {
            Button(action: action) {
                content.frame(maxWidth: .infinity, alignment: .leading).contentShape(Rectangle())
            }
            .buttonStyle(RowPressStyle())
            .help(help)
            actions.environment(\.compactRowActions, width < Self.labelledActionsWidth)
            // A faint chevron at the row's end says it opens something before the pointer finds it. It is decoration:
            // a click on it opens the row, but it takes no keyboard focus and VoiceOver skips it.
            Image(systemName: "chevron.right").font(.caption).foregroundStyle(.tertiary)
                .frame(width: 14, height: 22).contentShape(Rectangle())
                .onTapGesture(perform: action).accessibilityHidden(true)
        }
        .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { width = $0 }
        .padding(.horizontal, Theme.space2).padding(.vertical, 6)
        .background(RoundedRectangle(cornerRadius: Theme.radiusS).fill(Theme.rowFill(hovering: hovering, selected: selected)))
        .onHover { hovering = $0 }
    }
}

extension ClickableRow where Actions == EmptyView {
    init(selected: Bool = false, help: String, action: @escaping () -> Void, @ViewBuilder content: () -> Content) {
        self.init(selected: selected, help: help, action: action, content: content, actions: { EmptyView() })
    }
}

/// The top of every main window page: its sidebar name, one line on what it holds and its refresh button.
struct PageHeader<Accessory: View>: View {
    let title: String
    let subtitle: String
    /// While the page's store is busy the button is disabled and shows progress.
    var busy = false
    /// The page content's width, so the refresh button ends at the content's edge; nil spans the window.
    var maxWidth: CGFloat?
    var refresh: (() -> Void)?
    /// A page's own trailing button, before refresh, such as System's Ask agent.
    @ViewBuilder let accessory: Accessory

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: Theme.space3) {
            VStack(alignment: .leading, spacing: Theme.space1) {
                // The window title is hidden, so this is the page's only title.
                Text(title).font(.title2.weight(.semibold)).accessibilityAddTraits(.isHeader)
                if !subtitle.isEmpty { Text(subtitle).font(.callout).foregroundStyle(Theme.secondary) }
            }
            Spacer(minLength: Theme.space3)
            accessory
            if let refresh {
                Button(action: refresh) {
                    Group {
                        if busy { ProgressView().controlSize(.small) } else { Image(systemName: "arrow.clockwise") }
                    }.frame(width: 22, height: 22).contentShape(Rectangle())
                }
                .buttonStyle(.borderless).keyboardShortcut("r").disabled(busy)
                .help("Refresh (Command-R)").accessibilityLabel(busy ? "Refreshing \(title)" : "Refresh \(title)")
            }
        }
        .padding(.horizontal, Theme.space5).padding(.top, Theme.space4).padding(.bottom, Theme.space3)
        .frame(maxWidth: maxWidth ?? .infinity, alignment: .leading)
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

/// A System or Settings page: it scrolls, keeps the page inset and stops at the shared content width.
struct PageScroll<Content: View>: View {
    @ViewBuilder let content: Content

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: Theme.space4) { content }
                .padding(Theme.space5)
                .frame(maxWidth: Theme.contentWidth, alignment: .leading)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
    }
}

/// A titled group on a page: a section header over its content on a quiet fill.
struct Card<Content: View>: View {
    let title: String
    var subtitle = ""
    @ViewBuilder let content: Content

    var body: some View {
        VStack(alignment: .leading, spacing: Theme.space3) {
            SectionHeader(title: title, subtitle: subtitle)
            content
        }
        .padding(Theme.space4)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: Theme.radiusM).fill(.quaternary.opacity(0.5)))
    }
}

extension View {
    /// A page's main action: prominent while it can run; while it cannot, plain secondary text on a quiet fill,
    /// because the system's faded disabled buttons measured under 3:1.
    @ViewBuilder func primaryAction(enabled: Bool) -> some View {
        if enabled { buttonStyle(.borderedProminent) } else { buttonStyle(UnavailableActionStyle()).disabled(true) }
    }

    /// A secondary action with the same legible look while it cannot run.
    @ViewBuilder func secondaryAction(enabled: Bool) -> some View {
        if enabled { self } else { buttonStyle(UnavailableActionStyle()).disabled(true) }
    }

    /// A link in the app's link colour, which keeps 4.5:1 on the window and on cards.
    func linkStyle() -> some View { buttonStyle(.link).foregroundStyle(Theme.link) }
}

/// A main action that cannot run yet: legible, but flat, so it does not invite a click.
struct UnavailableActionStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .foregroundStyle(Theme.secondary)
            .padding(.horizontal, Theme.space3).padding(.vertical, Theme.space1)
            .background(RoundedRectangle(cornerRadius: Theme.radiusS).fill(.quaternary.opacity(0.6)))
    }
}

/// One line of a notice: an icon and a sentence in a status colour, or secondary text.
struct NoticeLine: View {
    let text: String
    var symbol = "exclamationmark.triangle"
    var color: Color = Theme.orange
    /// A link under the sentence, aligned with its text, that leads to where the notice can be acted on.
    var link: (title: String, action: () -> Void)?

    var body: some View {
        Label {
            VStack(alignment: .leading, spacing: Theme.space1) {
                Text(text).foregroundStyle(color).fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
                // In the link colour, not the notice's, so it reads as something to click.
                if let link { Button(link.title, action: link.action).linkStyle().font(.caption) }
            }
        } icon: { Image(systemName: symbol).foregroundStyle(color) }
        .font(.callout)
    }
}
