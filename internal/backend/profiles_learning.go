package backend

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/Dunky13/agent-job-queue/internal/wire"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
	"maps"
	"slices"
	"sort"
	"strings"
)

type profileGroup struct{ members, runs, envelopes []Object }

func profileDataset(c profileSQL) (map[string]Object, map[string]*profileGroup, error) {
	profiles, members := map[string]Object{}, map[string]Object{}
	has, e := hasProfileLearning(c)
	if e != nil {
		return nil, nil, e
	}
	if has {
		rows, e := profileRows(c, "SELECT * FROM learning_profiles")
		if e != nil {
			return nil, nil, e
		}
		for _, row := range rows {
			profiles[text(row["id"])] = row
		}
		rows, e = profileMemberRows(c, "")
		if e != nil {
			return nil, nil, e
		}
		for _, row := range rows {
			// Only the catalog fails on a classification it cannot interpret; grouping skips it.
			if _, ok := profileStoredClass(Object{"repository": row["learningRepository"], "tool": row["learningTool"], "operation": row["learningOperation"]}); !ok && row["learningTool"] != nil {
				return nil, nil, fmt.Errorf("Invalid stored workload classification")
			}
			members[text(row["family"])] = row
		}
	}
	runs, e := profileRunRows(c, "")
	if e != nil {
		return nil, nil, e
	}
	envelopes, e := profileRows(c, "SELECT * FROM envelopes")
	if e != nil {
		return nil, nil, e
	}
	if has {
		retained, e := profileRows(c, "SELECT * FROM learning_retained")
		if e != nil {
			return nil, nil, e
		}
		envelopes = append(envelopes, retained...)
	}
	for _, row := range append(append([]Object{}, runs...), envelopes...) {
		family := text(row["family"])
		if members[family] == nil {
			if profiles[family] != nil {
				return nil, nil, fmt.Errorf("Workload grouping is inconsistent")
			}
			profiles[family] = Object{"id": family, "label": nil, "memory_floor": nil, "cpu_floor": nil, "pinned": 0, "ignore_legacy": 0, "updated": row["sampled"]}
			members[family] = Object{"family": family, "profile": family, "title": nil, "project": nil, "executable": nil}
		}
	}
	groups := map[string]*profileGroup{}
	for id := range profiles {
		groups[id] = &profileGroup{members: []Object{}, runs: []Object{}, envelopes: []Object{}}
	}
	for _, member := range members {
		group := groups[text(member["profile"])]
		if group == nil {
			return nil, nil, fmt.Errorf("Workload grouping is inconsistent")
		}
		group.members = append(group.members, member)
	}
	for _, row := range runs {
		group := groups[text(members[text(row["family"])]["profile"])]
		group.runs = append(group.runs, row)
	}
	for _, row := range envelopes {
		group := groups[text(members[text(row["family"])]["profile"])]
		group.envelopes = append(group.envelopes, row)
	}
	return profiles, groups, nil
}

// profileOptional is a stored number that may be absent: nil stays null.
func profileOptional(value any) *float64 {
	if value == nil {
		return nil
	}
	n := metric(value)
	return &n
}

func profileSummary(profile Object, group *profileGroup) (wire.Profile, error) {
	if len(group.members) == 0 {
		return wire.Profile{}, fmt.Errorf("Workload profile has no members")
	}
	variants := map[string]bool{}
	successes, incomplete := 0, 0
	peakMemory, peakCPU := 0.0, 0.0
	var last any
	for _, row := range append(append([]Object{}, group.runs...), group.envelopes...) {
		variants[text(row["family"])+text(row["variant"])] = true
		peakMemory = max(peakMemory, metric(row["memory"]))
		peakCPU = max(peakCPU, metric(row["cpu"]))
		if last == nil || metric(row["sampled"]) > metric(last) {
			last = row["sampled"]
		}
	}
	for _, row := range group.runs {
		if metric(row["success"]) == 1 {
			successes++
		} else {
			incomplete++
		}
	}
	summary := wire.Profile{ID: text(profile["id"]), Label: profileGroupLabel(profile, group.members), Project: profileProject(group.members), Operation: profileGroupOperation(group.members), Tool: profileGroupTool(group.members), Confidence: "unknown", SignificantFeatures: []string{}, MemberCount: len(group.members), VariantCount: len(variants), SuccessCount: successes, IncompleteCount: incomplete, PeakMemoryBytes: int64(peakMemory), PeakCPUCores: peakCPU, LastRunAt: profileOptional(last), CPUFloorCores: profileOptional(profile["cpu_floor"])}
	if floor := profileOptional(profile["memory_floor"]); floor != nil {
		summary.MemoryFloorBytes = new(int64(*floor))
	}
	return summary, nil
}

// ProfileFilter narrows the catalog before paging. OtherProjects selects the
// projects the hierarchy collapses; it cannot be combined with Project.
// Significant keeps groups with a significant feature. Machine is not a filter:
// it is the Mac that confidence and features are measured on.
type ProfileFilter struct {
	Project, Operation, Tool, Confidence, Machine string
	OtherProjects, Significant                    bool
}

var profileConfidences = []string{"unknown", "low", "medium", "high"}

// ProfileConfidences is the fixed confidence vocabulary, as ProfileOperations.
func ProfileConfidences() []string { return append([]string{}, profileConfidences...) }

// profileAnnotate adds what is measured on this Mac to a group summary.
func profileAnnotate(c profileSQL, summary *wire.Profile, runs []Object, machine string) error {
	local := []Object{}
	if machine != "" {
		hashed := profileDigest([]any{"machine-v1", machine})
		for _, row := range runs {
			if text(row["machine"]) == hashed {
				local = append(local, row)
			}
		}
	}
	recent, latest := map[string]int{}, map[string]Object{}
	for _, row := range local {
		key := text(row["family"]) + text(row["variant"])
		if metric(row["success"]) != 0 && metric(row["sampled"]) >= resourceNow()-30*profileDay {
			recent[key]++
		}
		if latest[key] == nil || metric(row["sampled"]) > metric(latest[key]["sampled"]) {
			latest[key] = row
		}
	}
	for key, row := range latest {
		grade := "low"
		if metric(row["success"]) != 0 {
			grade = profileExactConfidence(recent[key])
		}
		if slices.Index(profileConfidences, grade) > slices.Index(profileConfidences, summary.Confidence) {
			summary.Confidence = grade
		}
	}
	pins, e := profilePins(c, summary.ID)
	if e != nil {
		return e
	}
	for _, entry := range profileSignificantFeatures(local, pins) {
		if len(summary.SignificantFeatures) < maxSignificance {
			summary.SignificantFeatures = append(summary.SignificantFeatures, entry.Feature)
		}
	}
	return nil
}

func (f ProfileFilter) validate() error {
	if f.Project != "" && (len([]rune(f.Project)) > 120 || !profilePrintable(f.Project) || strings.TrimSpace(f.Project) != f.Project) {
		return fmt.Errorf("Invalid workload project filter")
	}
	if f.Operation != "" && !containsString(profileOperations, f.Operation) {
		return fmt.Errorf("Invalid workload operation filter")
	}
	if f.Tool != "" && !containsString(profileTools, f.Tool) {
		return fmt.Errorf("Invalid workload tool filter")
	}
	if f.Confidence != "" && !containsString(profileConfidences, f.Confidence) {
		return fmt.Errorf("Invalid workload confidence filter")
	}
	if f.OtherProjects && f.Project != "" {
		return fmt.Errorf("Choose a project or the other projects, not both")
	}
	return nil
}

func (f ProfileFilter) any() bool {
	return f.Project != "" || f.Operation != "" || f.Tool != "" || f.Confidence != "" || f.Significant || f.OtherProjects
}

// profileProject is the group's display name: its most common member project.
func profileProject(members []Object) string {
	counts := map[string]int{}
	for _, member := range members {
		if name := norm.NFC.String(text(member["project"])); name != "" {
			counts[name]++
		}
	}
	best := ""
	for name, count := range counts {
		if count > counts[best] || count == counts[best] && name < best {
			best = name
		}
	}
	if best == "" {
		return "Unknown project"
	}
	return best
}

// profileGroupOperation is the shared operation of all members, else "other".
func profileGroupOperation(members []Object) string {
	return profileShared(members, "learningOperation")
}

// profileGroupTool is the shared tool of all members, else "other".
func profileGroupTool(members []Object) string { return profileShared(members, "learningTool") }

func profileShared(members []Object, column string) string {
	shared := ""
	for _, member := range members {
		value := text(member[column])
		if value == "" || shared != "" && value != shared {
			return "other"
		}
		shared = value
	}
	return profileDefault(shared)
}

func (s *ProfileStore) Catalog(offset, limit int, query string) (wire.Catalog, error) {
	return s.CatalogFiltered(offset, limit, query, ProfileFilter{})
}

func (s *ProfileStore) CatalogFiltered(offset, limit int, query string, filter ProfileFilter) (wire.Catalog, error) {
	if offset < 0 || limit < 1 || limit > 100 {
		return wire.Catalog{}, fmt.Errorf("Invalid workload profile page")
	}
	if len([]rune(query)) > 120 || !profilePrintable(query) {
		return wire.Catalog{}, fmt.Errorf("Invalid workload profile search")
	}
	if e := filter.validate(); e != nil {
		return wire.Catalog{}, e
	}
	result := wire.Catalog{Profiles: []wire.Profile{}, Offset: offset, Limit: limit}
	if s.empty {
		return result, nil
	}
	e := s.connection(false, func(c profileSQL) error {
		revision, e := profileRevision(c)
		if e != nil {
			return e
		}
		profiles, groups, e := profileDataset(c)
		if e != nil {
			return e
		}
		all := []wire.Profile{}
		memberProjects := map[string][]string{}
		for id, profile := range profiles {
			summary, e := profileSummary(profile, groups[id])
			if e != nil {
				return e
			}
			if e = profileAnnotate(c, &summary, groups[id].runs, filter.Machine); e != nil {
				return e
			}
			all = append(all, summary)
			for _, member := range groups[id].members {
				memberProjects[id] = append(memberProjects[id], profileFold(text(member["project"])))
			}
		}
		collapsed := map[string]bool{}
		if filter.OtherProjects {
			collapsed = profileCollapsedProjects(profileProjectTotals(all))
		}
		entries := []wire.Profile{}
		needle := strings.TrimSpace(profileFold(query))
		for _, summary := range all {
			id := summary.ID
			if filter.Project != "" && summary.Project != filter.Project || filter.Operation != "" && summary.Operation != filter.Operation || filter.OtherProjects && !collapsed[summary.Project] || filter.Tool != "" && summary.Tool != filter.Tool || filter.Confidence != "" && summary.Confidence != filter.Confidence || filter.Significant && len(summary.SignificantFeatures) == 0 {
				continue
			}
			// Search also matches any member project, so groups behind a truncated project list stay reachable.
			if needle == "" || strings.Contains(profileFold(summary.Label), needle) || strings.Contains(id, needle) || profileAnyContains(memberProjects[id], needle) {
				entries = append(entries, summary)
			}
		}
		// With a search, groups whose own label or id matches come before those matched only through a member project.
		direct := func(entry wire.Profile) bool {
			return needle == "" || strings.Contains(profileFold(entry.Label), needle) || strings.Contains(entry.ID, needle)
		}
		sort.Slice(entries, func(i, j int) bool {
			if di, dj := direct(entries[i]), direct(entries[j]); di != dj {
				return di
			}
			a, b := cases.Fold().String(entries[i].Label), cases.Fold().String(entries[j].Label)
			if a == b {
				return entries[i].ID < entries[j].ID
			}
			return a < b
		})
		result = wire.Catalog{Revision: revision, Profiles: entries[min(offset, len(entries)) : min(offset, len(entries))+min(limit, len(entries)-min(offset, len(entries)))], Total: len(entries), Offset: offset, Limit: limit}
		return nil
	})
	return result, e
}

// profileFold compares text the way a person sees it: precomposed and case folded.
// Foundation's Process hands arguments over decomposed, while stored names may be either form.
func profileFold(value string) string { return cases.Fold().String(norm.NFC.String(value)) }

func profileAnyContains(values []string, needle string) bool {
	for _, value := range values {
		if strings.Contains(value, needle) {
			return true
		}
	}
	return false
}

// A project with this many workloads or fewer folds into the other-projects row.
const profileCollapseThreshold = 2
const maxProfileHierarchyRows = 100

type profileTotals struct{ workloads, groups, runs int }

func (t *profileTotals) add(summary wire.Profile) {
	t.workloads += summary.MemberCount
	t.groups++
	t.runs += summary.SuccessCount + summary.IncompleteCount
}

func profileProjectTotals(summaries []wire.Profile) map[string]*profileTotals {
	totals := map[string]*profileTotals{}
	for _, summary := range summaries {
		project := summary.Project
		if totals[project] == nil {
			totals[project] = &profileTotals{}
		}
		totals[project].add(summary)
	}
	return totals
}

// profileCollapsedProjects is the one rule for which projects fold together,
// shared by the hierarchy and by the filter that lists the folded set.
func profileCollapsedProjects(totals map[string]*profileTotals) map[string]bool {
	collapsed := map[string]bool{}
	for project, total := range totals {
		if total.workloads <= profileCollapseThreshold {
			collapsed[project] = true
		}
	}
	return collapsed
}

func profileHierarchyRow(project string, collapsed bool, summaries []wire.Profile) wire.HierarchyProject {
	total := &profileTotals{}
	byOperation := map[string]*profileTotals{}
	for _, summary := range summaries {
		operation := summary.Operation
		if byOperation[operation] == nil {
			byOperation[operation] = &profileTotals{}
		}
		byOperation[operation].add(summary)
		total.add(summary)
	}
	operations := []wire.HierarchyOperation{}
	for _, operation := range profileOperations {
		if t := byOperation[operation]; t != nil {
			operations = append(operations, wire.HierarchyOperation{Operation: operation, WorkloadCount: t.workloads, GroupCount: t.groups, RunCount: t.runs})
		}
	}
	sort.SliceStable(operations, func(i, j int) bool { return operations[i].WorkloadCount > operations[j].WorkloadCount })
	return wire.HierarchyProject{Project: project, Collapsed: collapsed, WorkloadCount: total.workloads, GroupCount: total.groups, RunCount: total.runs, Operations: operations}
}

// Hierarchy lists projects with their operations, busiest first, in at most
// limit rows including the other-projects row. Projects over the limit are
// counted in total but not listed. Counts describe the same
// groups the project and operation filters return.
func (s *ProfileStore) Hierarchy(limit int) (wire.Hierarchy, error) {
	if limit < 1 || limit > maxProfileHierarchyRows {
		return wire.Hierarchy{}, fmt.Errorf("Invalid workload project limit")
	}
	result := wire.Hierarchy{Projects: []wire.HierarchyProject{}, Limit: limit}
	if s.empty {
		return result, nil
	}
	e := s.connection(false, func(c profileSQL) error {
		revision, e := profileRevision(c)
		if e != nil {
			return e
		}
		profiles, groups, e := profileDataset(c)
		if e != nil {
			return e
		}
		byProject := map[string][]wire.Profile{}
		all := []wire.Profile{}
		for id, profile := range profiles {
			summary, e := profileSummary(profile, groups[id])
			if e != nil {
				return e
			}
			byProject[summary.Project] = append(byProject[summary.Project], summary)
			all = append(all, summary)
		}
		totals := profileProjectTotals(all)
		collapsed := profileCollapsedProjects(totals)
		rows, folded := []wire.HierarchyProject{}, []wire.Profile{}
		for project, summaries := range byProject {
			if collapsed[project] {
				folded = append(folded, summaries...)
			} else {
				rows = append(rows, profileHierarchyRow(project, false, summaries))
			}
		}
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].WorkloadCount != rows[j].WorkloadCount {
				return rows[i].WorkloadCount > rows[j].WorkloadCount
			}
			return rows[i].Project < rows[j].Project
		})
		total := len(rows)
		if len(folded) > 0 {
			other := profileHierarchyRow("Other projects", true, folded)
			other.ProjectCount = len(collapsed)
			rows = append(rows, other)
		}
		// The limit counts every row returned, and truncation drops the other-projects row first.
		rows = rows[:min(limit, len(rows))]
		result = wire.Hierarchy{Revision: revision, Projects: rows, Total: total, Limit: limit}
		return nil
	})
	return result, e
}

type ProfileDetailOptions struct {
	Family       string
	MemberOffset int
	MemberLimit  int
	MemberQuery  string
}

func (s *ProfileStore) Detail(id, machine string) (wire.Detail, error) {
	return s.Inspect(id, machine, ProfileDetailOptions{MemberLimit: 256})
}

func (s *ProfileStore) Inspect(id, machine string, options ProfileDetailOptions) (wire.Detail, error) {
	if e := profileID(id); e != nil {
		return wire.Detail{}, e
	}
	if options.Family != "" {
		if e := profileID(options.Family); e != nil {
			return wire.Detail{}, e
		}
		if options.MemberOffset != 0 || options.MemberQuery != "" {
			return wire.Detail{}, fmt.Errorf("Choose a workload or search group members separately")
		}
	}
	if options.MemberOffset < 0 || options.MemberLimit < 1 || options.MemberLimit > 256 || len([]rune(options.MemberQuery)) > 120 || !profilePrintable(options.MemberQuery) {
		return wire.Detail{}, fmt.Errorf("Invalid group member page or search")
	}
	if s.empty {
		return wire.Detail{}, fmt.Errorf("Workload profile was not found")
	}
	var result wire.Detail
	e := s.connection(false, func(c profileSQL) error {
		profiles, groups, e := profileDataset(c)
		if e != nil {
			return e
		}
		profile, group := profiles[id], groups[id]
		if profile == nil {
			return fmt.Errorf("Workload profile was not found; refresh the list")
		}
		summary, e := profileSummary(profile, group)
		if e != nil {
			return e
		}
		originalGroup := group
		if e = profileAnnotate(c, &summary, group.runs, machine); e != nil {
			return e
		}
		if options.Family != "" {
			filtered := &profileGroup{}
			for _, member := range group.members {
				if text(member["family"]) == options.Family {
					filtered.members = append(filtered.members, member)
				}
			}
			if len(filtered.members) != 1 {
				return fmt.Errorf("That workload does not belong to this group; refresh learning")
			}
			for _, row := range group.runs {
				if text(row["family"]) == options.Family {
					filtered.runs = append(filtered.runs, row)
				}
			}
			for _, row := range group.envelopes {
				if text(row["family"]) == options.Family {
					filtered.envelopes = append(filtered.envelopes, row)
				}
			}
			group = filtered
		}
		sort.Slice(group.members, func(i, j int) bool { return text(group.members[i]["family"]) < text(group.members[j]["family"]) })
		variants := map[string]*wire.Variant{}
		for _, row := range append(append([]Object{}, group.envelopes...), group.runs...) {
			key := text(row["family"]) + text(row["variant"])
			item := variants[key]
			if item == nil {
				item = &wire.Variant{ID: text(row["variant"]), Family: text(row["family"]), LastRunAt: new(0.0)}
				variants[key] = item
			}
			*item.LastRunAt = max(*item.LastRunAt, metric(row["sampled"]))
			item.PeakMemoryBytes = int64(max(float64(item.PeakMemoryBytes), metric(row["memory"])))
			item.PeakCPUCores = max(item.PeakCPUCores, metric(row["cpu"]))
			if success, exists := row["success"]; exists {
				if metric(success) == 1 {
					item.SuccessCount++
				} else {
					item.IncompleteCount++
				}
			}
		}
		variantList := []wire.Variant{}
		for _, v := range variants {
			variantList = append(variantList, *v)
		}
		sort.Slice(variantList, func(i, j int) bool {
			a, b := variantList[i], variantList[j]
			if *a.LastRunAt != *b.LastRunAt {
				return *a.LastRunAt > *b.LastRunAt
			}
			if a.Family != b.Family {
				return a.Family < b.Family
			}
			return a.ID < b.ID
		})
		sort.Slice(group.runs, func(i, j int) bool {
			a, b := group.runs[i], group.runs[j]
			if metric(a["sampled"]) != metric(b["sampled"]) {
				return metric(a["sampled"]) > metric(b["sampled"])
			}
			return text(a["token"]) < text(b["token"])
		})
		members, memberPage, e := profileMemberPage(group, options)
		if e != nil {
			return e
		}
		runs := []wire.Run{}
		for _, row := range group.runs[:min(30, len(group.runs))] {
			runs = append(runs, wire.Run{Features: profileTags(row), ID: text(row["token"]), Family: text(row["family"]), Variant: text(row["variant"]), Machine: text(row["machine"]), SampledAt: metric(row["sampled"]), MemoryBytes: int64(metric(row["memory"])), CPUCores: metric(row["cpu"]), CPUSeconds: metric(row["cpu_seconds"]), DurationSeconds: metric(row["duration"]), Success: metric(row["success"]) != 0})
		}
		pins, e := profilePins(c, id)
		if e != nil {
			return e
		}
		var prediction *wire.GroupPrediction
		local := []Object{}
		var hashedMachine *string
		if machine != "" {
			hashedMachine = new(profileDigest([]any{"machine-v1", machine}))
			for _, row := range originalGroup.runs {
				if text(row["machine"]) == *hashedMachine {
					local = append(local, row)
				}
			}
			estimate, e := profilePrediction(c, text(originalGroup.members[0]["family"]), "", profileDigest([]any{"group-estimate-v1", id}), *hashedMachine, nil)
			if e != nil {
				return e
			}
			if prediction, e = profileGroupPrediction(estimate); e != nil {
				return e
			}
		}
		revision, e := profileRevision(c)
		if e != nil {
			return e
		}
		findings := profileSignificance(local, pins)
		result = wire.Detail{Revision: revision, Profile: summary, Members: members, MemberPage: memberPage, Variants: variantList[:min(100, len(variantList))], Runs: runs, Significance: findings[:min(maxSignificance, len(findings))], Prediction: prediction, PredictionMachine: hashedMachine, Truncated: wire.Truncated{Members: memberPage.Total > len(members), Variants: len(variantList) > 100, Runs: len(group.runs) > 30}, InspectedFamily: options.Family}
		return nil
	})
	return result, e
}

// profileGroupPrediction reads the estimate's JSON back strictly, so a field the
// wire type lacks fails here instead of silently leaving the API.
func profileGroupPrediction(estimate Object) (*wire.GroupPrediction, error) {
	// "confident" gates extra jobs in the scheduler; the learning API does not publish it.
	estimate = maps.Clone(estimate)
	delete(estimate, "confident")
	data, e := json.Marshal(estimate)
	if e != nil {
		return nil, e
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var result wire.GroupPrediction
	if e = decoder.Decode(&result); e != nil {
		return nil, e
	}
	return &result, nil
}

// profileTags is a stored run's features, empty when none were recorded.
func profileTags(row Object) []string {
	if list, known := row["features"].([]string); known {
		return slices.Clone(list)
	}
	return []string{}
}

func profileMemberPage(group *profileGroup, options ProfileDetailOptions) ([]wire.Member, wire.MemberPage, error) {
	byFamily := map[string]*profileGroup{}
	for _, member := range group.members {
		byFamily[text(member["family"])] = &profileGroup{members: []Object{member}}
	}
	for _, row := range group.runs {
		family := text(row["family"])
		byFamily[family].runs = append(byFamily[family].runs, row)
	}
	for _, row := range group.envelopes {
		family := text(row["family"])
		byFamily[family].envelopes = append(byFamily[family].envelopes, row)
	}
	needle := strings.TrimSpace(profileFold(options.MemberQuery))
	matching := []Object{}
	for _, member := range group.members {
		if needle == "" || strings.Contains(profileFold(strings.Join([]string{profileLabel(text(member["family"]), member), text(member["project"]), text(member["executable"]), text(member["family"])}, " ")), needle) {
			matching = append(matching, member)
		}
	}
	start := min(options.MemberOffset, len(matching))
	end := start + min(options.MemberLimit, len(matching)-start)
	result := []wire.Member{}
	for _, member := range matching[start:end] {
		family := text(member["family"])
		summary, e := profileSummary(Object{"id": family}, byFamily[family])
		if e != nil {
			return nil, wire.MemberPage{}, e
		}
		measurements := wire.Measurements{VariantCount: summary.VariantCount, SuccessCount: summary.SuccessCount, IncompleteCount: summary.IncompleteCount, PeakMemoryBytes: summary.PeakMemoryBytes, PeakCPUCores: summary.PeakCPUCores, LastRunAt: summary.LastRunAt}
		// A member's features are its latest run's; the cache state is per run.
		var latest Object
		for _, row := range byFamily[family].runs {
			if _, known := row["features"].([]string); known && (latest == nil || metric(row["sampled"]) > metric(latest["sampled"])) {
				latest = row
			}
		}
		features := slices.DeleteFunc(profileTags(latest), func(name string) bool { return strings.HasPrefix(name, "cache:") })
		result = append(result, wire.Member{Features: features, Operation: profileDefault(text(member["learningOperation"])), Tool: profileDefault(text(member["learningTool"])), Family: family, Label: profileLabel(family, member), Project: text(member["project"]), Executable: text(member["executable"]), Measurements: measurements})
	}
	return result, wire.MemberPage{Total: len(matching), Offset: options.MemberOffset, Limit: options.MemberLimit, Query: options.MemberQuery}, nil
}
func profileExpectedRevision(c profileSQL, revision int) error {
	if revision < 0 {
		return fmt.Errorf("Invalid expected learning revision")
	}
	current, e := profileRevision(c)
	if e != nil {
		return e
	}
	if current != revision {
		return fmt.Errorf("Learning changed since you opened it; refresh before saving")
	}
	return nil
}
func profileChanged(c profileSQL) error {
	// Pins of a merged or evicted group go with it.
	if e := profileExec(c, "DELETE FROM learning_pins WHERE profile NOT IN (SELECT id FROM learning_profiles)"); e != nil {
		return e
	}
	return profileExec(c, "UPDATE learning_state SET revision=revision+1 WHERE id=1")
}
func profileEditable(c profileSQL, id string) (Object, *profileGroup, error) {
	if e := profileID(id); e != nil {
		return nil, nil, e
	}
	profiles, groups, e := profileDataset(c)
	if e != nil {
		return nil, nil, e
	}
	profile, group := profiles[id], groups[id]
	if profile == nil {
		return nil, nil, fmt.Errorf("Workload profile was not found; refresh the list")
	}
	for _, member := range group.members {
		family := text(member["family"])
		if _, e = profileRegister(c, family, nil, true); e != nil {
			return nil, nil, e
		}
		// A family that only had runs is a member now, and every member is classified.
		legacy := profileValidLegacy(Object{"scope": member["learningScope"], "kind": member["learningKind"]})
		if e = profileStoreClass(c, family, profileBackfillClass(member, text(legacy["kind"]), text(legacy["scope"]), &profileHistory{})); e != nil {
			return nil, nil, e
		}
	}
	return profile, group, nil
}
func (s *ProfileStore) Edit(id string, revision int, label string, memoryFloor, cpuFloor any) error {
	if _, e := profileText(label, "profile label", false, 120, false); e != nil {
		return e
	}
	if memoryFloor != nil {
		n, ok := integer(memoryFloor)
		if !ok || n <= 0 || n > 1<<50 {
			return fmt.Errorf("Minimum memory must be a positive integer no greater than 2^50 bytes")
		}
		memoryFloor = n
	}
	if cpuFloor != nil {
		n, e := profileNumber(cpuFloor, "minimumCpuCores")
		if e != nil || n <= 0 || n > 1024 {
			return fmt.Errorf("Minimum CPU must be greater than zero and no greater than 1024 cores")
		}
		cpuFloor = n
	}
	return s.connection(true, func(c profileSQL) error {
		if e := profileExpectedRevision(c, revision); e != nil {
			return e
		}
		if _, _, e := profileEditable(c, id); e != nil {
			return e
		}
		if e := profileExec(c, "UPDATE learning_profiles SET label=?,memory_floor=?,cpu_floor=?,pinned=1,updated=? WHERE id=?", label, memoryFloor, cpuFloor, resourceNow(), id); e != nil {
			return e
		}
		return profileChanged(c)
	})
}
func (s *ProfileStore) Merge(id, target string, revision int) error {
	if e := profileID(id); e != nil {
		return e
	}
	if e := profileID(target); e != nil {
		return e
	}
	if id == target {
		return fmt.Errorf("Choose a different profile to share learning with")
	}
	return s.connection(true, func(c profileSQL) error {
		if e := profileExpectedRevision(c, revision); e != nil {
			return e
		}
		source, _, e := profileEditable(c, id)
		if e != nil {
			return e
		}
		destination, group, e := profileEditable(c, target)
		if e != nil {
			return e
		}
		if e = profileExec(c, "UPDATE learning_members SET profile=? WHERE profile=?", target, id); e != nil {
			return e
		}
		memory, cpu := max(metric(source["memory_floor"]), metric(destination["memory_floor"])), max(metric(source["cpu_floor"]), metric(destination["cpu_floor"]))
		var memoryValue, cpuValue any
		if memory > 0 {
			memoryValue = int64(memory)
		}
		if cpu > 0 {
			cpuValue = cpu
		}
		ignore := 0
		if metric(source["ignore_legacy"]) != 0 && metric(destination["ignore_legacy"]) != 0 {
			ignore = 1
		}
		if e = profileExec(c, "UPDATE learning_profiles SET label=?,memory_floor=?,cpu_floor=?,ignore_legacy=?,pinned=1,updated=? WHERE id=?", profileGroupLabel(destination, group.members), memoryValue, cpuValue, ignore, resourceNow(), target); e != nil {
			return e
		}
		if e = profileExec(c, "DELETE FROM learning_profiles WHERE id=?", id); e != nil {
			return e
		}
		return profileChanged(c)
	})
}
func (s *ProfileStore) Split(id, family string, revision int) (string, error) {
	if e := profileID(family); e != nil {
		return "", e
	}
	newID := ""
	e := s.connection(true, func(c profileSQL) error {
		if e := profileExpectedRevision(c, revision); e != nil {
			return e
		}
		source, group, e := profileEditable(c, id)
		if e != nil {
			return e
		}
		found := false
		for _, member := range group.members {
			found = found || text(member["family"]) == family
		}
		if !found {
			return fmt.Errorf("That job family does not belong to this profile")
		}
		if len(group.members) < 2 {
			return fmt.Errorf("This job family already has an independent profile")
		}
		newID = family
		existing, e := profileRow(c, "SELECT 1 FROM learning_profiles WHERE id=?", newID)
		if e != nil {
			return e
		}
		if existing != nil {
			newID = profileDigest([]any{"profile-v1", family, token()})
		}
		if e = profileExec(c, "INSERT INTO learning_profiles VALUES (?,?,?,?,1,?,?)", newID, nil, source["memory_floor"], source["cpu_floor"], source["ignore_legacy"], resourceNow()); e != nil {
			return e
		}
		if e = profileExec(c, "UPDATE learning_members SET profile=? WHERE family=?", newID, family); e != nil {
			return e
		}
		if e = profileExec(c, "UPDATE learning_profiles SET pinned=1,updated=? WHERE id=?", resourceNow(), id); e != nil {
			return e
		}
		return profileChanged(c)
	})
	return newID, e
}
func (s *ProfileStore) Reset(id string, revision int) error {
	return s.connection(true, func(c profileSQL) error {
		if e := profileExpectedRevision(c, revision); e != nil {
			return e
		}
		_, group, e := profileEditable(c, id)
		if e != nil {
			return e
		}
		for _, member := range group.members {
			for _, table := range []string{"runs", "envelopes", "learning_retained"} {
				if e = profileExec(c, "DELETE FROM "+table+" WHERE family=?", member["family"]); e != nil {
					return e
				}
			}
			if e = profileExec(c, "INSERT INTO learning_resets VALUES (?,?) ON CONFLICT(family) DO UPDATE SET sampled=MAX(sampled,excluded.sampled)", member["family"], resourceNow()); e != nil {
				return e
			}
		}
		if e = profileExec(c, "UPDATE learning_profiles SET ignore_legacy=1,pinned=1,updated=? WHERE id=?", resourceNow(), id); e != nil {
			return e
		}
		return profileChanged(c)
	})
}
