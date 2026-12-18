package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Dunky13/agent-job-queue/internal/policy"
	"github.com/Dunky13/agent-job-queue/internal/wire"
)

// Headroom is the share of memory and CPU that admission above the parallel
// limit keeps free, in percent. It never limits the floor.
const (
	headroomMin     = policy.HeadroomMin
	headroomMax     = policy.HeadroomMax
	headroomDefault = 10
)

const (
	headroomMemoryKey = "headroom.memory"
	headroomCPUKey    = "headroom.cpu"
)

// ResourceSettings are the operator's admission settings, stored in
// state/resource-settings.json. A missing file, or a missing key, means the
// default. scheduling.json keeps its own two keys, so an older worker's permit
// check still parses it.
type ResourceSettings struct{ MemoryHeadroom, CPUHeadroom int }

func defaultResourceSettings() ResourceSettings {
	return ResourceSettings{MemoryHeadroom: headroomDefault, CPUHeadroom: headroomDefault}
}

func validHeadroom(value int) bool { return value >= headroomMin && value <= headroomMax }

func resourceSettingsPath(g *Gate) string { return filepath.Join(g.State, "resource-settings.json") }

// LoadResourceSettings reads the settings, refusing unknown keys and values
// outside their range so a hand-edited file fails visibly.
func LoadResourceSettings(g *Gate) (ResourceSettings, error) {
	settings := defaultResourceSettings()
	value, err := ReadPrivate(resourceSettingsPath(g))
	if errors.Is(err, os.ErrNotExist) {
		return settings, nil
	}
	if err != nil {
		// The message reaches the dashboard and agents: no path, no home directory.
		if strings.HasPrefix(err.Error(), "Unsafe private job file") {
			return settings, errors.New("The headroom settings file is not private")
		}
		return settings, errors.New("The headroom settings file cannot be read")
	}
	for key, raw := range value {
		percent, ok := integer(raw)
		if !ok || !validHeadroom(percent) || key != headroomMemoryKey && key != headroomCPUKey {
			return settings, fmt.Errorf("Invalid resource settings; %s must be a whole percent from %d to %d", key, headroomMin, headroomMax)
		}
		if key == headroomMemoryKey {
			settings.MemoryHeadroom = percent
		} else {
			settings.CPUHeadroom = percent
		}
	}
	return settings, nil
}

// wire is the settings as `agent-heavy settings get` prints them.
func (s ResourceSettings) wire() wire.Settings {
	return policy.Settings(wire.Settings{HeadroomCPU: s.CPUHeadroom, HeadroomMemory: s.MemoryHeadroom})
}

// SetResourceSetting changes one setting. The next admission decision reads it.
func SetResourceSetting(g *Gate, key, value string) error {
	percent, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || !validHeadroom(percent) {
		return fmt.Errorf("%s must be a whole percent from %d to %d", key, headroomMin, headroomMax)
	}
	if key != headroomMemoryKey && key != headroomCPUKey {
		return fmt.Errorf("Unknown setting %q; use %s or %s", key, headroomMemoryKey, headroomCPUKey)
	}
	if err := g.Prepare(); err != nil {
		return err
	}
	unlock, err := LockPrivate(g, "resource-settings.lock")
	if err != nil {
		return err
	}
	defer unlock()
	current, err := LoadResourceSettings(g)
	if err != nil {
		return err
	}
	if key == headroomMemoryKey {
		current.MemoryHeadroom = percent
	} else {
		current.CPUHeadroom = percent
	}
	return WritePrivate(resourceSettingsPath(g), Object{headroomMemoryKey: current.MemoryHeadroom, headroomCPUKey: current.CPUHeadroom})
}

// SettingsMain implements `agent-heavy settings get` and `set KEY PERCENT`.
func SettingsMain(g *Gate, args []string, stdout io.Writer) error {
	switch {
	case len(args) == 1 && args[0] == "get":
		current, err := LoadResourceSettings(g)
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(current.wire())
	case (len(args) == 3 || len(args) == 4 && args[3] == "--json") && args[0] == "set":
		if err := SetResourceSetting(g, args[1], args[2]); err != nil {
			return err
		}
		if len(args) == 4 {
			return json.NewEncoder(stdout).Encode(wire.Result{Message: policy.HeadroomSaved(args[1])})
		}
		_, err := fmt.Fprintf(stdout, "agent-heavy: %s %s saved\n", args[1], strings.TrimSpace(args[2]))
		return err
	}
	return usageError("Usage: agent-heavy settings get | set headroom.memory|headroom.cpu PERCENT [--json]")
}
