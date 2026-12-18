package wire

// Advice is what `agent-heavy advice --json` prints: whether the parallel limit
// should change. It only suggests; nothing applies it. Limit is the limit the
// advice is about, null before any queue history exists. OtherAppsPressure is
// true when pressure or kills came from outside the queue.
// Word and Tone are what the System screens show for Action, and Hint the few
// words beside the Parallel menu while the advice says to change the limit.
type Advice struct {
	Action            string        `json:"action"`
	Limit             *int          `json:"limit"`
	Hint              string        `json:"hint"`
	OtherAppsPressure bool          `json:"otherAppsPressure"`
	Reason            string        `json:"reason"`
	Signals           AdviceSignals `json:"signals"`
	Tone              string        `json:"tone"`
	Word              string        `json:"word"`
}

// AdviceSignals are the measurements behind Advice, over the last 7 days at the
// current limit. Shares run from 0 to 1. FullShare is of the minutes with queue
// work; the pressure shares are of the minutes at the limit. QueueKills are the
// Kills that happened while queue jobs held a material share of memory.
type AdviceSignals struct {
	FinishedJobs       int     `json:"finishedJobs"`
	FullShare          float64 `json:"fullShare"`
	Kills              int     `json:"kills"`
	MinutesAtLimit     int     `json:"minutesAtLimit"`
	OtherPressureShare float64 `json:"otherPressureShare"`
	QueueKills         int     `json:"queueKills"`
	QueuePressureShare float64 `json:"queuePressureShare"`
	WaitSeconds        float64 `json:"waitSeconds"`
}
