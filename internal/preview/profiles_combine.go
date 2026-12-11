package preview

import (
	"errors"
	"slices"

	"github.com/Dunky13/agent-job-queue/internal/wire"
)

func (q *fakeQueue) combineProfiles(targetID string, value map[string]any, arguments []string) (any, error) {
	profiles := clone(q.profiles)
	destination, exists := profiles[targetID]
	if !exists {
		return nil, errors.New("Destination group no longer exists")
	}
	owners := map[string]string{}
	for id, detail := range profiles {
		for _, member := range detail.Members {
			owners[member.Family] = id
		}
	}
	groupIDs, err := fixtureSelectionIDs(value["profileIds"])
	if err != nil {
		return nil, err
	}
	familyIDs, err := fixtureSelectionIDs(value["families"])
	if err != nil {
		return nil, err
	}
	if len(groupIDs)+len(familyIDs) < 1 || len(groupIDs)+len(familyIDs) > 32 {
		return nil, errors.New("Invalid fixture merge selection size")
	}
	selected, involved := map[string]bool{}, map[string]bool{}
	for _, raw := range groupIDs {
		source, exists := profiles[raw]
		if !exists || raw == targetID {
			return nil, errors.New("Invalid selected source group")
		}
		involved[raw] = true
		for _, member := range source.Members {
			selected[member.Family] = true
		}
	}
	for _, family := range familyIDs {
		owner, exists := owners[family]
		if !exists || owner == targetID {
			return nil, errors.New("Invalid selected workload")
		}
		selected[family] = true
		involved[owner] = true
	}
	if len(selected) == 0 {
		return nil, errors.New("No merge sources were selected")
	}
	target := &destination.Profile
	for id := range involved {
		source := profiles[id]
		for _, member := range source.Members {
			if selected[member.Family] {
				destination.Members = append(destination.Members, member)
			}
		}
		source.Members = slices.DeleteFunc(source.Members, func(member wire.Member) bool { return selected[member.Family] })
		for _, variant := range source.Variants {
			if selected[variant.Family] {
				destination.Variants = append(destination.Variants, variant)
			}
		}
		for _, run := range source.Runs {
			if selected[run.Family] {
				destination.Runs = append(destination.Runs, run)
			}
		}
		if floor := valueOf(source.Profile.MemoryFloorBytes); floor > valueOf(target.MemoryFloorBytes) {
			target.MemoryFloorBytes = new(floor)
		}
		if floor := valueOf(source.Profile.CPUFloorCores); floor > valueOf(target.CPUFloorCores) {
			target.CPUFloorCores = new(floor)
		}
		source.Profile.MemberCount = len(source.Members)
		if len(source.Members) == 0 {
			delete(profiles, id)
		} else {
			retainProfileMembers(source)
		}
	}
	target.MemberCount = len(destination.Members)
	retainProfileMembers(destination)
	result, err := inspectProfile(destination, []string{"--json"})
	if err != nil {
		return nil, err
	}
	q.profiles = profiles
	q.profileRevision++
	q.events = append(q.events, append([]string(nil), arguments...))
	result.Revision = q.profileRevision
	return result, nil
}
func fixtureSelectionIDs(value any) ([]string, error) {
	result := []string{}
	values, ok := value.([]any)
	if !ok {
		return nil, errors.New("Fixture selections must be arrays")
	}
	seen := map[string]bool{}
	for _, raw := range values {
		id, ok := raw.(string)
		if !ok || seen[id] {
			return nil, errors.New("Invalid or duplicate fixture selection")
		}
		seen[id] = true
		result = append(result, id)
	}
	return result, nil
}
