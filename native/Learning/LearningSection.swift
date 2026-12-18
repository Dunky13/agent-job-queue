import AppKit
import SwiftUI

/// The main window's Learning: learned workload groups, filtered and searched. A row click opens the
/// group in the window's inspector (`LearningInspector`), as in Queue. Merging works on a selection
/// that its trailing button, Command-click or the context menu builds; dragging onto a group is a
/// shortcut into the same merge.
struct LearningSection: View {
    @ObservedObject var store: LearningStore

    var body: some View {
        VStack(spacing: 0) {
            LearningFilterBar(store: store)
            Divider()
            if !store.mergeSelection.isEmpty {
                LearningSelectionBar(store: store)
                Divider()
            }
            if let error = store.error {
                banner { NoticeLine(text: error) }
            } else if let notice = store.notice {
                banner { NoticeLine(text: notice, symbol: "checkmark.circle", color: Theme.green) }
            }
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 2) {
                    ForEach(store.catalog?.profiles ?? []) { profile in
                        LearningGroupRow(store: store, profile: profile)
                    }
                    if store.catalog?.profiles.isEmpty ?? !store.isLoading {
                        EmptyState(symbol: "chart.bar.doc.horizontal",
                            title: store.isFiltered ? "No matching groups" : "Nothing learned yet",
                            message: store.isFiltered ? "Clear a filter or the search to see more groups."
                                : "Learning fills as jobs run through the queue with resource monitoring on.")
                            .padding(.horizontal, Theme.space2)
                    }
                }
                .padding(.horizontal, Theme.space4).padding(.vertical, Theme.space2)
                .queueMotion(store.catalog?.profiles.map(\.id))
            }
            Divider()
            pager
        }
        .task { if store.catalog == nil { await store.loadPage()?.value } }
        .sheet(item: $store.confirmation) { LearningConfirmSheet(store: store, confirmation: $0) }
    }

    private func banner<Content: View>(@ViewBuilder _ content: () -> Content) -> some View {
        VStack(spacing: 0) {
            content().frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, Theme.space5).padding(.vertical, Theme.space2)
            Divider()
        }
    }

    private var pager: some View {
        HStack(spacing: Theme.space2) {
            RowAction(title: "Previous page", symbol: "chevron.left") {
                store.reloadPage(offset: max(0, (store.catalog?.offset ?? 0) - store.pageSize))
            }.disabled(!store.hasPrevious)
            Text(store.pageLabel).font(.caption.monospacedDigit()).foregroundStyle(Theme.secondary)
            RowAction(title: "Next page", symbol: "chevron.right") {
                store.reloadPage(offset: (store.catalog?.offset ?? 0) + store.pageSize)
            }.disabled(!store.hasNext)
            Spacer()
            Text("Command-click or drag groups to merge them.").font(.caption).foregroundStyle(Theme.secondary)
        }
        .disabled(store.isLoading || store.isMutating)
        .padding(.horizontal, Theme.space5).padding(.vertical, Theme.space2)
    }
}

/// Search and the four filters. Menus apply on choice; the search applies on Return.
struct LearningFilterBar: View {
    @ObservedObject var store: LearningStore

    var body: some View {
        // Two rows, so every filter stays visible beside an open inspector.
        VStack(alignment: .leading, spacing: Theme.space2) {
            HStack(spacing: Theme.space2) {
                TextField("Search groups, workloads and projects", text: $store.query)
                    .textFieldStyle(.roundedBorder)
                    .onSubmit { store.loadPage(preserveSelection: true) }
                    .help("Press Return to search.")
                Toggle("Significant", isOn: Binding(get: { store.filter.significant }, set: { value in
                    var next = store.filter; next.significant = value; store.apply(next)
                }))
                .toggleStyle(.button).fixedSize()
                .help("Only groups where a parameter, such as a flag or a scope, changes the cost")
                .accessibilityLabel("Only groups with significant parameters")
            }
            HStack(spacing: Theme.space2) {
                menu("Project", \.project, any: "Any project", options: store.projects, name: { $0 })
                menu("Tool", \.tool, any: "Any tool", options: LearningFilter.tools, name: learningToolName)
                menu("Confidence", \.confidence, any: "Any confidence", options: LearningFilter.confidences, name: { $0.capitalized })
                Spacer(minLength: 0)
            }
        }
        .controlSize(.small)
        .disabled(store.isLoading || store.isMutating)
        .padding(.horizontal, Theme.space5).padding(.vertical, Theme.space3)
    }

    private func menu(_ title: String, _ field: WritableKeyPath<LearningFilter, String?> & Sendable, any: String,
                      options: [String], name: @escaping (String) -> String) -> some View {
        Picker(title, selection: Binding(get: { store.filter[keyPath: field] }, set: { value in
            var next = store.filter
            next[keyPath: field] = value
            store.apply(next)
        })) {
            Text(any).tag(String?.none)
            Divider()
            ForEach(options, id: \.self) { Text(name($0)).tag(String?.some($0)) }
        }
        .pickerStyle(.menu).labelsHidden().fixedSize()
        .accessibilityLabel("\(title) filter")
    }
}

/// What a merge will take, and the way to it.
struct LearningSelectionBar: View {
    @ObservedObject var store: LearningStore

    var body: some View {
        HStack(spacing: Theme.space2) {
            // The same mark as a picked row's button.
            Image(systemName: "checkmark.circle.fill").foregroundStyle(Theme.secondary).accessibilityHidden(true)
            Text(summary).font(.callout).lineLimit(1)
            Spacer(minLength: Theme.space2)
            Button("Clear") { store.clearMergeSelection() }.disabled(store.isMutating)
            Button("Merge…") { store.confirmation = .merge(target: nil) }
                .primaryAction(enabled: store.canMergeSelection)
                .help("Choose the group to keep and merge the rest of the selection into it")
        }
        .controlSize(.small)
        .padding(.horizontal, Theme.space5).padding(.vertical, Theme.space2)
        .background(Color.accentColor.opacity(0.08))
    }

    private var summary: String {
        let groups = store.mergeSelection.filter(\.isGroup).count
        let workloads = store.mergeSelection.filter { !$0.isGroup && !store.movesWithItsGroup($0) }.count
        let parts = [groups > 0 ? learningPlural(groups, "group") : nil,
                     workloads > 0 ? learningPlural(workloads, "workload") : nil].compactMap { $0 }
        return "To merge: " + parts.joined(separator: " and ")
    }
}

/// A learned group: its name and confidence, its tags, and its measured runs. The row opens the inspector;
/// the trailing button adds it to the merge selection, and dropping a group or workload on it merges into it.
struct LearningGroupRow: View {
    @ObservedObject var store: LearningStore
    let profile: LearningProfile
    @State private var targeted = false

    var body: some View {
        let item = LearningMergeItem(identity: profile.id, label: profile.label, isGroup: true, sourceGroup: profile.id,
                                     revision: store.catalog?.revision ?? 0)
        let picked = store.isSelected(item)
        ClickableRow(selected: store.selectedID == profile.id || targeted, help: "Show this group") {
            // Command-click picks for a merge, as in Finder; a plain click opens the group.
            if NSEvent.modifierFlags.contains(.command) { store.toggleMergeItem(item) } else { store.select(profile.id) }
        } content: {
            LearningGroupSummary(profile: profile)
        } actions: {
            // Labelled as on the phone, so the button says what it adds to.
            RowAction(title: picked ? "Remove from merge selection" : "Add to merge selection",
                      symbol: picked ? "checkmark.circle.fill" : "plus.circle",
                      label: picked ? "Remove from merge selection" : "Add to merge selection") { store.toggleMergeItem(item) }
                .disabled(store.isLoading || store.isMutating)
        }
        .draggable(LearningDrag.group(profile.id))
        .dropDestination(for: String.self) { payloads, _ in
            guard let payload = payloads.first, let dragged = LearningDrag.item(payload, in: store), dragged.id != item.id,
                  store.prepareMerge([dragged], into: item) else { return false }
            store.confirmation = .merge(target: profile.id)
            return true
        } isTargeted: { targeted = $0 }
        .contextMenu {
            Button("Show Group") { store.select(profile.id) }
            Button(picked ? "Remove from Merge Selection" : "Add to Merge Selection") { store.toggleMergeItem(item) }
            if store.mergeSelection.contains(where: { $0.id != item.id }) {
                Button("Merge Selection into This Group…") {
                    // Opens only once this group is in the selection, so the sheet never offers a destination it cannot keep.
                    if store.prepareMerge([], into: item) { store.confirmation = .merge(target: profile.id) }
                }
            }
        }
        .accessibilityAction(named: picked ? "Remove from merge selection" : "Add to merge selection") { store.toggleMergeItem(item) }
    }
}

/// The row text of a group, shared by the list and the inspector's header.
struct LearningGroupSummary: View {
    let profile: LearningProfile
    var showsName = true

    var body: some View {
        VStack(alignment: .leading, spacing: Theme.space1) {
            if showsName {
                HStack(alignment: .firstTextBaseline, spacing: Theme.space2) {
                    Text(profile.label).font(.callout.weight(.medium)).lineLimit(1)
                    Spacer(minLength: Theme.space2)
                    LearningConfidence(confidence: profile.confidence)
                }
            }
            LearningTags(profile: profile)
            Text("\(learningPlural(profile.successCount, "run")) · \(profile.incompleteCount) incomplete · peak \(resourceBytes(profile.peakMemoryBytes)) · \(resourceCores(profile.peakCpuCores))\(profile.lastRunAt.map { " · last run \(Date(timeIntervalSince1970: $0).formatted(date: .abbreviated, time: .omitted))" } ?? "")")
                .font(.caption.monospacedDigit()).foregroundStyle(Theme.secondary)
        }
    }
}

/// A group's tags as chips: project, tool and operation, then each significant parameter, marked.
struct LearningTags: View {
    let profile: LearningProfile

    var body: some View {
        let tags = [profile.project, profile.tool.map(learningToolName), profile.operation].compactMap { $0 }.filter { !$0.isEmpty }
        let significant = profile.significantFeatures ?? []
        if !tags.isEmpty || !significant.isEmpty {
            FlowLayout(spacing: Theme.space1) {
                ForEach(tags, id: \.self) { TagChip(text: $0) }
                ForEach(significant, id: \.self) { feature in
                    TagChip(text: feature, prominent: true, symbol: learningSignificantSymbol)
                        .help("This parameter changes the cost, so jobs with and without it are estimated apart")
                        .accessibilityLabel("Significant parameter \(feature)")
                }
            }
        }
    }
}

struct LearningConfidence: View {
    let confidence: String?

    var body: some View {
        let value = confidence ?? "unknown"
        Text("\(value.capitalized) confidence")
            .font(.caption.weight(.medium))
            .foregroundStyle(value == "high" ? Theme.green : value == "low" ? Theme.orange : Theme.secondary)
    }
}

/// The text a drag carries: a group or a workload by identity, read back against what is on screen.
enum LearningDrag {
    static func group(_ id: String) -> String { "group:\(id)" }
    static func workload(_ family: String) -> String { "workload:\(family)" }

    @MainActor static func item(_ payload: String, in store: LearningStore) -> LearningMergeItem? {
        let (kind, identity) = payload.split(separator: ":", maxSplits: 1).map(String.init).splitPair
        if let picked = store.mergeSelection.first(where: { $0.identity == identity && $0.isGroup == (kind == "group") }) { return picked }
        if kind == "group", let profile = store.catalog?.profiles.first(where: { $0.id == identity }) {
            return LearningMergeItem(identity: profile.id, label: profile.label, isGroup: true, sourceGroup: profile.id,
                                     revision: store.catalog?.revision ?? 0)
        }
        if kind == "workload", let detail = store.detail, let member = detail.members.first(where: { $0.family == identity }) {
            return LearningMergeItem(identity: member.family, label: member.label, isGroup: false, sourceGroup: detail.profile.id,
                                     revision: detail.revision)
        }
        return nil
    }
}

private extension Array where Element == String {
    var splitPair: (String, String) { count == 2 ? (self[0], self[1]) : ("", "") }
}

/// The selected group in the window's inspector column, beside the whole page as in Queue (see `AppShell`).
struct LearningInspector: View {
    @ObservedObject var store: LearningStore

    var body: some View {
        if let detail = store.detail {
            LearningDetailView(store: store, detail: detail).id(detail.profile.id)
        } else if store.isDetailLoading {
            ProgressView("Loading group…").frame(maxWidth: .infinity, maxHeight: .infinity)
        } else {
            ContentUnavailableView("Group unavailable", systemImage: "exclamationmark.triangle",
                description: Text("Reload the group to try again."))
        }
    }
}

/// A group's estimate, runs, parameters, members and corrections.
struct LearningDetailView: View {
    @ObservedObject var store: LearningStore
    let detail: LearningDetail
    @State private var splitTargeted = false

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: Theme.space5) {
                header
                estimate
                runs
                parameters
                members
                corrections
                history
                HStack {
                    Button("Reset Measurements…", role: .destructive) {
                        store.confirmation = .reset(sourceID: detail.profile.id, revision: detail.revision)
                    }.disabled(!store.canSave)
                    Spacer()
                    Button("Reload Group", systemImage: "arrow.clockwise") { store.reloadSelection() }
                        .disabled(store.isMutating).help("Discard unsaved edits and read the group again")
                }
            }
            .padding(Theme.space4)
            // The offered width, so trailing buttons stay inside it however long a line is. Not
            // containerRelativeFrame: reading the viewport fed each legacy scroller toggle back into the
            // inspector column's size until AppKit aborted the window's constraint pass.
            .frame(minWidth: 0, maxWidth: .infinity, alignment: .leading)
        }
    }

    private var header: some View {
        VStack(alignment: .leading, spacing: Theme.space2) {
            HStack(alignment: .firstTextBaseline) {
                Text(detail.profile.label).font(.title3.weight(.semibold)).textSelection(.enabled)
                Spacer()
                RowAction(title: "Close", symbol: "xmark") { store.deselect() }
            }
            if let group = store.ungroupedFrom, group.id != detail.profile.id {
                Button("Back to \(group.label)", systemImage: "chevron.left") { store.select(group.id) }
                    .linkStyle().disabled(store.isMutating)
            }
            HStack(spacing: Theme.space2) {
                LearningConfidence(confidence: detail.profile.confidence)
                Text("\(learningPlural(detail.profile.memberCount, "workload")) · \(learningPlural(detail.profile.variantCount, "variant"))")
                    .font(.caption).foregroundStyle(Theme.secondary)
            }
            LearningTags(profile: detail.profile)
            if let message = store.controllerMessage {
                Text(message).font(.caption).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
            }
        }
    }

    private var estimate: some View {
        section("Estimate on this Mac") {
            if let prediction = detail.prediction {
                Text("\(resourceBytes(prediction.memoryBytes)) · \(resourceCores(prediction.cpuCores))\(prediction.durationSeconds.map { " · about \(durationText($0))" } ?? "")")
                    .font(.callout.monospacedDigit())
                Text(learningEstimateBasis(prediction))
                    .font(.caption).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
            } else {
                Text("No estimate until this Mac is identified. Nothing is invented meanwhile.").font(.callout).foregroundStyle(Theme.secondary)
            }
            Text("Your minimums: RAM \(detail.profile.memoryFloorBytes.map(learningMemoryFloor) ?? "automatic") · CPU \(detail.profile.cpuFloorCores.map(learningCPUFloor) ?? "automatic")")
                .font(.caption).foregroundStyle(Theme.secondary)
        }
    }

    private var runs: some View {
        section("Runs") {
            Grid(alignment: .leading, horizontalSpacing: Theme.space4, verticalSpacing: Theme.space1) {
                row("Successful", String(detail.profile.successCount))
                row("Incomplete or failed", String(detail.profile.incompleteCount))
                row("Peak memory", resourceBytes(detail.profile.peakMemoryBytes))
                row("Peak CPU", resourceCores(detail.profile.peakCpuCores))
                if let last = detail.profile.lastRunAt { row("Last run", learningDate(last)) }
            }.font(.callout)
        }
    }

    private var parameters: some View {
        section("Parameters") {
            let findings = detail.significance ?? []
            Text("A significant parameter, such as a flag or a test scope, changes the cost, so jobs with and without it are estimated separately. Pin one to keep it separate before the runs show it; ignore one to keep a single estimate.")
                .font(.caption).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
            if findings.isEmpty {
                Text("None yet. One counts once 8 runs with it and 8 without differ by half again or more.")
                    .font(.caption).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
            }
            ForEach(findings, id: \.feature) { finding in
                HStack(alignment: .top, spacing: Theme.space2) {
                    VStack(alignment: .leading, spacing: Theme.space1) {
                        HStack(spacing: Theme.space2) {
                            TagChip(text: finding.feature, prominent: finding.significant,
                                    symbol: finding.significant ? learningSignificantSymbol : nil)
                            // A state, not a warning: primary text beside the accented chip.
                            Text(learningFindingWord(finding)).font(.caption.weight(.medium))
                                .foregroundStyle(finding.significant ? AnyShapeStyle(.primary) : AnyShapeStyle(Theme.secondary))
                        }
                        Text(learningFinding(finding)).font(.caption).foregroundStyle(Theme.secondary)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    .accessibilityElement(children: .combine)
                    Spacer(minLength: 0)
                    switch finding.pinned {
                    case .ignored:
                        Button("Stop Ignoring") { store.pin(feature: finding.feature, as: nil) }
                            .help("Let the measured runs decide again")
                    case .significant:
                        Button("Unpin") { store.pin(feature: finding.feature, as: nil) }
                            .help("Let the measured runs decide again")
                    case nil:
                        Button("Pin") { store.pin(feature: finding.feature, as: .significant) }
                            .help("Always estimate jobs with this parameter separately")
                        Button("Ignore") { store.pin(feature: finding.feature, as: .ignored) }
                            .help("Never estimate jobs with this parameter separately")
                    }
                }
                .controlSize(.small)
                .disabled(!store.canSave)
            }
        }
    }

    private var members: some View {
        section("Workloads", trailing: learningPlural(detail.memberPage?.total ?? detail.members.count, "workload")) {
            if let page = detail.memberPage, page.total > page.limit || !page.query.isEmpty {
                HStack {
                    TextField("Find a workload in this group", text: $store.memberQuery).textFieldStyle(.roundedBorder)
                        .onSubmit { store.loadMembers() }
                    RowAction(title: "Previous workloads", symbol: "chevron.left") { store.loadMembers(offset: max(0, page.offset - page.limit)) }
                        .disabled(page.offset == 0)
                    RowAction(title: "Next workloads", symbol: "chevron.right") { store.loadMembers(offset: page.offset + page.limit) }
                        .disabled(page.offset + detail.members.count >= page.total)
                }
                .controlSize(.small).disabled(store.isMutating || store.isMemberPageLoading)
            }
            if let error = store.memberError { NoticeLine(text: error) }
            ForEach(detail.members) { member in memberRow(member) }
            if detail.members.isEmpty {
                Text("No workload matches this search.").font(.caption).foregroundStyle(Theme.secondary)
            }
            if detail.profile.memberCount > 1 {
                Text("Drop a workload here to split it into its own group")
                    .font(.caption).foregroundStyle(Theme.secondary)
                    .frame(maxWidth: .infinity).padding(Theme.space3)
                    .background(RoundedRectangle(cornerRadius: Theme.radiusS)
                        .strokeBorder(splitTargeted ? Color.accentColor : Theme.secondary.opacity(0.5), style: StrokeStyle(lineWidth: 1, dash: [4])))
                    .dropDestination(for: String.self) { payloads, _ in
                        guard let payload = payloads.first, let dragged = LearningDrag.item(payload, in: store), !dragged.isGroup,
                              dragged.sourceGroup == detail.profile.id else { return false }
                        store.confirmation = .split(family: dragged.identity, label: dragged.label, sourceID: detail.profile.id, revision: detail.revision)
                        return true
                    } isTargeted: { splitTargeted = $0 }
                    .accessibilityHidden(true)
            }
        }
    }

    /// A workload opens nothing further, so it is not a button: it drags, and its actions trail it.
    private func memberRow(_ member: LearningMember) -> some View {
        let item = LearningMergeItem(identity: member.family, label: member.label, isGroup: false,
                                     sourceGroup: detail.profile.id, revision: detail.revision)
        let picked = store.isSelected(item)
        let significant = Set(detail.profile.significantFeatures ?? [])
        return HStack(alignment: .top, spacing: Theme.space1) {
            VStack(alignment: .leading, spacing: Theme.space1) {
                Text(member.label).font(.callout)
                Text([member.project, member.executable].filter { !$0.isEmpty }.joined(separator: " · "))
                    .font(.caption).foregroundStyle(Theme.secondary)
                if let features = member.features, !features.isEmpty {
                    HStack(spacing: Theme.space1) {
                        ForEach(features, id: \.self) { feature in
                            TagChip(text: feature, prominent: significant.contains(feature),
                                    symbol: significant.contains(feature) ? learningSignificantSymbol : nil)
                        }
                    }
                }
                if let stats = member.measurements {
                    Text("\(learningPlural(stats.successCount, "run")) · peak \(resourceBytes(stats.peakMemoryBytes)) · \(resourceCores(stats.peakCpuCores))")
                        .font(.caption.monospacedDigit()).foregroundStyle(Theme.secondary)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .accessibilityElement(children: .combine)
            RowAction(title: picked ? "Remove from merge selection" : "Add to merge selection",
                      symbol: picked ? "checkmark.circle.fill" : "plus.circle") { store.toggleMergeItem(item) }
            if detail.profile.memberCount > 1 {
                RowAction(title: "Split into its own group", symbol: "rectangle.split.2x1") {
                    store.confirmation = .split(family: member.family, label: member.label, sourceID: detail.profile.id, revision: detail.revision)
                }
            }
        }
        .padding(.vertical, Theme.space1)
        .contentShape(Rectangle())
        .draggable(LearningDrag.workload(member.family))
        .contextMenu {
            Button(picked ? "Remove from Merge Selection" : "Add to Merge Selection") { store.toggleMergeItem(item) }
            if detail.profile.memberCount > 1 {
                Button("Split into Its Own Group…") {
                    store.confirmation = .split(family: member.family, label: member.label, sourceID: detail.profile.id, revision: detail.revision)
                }
            }
        }
        .disabled(store.isMutating || store.isMemberPageLoading)
    }

    private var corrections: some View {
        section("Corrections") {
            Grid(alignment: .leading, horizontalSpacing: Theme.space3, verticalSpacing: Theme.space2) {
                GridRow {
                    Text("Name").foregroundStyle(Theme.secondary)
                    TextField("Group name", text: $store.draftLabel).textFieldStyle(.roundedBorder)
                }
                GridRow {
                    Text("Minimum RAM").foregroundStyle(Theme.secondary)
                    HStack {
                        TextField("Automatic", text: $store.draftMemory).textFieldStyle(.roundedBorder)
                        Picker("RAM unit", selection: Binding(get: { store.memoryUnit }, set: { store.changeMemoryUnit($0) })) {
                            ForEach(LearningMemoryUnit.allCases, id: \.self) { Text($0.rawValue).tag($0) }
                        }.labelsHidden().fixedSize()
                    }
                }
                GridRow {
                    Text("Minimum CPU").foregroundStyle(Theme.secondary)
                    HStack {
                        TextField("Automatic", text: $store.draftCPU).textFieldStyle(.roundedBorder)
                        Text("cores").font(.caption).foregroundStyle(Theme.secondary)
                    }
                }
            }.font(.callout)
            Text("Minimums only raise the learned reservation. Leave a field blank for automatic.")
                .font(.caption).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
            HStack {
                Button("Save Corrections") { store.save() }.disabled(!store.canSave)
                if store.isMutating { ProgressView().controlSize(.small) }
            }
        }
        .disabled(store.isMutating)
    }

    private var history: some View {
        VStack(alignment: .leading, spacing: Theme.space2) {
            DisclosureGroup("Variants (\(detail.variants.count))") {
                VStack(alignment: .leading, spacing: Theme.space2) {
                    ForEach(detail.variants) { variant in
                        Text("\(memberLabel(variant.family)) · \(variant.successCount) successful · \(variant.incompleteCount) incomplete · \(resourceBytes(variant.peakMemoryBytes)) · \(resourceCores(variant.peakCpuCores))")
                            .font(.caption).foregroundStyle(Theme.secondary)
                    }
                    if detail.truncated.variants { truncated("variants") }
                }.padding(.top, Theme.space1).frame(maxWidth: .infinity, alignment: .leading)
            }
            DisclosureGroup("Recent runs (\(detail.runs.count))", isExpanded: $store.showsRecentRuns) {
                VStack(alignment: .leading, spacing: Theme.space2) {
                    ForEach(detail.runs) { run in
                        VStack(alignment: .leading, spacing: 2) {
                            Text("\(memberLabel(run.family)) · \(learningDate(run.sampledAt)) · \(run.success ? "Succeeded" : "Incomplete or failed")")
                                .font(.caption.weight(.medium))
                            Text("\(resourceBytes(run.memoryBytes)) · \(resourceCores(run.cpuCores)) · \(durationText(run.durationSeconds))")
                                .font(.caption.monospacedDigit()).foregroundStyle(Theme.secondary)
                        }
                    }
                    if detail.runs.isEmpty { Text("No retained runs.").font(.caption).foregroundStyle(Theme.secondary) }
                    if detail.truncated.runs { truncated("runs") }
                }.padding(.top, Theme.space1).frame(maxWidth: .infinity, alignment: .leading)
            }
        }
        .font(.callout)
    }

    private func section<Content: View>(_ title: String, trailing: String? = nil, @ViewBuilder content: () -> Content) -> some View {
        VStack(alignment: .leading, spacing: Theme.space2) {
            SectionHeader(title: title, subtitle: "", count: nil)
                .overlay(alignment: .trailing) {
                    if let trailing { Text(trailing).font(.caption).foregroundStyle(Theme.secondary) }
                }
            content()
        }
    }
    private func row(_ title: String, _ value: String) -> some View {
        GridRow { Text(title).foregroundStyle(Theme.secondary); Text(value).monospacedDigit().textSelection(.enabled) }
    }
    private func truncated(_ noun: String) -> some View {
        Text("Showing a bounded selection of retained \(noun).").font(.caption).foregroundStyle(Theme.secondary)
    }
    private func memberLabel(_ family: String) -> String {
        detail.members.first(where: { $0.family == family })?.label ?? "Workload \(family.prefix(12))"
    }
}

/// Confirms a merge, split or reset over the window, saying what changes before anything does.
struct LearningConfirmSheet: View {
    @ObservedObject var store: LearningStore
    let confirmation: LearningConfirmation
    @State private var target: String?
    /// The selection as reviewed here; the merge refuses to run if it changes underneath.
    @State private var reviewed: [LearningMergeItem] = []

    var body: some View {
        VStack(alignment: .leading, spacing: Theme.space3) {
            Text(title).font(.title3.weight(.semibold))
            switch confirmation {
            case .merge:
                if store.mergeTargets.isEmpty {
                    Text("Add the group to keep to the selection first: use its add button or Command-click it.")
                        .foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
                } else {
                    Picker("Keep", selection: $target) {
                        ForEach(store.mergeTargets) { Text($0.label).tag(String?.some($0.identity)) }
                    }
                    Text(mergeEffect).font(.callout).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
                    ScrollView {
                        VStack(alignment: .leading, spacing: Theme.space1) {
                            ForEach(reviewed) { item in
                                Text("\(item.isGroup ? "Group" : "Workload"): \(item.label)\(item.identity == target ? " (kept)" : store.movesWithItsGroup(item) ? " (moves with its group)" : "")")
                                    .font(.caption)
                            }
                        }.frame(maxWidth: .infinity, alignment: .leading)
                    }.frame(maxHeight: 140)
                }
            case .split(_, let label, _, _):
                Text("Move ‘\(label)’ to its own group with all of its variants and runs. It stays out of automatic grouping, and active jobs continue.")
                    .font(.callout).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
            case .reset:
                Text("Remove this group's measured runs and return it to cautious first-run estimates. Its name, grouping and minimums stay, and active jobs continue.")
                    .font(.callout).foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
            }
            HStack {
                Spacer()
                Button("Cancel", role: .cancel) { store.confirmation = nil }.keyboardShortcut(.cancelAction)
                Button(actionLabel, role: isReset ? .destructive : nil) { perform() }
                    .keyboardShortcut(.defaultAction).disabled(!canPerform)
            }
        }
        .padding(Theme.space5)
        .frame(width: 460)
        .onAppear {
            reviewed = store.mergeSelection
            if case .merge(let preset) = confirmation { target = preset ?? store.mergeTargets.first?.identity }
        }
    }

    private var title: String {
        switch confirmation {
        case .merge: "Merge \(learningPlural(reviewed.filter { !store.movesWithItsGroup($0) }.count, "item"))?"
        case .split: "Split this workload out?"
        case .reset: "Reset measured runs?"
        }
    }
    private var actionLabel: String {
        switch confirmation { case .merge: "Merge"; case .split: "Split"; case .reset: "Reset" }
    }
    private var isReset: Bool { if case .reset = confirmation { true } else { false } }
    private var canPerform: Bool {
        if case .merge = confirmation { return target != nil && store.canMergeSelection }
        return store.canSave
    }
    private var mergeEffect: String {
        let kept = store.mergeTargets.first { $0.identity == target }?.label ?? "the kept group"
        return "Everything else selected moves into ‘\(kept)’ with its history, keeping that name and the highest minimums. Future runs share one estimate. Active jobs continue."
    }

    private func perform() {
        switch confirmation {
        case .merge:
            if let target { store.combine(into: target, reviewed: reviewed) }
        case .split(let family, _, let source, let revision):
            store.confirm(sourceID: source, revision: revision) { store.split(family: family) }
        case .reset(let source, let revision):
            store.confirm(sourceID: source, revision: revision) { store.reset() }
        }
        store.confirmation = nil
    }
}

/// Marks a significant parameter's chip: it weighs on the cost. Neutral, so it never reads as a warning.
let learningSignificantSymbol = "scalemass"

/// One phrase for a parameter's state.
func learningFindingWord(_ finding: LearningSignificance) -> String {
    switch finding.pinned {
    case .significant: "Pinned as significant"
    case .ignored: "Ignored"
    case nil: finding.significant ? "Significant" : "Not significant"
    }
}

/// One sentence on what a parameter does to the cost.
func learningFinding(_ finding: LearningSignificance) -> String {
    var sentence: String
    if let difference = finding.differences.first, difference.ratio > 0 {
        let metric = ["memory": "memory", "cpu": "CPU", "duration": "time"][difference.metric] ?? difference.metric
        let factor = difference.ratio >= 1 ? difference.ratio : 1 / difference.ratio
        let amount = factor.formatted(.number.precision(.fractionLength(0...1)))
        sentence = "Runs with it use \(amount)× \(difference.ratio >= 1 ? "more" : "less") \(metric) than runs without it (\(difference.runs) against \(difference.otherRuns) runs)."
    } else {
        sentence = finding.significant ? "Kept apart by your pin." : "Not enough difference measured to keep it apart."
    }
    switch finding.pinned {
    case .ignored: sentence += " Ignored by you, so estimates borrow across it."
    case .significant: if !finding.differences.isEmpty { sentence += " Pinned by you." }
    case nil: break
    }
    if finding.oneWorkload { sentence += " Only one workload has it." }
    return sentence
}

/// What a group's estimate rests on. The group view asks for no particular command, so it rests on the group's
/// successful runs on this Mac in the last 30 days, a subset of the Successful count below it.
func learningEstimateBasis(_ prediction: ResourcePrediction) -> String {
    let runs = prediction.familySamples.map { ", from \(learningPlural($0, "successful run")) on this Mac in the last 30 days" } ?? ""
    return "\(prediction.confidence.capitalized) confidence\(runs). A workload new to the group borrows this estimate."
}

/// "1 run", "3 runs"; `plural` for words that take more than an s.
func learningPlural(_ count: Int, _ word: String, plural: String? = nil) -> String {
    "\(count.formatted()) \(count == 1 ? word : plural ?? word + "s")"
}

func learningDate(_ timestamp: Double) -> String {
    Date(timeIntervalSince1970: timestamp).formatted(date: .abbreviated, time: .shortened)
}
