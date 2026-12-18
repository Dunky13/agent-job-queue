package wire

// Agent assist: the redacted report `agent-heavy assist report --json` prints,
// what `assist prepare` gives the app before Ask agent, and the suggestions a
// harness must answer with, as `assist parse` prints them.

// AssistReport is the redacted view of this Mac's queue and learning that may
// leave the machine. It holds no arguments, paths, environment, hogs' names or
// long hashes. Unless Names is true, projects, group labels and workload
// labels are pseudonyms (project-1, group-3, workload-7). Group and workload
// ids are short ids (g1, w1) that only mean something within this report.
type AssistReport struct {
	Advice   AssistAdvice  `json:"advice"`
	Groups   []AssistGroup `json:"groups"`
	Hogs     []AssistHog   `json:"hogs"`
	Machine  AssistMachine `json:"machine"`
	Names    bool          `json:"names"`
	Revision int           `json:"revision"`
	Version  int           `json:"version"`
}

// AssistAdvice is the queue advice as the harness sees it: what it measured and
// suggests, without the words and tone the screens add.
type AssistAdvice struct {
	Action            string        `json:"action"`
	Limit             *int          `json:"limit"`
	OtherAppsPressure bool          `json:"otherAppsPressure"`
	Reason            string        `json:"reason"`
	Signals           AdviceSignals `json:"signals"`
}

// AssistMachine is the Mac and the settings that bound the queue. Limit is null
// without a default group.
// CPUCores and MemoryBytes are 0 and Brake is null while the resource controller
// is unavailable. Running and Waiting count the default queue's jobs.
type AssistMachine struct {
	Brake             *Brake  `json:"brake"`
	CPUCores          float64 `json:"cpuCores"`
	FloorOverHeadroom bool    `json:"floorOverHeadroom"`
	HeadroomCPU       int     `json:"headroomCpuPercent"`
	HeadroomMemory    int     `json:"headroomMemoryPercent"`
	Limit             *int    `json:"limit"`
	MemoryBytes       int64   `json:"memoryBytes"`
	Mode              string  `json:"mode"`
	Running           int     `json:"running"`
	Waiting           int     `json:"waiting"`
}

// AssistHog is one category of other apps' resource use, without names.
type AssistHog struct {
	Category    string  `json:"category"`
	CPUCores    float64 `json:"cpuCores"`
	MemoryBytes int64   `json:"memoryBytes"`
	Processes   int     `json:"processes"`
}

// AssistGroup is one workload group. Tool is a known tool or "other";
// Operation is a short word or "other".
type AssistGroup struct {
	Confidence          string           `json:"confidence"`
	CPUFloorCores       *float64         `json:"cpuFloorCores"`
	ID                  string           `json:"id"`
	IncompleteCount     int              `json:"incompleteCount"`
	Label               string           `json:"label"`
	MemoryFloorBytes    *int64           `json:"memoryFloorBytes"`
	Operation           string           `json:"operation"`
	PeakCPUCores        float64          `json:"peakCpuCores"`
	PeakMemoryBytes     int64            `json:"peakMemoryBytes"`
	Project             string           `json:"project"`
	SignificantFeatures []string         `json:"significantFeatures"`
	SuccessCount        int              `json:"successCount"`
	Tool                string           `json:"tool"`
	WorkloadCount       int              `json:"workloadCount"`
	Workloads           []AssistWorkload `json:"workloads"`
}

// AssistWorkload is one workload of a group. Features are argument shapes,
// such as flag:-race, never values.
type AssistWorkload struct {
	Features        []string `json:"features"`
	ID              string   `json:"id"`
	IncompleteCount int      `json:"incompleteCount"`
	Label           string   `json:"label"`
	PeakCPUCores    float64  `json:"peakCpuCores"`
	PeakMemoryBytes int64    `json:"peakMemoryBytes"`
	SuccessCount    int      `json:"successCount"`
}

// AssistPrepared is what the app needs for one Ask agent: the exact prompt the
// harness gets on stdin, the exact command, and the short ids mapped back to
// real ones, with real names so the app can say what Apply changes. The mapping
// and Machine never leave the Mac outside the prompt. Features maps the
// pseudonyms of script and flag features back to real ones. Runners lists every runner with
// an assist command; Runner is the chosen one. Preset is false for a command
// the user configured.
type AssistPrepared struct {
	Command   []string                  `json:"command"`
	Features  map[string]string         `json:"features"`
	Groups    map[string]AssistTarget   `json:"groups"`
	Machine   AssistMachine             `json:"machine"`
	Preset    bool                      `json:"preset"`
	Prompt    string                    `json:"prompt"`
	Revision  int                       `json:"revision"`
	Runner    string                    `json:"runner"`
	Runners   []AssistRunner            `json:"runners"`
	Workloads map[string]AssistWorkItem `json:"workloads"`
}

// AssistRunner names a runner that can answer Ask agent.
type AssistRunner struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// AssistTarget is the real group behind a short id, its real label and
// project, and the floors a label change must keep.
type AssistTarget struct {
	CPUFloorCores    *float64 `json:"cpuFloorCores"`
	ID               string   `json:"id"`
	Label            string   `json:"label"`
	MemoryFloorBytes *int64   `json:"memoryFloorBytes"`
	Project          string   `json:"project"`
}

// AssistWorkItem is the real workload behind a short id, its real label and its
// group's short id.
type AssistWorkItem struct {
	Family string `json:"family"`
	Group  string `json:"group"`
	Label  string `json:"label"`
}

// AssistResult is a harness's answer. Each suggestion kind carries exactly its
// own fields:
//   - merge: groups [from, into];
//   - split: groups [group] and the workload to separate;
//   - label: groups [group] and label;
//   - limit: limit;
//   - headroom: memoryPercent, cpuPercent or both;
//   - pin: groups [group], feature and pin ("significant" or "ignored");
//   - note: nothing else. A note is display-only.
type AssistResult struct {
	Suggestions []AssistSuggestion `json:"suggestions"`
	Summary     string             `json:"summary"`
	Version     int                `json:"version"`
}

// AssistSuggestion is one suggested change, applied only by an operator click.
type AssistSuggestion struct {
	CPUPercent    int      `json:"cpuPercent,omitempty"`
	Feature       string   `json:"feature,omitempty"`
	Groups        []string `json:"groups,omitempty"`
	Kind          string   `json:"kind"`
	Label         string   `json:"label,omitempty"`
	Limit         int      `json:"limit,omitempty"`
	MemoryPercent int      `json:"memoryPercent,omitempty"`
	Pin           string   `json:"pin,omitempty"`
	Rationale     string   `json:"rationale"`
	Title         string   `json:"title"`
	Workload      string   `json:"workload,omitempty"`
}

// System is what `agent-heavy system --json` prints for agent sessions: the
// queue, the resource controller (with hogs while resources are short), the
// queue advice and the headroom settings.
type System struct {
	Advice    Advice     `json:"advice"`
	Queue     Queue      `json:"queue"`
	Scheduler *Scheduler `json:"scheduler"`
	Settings  Settings   `json:"settings"`
}
