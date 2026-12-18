package policy

import (
	"fmt"

	"github.com/Dunky13/agent-job-queue/internal/wire"
)

// The sentence a shell shows once an action command succeeded.

func MovedFirst(id int) string { return fmt.Sprintf("Job #%d moved to the front of its lane.", id) }
func MovedLast(id int) string  { return fmt.Sprintf("Job #%d moved to the end of its lane.", id) }
func Started(id int) string {
	return fmt.Sprintf("Job #%d requested to start outside the parallel limit.", id)
}
func Cancelled(id int) string { return fmt.Sprintf("Cancellation requested for job #%d.", id) }
func Resumed() string         { return "Queue resumed." }
func Drained(minutes int) string {
	return fmt.Sprintf("Draining for %s. %s", DrainLabel(minutes), DrainEffect)
}
func Undrained() string         { return "Drain removed. New jobs are accepted." }
func LimitChanged(n int) string { return fmt.Sprintf("Parallel job limit changed to %d.", n) }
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
		Error: fmt.Sprintf("Headroom is a whole percent from %d to %d.", HeadroomMin, HeadroomMax),
		Max:   HeadroomMax, Min: HeadroomMin,
		Text: fmt.Sprintf("From %d to %d percent.", HeadroomMin, HeadroomMax),
	}
}

// Settings fills the policy fields of a settings reading.
func Settings(settings wire.Settings) wire.Settings {
	settings.HeadroomRange = Range()
	return settings
}

// AdviceWords fills the word and tone the System screens show for the advice.
func AdviceWords(advice wire.Advice) wire.Advice {
	advice.Word, advice.Tone = capitalized(advice.Action), wire.ToneCaution
	if advice.Action == "keep" {
		advice.Tone = wire.TonePositive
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

// Rules are the limits and refusals the learning screens apply.
func Rules() wire.LearningRules {
	return wire.LearningRules{
		CPUInvalid:          "Minimum CPU must be at most 1024 cores, or blank for automatic.",
		CPUNumberInvalid:    "Minimum CPU must be a positive number, or blank for automatic.",
		DraftUnsaved:        "Save your correction draft before merging the selection.",
		LabelInvalid:        "Use a name of 1 to 120 printable characters.",
		MaxSelection:        32,
		MemoryInvalid:       "Minimum RAM must be between 1 byte and 1 PiB, or blank for automatic.",
		MemoryNumberInvalid: "Minimum RAM must be a positive number, or blank for automatic.",
		NeedDestination:     "Add the group to keep to the selection first.",
		NeedOther:           "Select another group or workload for this destination.",
		SelectionChanged:    "The merge selection changed. Review it again before confirming.",
		SelectionStale:      "Learning changed. Clear the selection, reload and review the items again.",
		TooMany:             "Select at most 32 groups or workloads per merge.",
		WorkloadChanged:     "The selected workload changed. Review its details before confirming.",
	}
}

// Catalog fills the policy fields of a catalog page.
func Catalog(catalog wire.Catalog) wire.Catalog {
	catalog.ControllerText = ControllerText(catalog.Revision, catalog.ControllerAppliedRevision, catalog.ControllerStatus)
	catalog.Rules = Rules()
	return catalog
}

// Detail fills the policy fields of a group's detail.
func Detail(detail wire.Detail) wire.Detail {
	detail.ControllerText = ControllerText(detail.Revision, detail.ControllerAppliedRevision, detail.ControllerStatus)
	detail.Rules = Rules()
	return detail
}
