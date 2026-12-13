package backend

import "testing"

// The confident flag decides whether a job may run above the parallel limit.
func TestProfileEstimateConfidentTable(t *testing.T) {
	const family, variant, sibling = "fam", "var", "sib"
	recent := resourceNow() - profileDay
	envelope := func(v string) Object {
		return Object{"family": family, "variant": v, "memory": GiB, "cpu": 1.0, "duration": 10.0, "sampled": recent}
	}
	runs := func(v string, count int, success int) (rows []Object) {
		for i := 0; i < count; i++ {
			rows = append(rows, Object{"family": family, "variant": v, "success": success, "sampled": recent - float64(i), "memory": GiB, "cpu": 1.0})
		}
		return rows
	}
	// other is a different workload in the same group, with the same runs.
	other := func(rows []Object) []Object {
		for _, row := range rows {
			row["family"] = "other"
		}
		return rows
	}
	// failedLatest is a failed run of the exact variant newer than everything else.
	failedLatest := []Object{{"family": family, "variant": variant, "success": 0, "sampled": recent + 1, "memory": GiB, "cpu": 1.0}}
	for _, entry := range []struct {
		name      string
		envelopes []Object
		runs      []Object
		source    string
		confident bool
	}{
		{"exact with 12 runs is high", []Object{envelope(variant)}, runs(variant, 12, 1), "variant", true},
		{"exact with 5 runs is medium", []Object{envelope(variant)}, runs(variant, 5, 1), "variant", true},
		{"exact with 4 runs is low", []Object{envelope(variant)}, runs(variant, 4, 1), "variant", false},
		{"exact whose latest run failed", []Object{envelope(variant)}, append(runs(variant, 12, 1), failedLatest...), "variant", false},
		{"family with 5 runs of another variant", []Object{envelope(sibling)}, runs(sibling, 5, 1), "family", true},
		{"family with 4 runs of another variant", []Object{envelope(sibling)}, runs(sibling, 4, 1), "family", false},
		{"exact and another variant reach 5 together", []Object{envelope(variant), envelope(sibling)}, append(runs(variant, 2, 1), runs(sibling, 3, 1)...), "family", true},
		{"never run beside 12 runs of another workload", other([]Object{envelope(sibling)}), other(runs(sibling, 12, 1)), "family", false},
		{"4 exact runs beside another workload", append([]Object{envelope(variant)}, other([]Object{envelope(sibling)})...), append(runs(variant, 4, 1), other(runs(sibling, 12, 1))...), "family", false},
		{"family whose own latest run failed", []Object{envelope(variant), envelope(sibling)}, append(runs(sibling, 5, 1), failedLatest...), "family", false},
		{"no history is the prior", nil, nil, "prior", false},
	} {
		t.Run(entry.name, func(t *testing.T) {
			got := profileEstimate(family, variant, Object{}, entry.envelopes, entry.runs, nil, nil, nil)
			// The status shows the confidence admission uses.
			shown := got["confidence"] == "medium" || got["confidence"] == "high"
			if got["source"] != entry.source || boolean(got["confident"]) != entry.confident || shown != entry.confident {
				t.Fatalf("source %v confident %v (confidence %v), want %s %v", got["source"], got["confident"], got["confidence"], entry.source, entry.confident)
			}
		})
	}
}
