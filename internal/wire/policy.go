package wire

// What the shells render of the queue's policy (ADR 0014 decisions 2 to 5):
// words, tones, marks and the state of every action. The Go policy package
// computes them; a shell never decides any of them itself.

// Tones a shell maps to its color tokens.
const (
	ToneNeutral  = "neutral"
	TonePositive = "positive"
	ToneCaution  = "caution"
	ToneCritical = "critical"
)

// Marks are the queue's icon states.
const (
	MarkIdle      = "idle"
	MarkRunning   = "running"
	MarkPaused    = "paused"
	MarkDraining  = "draining"
	MarkAttention = "attention"
)

// Action is one control. Visible says whether a shell shows it at all, and
// Enabled whether it may be used; Reason says why not, and is empty while the
// action is enabled. Confirm is set for an action a shell must confirm first.
type Action struct {
	Confirm *Confirm `json:"confirm,omitempty"`
	Enabled bool     `json:"enabled"`
	Reason  string   `json:"reason,omitempty"`
	Visible bool     `json:"visible"`
}

// Confirm is the confirmation a shell asks before it sends an action: the
// title and body, and the labels of its two buttons.
type Confirm struct {
	Action  string `json:"action"`
	Body    string `json:"body"`
	Decline string `json:"decline"`
	Title   string `json:"title"`
}

// JobActions are the actions on one job. Next and Last are visible only while
// they would change the job's place in its lane. OpenLog is the row's button for a
// finished job that kept a log. Pause is visible for a running command and
// Resume for a paused one.
type JobActions struct {
	Cancel  Action `json:"cancel"`
	Last    Action `json:"last"`
	Next    Action `json:"next"`
	OpenLog Action `json:"openLog"`
	Pause   Action `json:"pause"`
	Resume  Action `json:"resume"`
	Start   Action `json:"start"`
}

// Choice is one allowed value of a queue action. A choice is disabled while it
// is the value already set.
type Choice[T int | string] struct {
	Enabled bool   `json:"enabled"`
	Label   string `json:"label"`
	Value   T      `json:"value"`
}

// ChoiceAction is a queue action that takes one of a fixed list of values.
type ChoiceAction[T int | string] struct {
	Choices []Choice[T] `json:"choices"`
	Action
}

// DrainAction is the drain choice with the sentence that says what a drain does.
type DrainAction struct {
	Choices []Choice[int] `json:"choices"`
	Effect  string        `json:"effect"`
	Action
}

// QueueActions are the actions on the queue as a whole.
type QueueActions struct {
	Drain      DrainAction          `json:"drain"`
	Limit      ChoiceAction[int]    `json:"limit"`
	Resume     Action               `json:"resume"`
	Scheduling ChoiceAction[string] `json:"scheduling"`
	Undrain    Action               `json:"undrain"`
}

// Result is what an action command prints with --json: the sentence the shell
// shows after the action succeeded. A refusal is an error carrying its reason.
type Result struct {
	Message string `json:"message"`
}

// HeadroomRange is the whole percents the headroom accepts, with the sentence
// that names them and the ones that refuse anything else, one per resource.
type HeadroomRange struct {
	CPUError    string `json:"cpuError"`
	Max         int    `json:"max"`
	MemoryError string `json:"memoryError"`
	Min         int    `json:"min"`
	Text        string `json:"text"`
}

// LearningRules are the limits and refusals the learning screens apply before
// they send a change. A catalog carries them, so no shell restates them.
type LearningRules struct {
	CPUInvalid          string `json:"cpuInvalid"`
	CPUNumberInvalid    string `json:"cpuNumberInvalid"`
	DraftUnsaved        string `json:"draftUnsaved"`
	LabelInvalid        string `json:"labelInvalid"`
	MaxCPUCores         int    `json:"maxCpuCores"`
	MaxLabelLength      int    `json:"maxLabelLength"`
	MaxMemoryBytes      int64  `json:"maxMemoryBytes"`
	MaxSearchLength     int    `json:"maxSearchLength"`
	MaxSelection        int    `json:"maxSelection"`
	MemoryInvalid       string `json:"memoryInvalid"`
	MemoryNumberInvalid string `json:"memoryNumberInvalid"`
	NeedDestination     string `json:"needDestination"`
	NeedOther           string `json:"needOther"`
	SearchInvalid       string `json:"searchInvalid"`
	SelectionChanged    string `json:"selectionChanged"`
	SelectionStale      string `json:"selectionStale"`
	TooMany             string `json:"tooMany"`
	WorkloadChanged     string `json:"workloadChanged"`
}
