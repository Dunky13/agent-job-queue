package wire

// The learning API: what `agent-heavy profiles ... --json` prints and the
// dashboard's /api/profiles routes publish. Fields are declared in JSON key
// order so the output keeps the sorted keys consumers have always seen.
// "Profile" is the code name for a workload group.

// Profile summarizes one workload group. LastRunAt, MemoryFloorBytes and
// CPUFloorCores are null until a run or an operator sets them. Confidence is
// the best exact-variant confidence on this Mac ("unknown", "low", "medium" or
// "high"), and SignificantFeatures names the features estimates do not borrow
// across.
type Profile struct {
	Confidence          string   `json:"confidence"`
	CPUFloorCores       *float64 `json:"cpuFloorCores"`
	ID                  string   `json:"id"`
	IncompleteCount     int      `json:"incompleteCount"`
	Label               string   `json:"label"`
	LastRunAt           *float64 `json:"lastRunAt"`
	MemberCount         int      `json:"memberCount"`
	MemoryFloorBytes    *int64   `json:"memoryFloorBytes"`
	Operation           string   `json:"operation"`
	PeakCPUCores        float64  `json:"peakCpuCores"`
	PeakMemoryBytes     int64    `json:"peakMemoryBytes"`
	Project             string   `json:"project"`
	SignificantFeatures []string `json:"significantFeatures"`
	SuccessCount        int      `json:"successCount"`
	Tool                string   `json:"tool"`
	VariantCount        int      `json:"variantCount"`
}

// Catalog is one page of workload groups. ControllerAppliedRevision is null
// until the resource controller has applied a learning revision.
type Catalog struct {
	ControllerAppliedRevision *int      `json:"controllerAppliedRevision"`
	ControllerStatus          string    `json:"controllerStatus"`
	Limit                     int       `json:"limit"`
	Offset                    int       `json:"offset"`
	Profiles                  []Profile `json:"profiles"`
	Revision                  int       `json:"revision"`
	Total                     int       `json:"total"`
}

// HierarchyOperation counts one operation inside a project row.
type HierarchyOperation struct {
	GroupCount    int    `json:"groupCount"`
	Operation     string `json:"operation"`
	RunCount      int    `json:"runCount"`
	WorkloadCount int    `json:"workloadCount"`
}

// HierarchyProject is one project row. ProjectCount is set only on the
// collapsed other-projects row, as the number of projects it folds.
type HierarchyProject struct {
	Collapsed     bool                 `json:"collapsed"`
	GroupCount    int                  `json:"groupCount"`
	Operations    []HierarchyOperation `json:"operations"`
	Project       string               `json:"project"`
	ProjectCount  int                  `json:"projectCount,omitempty"`
	RunCount      int                  `json:"runCount"`
	WorkloadCount int                  `json:"workloadCount"`
}

// Hierarchy lists projects with their operations, busiest first. Total counts
// the projects before the limit truncates the rows.
type Hierarchy struct {
	ControllerAppliedRevision *int               `json:"controllerAppliedRevision"`
	ControllerStatus          string             `json:"controllerStatus"`
	Limit                     int                `json:"limit"`
	Projects                  []HierarchyProject `json:"projects"`
	Revision                  int                `json:"revision"`
	Total                     int                `json:"total"`
}

// Measurements are one workload's history, as in a member row.
type Measurements struct {
	IncompleteCount int      `json:"incompleteCount"`
	LastRunAt       *float64 `json:"lastRunAt"`
	PeakCPUCores    float64  `json:"peakCpuCores"`
	PeakMemoryBytes int64    `json:"peakMemoryBytes"`
	SuccessCount    int      `json:"successCount"`
	VariantCount    int      `json:"variantCount"`
}

// Member is one workload (job family) in a group. Features are the argument
// shape of its latest run, such as flag:-race or scope:subset.
type Member struct {
	Executable   string       `json:"executable"`
	Family       string       `json:"family"`
	Features     []string     `json:"features"`
	Label        string       `json:"label"`
	Measurements Measurements `json:"measurements"`
	Operation    string       `json:"operation"`
	Project      string       `json:"project"`
	Tool         string       `json:"tool"`
}

// MemberPage describes which members of a group the detail lists.
type MemberPage struct {
	Limit  int    `json:"limit"`
	Offset int    `json:"offset"`
	Query  string `json:"query"`
	Total  int    `json:"total"`
}

// Variant is one exact setup of a workload.
type Variant struct {
	Family          string   `json:"family"`
	ID              string   `json:"id"`
	IncompleteCount int      `json:"incompleteCount"`
	LastRunAt       *float64 `json:"lastRunAt"`
	PeakCPUCores    float64  `json:"peakCpuCores"`
	PeakMemoryBytes int64    `json:"peakMemoryBytes"`
	SuccessCount    int      `json:"successCount"`
}

// Run is the learning record of one job attempt. Features also carry the
// cache state, and are empty for runs recorded before they were stored.
type Run struct {
	CPUCores        float64  `json:"cpuCores"`
	CPUSeconds      float64  `json:"cpuSeconds"`
	DurationSeconds float64  `json:"durationSeconds"`
	Family          string   `json:"family"`
	Features        []string `json:"features"`
	ID              string   `json:"id"`
	Machine         string   `json:"machine"`
	MemoryBytes     int64    `json:"memoryBytes"`
	SampledAt       float64  `json:"sampledAt"`
	Success         bool     `json:"success"`
	Variant         string   `json:"variant"`
}

// Difference is one metric ("memory", "cpu" or "duration") that separates the
// runs with a feature from the group's other runs. Median is in bytes, cores or
// seconds, and Ratio is Median over OtherMedian.
type Difference struct {
	Median      float64 `json:"median"`
	Metric      string  `json:"metric"`
	OtherMedian float64 `json:"otherMedian"`
	OtherRuns   int     `json:"otherRuns"`
	Ratio       float64 `json:"ratio"`
	Runs        int     `json:"runs"`
}

// Significance is one feature of a group that changes resource use, or that the
// operator pinned. Pinned is "significant", "ignored" or null. Estimates do not
// borrow across a significant feature. OneWorkload marks a feature whose runs
// all come from one workload; unless it is a cache state or pinned, it is not
// significant.
type Significance struct {
	Differences []Difference `json:"differences"`
	Feature     string       `json:"feature"`
	OneWorkload bool         `json:"oneWorkload"`
	Pinned      *string      `json:"pinned"`
	Significant bool         `json:"significant"`
}

// GroupPrediction is the estimate for a group on one machine.
type GroupPrediction struct {
	Confidence      string   `json:"confidence"`
	CPUCores        float64  `json:"cpuCores"`
	DurationSeconds *float64 `json:"durationSeconds"`
	FamilySamples   int      `json:"familySamples"`
	MemoryBytes     int64    `json:"memoryBytes"`
	Samples         int      `json:"samples"`
	Source          string   `json:"source"`
}

// Truncated reports which lists of a detail hold fewer rows than exist.
type Truncated struct {
	Members  bool `json:"members"`
	Runs     bool `json:"runs"`
	Variants bool `json:"variants"`
}

// Detail is one workload group with a page of its members, variants and
// recent runs. Prediction and PredictionMachine are null without a machine.
// Significance is measured on that machine; without one it lists only pins.
// InspectedFamily is set only when one member was inspected.
type Detail struct {
	ControllerAppliedRevision *int             `json:"controllerAppliedRevision"`
	ControllerStatus          string           `json:"controllerStatus"`
	InspectedFamily           string           `json:"inspectedFamily,omitempty"`
	MemberPage                MemberPage       `json:"memberPage"`
	Members                   []Member         `json:"members"`
	Prediction                *GroupPrediction `json:"prediction"`
	PredictionMachine         *string          `json:"predictionMachine"`
	Profile                   Profile          `json:"profile"`
	Revision                  int              `json:"revision"`
	Runs                      []Run            `json:"runs"`
	Significance              []Significance   `json:"significance"`
	Truncated                 Truncated        `json:"truncated"`
	Variants                  []Variant        `json:"variants"`
}

// RegroupGroup is one group the regroup would form.
type RegroupGroup struct {
	ID              string `json:"id"`
	IncompleteCount int    `json:"incompleteCount"`
	Label           string `json:"label"`
	MemberCount     int    `json:"memberCount"`
	SuccessCount    int    `json:"successCount"`
}

// Regroup is the preview of, or the result of applying, a regroup.
type Regroup struct {
	Applied         bool           `json:"applied"`
	FamiliesGrouped int            `json:"familiesGrouped"`
	Groups          []RegroupGroup `json:"groups"`
	ProfilesAfter   int            `json:"profilesAfter"`
	ProfilesBefore  int            `json:"profilesBefore"`
	Revision        int            `json:"revision"`
}
