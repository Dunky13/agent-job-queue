// Package wire defines the JSON that `agent-heavy status --json` and the
// dashboard's /api/status publish. The queue daemon's private state is a
// different shape and does not belong here.
//
// Fields are declared in JSON key order so that the output keeps the sorted keys
// consumers have always seen. Metrics the resource controller measures are
// json.Number so their literals pass through unchanged.
package wire

import "encoding/json"

// Snapshot is one complete status reading. Lanes and Plugins are omitted only
// when nil: an empty list is a real answer from a current daemon.
type Snapshot struct {
	Jobs      []Job      `json:"jobs"`
	Lanes     []Lane     `json:"lanes,omitzero"`
	Plugins   []Plugin   `json:"plugins,omitzero"`
	Queue     Queue      `json:"queue"`
	Scheduler *Scheduler `json:"scheduler,omitempty"`
	UpdatedAt string     `json:"updatedAt"`
}

// Queue summarizes the default queue. Limit is null when the daemon publishes no
// default group. DrainUntil is set only while a drain closes intake, as an RFC
// 3339 UTC time; DrainError only when the drain file cannot be trusted, in which
// case intake is closed as well. PausedByRestart says a paused queue was paused
// by the daemon after an unclean restart, not by the operator: its callers wait
// in the queue instead of running outside it.
//
// Actions, ActiveText, Mark, PausedText, StatusWord and Tone are the policy the
// shells render (ADR 0014): ActiveText is the count line "1 running · 2 waiting",
// Mark the icon state, and PausedText the banner sentence while the queue is
// paused.
type Queue struct {
	Actions         QueueActions `json:"actions,omitzero"`
	ActiveText      string       `json:"activeText"`
	DrainError      string       `json:"drainError,omitempty"`
	DrainUntil      string       `json:"drainUntil,omitempty"`
	LegacyOccupied  bool         `json:"legacyOccupied"`
	Limit           *int         `json:"limit"`
	Mark            string       `json:"mark"`
	PausedByRestart bool         `json:"pausedByRestart"`
	PausedText      string       `json:"pausedText,omitempty"`
	// RecentFailures counts the jobs that failed in the last hour, leaving out
	// the kills and stops a cancel causes.
	RecentFailures int    `json:"recentFailures"`
	Running        int    `json:"running"`
	Status         string `json:"status"`
	StatusWord     string `json:"statusWord"`
	Tone           string `json:"tone"`
	Waiting        int    `json:"waiting"`
}

// Job is a queued, running or finished command or lease. Lease is set only for
// leases; a command has none of its keys, while a lease has all of them.
// StatusWord is the one word every surface shows for the job, Tone how it is
// colored, and Actions what the operator may do with it. Icon names the glyph a
// surface draws (running, paused, waiting, failed, succeeded or stopped), and
// List the list the job belongs to (running, waiting or finished). PhaseText is the phase when it says more than the state, Tags the labels of its row, and
// WaitDetail why a waiting job has not started: it continues the status word
// ("for memory headroom") when WaitInline, and stands alone otherwise.
type Job struct {
	Actions    JobActions `json:"actions"`
	Branch     string     `json:"branch"`
	CanCancel  bool       `json:"canCancel"`
	CanReorder bool       `json:"canReorder"`
	CanStart   bool       `json:"canStart"`
	// Command is the command line as submitted, quoted for a shell and cut when very long. It is absent for a lease and for
	// a job submitted before commands were recorded. It can hold a secret typed as an argument, so phone access drops it.
	Command string `json:"command,omitempty"`
	// CountsAsFailure is whether the job is its command's own failure, as the queue's recentFailures counts it: it failed and
	// has an end time, and a kill or a stop (exit 137 or 143, what a cancel leaves) is not one. A shell that tells a person
	// of a failure tells it for the jobs with this set, whatever the job's tone is.
	CountsAsFailure bool   `json:"countsAsFailure"`
	Directory       string `json:"directory"`
	// ElapsedTone is the tone of the running job's elapsed time: caution once it has run longer than its estimate,
	// neutral otherwise. It is read when the status is, so it moves with the next reading.
	ElapsedTone   string     `json:"elapsedTone"`
	Executable    string     `json:"executable"`
	ExitCode      *int       `json:"exitCode"`
	FinishedAt    *string    `json:"finishedAt"`
	Icon          string     `json:"icon"`
	ID            int        `json:"id"`
	Kind          string     `json:"kind,omitempty"`
	Lane          string     `json:"lane,omitempty"`
	List          string     `json:"list"`
	LogPath       string     `json:"logPath"`
	Phase         string     `json:"phase"`
	PhaseText     string     `json:"phaseText"`
	Priority      int        `json:"priority"`
	Project       string     `json:"project"`
	QueuePosition *int       `json:"queuePosition"`
	Resources     *Resources `json:"resources,omitempty"`
	StartedAt     *string    `json:"startedAt"`
	State         string     `json:"state"`
	// StatusInLine is whether a row's detail line names the status word. A plain running job sits under Running with
	// its glyph and does not say Running again; Paused, Leased and every other job do say theirs.
	StatusInLine bool    `json:"statusInLine"`
	StatusWord   string  `json:"statusWord"`
	SubmittedAt  *string `json:"submittedAt"`
	Tags         []Tag   `json:"tags"`
	Title        string  `json:"title"`
	Tone         string  `json:"tone"`
	WaitDetail   string  `json:"waitDetail"`
	WaitInline   bool    `json:"waitInline"`
	*Lease
}

// Lease holds the keys only a lease has. Unset values are explicit nulls.
type Lease struct {
	ExpiresAt  *string           `json:"expiresAt"`
	GrantedAt  *string           `json:"grantedAt"`
	Label      string            `json:"label"`
	Meta       map[string]string `json:"meta"`
	OwnerAlive *bool             `json:"ownerAlive"`
	OwnerPid   *int              `json:"ownerPid"`
	Position   *int              `json:"position"`
	QueuedAt   *string           `json:"queuedAt"`
	Reason     *string           `json:"reason"`
	RenewedAt  *string           `json:"renewedAt"`
}

// MarshalJSON merges the embedded lease keys back into sorted order.
func (j Job) MarshalJSON() ([]byte, error) {
	type plain Job
	data, err := json.Marshal(plain(j))
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	return json.Marshal(fields)
}

// Resources is the resource controller's estimate and decision for one job.
type Resources struct {
	Decision   *Decision    `json:"decision"`
	Learning   *Learning    `json:"learning,omitempty"`
	Observed   *Observation `json:"observed"`
	Prediction Prediction   `json:"prediction"`
}

// Decision is an admission decision.
type Decision struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason"`
}

// Learning names the learned workload behind a prediction, with the job's
// learned operation and parameter features when it has them.
type Learning struct {
	Features  []string `json:"features,omitempty"`
	ID        string   `json:"id"`
	Label     string   `json:"label"`
	Operation string   `json:"operation,omitempty"`
	Reason    string   `json:"reason"`
}

// Observation is what the controller has measured of a running job.
type Observation struct {
	Complete        bool        `json:"complete"`
	CPUCores        json.Number `json:"cpuCores"`
	CPUSeconds      json.Number `json:"cpuSeconds"`
	DurationSeconds json.Number `json:"durationSeconds"`
	MemoryBytes     json.Number `json:"memoryBytes"`
	PeakMemoryBytes json.Number `json:"peakMemoryBytes"`
	Samples         json.Number `json:"samples"`
}

// Prediction estimates a job's resources. FamilySamples is absent from
// predictions written before it existed; the dashboard ignores it.
type Prediction struct {
	Confidence      string       `json:"confidence"`
	CPUCores        json.Number  `json:"cpuCores"`
	DurationSeconds *json.Number `json:"durationSeconds"`
	FamilySamples   json.Number  `json:"familySamples,omitempty"`
	MemoryBytes     json.Number  `json:"memoryBytes"`
	Samples         json.Number  `json:"samples"`
	Source          string       `json:"source"`
}

// Scheduler is the resource controller's published status. Brake is null while
// the controller is unavailable. FloorOverHeadroom is true while the jobs the
// parallel limit guarantees leave less than the operator's headroom free;
// OverHeadroom then names the resource: memory, cpu or both.
type Scheduler struct {
	Available bool   `json:"available"`
	Brake     *Brake `json:"brake"`
	// BrakeState is the swap brake in words; Pressure the memory pressure, as the
	// System screens show them.
	BrakeState        *BrakeState `json:"brakeState,omitempty"`
	FloorOverHeadroom bool        `json:"floorOverHeadroom"`
	// Headroom is what the capacity meters mark as kept free; it is absent while
	// the host is unmeasured.
	Headroom *Headroom `json:"headroom,omitempty"`
	// Hogs is omitted unless the Mac is short of resources; an empty list then
	// means no app is large enough to name.
	Hogs []Hog  `json:"hogs,omitzero"`
	Host *Host  `json:"host"`
	Mode string `json:"mode"`
	// Notes are what the status pill adds: the floor over the headroom and the
	// swap brake. OverHeadroomText says it in numbers; Summary is the mode and
	// whether the resource monitoring is active.
	Notes            []Note `json:"notes"`
	OverHeadroom     string `json:"overHeadroom,omitempty"`
	OverHeadroomText string `json:"overHeadroomText,omitempty"`
	// OverHeadroomValues are the numbers the OverHeadroomText template names.
	OverHeadroomValues *OverHeadroomValues `json:"overHeadroomValues,omitempty"`
	Pressure           *Pressure           `json:"pressure,omitempty"`
	Reason             string              `json:"reason"`
	Summary            string              `json:"summary"`
	UpdatedAt          *string             `json:"updatedAt"`
}

// BrakeState is the swap brake's state in plain words, with how to color it.
type BrakeState struct {
	Detail string `json:"detail"`
	Tone   string `json:"tone"`
	Word   string `json:"word"`
}

// Pressure is the memory pressure as a word in its tone.
type Pressure struct {
	Tone string `json:"tone"`
	Word string `json:"word"`
}

// Tag is one label on a job row. Accent marks the learned group.
type Tag struct {
	Accent bool   `json:"accent"`
	Text   string `json:"text"`
}

// OverHeadroomValues fills the placeholders of the over-headroom notice:
// {memoryFree} (bytes), {memoryFreeShare} and {cpuIdleShare} (0 to 1). A shell
// formats them with the locale it formats its job rows with.
type OverHeadroomValues struct {
	CPUIdleShare    float64 `json:"cpuIdleShare"`
	MemoryFreeBytes int64   `json:"memoryFreeBytes"`
	MemoryFreeShare float64 `json:"memoryFreeShare"`
}

// Headroom is the share of memory and CPU kept free, as the meters mark it. The
// memory share is the operator's, at least the controller's minimum.
type Headroom struct {
	CPULabel    string  `json:"cpuLabel"`
	CPUShare    float64 `json:"cpuShare"`
	MemoryLabel string  `json:"memoryLabel"`
	MemoryShare float64 `json:"memoryShare"`
}

// Note is one word beside the status pill, with the sentence that explains it.
type Note struct {
	Detail string `json:"detail"`
	Text   string `json:"text"`
}

// Brake is the swap brake. While Engaged, no job starts above the parallel
// limit; the floor is not affected. Reason is a short plain-words explanation.
type Brake struct {
	Engaged bool   `json:"engaged"`
	Reason  string `json:"reason"`
}

// Hog is one app's, or one category's, share of the machine. Name is an app
// bundle name, an executable name or the category's label, never a path or an
// argument. Category is containers, simulators, agents, browsers, ides, other,
// or queue for the queue's own jobs.
type Hog struct {
	Category    string  `json:"category"`
	CPUCores    float64 `json:"cpuCores"`
	MemoryBytes int64   `json:"memoryBytes"`
	Name        string  `json:"name"`
	Processes   int     `json:"processes"`
	Suggestion  string  `json:"suggestion,omitempty"`
}

// Host is one sample of the machine's resources.
type Host struct {
	AvailableMemoryBytes  json.Number `json:"availableMemoryBytes"`
	Complete              *bool       `json:"complete,omitempty"`
	CPUBusyCores          json.Number `json:"cpuBusyCores"`
	CPUCores              json.Number `json:"cpuCores"`
	DiskFreeBytes         json.Number `json:"diskFreeBytes"`
	Machine               string      `json:"machine"`
	MemoryPressure        string      `json:"memoryPressure"`
	SampledAt             json.Number `json:"sampledAt"`
	SwapInBytesPerSecond  json.Number `json:"swapInBytesPerSecond"`
	SwapOutBytesPerSecond json.Number `json:"swapOutBytesPerSecond"`
	SwapUsedBytes         json.Number `json:"swapUsedBytes"`
	TotalMemoryBytes      json.Number `json:"totalMemoryBytes"`
}

// Lane is one lane's definition and current use.
type Lane struct {
	Concurrency *int    `json:"concurrency"`
	Held        int     `json:"held"`
	Label       string  `json:"label"`
	Name        string  `json:"name"`
	Plugin      *string `json:"plugin"`
	Priority    int     `json:"priority"`
	Removed     bool    `json:"removed,omitempty"`
	Running     int     `json:"running"`
	SharesLimit bool    `json:"sharesLimit"`
	Waiting     int     `json:"waiting"`
}

// Plugin is one plugin's load result.
type Plugin struct {
	Error   *string  `json:"error"`
	Lanes   []string `json:"lanes"`
	Loaded  bool     `json:"loaded"`
	Name    string   `json:"name"`
	Warning *string  `json:"warning"`
}
