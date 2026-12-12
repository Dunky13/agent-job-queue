package wire

// Advice is what `agent-heavy advice --json` prints: whether the parallel limit
// should change. It only suggests; nothing applies it. Limit is the limit the
// advice is about, null before any queue history exists. OtherAppsPressure is
// true when memory pressure at the limit came from outside the queue.
type Advice struct {
	Action            string        `json:"action"`
	Limit             *int          `json:"limit"`
	OtherAppsPressure bool          `json:"otherAppsPressure"`
	Reason            string        `json:"reason"`
	Signals           AdviceSignals `json:"signals"`
}

// AdviceSignals are the measurements behind Advice, over the last 7 days at the
// current limit. Shares run from 0 to 1. FullShare is of the minutes with queue
// work; the pressure shares are of the minutes at the limit.
type AdviceSignals struct {
	FinishedJobs       int     `json:"finishedJobs"`
	FullShare          float64 `json:"fullShare"`
	Kills              int     `json:"kills"`
	MinutesAtLimit     int     `json:"minutesAtLimit"`
	OtherPressureShare float64 `json:"otherPressureShare"`
	QueuePressureShare float64 `json:"queuePressureShare"`
	WaitSeconds        float64 `json:"waitSeconds"`
}
