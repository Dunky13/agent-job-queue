package backend

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Dunky13/agent-job-queue/internal/policy"
	"github.com/Dunky13/agent-job-queue/internal/wire"
)

// The rule table of the queue-length advisor, spec section 6.
const (
	adviceMinJobs           = 30
	adviceMinMinutesAtLimit = 120
	adviceRaiseFullShare    = 0.20
	adviceRaiseWaitSeconds  = 60
	adviceRaisePressure     = 0.02 // Raise needs less than this.
	adviceLowerPressure     = 0.10
	adviceOtherPressure     = 0.10
	adviceLowerKills        = 2
	// Queue jobs hold a material share of memory at either of these.
	adviceMaterialOfTotal = 0.25
	adviceMaterialOfUsed  = 0.50
	// A minute of host_minutes, named h, under memory pressure.
	advicePressured = "(h.pressure<>'normal' OR h.brake=1)"
)

// adviseQueue turns the signals into advice. It reads no scheduling mode: the
// limit is the floor in adaptive mode, and the same evidence moves it.
func adviseQueue(limit int, signals wire.AdviceSignals) wire.Advice {
	advice := wire.Advice{Action: "keep", Signals: signals}
	if limit < 1 {
		advice.Reason = "No queue history yet. It is recorded while Agent Queue runs."
		return advice
	}
	advice.Limit = &limit
	if signals.FinishedJobs < adviceMinJobs || signals.MinutesAtLimit < adviceMinMinutesAtLimit {
		advice.Reason = fmt.Sprintf("Not enough data yet: %d of %d finished jobs and %d of %d minutes at the limit of %d in the last 7 days.",
			signals.FinishedJobs, adviceMinJobs, signals.MinutesAtLimit, adviceMinMinutesAtLimit, limit)
		return advice
	}
	otherKills := signals.Kills - signals.QueueKills
	advice.OtherAppsPressure = signals.OtherPressureShare >= adviceOtherPressure || otherKills >= adviceLowerKills
	causes := []string{}
	if signals.QueuePressureShare >= adviceLowerPressure {
		causes = append(causes, fmt.Sprintf("queue jobs put memory under pressure for %.0f%% of the time at the limit", 100*signals.QueuePressureShare))
	}
	if signals.QueueKills >= adviceLowerKills {
		causes = append(causes, fmt.Sprintf("%d jobs were killed while queue jobs held much of the memory under pressure", signals.QueueKills))
	}
	waiting := signals.FullShare >= adviceRaiseFullShare && signals.WaitSeconds >= adviceRaiseWaitSeconds
	calm := signals.QueuePressureShare+signals.OtherPressureShare < adviceRaisePressure && signals.Kills == 0
	switch {
	case len(causes) > 0 && limit > 1:
		advice.Action = "lower"
		advice.Reason = fmt.Sprintf("Lower the limit to %d: %s.", limit-1, strings.Join(causes, " and "))
	case len(causes) > 0:
		advice.Reason = fmt.Sprintf("Keep the limit at 1, the lowest, although %s.", strings.Join(causes, " and "))
	case advice.OtherAppsPressure && signals.OtherPressureShare < adviceOtherPressure:
		advice.Reason = fmt.Sprintf("Keep the limit at %d: %d jobs were killed under memory pressure caused by other apps. Free memory there.", limit, otherKills)
	case advice.OtherAppsPressure:
		advice.Reason = fmt.Sprintf("Keep the limit at %d: memory was under pressure for %.0f%% of the time at the limit, caused by other apps. Free memory there.", limit, 100*signals.OtherPressureShare)
	case waiting && calm && limit < MaxParallel:
		advice.Action = "raise"
		advice.Reason = fmt.Sprintf("Raise the limit to %d: the queue was full with jobs waiting %.0f%% of the time it was busy, a quarter of jobs waited %.0f seconds or more, and memory stayed free.", limit+1, 100*signals.FullShare, signals.WaitSeconds)
	case waiting && calm:
		advice.Reason = fmt.Sprintf("Keep the limit at %d, the highest, although jobs wait for a slot.", limit)
	case waiting:
		source := ""
		if signals.QueuePressureShare == 0 && signals.QueueKills == 0 {
			source = " caused by other apps"
		}
		advice.Reason = fmt.Sprintf("Keep the limit at %d: jobs wait for a slot, but there was some memory pressure or a killed job%s.", limit, source)
	default:
		advice.Reason = fmt.Sprintf("Keep the limit at %d: jobs rarely wait long for a slot.", limit)
	}
	return advice
}

// Advice measures the four signals from the last 7 days of history at the most
// recently recorded limit. totalMemory is the Mac's physical memory.
func (s *ProfileStore) Advice(totalMemory int64, now float64) (wire.Advice, error) {
	advice, err := s.measureAdvice(totalMemory, now)
	return policy.AdviceWords(advice), err
}

func (s *ProfileStore) measureAdvice(totalMemory int64, now float64) (wire.Advice, error) {
	signals, limit := wire.AdviceSignals{}, 0
	if totalMemory <= 0 {
		return wire.Advice{Action: "keep", Reason: hostWords("This Mac's memory size is not known yet. Advice starts once Agent Queue has sampled it.")}, nil
	}
	if s.empty {
		return adviseQueue(limit, signals), nil
	}
	firstMinute := int64(now)/60 - maxHostMinutes
	since := now - maxHostMinutes*60
	err := s.connection(false, func(c profileSQL) error {
		// A store an earlier build wrote has no history of this kind yet.
		if has, e := profileHasTable(c, "host_minutes"); e != nil || !has {
			return e
		}
		latest, e := profileRow(c, "SELECT parallel_limit FROM host_minutes WHERE minute>? ORDER BY minute DESC LIMIT 1", firstMinute)
		if e != nil || latest == nil {
			return e
		}
		limit = int(metric(latest["parallel_limit"]))
		material := fmt.Sprintf("(h.queue_memory_max>0 AND (h.queue_memory_max>=%g OR h.queue_memory_max>=%g*(%d-h.available_min)))", adviceMaterialOfTotal*float64(totalMemory), adviceMaterialOfUsed, totalMemory)
		minutes, e := profileRows(c, "SELECT h.*,"+advicePressured+" AS pressured,"+material+" AS material FROM host_minutes h WHERE h.minute>? AND h.parallel_limit=?", firstMinute, limit)
		if e != nil {
			return e
		}
		busy, full, queuePressure, otherPressure := 0, 0, 0, 0
		for _, minute := range minutes {
			occupied := int(metric(minute["occupied_max"]))
			if occupied > 0 {
				busy++
			}
			if occupied < limit {
				continue
			}
			signals.MinutesAtLimit++
			if metric(minute["waiting_max"]) > 0 {
				full++
			}
			switch {
			case metric(minute["pressured"]) == 0:
			case metric(minute["material"]) == 1:
				queuePressure++
			default:
				otherPressure++
			}
		}
		if busy > 0 {
			signals.FullShare = float64(full) / float64(busy)
		}
		if signals.MinutesAtLimit > 0 {
			signals.QueuePressureShare = float64(queuePressure) / float64(signals.MinutesAtLimit)
			signals.OtherPressureShare = float64(otherPressure) / float64(signals.MinutesAtLimit)
		}
		// Only jobs sharing the limit record when they were created.
		waits, e := profileRows(c, `SELECT d.started-d.created AS wait FROM run_details d JOIN runs r ON r.token=d.token JOIN host_minutes h ON h.minute=CAST(d.started/60 AS INTEGER) WHERE r.sampled>? AND h.parallel_limit=? AND d.created IS NOT NULL ORDER BY wait`, since, limit)
		if e != nil {
			return e
		}
		if n := len(waits); n > 0 {
			signals.FinishedJobs = n
			// Nearest-rank 75th percentile.
			signals.WaitSeconds = max(0, metric(waits[(3*n-1)/4]["wait"]))
		}
		// A job's last sample is within one minute of its end. queued is null
		// when neither minute was under pressure.
		killed, e := profileRow(c, "SELECT COUNT(queued) AS kills, TOTAL(queued) AS queue_kills FROM (SELECT (SELECT MAX("+material+") FROM host_minutes h WHERE h.minute BETWEEN CAST(r.sampled/60 AS INTEGER)-1 AND CAST(r.sampled/60 AS INTEGER) AND h.parallel_limit=? AND "+advicePressured+") AS queued FROM run_details d JOIN runs r ON r.token=d.token WHERE d.code=137 AND r.sampled>?)", limit, since)
		if e != nil {
			return e
		}
		signals.Kills, signals.QueueKills = int(metric(killed["kills"])), int(metric(killed["queue_kills"]))
		return nil
	})
	if err != nil {
		return wire.Advice{}, err
	}
	return adviseQueue(limit, signals), nil
}

// storedAdvice computes queue advice from stored history, with the hogs the
// controller last published; they are only there while the Mac is short of resources.
func storedAdvice(g *Gate) (wire.Advice, []wire.Hog, error) {
	// The controller's last host sample says how much memory this Mac has.
	status, err := ReadPrivate(filepath.Join(g.State, "resource-status.json"))
	if err != nil && !os.IsNotExist(err) {
		return wire.Advice{}, nil, err
	}
	store, err := NewProfileStore(g.State, true)
	if err != nil {
		return wire.Advice{}, nil, err
	}
	advice, err := store.Advice(int64(metric(obj(status["host"])["totalMemoryBytes"])), resourceNow())
	if err != nil {
		return wire.Advice{}, nil, err
	}
	hogs, err := decodeWire[[]wire.Hog](status["hogs"])
	return advice, hogs, err
}

// AdviceMain prints queue advice, computed on demand from stored history.
func AdviceMain(g *Gate, args []string, stdout io.Writer) error {
	if len(args) > 1 || (len(args) == 1 && args[0] != "--json") {
		return usageError("Usage: agent-heavy advice [--json]")
	}
	advice, hogs, err := storedAdvice(g)
	if err != nil {
		return err
	}
	advice = nameHogs(advice, hogs)
	if len(args) == 1 {
		return json.NewEncoder(stdout).Encode(advice)
	}
	_, err = fmt.Fprintln(stdout, advice.Reason)
	return err
}
