package backend

import (
	"encoding/json"
	"fmt"
	"github.com/Dunky13/agent-job-queue/internal/wire"
	"math"
	"sort"
	"strconv"
	"strings"
)

func profilePredictionGroup(c profileSQL, family string) ([]string, Object, error) {
	has, e := hasProfileLearning(c)
	if e != nil {
		return nil, nil, e
	}
	if !has {
		return []string{family}, Object{}, nil
	}
	member, e := profileRow(c, "SELECT profile FROM learning_members WHERE family=?", family)
	if e != nil {
		return nil, nil, e
	}
	if member == nil {
		return []string{family}, Object{}, nil
	}
	operator, e := profileRow(c, "SELECT * FROM learning_profiles WHERE id=?", member["profile"])
	if e != nil {
		return nil, nil, e
	}
	if operator == nil {
		return nil, nil, fmt.Errorf("Workload grouping is inconsistent")
	}
	rows, e := profileRows(c, "SELECT family FROM learning_members WHERE profile=? ORDER BY family", member["profile"])
	if e != nil {
		return nil, nil, e
	}
	families := []string{}
	for _, row := range rows {
		families = append(families, text(row["family"]))
	}
	return families, operator, nil
}
func (s *ProfileStore) Prediction(identity Object, machine string) (Object, error) {
	if !validProfileIdentity(identity) {
		return nil, fmt.Errorf("Invalid workload identity")
	}
	if machine == "" {
		return nil, fmt.Errorf("A prediction needs a machine identity")
	}
	if s.empty {
		return Object{"memoryBytes": GiB, "cpuCores": 2.0, "durationSeconds": nil, "samples": 0, "familySamples": 0, "confidence": "unknown", "confident": false, "source": "prior"}, nil
	}
	var result Object
	e := s.connection(false, func(c profileSQL) error {
		var err error
		result, err = profilePrediction(c, text(identity["family"]), text(identity["family"]), text(identity["variant"]), profileDigest([]any{"machine-v1", machine}), nil)
		return err
	})
	return result, e
}

// profilePrediction estimates family within member's group. An empty family is
// a workload the group has not seen, which is what a group estimate describes.
func profilePrediction(c profileSQL, member, family, variant, machine string, candidate []string) (Object, error) {
	families, operator, e := profilePredictionGroup(c, member)
	if e != nil {
		return nil, e
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(families)), ",")
	args := []any{machine}
	for _, f := range families {
		args = append(args, f)
	}
	envelopes, e := profileRows(c, "SELECT * FROM envelopes WHERE machine=? AND family IN ("+placeholders+")", args...)
	if e != nil {
		return nil, e
	}
	has, e := hasProfileLearning(c)
	if e != nil {
		return nil, e
	}
	if has {
		retained, e := profileRows(c, "SELECT * FROM learning_retained WHERE machine=? AND family IN ("+placeholders+")", args...)
		if e != nil {
			return nil, e
		}
		envelopes = append(envelopes, retained...)
	}
	runArgs := append(append([]any{}, args...), resourceNow()-90*profileDay)
	runs, e := profileRunRows(c, " WHERE machine=? AND family IN ("+placeholders+") AND sampled>=?", runArgs...)
	if e != nil {
		return nil, e
	}
	floors := []Object{}
	if metric(operator["ignore_legacy"]) == 0 {
		floors, e = profileRows(c, "SELECT memory,cpu FROM floors WHERE machine IN (?, '*')", machine)
		if e != nil {
			return nil, e
		}
	}
	// An unregistered workload has no group row, so no pins.
	pins, e := profilePins(c, text(operator["id"]))
	if e != nil {
		return nil, e
	}
	return profileEstimate(family, variant, operator, envelopes, runs, floors, profileSignificantFeatures(runs, pins), candidate), nil
}

// profileEstimate is shared by individual reads and a collection's batched snapshot.
// significant lists the group's features estimates may not borrow across, and
// candidate the features of the job being estimated, nil when unknown.
func profileEstimate(family, variant string, operator Object, envelopes, runs, floors []Object, significant []wire.Significance, candidate []string) Object {
	now := resourceNow()
	exact := []Object{}
	sibling := false
	for _, row := range envelopes {
		if text(row["family"]) == family && text(row["variant"]) == variant {
			exact = append(exact, row)
		} else {
			sibling = true
		}
	}
	samples, recent, familySamples := 0, 0, 0
	var latest Object
	for _, row := range runs {
		if metric(row["success"]) != 0 && metric(row["sampled"]) >= now-30*profileDay {
			familySamples++
		}
		if text(row["family"]) != family || text(row["variant"]) != variant {
			continue
		}
		if metric(row["success"]) != 0 {
			samples++
			if metric(row["sampled"]) >= now-30*profileDay {
				recent++
			}
		}
		if latest == nil || metric(row["sampled"]) > metric(latest["sampled"]) {
			latest = row
		}
	}
	borrowing := len(exact) > 0 && recent < 5 && sibling
	useExact := len(exact) > 0 && !borrowing
	selected := envelopes
	if !borrowing && len(exact) > 0 {
		selected = exact
	}
	// A significant parameter stops borrowing across it: only siblings that share
	// it count, and with three of those their runs alone set the estimate.
	// A group estimate has no family, so it describes every sibling.
	if narrowing := profileNarrowing(runs, significant, candidate); len(narrowing) > 0 && family != "" {
		matched := profileMatchedRuns(runs, narrowing, candidate)
		// Each feature has two workloads behind it, but their intersection may not.
		if profileGuarded(significant, narrowing) && profileFamilies(matched) < 2 {
			matched = nil
		}
		familySamples = 0
		for _, row := range matched {
			if metric(row["sampled"]) >= now-30*profileDay {
				familySamples++
			}
		}
		if !useExact && len(matched) >= minimumMatchedRuns {
			selected = append(append([]Object{}, exact...), matched...)
		}
	}
	source := "prior"
	if useExact {
		source = "variant"
	} else if len(envelopes) > 0 {
		source = "family"
	}
	minimumMemory, minimumCPU := metric(operator["memory_floor"]), metric(operator["cpu_floor"])
	memoryFloor, cpuFloor := max(float64(GiB), minimumMemory), max(2.0, minimumCPU)
	for _, row := range floors {
		memoryFloor = max(memoryFloor, metric(row["memory"]))
		cpuFloor = max(cpuFloor, metric(row["cpu"]))
	}
	if len(selected) == 0 {
		return Object{"memoryBytes": profileCeilInteger(memoryFloor), "cpuCores": cpuFloor, "durationSeconds": nil, "samples": 0, "familySamples": 0, "confidence": "unknown", "confident": false, "source": source}
	}
	// The own family counts in full. Each other family counts once and one in
	// ten of them, the highest, is set aside, so a single unusual workload cannot
	// set a large group's estimate. Under ten others share their largest peak.
	latestAt := 0.0
	var peak [3]float64 // memory, cpu, duration
	others := map[string]*[3]float64{}
	for _, row := range selected {
		latestAt = max(latestAt, metric(row["sampled"]))
		target := &peak
		if other := text(row["family"]); other != family {
			if others[other] == nil {
				others[other] = &[3]float64{}
			}
			target = others[other]
		}
		for i, key := range []string{"memory", "cpu", "duration"} {
			target[i] = max(target[i], metric(row[key]))
		}
	}
	for i := range peak {
		shared := make([]float64, 0, len(others))
		for _, other := range others {
			shared = append(shared, other[i])
		}
		if len(shared) > 0 {
			sort.Float64s(shared)
			peak[i] = max(peak[i], shared[(len(shared)*9+9)/10-1])
		}
	}
	maxMemory, maxCPU, maxDuration := peak[0], peak[1], peak[2]
	age := max(0.0, now-latestAt)
	margin := 1.5
	if useExact {
		margin = 1.25
	}
	factor := max(.75, 1-max(0.0, age-30*profileDay)/(240*profileDay))
	memory, cpu := maxMemory*margin*factor, maxCPU*margin*factor
	confidence := "low"
	if useExact {
		confidence = profileExactConfidence(recent)
	}
	if age > 30*profileDay || (latest != nil && metric(latest["success"]) == 0) {
		confidence = "low"
	}
	// Confident estimates may run above the parallel limit. An exact estimate
	// needs medium or high confidence. A family estimate needs five recent
	// successful sibling runs and a candidate whose latest run did not fail.
	confident := confidence == "medium" || confidence == "high" || source == "family" && familySamples >= 5 && (latest == nil || metric(latest["success"]) != 0)
	// The prior's 1 GiB and 2 cores stand in for missing evidence. A confident
	// estimate rests on measured peaks with their margin, so it keeps only the
	// small and operator floors.
	if !confident && (!useExact || recent < 5) {
		memory = max(memory, memoryFloor)
		cpu = max(cpu, cpuFloor)
	} else {
		memory = max(memory, 64*1024*1024, minimumMemory)
		cpu = max(cpu, .1, minimumCPU)
		for _, row := range floors {
			memory = max(memory, metric(row["memory"]))
			cpu = max(cpu, metric(row["cpu"]))
		}
	}
	var duration any
	if maxDuration > 0 {
		duration = maxDuration * margin
	}
	return Object{"memoryBytes": profileCeilInteger(memory), "cpuCores": max(profileRoundedCPU(cpu), minimumCPU), "durationSeconds": duration, "samples": samples, "familySamples": familySamples, "confidence": confidence, "confident": confident, "source": source}
}
func (s *ProfileStore) Record(runToken string, identity Object, machine string, metrics Object, complete bool, exitCode *int) error {
	if metrics == nil {
		return fmt.Errorf("Invalid resource metrics")
	}
	if !validProfileIdentity(identity) {
		return fmt.Errorf("Invalid workload identity")
	}
	if runToken == "" || machine == "" {
		return fmt.Errorf("A resource sample needs a token and machine identity")
	}
	values := map[string]float64{}
	for _, key := range []string{"memoryBytes", "cpuSeconds", "durationSeconds", "cpuCores", "sampledAt"} {
		value, exists := metrics[key]
		if !exists {
			value = 0
			if key == "sampledAt" {
				value = resourceNow()
			}
		}
		n, e := profileNumber(value, key)
		if e != nil {
			return e
		}
		values[key] = n
	}
	memory := math.Ceil(values["memoryBytes"])
	if memory >= 9223372036854775808 || values["sampledAt"] > resourceNow()+300 {
		return fmt.Errorf("Resource metric is out of range")
	}
	cpu := values["cpuCores"]
	if values["durationSeconds"] > 0 {
		cpu = max(cpu, values["cpuSeconds"]/values["durationSeconds"])
	}
	if math.IsInf(cpu, 0) || math.IsNaN(cpu) {
		return fmt.Errorf("Invalid resource metric: cpuCores")
	}
	family, variant, context := text(identity["family"]), text(identity["variant"]), text(identity["context"])
	hashedToken, hashedMachine := profileDigest([]any{"run-v1", runToken}), profileDigest([]any{"machine-v1", machine})
	success := 0
	if complete && exitCode != nil && *exitCode == 0 && memory > 0 && values["durationSeconds"] > 0 {
		success = 1
	}
	var features any
	if list := profileFeatureList(metrics["features"]); list != nil {
		encoded, e := json.Marshal(list)
		if e != nil {
			return e
		}
		features = string(encoded)
	}
	optional := func(key string) any {
		if n, ok := number(metrics[key]); ok && n > 0 && !math.IsInf(n, 0) {
			return n
		}
		return nil
	}
	var code any
	// A forced cancel also ends with 137; queue advice must not read it as a kill.
	if exitCode != nil && metrics["cancelled"] != true {
		code = *exitCode
	}
	return s.connection(true, func(c profileSQL) error {
		reset, e := profileRow(c, "SELECT sampled FROM learning_resets WHERE family=?", family)
		if e != nil {
			return e
		}
		if reset != nil && values["sampledAt"] <= metric(reset["sampled"]) {
			return nil
		}
		prior, e := profileRow(c, "SELECT family,variant,machine FROM runs WHERE token=?", hashedToken)
		if e != nil {
			return e
		}
		if prior != nil && (text(prior["family"]) != family || text(prior["variant"]) != variant || text(prior["machine"]) != hashedMachine) {
			return fmt.Errorf("A resource token cannot change workload identity")
		}
		if e = profileExec(c, `INSERT INTO runs VALUES (?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(token) DO UPDATE SET memory=MAX(memory,excluded.memory),cpu=MAX(cpu,excluded.cpu),cpu_seconds=MAX(cpu_seconds,excluded.cpu_seconds),duration=MAX(duration,excluded.duration),sampled=CASE WHEN success=1 AND excluded.success=0 THEN sampled ELSE MAX(sampled,excluded.sampled) END,success=MAX(success,excluded.success)`, hashedToken, family, variant, context, hashedMachine, int64(memory), cpu, values["cpuSeconds"], values["durationSeconds"], values["sampledAt"], success); e != nil {
			return e
		}
		if e = profileExec(c, `INSERT INTO envelopes VALUES (?,?,?,?,?,?,?) ON CONFLICT(machine,family,variant) DO UPDATE SET memory=MAX(memory,excluded.memory),cpu=MAX(cpu,excluded.cpu),duration=MAX(duration,excluded.duration),sampled=MAX(sampled,excluded.sampled)`, hashedMachine, family, variant, int64(memory), cpu, values["durationSeconds"], values["sampledAt"]); e != nil {
			return e
		}
		if e = profileExec(c, "DELETE FROM runs WHERE token IN (SELECT token FROM runs ORDER BY sampled DESC LIMIT -1 OFFSET ?)", maxProfileRuns); e != nil {
			return e
		}
		if e = profileExec(c, `INSERT INTO run_details VALUES (?,?,?,?,?) ON CONFLICT(token) DO UPDATE SET features=COALESCE(excluded.features,features),created=COALESCE(excluded.created,created),started=COALESCE(excluded.started,started),code=COALESCE(excluded.code,code)`, hashedToken, features, optional("created"), optional("started"), code); e != nil {
			return e
		}
		if e = profileExec(c, "DELETE FROM run_details WHERE token NOT IN (SELECT token FROM runs)"); e != nil {
			return e
		}
		overflow, e := profileRows(c, "SELECT * FROM envelopes ORDER BY sampled DESC LIMIT -1 OFFSET ?", maxProfileEnvelopes)
		if e != nil {
			return e
		}
		for _, row := range overflow {
			if e = profileExec(c, `INSERT INTO learning_retained VALUES (?,?,?,?,?,?,?) ON CONFLICT(machine,family,variant) DO UPDATE SET memory=MAX(memory,excluded.memory),cpu=MAX(cpu,excluded.cpu),duration=MAX(duration,excluded.duration),sampled=MAX(sampled,excluded.sampled)`, row["machine"], row["family"], row["variant"], row["memory"], row["cpu"], row["duration"], row["sampled"]); e != nil {
				return e
			}
			if e = profileExec(c, "DELETE FROM envelopes WHERE machine=? AND family=? AND variant=?", row["machine"], row["family"], row["variant"]); e != nil {
				return e
			}
		}
		// History past the outer bound is forgotten, so its workload starts again like
		// one never seen. Kept as a machine floor, it only ever raised every estimate.
		return profileExec(c, "DELETE FROM learning_retained WHERE rowid IN (SELECT rowid FROM learning_retained ORDER BY sampled DESC LIMIT -1 OFFSET ?)", maxRetainedEnvelopes)
	})
}

// profileExactConfidence grades an exact variant by its recent successes.
func profileExactConfidence(recent int) string {
	switch {
	case recent >= 12:
		return "high"
	case recent >= 5:
		return "medium"
	}
	return "low"
}

func profileCeilInteger(value float64) any {
	rounded := math.Ceil(value)
	if rounded < 9223372036854775808 {
		return int64(rounded)
	}
	return json.Number(strconv.FormatFloat(rounded, 'f', 0, 64))
}
func profileRoundedCPU(value float64) float64 {
	rounded, e := strconv.ParseFloat(strconv.FormatFloat(value, 'f', 3, 64), 64)
	if e != nil {
		return value
	}
	return rounded
}
