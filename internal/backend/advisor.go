package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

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
	advice.OtherAppsPressure = signals.OtherPressureShare >= adviceOtherPressure
	causes := []string{}
	if signals.QueuePressureShare >= adviceLowerPressure {
		causes = append(causes, fmt.Sprintf("queue jobs put memory under pressure for %.0f%% of the time at the limit", 100*signals.QueuePressureShare))
	}
	if signals.Kills >= adviceLowerKills {
		causes = append(causes, fmt.Sprintf("%d jobs were killed while memory was under pressure", signals.Kills))
	}
	waiting := signals.FullShare >= adviceRaiseFullShare && signals.WaitSeconds >= adviceRaiseWaitSeconds
	calm := signals.QueuePressureShare+signals.OtherPressureShare < adviceRaisePressure && signals.Kills == 0
	switch {
	case len(causes) > 0 && limit > 1:
		advice.Action = "lower"
		advice.Reason = fmt.Sprintf("Lower the limit to %d: %s.", limit-1, strings.Join(causes, " and "))
	case len(causes) > 0:
		advice.Reason = fmt.Sprintf("Keep the limit at 1, the lowest, although %s.", strings.Join(causes, " and "))
	case advice.OtherAppsPressure:
		advice.Reason = fmt.Sprintf("Keep the limit at %d: memory was under pressure for %.0f%% of the time at the limit, caused by other apps. Free memory there.", limit, 100*signals.OtherPressureShare)
	case waiting && calm && limit < MaxParallel:
		advice.Action = "raise"
		advice.Reason = fmt.Sprintf("Raise the limit to %d: the queue was full with jobs waiting %.0f%% of the time it was busy, a quarter of jobs waited %.0f seconds or more, and memory stayed free.", limit+1, 100*signals.FullShare, signals.WaitSeconds)
	case waiting && calm:
		advice.Reason = fmt.Sprintf("Keep the limit at %d, the highest, although jobs wait for a slot.", limit)
	case waiting:
		advice.Reason = fmt.Sprintf("Keep the limit at %d: jobs wait for a slot, but there was some memory pressure or a killed job.", limit)
	default:
		advice.Reason = fmt.Sprintf("Keep the limit at %d: jobs rarely wait long for a slot.", limit)
	}
	return advice
}

// Advice measures the four signals from the last 7 days of history at the most
// recently recorded limit. totalMemory is the Mac's physical memory.
func (s *ProfileStore) Advice(totalMemory int64, now float64) (wire.Advice, error) {
	signals, limit := wire.AdviceSignals{}, 0
	if s.empty || totalMemory <= 0 {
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
		minutes, e := profileRows(c, "SELECT * FROM host_minutes WHERE minute>? AND parallel_limit=?", firstMinute, limit)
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
			if text(minute["pressure"]) == "normal" && metric(minute["brake"]) == 0 {
				continue
			}
			queue, used := metric(minute["queue_memory_max"]), float64(totalMemory)-metric(minute["available_min"])
			if queue >= adviceMaterialOfTotal*float64(totalMemory) || used > 0 && queue >= adviceMaterialOfUsed*used {
				queuePressure++
			} else {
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
		// A job's last sample is within one minute of its end.
		killed, e := profileRow(c, `SELECT COUNT(*) AS kills FROM run_details d JOIN runs r ON r.token=d.token WHERE d.code=137 AND r.sampled>? AND EXISTS (SELECT 1 FROM host_minutes h WHERE h.minute BETWEEN CAST(r.sampled/60 AS INTEGER)-1 AND CAST(r.sampled/60 AS INTEGER) AND h.parallel_limit=? AND h.pressure<>'normal')`, since, limit)
		if e != nil {
			return e
		}
		signals.Kills = int(metric(killed["kills"]))
		return nil
	})
	if err != nil {
		return wire.Advice{}, err
	}
	return adviseQueue(limit, signals), nil
}

// AdviceMain prints queue advice, computed on demand from stored history.
func AdviceMain(g *Gate, args []string, stdout io.Writer) error {
	if len(args) > 1 || (len(args) == 1 && args[0] != "--json") {
		return errors.New("Usage: agent-heavy advice [--json]")
	}
	// The controller's last host sample says how much memory this Mac has.
	status, err := ReadPrivate(filepath.Join(g.State, "resource-status.json"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	store, err := NewProfileStore(g.State, true)
	if err != nil {
		return err
	}
	advice, err := store.Advice(int64(metric(obj(status["host"])["totalMemoryBytes"])), resourceNow())
	if err != nil {
		return err
	}
	if len(args) == 1 {
		return json.NewEncoder(stdout).Encode(advice)
	}
	_, err = fmt.Fprintln(stdout, advice.Reason)
	return err
}
