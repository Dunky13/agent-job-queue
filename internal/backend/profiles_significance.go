package backend

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/Dunky13/agent-job-queue/internal/wire"
)

// A feature is significant when runs with it use measurably different
// resources than the group's other runs. It is computed on every read; only
// operator pins are stored.
const (
	significantRuns     = 8
	significantRatio    = 1.5
	minimumMatchedRuns  = 3
	pinSignificant      = "significant"
	pinIgnored          = "ignored"
	maxProfilePins      = 64
	significanceHistory = 90 * profileDay
	// A list this long only happens with runaway script names.
	maxSignificance = 256
)

var significanceMetrics = []struct {
	column, name string
	floor        float64
}{
	{"memory", "memory", 256 * 1024 * 1024},
	{"cpu", "cpu", 0.5},
	{"duration", "duration", 30},
}

// profileRunRows reads runs with their stored features, decoded once into a
// []string. A store an older build wrote has no details table yet.
func profileRunRows(c profileSQL, where string, args ...any) ([]Object, error) {
	has, e := profileHasTable(c, "run_details")
	if e != nil {
		return nil, e
	}
	if !has {
		return profileRows(c, "SELECT * FROM runs"+where, args...)
	}
	rows, e := profileRows(c, "SELECT runs.*,run_details.features FROM runs LEFT JOIN run_details ON run_details.token=runs.token"+where, args...)
	for _, row := range rows {
		if list := profileFeatureList(row["features"]); list != nil {
			row["features"] = list
		}
	}
	return rows, e
}

func profileHasTable(c profileSQL, name string) (bool, error) {
	row, e := profileRow(c, "SELECT 1 FROM sqlite_master WHERE type='table' AND name=?", name)
	return row != nil, e
}

// profileFeatureList reads features from job metadata or a stored row. It
// returns nil when they are unknown, which differs from a job with none.
func profileFeatureList(value any) []string {
	var raw []any
	switch v := value.(type) {
	case []any:
		raw = v
	case []string:
		for _, item := range v {
			raw = append(raw, item)
		}
		if v != nil && raw == nil {
			raw = []any{}
		}
	case string:
		if json.Unmarshal([]byte(v), &raw) != nil {
			return nil
		}
	}
	if raw == nil || len(raw) > maxProfileFeatures {
		return nil
	}
	result := []string{}
	for _, item := range raw {
		name, ok := item.(string)
		if !ok || !profileFeatureName.MatchString(name) {
			return nil
		}
		result = append(result, name)
	}
	return result
}

// profilePins reads the operator's pins of one group.
func profilePins(c profileSQL, profile string) (map[string]string, error) {
	pins := map[string]string{}
	has, e := profileHasTable(c, "learning_pins")
	if e != nil || !has {
		return pins, e
	}
	rows, e := profileRows(c, "SELECT feature,significant FROM learning_pins WHERE profile=?", profile)
	if e != nil {
		return nil, e
	}
	for _, row := range rows {
		pins[text(row["feature"])] = pinIgnored
		if metric(row["significant"]) != 0 {
			pins[text(row["feature"])] = pinSignificant
		}
	}
	return pins, nil
}

// profileQuantile interpolates within sorted values.
func profileQuantile(sorted []float64, q float64) float64 {
	position := q * float64(len(sorted)-1)
	low := int(position)
	if low+1 >= len(sorted) {
		return sorted[low]
	}
	return sorted[low] + (position-float64(low))*(sorted[low+1]-sorted[low])
}

// profileDifference compares one metric of the runs with a feature against the
// rest. Both slices are sorted.
func profileDifference(with, without []float64, floor float64) (wire.Difference, bool) {
	if len(with) < significantRuns || len(without) < significantRuns {
		return wire.Difference{}, false
	}
	a, b := profileQuantile(with, .5), profileQuantile(without, .5)
	high, low, highMedian, lowMedian := with, without, a, b
	if b > a {
		high, low, highMedian, lowMedian = without, with, b, a
	}
	if lowMedian <= 0 || highMedian/lowMedian < significantRatio || highMedian-lowMedian < floor || profileQuantile(high, .25) <= profileQuantile(low, .75) {
		return wire.Difference{}, false
	}
	return wire.Difference{Ratio: a / b, Runs: len(with), Median: a, OtherRuns: len(without), OtherMedian: b}, true
}

func profileCacheFeature(name string) bool { return strings.HasPrefix(name, "cache:") }

// profileWorkloads counts the workloads among the successful runs that carry the
// feature, or that lack it when carrying is false.
func profileWorkloads(runs []Object, feature string, carrying bool) int {
	rows := []Object{}
	for _, row := range runs {
		features, known := row["features"].([]string)
		if known && metric(row["success"]) != 0 && slices.Contains(features, feature) == carrying {
			rows = append(rows, row)
		}
	}
	return profileFamilies(rows)
}

// profileSignificance lists the group's significant, pinned and measured features. runs
// are one group's runs on one machine; only recent successful runs with known
// features count. Cache features compare only runs whose cache state is known.
// A flag, scope or script seen in one workload is listed but not significant:
// the difference may be that workload's alone.
func profileSignificance(runs []Object, pins map[string]string) []wire.Significance {
	type sample struct {
		row      Object
		features map[string]bool
		cached   bool
	}
	samples, names := []sample{}, map[string]bool{}
	since := resourceNow() - significanceHistory
	for _, row := range runs {
		list, known := row["features"].([]string)
		if !known || metric(row["success"]) == 0 || metric(row["sampled"]) < since {
			continue
		}
		entry := sample{row: row, features: map[string]bool{}}
		for _, name := range list {
			entry.features[name], names[name] = true, true
			entry.cached = entry.cached || name == "cache:cold" || name == "cache:warm"
		}
		samples = append(samples, entry)
	}
	differences := map[string][]wire.Difference{}
	for _, m := range significanceMetrics {
		sort.Slice(samples, func(i, j int) bool { return metric(samples[i].row[m.column]) < metric(samples[j].row[m.column]) })
		for name := range names {
			cache := profileCacheFeature(name)
			with, without := []float64{}, []float64{}
			for _, entry := range samples {
				if entry.features[name] {
					with = append(with, metric(entry.row[m.column]))
				} else if !cache || entry.cached {
					without = append(without, metric(entry.row[m.column]))
				}
			}
			if difference, ok := profileDifference(with, without, m.floor); ok {
				difference.Metric = m.name
				differences[name] = append(differences[name], difference)
			}
		}
	}
	for name := range pins {
		names[name] = true
	}
	eligible := make([]Object, len(samples))
	for i, entry := range samples {
		eligible[i] = entry.row
	}
	result := []wire.Significance{}
	for name := range names {
		entry := wire.Significance{Feature: name, Differences: []wire.Difference{}}
		if found := differences[name]; found != nil {
			entry.Differences = found
		}
		if pin := pins[name]; pin != "" {
			entry.Pinned = new(pin)
		}
		workloads := profileWorkloads(eligible, name, true)
		entry.OneWorkload = workloads == 1
		entry.Significant = pins[name] == pinSignificant || pins[name] == "" && len(entry.Differences) > 0 && (workloads > 1 || profileCacheFeature(name))
		if len(entry.Differences) > 0 || entry.Pinned != nil {
			result = append(result, entry)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Feature < result[j].Feature })
	return result
}

// profileSignificantFeatures are the entries estimates may not borrow across.
func profileSignificantFeatures(runs []Object, pins map[string]string) []wire.Significance {
	return slices.DeleteFunc(profileSignificance(runs, pins), func(entry wire.Significance) bool { return !entry.Significant })
}

// profileNarrowing names the significant features that narrow borrowing for one
// candidate. A detected argument feature also needs two workloads on the side a
// candidate without it would borrow from, so one workload never sets the
// estimate. Cache features and operator pins are exempt.
func profileNarrowing(runs []Object, significant []wire.Significance, candidate []string) []string {
	names := []string{}
	for _, entry := range significant {
		if candidate != nil && entry.Pinned == nil && !profileCacheFeature(entry.Feature) && !slices.Contains(candidate, entry.Feature) && profileWorkloads(runs, entry.Feature, false) < 2 {
			continue
		}
		names = append(names, entry.Feature)
	}
	return names
}

// profileGuarded reports that a detected argument feature is among the
// narrowing ones, so one workload's runs must not set the estimate.
func profileGuarded(significant []wire.Significance, narrowing []string) bool {
	return slices.ContainsFunc(significant, func(entry wire.Significance) bool {
		return entry.Pinned == nil && !profileCacheFeature(entry.Feature) && slices.Contains(narrowing, entry.Feature)
	})
}

func profileFamilies(rows []Object) int {
	families := map[string]bool{}
	for _, row := range rows {
		families[text(row["family"])] = true
	}
	return len(families)
}

// profileMatchedRuns are the successful runs that share the candidate's value
// for every significant feature. An unknown candidate matches nothing.
func profileMatchedRuns(runs []Object, significant, candidate []string) []Object {
	matched := []Object{}
	if candidate == nil {
		return matched
	}
	for _, row := range runs {
		features, known := row["features"].([]string)
		if !known || metric(row["success"]) == 0 {
			continue
		}
		if !slices.ContainsFunc(significant, func(name string) bool {
			return slices.Contains(features, name) != slices.Contains(candidate, name)
		}) {
			matched = append(matched, row)
		}
	}
	return matched
}

func profileCarries(runs []Object, feature string) bool {
	return slices.ContainsFunc(runs, func(row Object) bool { return slices.Contains(profileTags(row), feature) })
}

// profilePrunePins drops the pins of a group on features that only the moved
// workloads carried.
func profilePrunePins(c profileSQL, id string, group *profileGroup, moved []string) error {
	pins, e := profilePins(c, id)
	if e != nil {
		return e
	}
	leaving, staying := []Object{}, []Object{}
	for _, row := range group.runs {
		if slices.Contains(moved, text(row["family"])) {
			leaving = append(leaving, row)
		} else {
			staying = append(staying, row)
		}
	}
	for feature := range pins {
		if profileCarries(leaving, feature) && !profileCarries(staying, feature) {
			if e = profileExec(c, "DELETE FROM learning_pins WHERE profile=? AND feature=?", id, feature); e != nil {
				return e
			}
		}
	}
	return nil
}

// Pin records the operator's verdict on one feature of a group, or clears it.
func (s *ProfileStore) Pin(id string, revision int, feature, pin string) error {
	if !profileFeatureName.MatchString(feature) {
		return fmt.Errorf("Invalid workload feature")
	}
	if pin != "" && pin != pinSignificant && pin != pinIgnored {
		return fmt.Errorf("Invalid workload significance pin")
	}
	return s.connection(true, func(c profileSQL) error {
		if e := profileExpectedRevision(c, revision); e != nil {
			return e
		}
		_, group, e := profileEditable(c, id)
		if e != nil {
			return e
		}
		existing, e := profilePins(c, id)
		if e != nil {
			return e
		}
		if pin != "" && existing[feature] == "" && !profileCarries(group.runs, feature) {
			return fmt.Errorf("No workload in this group has that parameter")
		}
		if e := profileExec(c, "DELETE FROM learning_pins WHERE profile=? AND feature=?", id, feature); e != nil {
			return e
		}
		if pin != "" {
			pins, e := profilePins(c, id)
			if e != nil {
				return e
			}
			if len(pins) >= maxProfilePins {
				return fmt.Errorf("A workload group holds at most %d pinned features", maxProfilePins)
			}
			significant := 0
			if pin == pinSignificant {
				significant = 1
			}
			if e = profileExec(c, "INSERT INTO learning_pins VALUES (?,?,?)", id, feature, significant); e != nil {
				return e
			}
		}
		return profileChanged(c)
	})
}
