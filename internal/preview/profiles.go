package preview

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Dunky13/agent-job-queue/internal/wire"
)

const previewControllerStatus = "Waiting for next fresh pass"

func previewController() *int { return new(3) }

func learningProfiles() map[string]*wire.Detail {
	detail := func(id, label, project, operation string, families []string) *wire.Detail {
		members := make([]wire.Member, 0, len(families))
		for index, family := range families {
			var measurements wire.Measurements
			if index == 0 {
				measurements = wire.Measurements{VariantCount: 1, SuccessCount: 5, IncompleteCount: 1, PeakMemoryBytes: 1610612736, PeakCPUCores: 1.5, LastRunAt: new(1792404000.0)}
			}
			members = append(members, wire.Member{Family: family, Label: fmt.Sprintf("%s task %d", label, index+1), Project: project, Executable: "go", Features: []string{"scope:all"}, Operation: operation, Tool: "go", Measurements: measurements})
		}
		return &wire.Detail{
			Revision: 4,
			Profile:  wire.Profile{ID: id, Label: label, Project: project, Operation: operation, Tool: "go", Confidence: "unknown", SignificantFeatures: []string{}, MemberCount: len(members), VariantCount: 1, SuccessCount: 5, IncompleteCount: 1, PeakMemoryBytes: 1610612736, PeakCPUCores: 1.5, LastRunAt: new(1792404000.0)},
			Members:  members, ControllerAppliedRevision: previewController(), ControllerStatus: previewControllerStatus,
			Variants:          []wire.Variant{{ID: strings.Repeat("f", 64), Family: families[0], SuccessCount: 5, IncompleteCount: 1, LastRunAt: new(1792404000.0), PeakMemoryBytes: 1610612736, PeakCPUCores: 1.5}},
			Runs:              []wire.Run{{ID: strings.Repeat("9", 64), Family: families[0], Variant: strings.Repeat("f", 64), Machine: strings.Repeat("2", 64), SampledAt: 1792404000, MemoryBytes: 1610612736, CPUCores: 1.5, CPUSeconds: 20, DurationSeconds: 15, Features: []string{"scope:all"}}},
			Significance:      []wire.Significance{},
			Prediction:        &wire.GroupPrediction{MemoryBytes: 2147483648, CPUCores: 2, DurationSeconds: new(60.0), Confidence: "unknown", Source: "family"},
			PredictionMachine: new(strings.Repeat("2", 64)),
		}
	}
	profiles := map[string]*wire.Detail{
		strings.Repeat("a", 64): detail(strings.Repeat("a", 64), "Browser tests", "Sample app", "browser-tests", []string{strings.Repeat("c", 64), strings.Repeat("d", 64)}),
		strings.Repeat("b", 64): detail(strings.Repeat("b", 64), "Client build", "Sample app", "build", []string{strings.Repeat("e", 64)}),
	}
	// Two projects with several operations each, plus two small projects that fold into the other-projects row.
	next := 0
	for _, group := range []struct {
		label, project, operation string
		families                  int
	}{
		{"Unit tests", "Sample app", "tests", 3}, {"Component tests", "Sample app", "tests", 2}, {"Lint", "Sample app", "lint", 1}, {"Race tests", "Sample app", "race-tests", 2},
		{"API tests", "Sample service", "tests", 3}, {"Service build", "Sample service", "build", 2}, {"Integration tests", "Sample service", "full-tests", 2},
		{"Dependency update", "Sample service", "dependencies", 1}, {"Static checks", "Sample service", "checks", 1}, {"Service helper", "Sample service", "other", 1},
		{"Docs build", "Docs site", "build", 1}, {"Script tests", "Tooling scripts", "tests", 1},
	} {
		next++
		families := make([]string, group.families)
		for index := range families {
			families[index] = fmt.Sprintf("%064x", 0x10000+next*8+index)
		}
		id := fmt.Sprintf("%064x", 0x20000+next)
		profiles[id] = detail(id, group.label, group.project, group.operation, families)
	}
	return profiles
}

var previewOperations = []string{"tests", "browser-tests", "native-tests", "race-tests", "full-tests", "build", "lint", "typecheck", "dependencies", "benchmark", "checks", "other"}

type previewCounts struct{ workloads, groups, runs int }

func (c *previewCounts) add(profile wire.Profile) {
	c.workloads += profile.MemberCount
	c.runs += profile.SuccessCount + profile.IncompleteCount
	c.groups++
}

func previewOr(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

// previewFolded mirrors the backend rule: a project with two workloads or fewer joins the other-projects row.
func previewFolded(profiles []wire.Profile) map[string]bool {
	totals := map[string]*previewCounts{}
	for _, profile := range profiles {
		project := previewOr(profile.Project, "Unknown project")
		if totals[project] == nil {
			totals[project] = &previewCounts{}
		}
		totals[project].add(profile)
	}
	folded := map[string]bool{}
	for project, total := range totals {
		folded[project] = total.workloads <= 2
	}
	return folded
}

func (q *fakeQueue) listProfiles(arguments []string) (any, error) {
	offset, limit, query, project, operation := 0, 100, "", "", ""
	var other, hierarchy bool
	seen := map[string]bool{}
	for index := 0; index < len(arguments); index++ {
		flag := arguments[index]
		seen[flag] = true
		switch flag {
		case "--json":
		case "--other-projects":
			other = true
		case "--hierarchy":
			hierarchy = true
		case "--offset", "--limit", "--query", "--project", "--operation":
			if index+1 >= len(arguments) {
				return nil, errors.New("Missing fixture profile filter value")
			}
			index++
			value := arguments[index]
			var err error
			switch flag {
			case "--offset":
				offset, err = strconv.Atoi(value)
			case "--limit":
				limit, err = strconv.Atoi(value)
			case "--query":
				query = strings.ToLower(value)
			case "--project":
				project = value
			case "--operation":
				if !slices.Contains(previewOperations, value) {
					err = errors.New("Invalid profile filter")
				}
				operation = value
			}
			if err != nil || offset < 0 || limit < 1 || limit > 100 {
				return nil, errors.New("Invalid profile pagination or filter")
			}
		default:
			return nil, errors.New("Unknown profile option")
		}
	}
	if other && seen["--project"] {
		return nil, errors.New("Invalid profile filter combination")
	}
	for flag := range seen {
		if hierarchy && !slices.Contains([]string{"--hierarchy", "--limit", "--json"}, flag) {
			return nil, errors.New("The project hierarchy takes only a limit")
		}
	}
	ids := make([]string, 0, len(q.profiles))
	for id := range q.profiles {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	all := make([]wire.Profile, 0, len(ids))
	memberProjects := map[string]string{}
	for _, id := range ids {
		all = append(all, q.profiles[id].Profile)
		for _, member := range q.profiles[id].Members {
			memberProjects[id] += " " + strings.ToLower(member.Project)
		}
	}
	if hierarchy {
		return q.hierarchy(all, limit), nil
	}
	folded := previewFolded(all)
	profiles := []wire.Profile{}
	for _, profile := range all {
		name := previewOr(profile.Project, "Unknown project")
		if project != "" && name != project || operation != "" && previewOr(profile.Operation, "other") != operation || other && !folded[name] || !strings.Contains(strings.ToLower(profile.Label)+memberProjects[profile.ID], query) {
			continue
		}
		profiles = append(profiles, profile)
	}
	total := len(profiles)
	start := min(offset, total)
	end := min(start+limit, total)
	return wire.Catalog{Revision: q.profileRevision, Profiles: profiles[start:end], Total: total, Offset: offset, Limit: limit, ControllerAppliedRevision: previewController(), ControllerStatus: previewControllerStatus}, nil
}

func (q *fakeQueue) hierarchy(all []wire.Profile, limit int) wire.Hierarchy {
	folded := previewFolded(all)
	byProject := map[string][]wire.Profile{}
	var foldedProfiles []wire.Profile
	for _, profile := range all {
		name := previewOr(profile.Project, "Unknown project")
		if folded[name] {
			foldedProfiles = append(foldedProfiles, profile)
		} else {
			byProject[name] = append(byProject[name], profile)
		}
	}
	row := func(project string, collapsed bool, profiles []wire.Profile) wire.HierarchyProject {
		total, byOperation := previewCounts{}, map[string]*previewCounts{}
		for _, profile := range profiles {
			operation := previewOr(profile.Operation, "other")
			if byOperation[operation] == nil {
				byOperation[operation] = &previewCounts{}
			}
			byOperation[operation].add(profile)
			total.add(profile)
		}
		operations := make([]wire.HierarchyOperation, 0, len(byOperation))
		for _, operation := range previewOperations {
			if counts := byOperation[operation]; counts != nil {
				operations = append(operations, wire.HierarchyOperation{Operation: operation, WorkloadCount: counts.workloads, GroupCount: counts.groups, RunCount: counts.runs})
			}
		}
		slices.SortStableFunc(operations, func(a, b wire.HierarchyOperation) int { return b.WorkloadCount - a.WorkloadCount })
		return wire.HierarchyProject{Project: project, Collapsed: collapsed, WorkloadCount: total.workloads, GroupCount: total.groups, RunCount: total.runs, Operations: operations}
	}
	rows := make([]wire.HierarchyProject, 0, len(byProject)+1)
	for project, profiles := range byProject {
		rows = append(rows, row(project, false, profiles))
	}
	slices.SortFunc(rows, func(a, b wire.HierarchyProject) int {
		if a.WorkloadCount != b.WorkloadCount {
			return b.WorkloadCount - a.WorkloadCount
		}
		return strings.Compare(a.Project, b.Project)
	})
	total := len(rows)
	if len(foldedProfiles) > 0 {
		other := row("Other projects", true, foldedProfiles)
		for _, isFolded := range folded {
			if isFolded {
				other.ProjectCount++
			}
		}
		rows = append(rows, other)
	}
	return wire.Hierarchy{Revision: q.profileRevision, Projects: rows[:min(limit, len(rows))], Total: total, Limit: limit, ControllerAppliedRevision: previewController(), ControllerStatus: previewControllerStatus}
}

// profilesCall answers the `profiles` commands with a wire.Catalog,
// wire.Hierarchy or wire.Detail.
func (q *fakeQueue) profilesCall(arguments []string, input []byte) (any, error) {
	action := arguments[1]
	if action == "list" {
		return q.listProfiles(arguments[2:])
	}
	id := arguments[2]
	detail, ok := q.profiles[id]
	if !ok {
		return nil, errors.New("Workload profile no longer exists; refresh learning")
	}
	if action == "show" {
		result, err := inspectProfile(detail, arguments[3:])
		if err != nil {
			return nil, err
		}
		result.Revision = q.profileRevision
		return result, nil
	}
	var value map[string]any
	if err := json.Unmarshal(input, &value); err != nil {
		return nil, err
	}
	if value["revision"] != float64(q.profileRevision) {
		return nil, errors.New("Learning changed; refresh before saving corrections")
	}
	if action == "combine" {
		return q.combineProfiles(id, value, arguments)
	}
	q.events = append(q.events, append([]string(nil), arguments...))
	profile := &detail.Profile
	switch action {
	case "edit":
		var edit struct {
			Label            string   `json:"label"`
			MemoryFloorBytes *int64   `json:"memoryFloorBytes"`
			CPUFloorCores    *float64 `json:"cpuFloorCores"`
		}
		if err := json.Unmarshal(input, &edit); err != nil {
			return nil, err
		}
		profile.Label, profile.MemoryFloorBytes, profile.CPUFloorCores = edit.Label, edit.MemoryFloorBytes, edit.CPUFloorCores
	case "reset":
		detail.Runs = []wire.Run{}
		detail.Variants = []wire.Variant{}
		profile.SuccessCount, profile.IncompleteCount, profile.VariantCount, profile.PeakMemoryBytes, profile.PeakCPUCores, profile.LastRunAt = 0, 0, 0, 0, 0, nil
		for index := range detail.Members {
			detail.Members[index].Measurements = wire.Measurements{}
		}
	case "merge":
		targetID, _ := value["targetId"].(string)
		target, exists := q.profiles[targetID]
		if !exists {
			return nil, errors.New("Fixture merge target no longer exists")
		}
		target.Members = append(target.Members, detail.Members...)
		target.Variants = append(target.Variants, detail.Variants...)
		target.Runs = append(target.Runs, detail.Runs...)
		retainProfileMembers(target)
		target.Profile.MemberCount = len(target.Members)
		delete(q.profiles, id)
		detail = target
	case "split":
		index := slices.IndexFunc(detail.Members, func(member wire.Member) bool { return member.Family == value["family"] })
		if index < 0 {
			return nil, errors.New("Fixture member no longer exists")
		}
		member := detail.Members[index]
		separate := clone(detail)
		detail.Members = slices.Delete(detail.Members, index, index+1)
		profile.MemberCount = len(detail.Members)
		separate.Profile.ID = strings.Repeat("3", 64)
		separate.Profile.Label = member.Label
		separate.Profile.MemberCount = 1
		separate.Members = []wire.Member{member}
		retainProfileMembers(detail)
		retainProfileMembers(separate)
		q.profiles[strings.Repeat("3", 64)] = separate
		detail = separate
	default:
		return nil, errors.New("Unknown fixture profile action")
	}
	q.profileRevision++
	result, err := inspectProfile(detail, nil)
	if err != nil {
		return nil, err
	}
	result.Revision = q.profileRevision
	return result, nil
}

func inspectProfile(detail *wire.Detail, arguments []string) (wire.Detail, error) {
	result := *clone(detail)
	family, query, offset, limit := "", "", 0, 256
	for i := 0; i < len(arguments); i++ {
		key := arguments[i]
		if key == "--json" {
			continue
		}
		i++
		if i >= len(arguments) {
			return wire.Detail{}, errors.New("Missing fixture inspection value")
		}
		switch key {
		case "--family":
			family = arguments[i]
		case "--members-query":
			query = arguments[i]
		case "--members-offset":
			offset, _ = strconv.Atoi(arguments[i])
		case "--members-limit":
			limit, _ = strconv.Atoi(arguments[i])
		default:
			return wire.Detail{}, errors.New("Unknown fixture inspection option")
		}
	}
	if offset < 0 || limit < 1 || limit > 256 {
		return wire.Detail{}, errors.New("Invalid fixture member page")
	}
	matching := []wire.Member{}
	for _, member := range result.Members {
		if family != "" && member.Family != family {
			continue
		}
		if family != "" || query == "" || strings.Contains(strings.ToLower(fmt.Sprint(member.Label, " ", member.Project, " ", member.Executable, " ", member.Family)), strings.ToLower(query)) {
			matching = append(matching, member)
		}
	}
	if family != "" {
		if len(matching) != 1 {
			return wire.Detail{}, errors.New("That workload does not belong to this group")
		}
		result.InspectedFamily = family
	}
	start := min(offset, len(matching))
	end := start + min(limit, len(matching)-start)
	result.Members = matching[start:end]
	result.MemberPage = wire.MemberPage{Total: len(matching), Offset: offset, Limit: limit, Query: query}
	result.Truncated.Members = len(matching) > end-start
	if family != "" {
		result.Variants = slices.DeleteFunc(result.Variants, func(row wire.Variant) bool { return row.Family != family })
		result.Runs = slices.DeleteFunc(result.Runs, func(row wire.Run) bool { return row.Family != family })
	}
	result.Truncated.Variants, result.Truncated.Runs = len(result.Variants) > 100, len(result.Runs) > 30
	result.Variants, result.Runs = result.Variants[:min(100, len(result.Variants))], result.Runs[:min(30, len(result.Runs))]
	return result, nil
}

// retainProfileMembers drops variants and runs of families the group no longer
// holds, then recomputes the group totals from its members.
func retainProfileMembers(detail *wire.Detail) {
	families := map[string]bool{}
	for _, member := range detail.Members {
		families[member.Family] = true
	}
	detail.Variants = slices.DeleteFunc(detail.Variants, func(row wire.Variant) bool { return !families[row.Family] })
	detail.Runs = slices.DeleteFunc(detail.Runs, func(row wire.Run) bool { return !families[row.Family] })
	profile := &detail.Profile
	profile.VariantCount, profile.SuccessCount, profile.IncompleteCount, profile.PeakMemoryBytes, profile.PeakCPUCores, profile.LastRunAt = 0, 0, 0, 0, 0, nil
	for _, member := range detail.Members {
		measurements := member.Measurements
		profile.VariantCount += measurements.VariantCount
		profile.SuccessCount += measurements.SuccessCount
		profile.IncompleteCount += measurements.IncompleteCount
		profile.PeakMemoryBytes = max(profile.PeakMemoryBytes, measurements.PeakMemoryBytes)
		profile.PeakCPUCores = max(profile.PeakCPUCores, measurements.PeakCPUCores)
		if measurements.LastRunAt != nil && *measurements.LastRunAt > valueOf(profile.LastRunAt) {
			profile.LastRunAt = measurements.LastRunAt
		}
	}
}

func valueOf[T any](p *T) (v T) {
	if p != nil {
		v = *p
	}
	return
}

func orEmpty[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}
