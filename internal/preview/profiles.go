package preview

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Dunky13/agent-job-queue/internal/policy"
	"github.com/Dunky13/agent-job-queue/internal/wire"
	"github.com/Dunky13/agent-job-queue/native/tests/fixtures"
)

// The preview's learning data is the Go producers' golden output, so it cannot
// drift from the wire types. Corrections only move groups and workloads around
// enough to show their result; the backend's rules are tested in the backend.

type fakeLearning struct {
	catalog wire.Catalog
	details map[string]*wire.Detail
}

func golden[T any](name string) (value T) {
	data, err := fixtures.Files.ReadFile(name)
	if err == nil {
		err = fixtureValue(data, &value)
	}
	if err != nil {
		panic(err) // An embedded fixture that no longer matches its wire type is a build defect.
	}
	return value
}

func derived(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, ":")))
	return hex.EncodeToString(sum[:])
}

func newLearning() fakeLearning {
	learning := fakeLearning{catalog: golden[wire.Catalog]("learning-catalog.json"), details: map[string]*wire.Detail{}}
	// The significance scenario adds the one group with parameter findings.
	captured := []wire.Detail{golden[wire.Detail]("learning-detail.json"), golden[wire.Detail]("learning-significance.json")}
	learning.catalog.Profiles = append(learning.catalog.Profiles, captured[1].Profile)
	for _, profile := range learning.catalog.Profiles {
		// A group without a captured detail lists one stand-in workload per member.
		detail := &wire.Detail{Profile: profile, Members: []wire.Member{}, Variants: []wire.Variant{}, Runs: []wire.Run{}, Significance: []wire.Significance{},
			ControllerAppliedRevision: learning.catalog.ControllerAppliedRevision, ControllerStatus: learning.catalog.ControllerStatus}
		for index := range profile.MemberCount {
			detail.Members = append(detail.Members, wire.Member{Family: derived(profile.ID, strconv.Itoa(index)), Label: fmt.Sprintf("%s %d", profile.Label, index+1),
				Project: profile.Project, Operation: profile.Operation, Tool: profile.Tool, Executable: profile.Tool, Features: []string{}})
		}
		learning.details[profile.ID] = detail
	}
	for _, detail := range captured {
		id := detail.Profile.ID
		detail.ControllerAppliedRevision = learning.catalog.ControllerAppliedRevision
		detail.Profile.MemberCount = len(detail.Members)
		learning.details[id] = &detail
		learning.sync(id)
	}
	learning.catalog.Total = len(learning.catalog.Profiles)
	return learning
}

// sync copies a group's detail summary back into its catalog row, and drops an
// emptied group.
func (l *fakeLearning) sync(id string) {
	index := slices.IndexFunc(l.catalog.Profiles, func(profile wire.Profile) bool { return profile.ID == id })
	detail := l.details[id]
	detail.Profile.MemberCount = len(detail.Members)
	switch {
	case len(detail.Members) == 0:
		delete(l.details, id)
		l.catalog.Profiles = slices.Delete(l.catalog.Profiles, index, index+1)
	case index < 0:
		l.catalog.Profiles = append(l.catalog.Profiles, detail.Profile)
	default:
		l.catalog.Profiles[index] = detail.Profile
	}
	l.catalog.Total = len(l.catalog.Profiles)
}

// options reads "--name value" pairs; a flag without a value maps to "true".
func options(arguments []string) map[string]string {
	result := map[string]string{}
	for index := 0; index < len(arguments); index++ {
		switch name := arguments[index]; name {
		case "--json":
		case "--significant":
			result[name] = "true"
		default:
			if index+1 < len(arguments) {
				index++
				result[name] = arguments[index]
			}
		}
	}
	return result
}

func (l *fakeLearning) list(filters map[string]string) wire.Catalog {
	result := l.catalog
	result.Offset, _ = strconv.Atoi(filters["--offset"])
	result.Limit, _ = strconv.Atoi(filters["--limit"])
	matching := []wire.Profile{}
	for _, profile := range l.catalog.Profiles {
		if differs(filters["--project"], profile.Project) || differs(filters["--tool"], profile.Tool) || differs(filters["--confidence"], profile.Confidence) ||
			filters["--significant"] != "" && len(profile.SignificantFeatures) == 0 ||
			!strings.Contains(strings.ToLower(profile.Label+" "+profile.Project), strings.ToLower(filters["--query"])) {
			continue
		}
		matching = append(matching, profile)
	}
	result.Total = len(matching)
	start := min(result.Offset, len(matching))
	result.Profiles = matching[start:min(start+result.Limit, len(matching))]
	return policy.Catalog(result)
}

func differs(wanted, value string) bool { return wanted != "" && wanted != value }

func (l *fakeLearning) show(id string, filters map[string]string) (wire.Detail, error) {
	detail, exists := l.details[id]
	if !exists {
		return wire.Detail{}, errors.New("Workload profile no longer exists; refresh learning")
	}
	result := *detail
	offset, _ := strconv.Atoi(filters["--members-offset"])
	query := filters["--members-query"]
	matching := slices.DeleteFunc(slices.Clone(detail.Members), func(member wire.Member) bool {
		return !strings.Contains(strings.ToLower(member.Label), strings.ToLower(query))
	})
	start := min(offset, len(matching))
	result.Members = matching[start:min(start+256, len(matching))]
	result.MemberPage = wire.MemberPage{Limit: 256, Offset: offset, Query: query, Total: len(matching)}
	result.Revision = l.catalog.Revision
	return policy.Detail(result), nil
}

// take moves the named workloads out of a group, with their variants and runs.
func (l *fakeLearning) take(id string, families []string, into *wire.Detail) {
	source := l.details[id]
	chosen := func(family string) bool { return slices.Contains(families, family) }
	for _, member := range source.Members {
		if chosen(member.Family) {
			into.Members = append(into.Members, member)
		}
	}
	for _, variant := range source.Variants {
		if chosen(variant.Family) {
			into.Variants = append(into.Variants, variant)
		}
	}
	for _, run := range source.Runs {
		if chosen(run.Family) {
			into.Runs = append(into.Runs, run)
		}
	}
	source.Members = slices.DeleteFunc(slices.Clone(source.Members), func(member wire.Member) bool { return chosen(member.Family) })
	source.Variants = slices.DeleteFunc(slices.Clone(source.Variants), func(variant wire.Variant) bool { return chosen(variant.Family) })
	source.Runs = slices.DeleteFunc(slices.Clone(source.Runs), func(run wire.Run) bool { return chosen(run.Family) })
	l.sync(id)
}

func (l *fakeLearning) correct(action, id string, input []byte) (wire.Detail, error) {
	var change struct {
		Revision         int      `json:"revision"`
		Label            string   `json:"label"`
		MemoryFloorBytes *int64   `json:"memoryFloorBytes"`
		CPUFloorCores    *float64 `json:"cpuFloorCores"`
		Family           string   `json:"family"`
		ProfileIDs       []string `json:"profileIds"`
		Families         []string `json:"families"`
		Confirm          bool     `json:"confirm"`
	}
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&change); err != nil {
		return wire.Detail{}, err
	}
	detail, exists := l.details[id]
	if !exists || change.Revision != l.catalog.Revision {
		return wire.Detail{}, errors.New("Learning changed; refresh before saving corrections")
	}
	switch action {
	case "edit":
		detail.Profile.Label, detail.Profile.MemoryFloorBytes, detail.Profile.CPUFloorCores = change.Label, change.MemoryFloorBytes, change.CPUFloorCores
		l.sync(id)
	case "reset":
		detail.Runs, detail.Variants = []wire.Run{}, []wire.Variant{}
		detail.Profile.SuccessCount, detail.Profile.IncompleteCount, detail.Profile.VariantCount = 0, 0, 0
		detail.Profile.PeakMemoryBytes, detail.Profile.PeakCPUCores, detail.Profile.LastRunAt = 0, 0, nil
		l.sync(id)
	case "split":
		index := slices.IndexFunc(detail.Members, func(member wire.Member) bool { return member.Family == change.Family })
		if index < 0 {
			return wire.Detail{}, errors.New("That workload does not belong to this group")
		}
		separate := *detail
		separate.Profile.ID, separate.Profile.Label = derived(id, change.Family), detail.Members[index].Label
		separate.Members, separate.Variants, separate.Runs, separate.Significance = []wire.Member{}, []wire.Variant{}, []wire.Run{}, []wire.Significance{}
		separate.Profile.SignificantFeatures = []string{}
		id = separate.Profile.ID
		l.details[id] = &separate
		l.take(detail.Profile.ID, []string{change.Family}, &separate)
		l.sync(id)
	case "combine":
		moves := map[string][]string{}
		for _, source := range change.ProfileIDs {
			if other, known := l.details[source]; known && source != id {
				for _, member := range other.Members {
					moves[source] = append(moves[source], member.Family)
				}
			} else {
				return wire.Detail{}, errors.New("Invalid selected source group")
			}
		}
		for _, family := range change.Families {
			for source, other := range l.details {
				if source != id && slices.ContainsFunc(other.Members, func(member wire.Member) bool { return member.Family == family }) {
					moves[source] = append(moves[source], family)
				}
			}
		}
		if len(moves) == 0 {
			return wire.Detail{}, errors.New("No merge sources were selected")
		}
		for source, families := range moves {
			l.take(source, families, detail)
		}
		l.sync(id)
	default:
		return wire.Detail{}, errors.New("Unknown fixture profile action")
	}
	l.catalog.Revision++
	result, err := l.show(id, nil)
	if err == nil {
		result.Message = policy.LearningMessage(action, "")
	}
	return result, err
}
