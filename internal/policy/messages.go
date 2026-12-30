package policy

import (
	"fmt"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/wire"
)

// The sentence a shell shows once an action command succeeded.

// MovedFirst is the result of Run next.
func MovedFirst(id int) string { return fmt.Sprintf("Job #%d moved to the front of its lane.", id) }

// MovedLast is the result of Move to end.
func MovedLast(id int) string { return fmt.Sprintf("Job #%d moved to the end of its lane.", id) }

// MovedAllFirst is the result of moving count jobs to the front at once.
func MovedAllFirst(count int) string {
	return fmt.Sprintf("%d jobs moved to the front of their lanes.", count)
}

// MovedAllLast is the result of moving count jobs to the end at once.
func MovedAllLast(count int) string {
	return fmt.Sprintf("%d jobs moved to the end of their lanes.", count)
}

// Started is the result of Start now.
func Started(id int) string {
	return fmt.Sprintf("Job #%d requested to start outside the parallel limit.", id)
}

// Cancelled is the result of Cancel.
func Cancelled(id int) string { return fmt.Sprintf("Cancellation requested for job #%d.", id) }

// JobPaused is the result of Pause on a running job.
func JobPaused(id int) string { return fmt.Sprintf("Job #%d paused.", id) }

// JobResumed is the result of Resume on a paused job.
func JobResumed(id int) string { return fmt.Sprintf("Job #%d resumed.", id) }

// Resumed is the result of Resume.
func Resumed() string { return "Queue resumed." }

// Drained is the result of a drain: its length, when the command named one (a
// drain that is already active keeps its end), and what it does to the jobs.
func Drained(length time.Duration, lengthGiven, cancelQueued, cancelRunning bool) string {
	effect := DrainEffect(cancelQueued, cancelRunning)
	if !lengthGiven {
		return "Draining. " + effect
	}
	return fmt.Sprintf("Draining for %s. %s", DrainLabel(length), effect)
}

// Undrained is the result of Stop draining.
func Undrained() string { return "Drain removed. New jobs are accepted." }

// LimitChanged is the result of a parallel limit change.
func LimitChanged(limit int) string { return fmt.Sprintf("Parallel job limit changed to %d.", limit) }

// SchedulingChanged is the result of a scheduling mode change.
func SchedulingChanged(mode string) string {
	return fmt.Sprintf("Scheduling changed to %s.", ModeLabel(mode))
}

// HeadroomSaved is the sentence after a headroom was saved; key is
// "headroom.memory" or "headroom.cpu".
func HeadroomSaved(key string) string {
	name := "CPU"
	if key == "headroom.memory" {
		name = "Memory"
	}
	return name + " headroom saved. The next admission decision uses it."
}

// Range is the headroom range with its two sentences.
func Range() wire.HeadroomRange {
	return wire.HeadroomRange{
		CPUError:    fmt.Sprintf("CPU headroom is a whole percent from %d to %d.", HeadroomMin, HeadroomMax),
		MemoryError: fmt.Sprintf("Memory headroom is a whole percent from %d to %d.", HeadroomMin, HeadroomMax),
		Max:         HeadroomMax, Min: HeadroomMin,
		Text: fmt.Sprintf("From %d to %d percent.", HeadroomMin, HeadroomMax),
	}
}

// Settings fills the policy fields of a settings reading.
func Settings(settings wire.Settings) wire.Settings {
	settings.HeadroomRange = Range()
	return settings
}

// AdviceWords fills the word, tone and hint the screens show for the advice.
// The hint is empty unless the advice says to change its limit.
func AdviceWords(advice wire.Advice) wire.Advice {
	advice.Word, advice.Tone, advice.Hint = capitalized(advice.Action), wire.ToneCaution, ""
	if advice.Action == "keep" {
		advice.Tone = wire.TonePositive
	}
	if advice.Limit != nil {
		switch {
		case advice.Action == "raise":
			advice.Hint = fmt.Sprintf("Advice: raise to %d", *advice.Limit+1)
		case advice.Action == "lower" && *advice.Limit > 1:
			advice.Hint = fmt.Sprintf("Advice: lower to %d", *advice.Limit-1)
		}
	}
	return advice
}

// Learning change results.
const (
	CorrectionsSaved = "Workload corrections saved."
	Combined         = "Selected groups and workloads merged. History and minimum reservations are preserved."
	Split            = "Workload ungrouped. Its measurements are preserved and it stays out of automatic grouping."
	PinCleared       = "Pin cleared. Significance follows the measured runs again."
	PinSaved         = "Pin saved. Estimates follow it from the next job."
	Reset            = "Measurements reset. Naming, grouping and minimum reservations are preserved."
)

// LearningMessage is the sentence after a learning change applied; operation is
// the one `profiles` was asked for and pin the pin a significance change set,
// empty when it cleared one.
func LearningMessage(operation, pin string) string {
	switch operation {
	case "edit":
		return CorrectionsSaved
	case "combine", "merge":
		return Combined
	case "split":
		return Split
	case "reset":
		return Reset
	case "significance":
		if pin == "" {
			return PinCleared
		}
		return PinSaved
	}
	return ""
}

// ControllerText says whether the resource controller has applied the learning.
func ControllerText(revision int, applied *int, status string) string {
	switch {
	case applied != nil && *applied >= revision:
		return "Controller has applied these corrections."
	case status != "" && status != "applied":
		return fmt.Sprintf("Controller: %s. Corrections take effect on its next fresh pass. Active jobs continue.", status)
	}
	return "Waiting for the controller to apply these corrections. Active jobs continue."
}

// MemoryWords names a byte count in the largest unit that divides it.
func MemoryWords(bytes int64) string {
	for _, unit := range []struct {
		size int64
		name string
	}{{1 << 50, "PiB"}, {1 << 40, "TiB"}, {1 << 30, "GiB"}, {1 << 20, "MiB"}, {1 << 10, "KiB"}} {
		if bytes%unit.size == 0 {
			return fmt.Sprintf("%d %s", bytes/unit.size, unit.name)
		}
	}
	return plural(int(bytes), "byte")
}

// Rules are the limits and refusals the learning screens apply. The sentences
// are built from the same numbers the backend validates with.
func Rules() wire.LearningRules {
	return wire.LearningRules{
		CPUInvalid:          fmt.Sprintf("Minimum CPU must be at most %d cores, or blank for automatic.", MaxCPUFloorCores),
		CPUNumberInvalid:    "Minimum CPU must be a positive number, or blank for automatic.",
		DraftUnsaved:        "Save your correction draft before merging the selection.",
		LabelInvalid:        fmt.Sprintf("Use a name of 1 to %d printable characters.", MaxLabelLength),
		MaxCPUCores:         MaxCPUFloorCores,
		MaxLabelLength:      MaxLabelLength,
		MaxMemoryBytes:      MaxMemoryFloorBytes,
		MaxSearchLength:     MaxSearchLength,
		MaxSelection:        MaxSelection,
		MemoryInvalid:       fmt.Sprintf("Minimum RAM must be between 1 byte and %s, or blank for automatic.", MemoryWords(MaxMemoryFloorBytes)),
		MemoryNumberInvalid: "Minimum RAM must be a positive number, or blank for automatic.",
		NeedDestination:     "Add the group to keep to the selection first.",
		NeedOther:           "Select another group or workload for this destination.",
		SearchInvalid:       fmt.Sprintf("Search with up to %d printable characters.", MaxSearchLength),
		SelectionChanged:    "The merge selection changed. Review it again before confirming.",
		SelectionStale:      "Learning changed. Clear the selection, reload and review the items again.",
		TooMany:             fmt.Sprintf("Select at most %d groups or workloads per merge.", MaxSelection),
		WorkloadChanged:     "The selected workload changed. Review its details before confirming.",
	}
}

// confidenceWords is a profile's confidence as a word in its tone: "High confidence".
func confidenceWords(profile wire.Profile) wire.Profile {
	profile.ConfidenceText, profile.ConfidenceTone = capitalized(profile.Confidence)+" confidence", wire.ToneNeutral
	switch profile.Confidence {
	case "high":
		profile.ConfidenceTone = wire.TonePositive
	case "low":
		profile.ConfidenceTone = wire.ToneCaution
	}
	return profile
}

// Catalog fills the policy fields of a catalog page.
func Catalog(catalog wire.Catalog) wire.Catalog {
	catalog.ControllerText = ControllerText(catalog.Revision, catalog.ControllerAppliedRevision, catalog.ControllerStatus)
	catalog.Rules = Rules()
	for index, profile := range catalog.Profiles {
		catalog.Profiles[index] = confidenceWords(profile)
	}
	return catalog
}

// Detail fills the policy fields of a group's detail.
func Detail(detail wire.Detail) wire.Detail {
	detail.ControllerText = ControllerText(detail.Revision, detail.ControllerAppliedRevision, detail.ControllerStatus)
	detail.Rules = Rules()
	detail.Profile = confidenceWords(detail.Profile)
	return detail
}

const openLogUnavailable = "Only a finished job that kept a log can open it."

const (
	pauseUnavailable  = "Only a running command can be paused."
	resumeUnavailable = "Only a paused job can be resumed."
)
