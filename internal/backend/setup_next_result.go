package backend

// The answer of `agent-heavy setup next --json`, the same on every platform (ADR 0014, decision 6).

// setupRefusal is a guard's refusal that has its own title for the operator.
type setupRefusal struct{ title, detail string }

func (e *setupRefusal) Error() string { return e.detail }

// setupNextVersion is the schema of `setup next --json`.
const setupNextVersion = 1

// What the shell does now (ADR 0014, decision 6). The shell keeps only presentation state: which step it
// shows and whether a request is in flight.
const (
	setupNone    = "none"    // nothing: setup is complete
	setupInstall = "install" // run setup, showing Reason
	setupFix     = "repair"  // run the approved Repair, then ask again
	setupWait    = "wait"    // jobs or another installer must finish first; ask again later
	setupAsk     = "ask"     // the operator decides about Issues, each with its own recoveries
)

type setupRepair struct {
	Action string `json:"action"`
	JobID  *int   `json:"jobId,omitempty"`
}

type setupNextResult struct {
	SchemaVersion int                     `json:"schemaVersion"`
	Action        string                  `json:"action"`
	Reason        string                  `json:"reason,omitempty"`
	Repair        *setupRepair            `json:"repair,omitempty"`
	Issues        []installPreflightIssue `json:"issues,omitempty"`
}
